// Command mockupstream is the stand-in OpenAI-compatible provider of the
// benchmark. Chat completions answer after a fixed delay; embeddings are
// computed from the input text and answer at once, so a retrieval measurement
// is the gateway and the database and nothing else.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"log"
	"math"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"
)

const (
	defaultDelay = 50 * time.Millisecond
	// answerWords is the length of every completion; each word is one stream chunk.
	answerWords = 32
)

type server struct {
	delay time.Duration
	dims  int
	words []string
}

type chatRequest struct {
	Model         string `json:"model"`
	Stream        bool   `json:"stream"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

type usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func main() {
	delay := defaultDelay
	if v := os.Getenv("BENCH_UPSTREAM_DELAY"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			log.Fatalf("invalid BENCH_UPSTREAM_DELAY %q: %v", v, err) //nolint:gosec // G706: the operator's own setting, quoted
		}
		delay = d
	}
	listen := flag.String("listen", ":9100", "listen address")
	flag.DurationVar(&delay, "delay", delay, "time to the first byte of a chat completion")
	dims := flag.Int("dims", 768, "width of the embedding vectors")
	flag.Parse()
	if delay < 0 || *dims < 1 {
		log.Fatal("delay must not be negative and dims must be positive")
	}

	s := &server{delay: delay, dims: *dims, words: make([]string, answerWords)}
	for i := range s.words {
		s.words[i] = fmt.Sprintf("word%d ", i)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", s.chat)
	mux.HandleFunc("POST /v1/embeddings", s.embeddings)
	mux.HandleFunc("GET /healthz", s.health)
	srv := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("mock upstream on %q, delay %s, %d dimensions", *listen, delay, *dims) //nolint:gosec // G706: the operator's own setting, quoted
	log.Fatal(srv.ListenAndServe())
}

// health also reports the settings, so the report records the values the mock
// really ran with.
func (s *server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{
		"delay_ms":       float64(s.delay) / float64(time.Millisecond),
		"embedding_dims": s.dims,
	})
}

func (s *server) chat(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	select {
	case <-time.After(s.delay):
	case <-r.Context().Done():
		return
	}
	tokens := usage{PromptTokens: 16, CompletionTokens: answerWords, TotalTokens: 16 + answerWords}
	now := time.Now().Unix()
	if !req.Stream {
		writeJSON(w, map[string]any{
			"id": "chatcmpl-bench", "object": "chat.completion", "created": now, "model": req.Model,
			"choices": []any{map[string]any{
				"index": 0, "finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": strings.Join(s.words, "")},
			}},
			"usage": tokens,
		})
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(choices []any, extra *usage) bool {
		body := map[string]any{"id": "chatcmpl-bench", "object": "chat.completion.chunk",
			"created": now, "model": req.Model, "choices": choices}
		if extra != nil {
			body["usage"] = extra
		}
		b, err := json.Marshal(body)
		if err != nil {
			return false
		}
		_, err = fmt.Fprintf(w, "data: %s\n\n", b)
		return err == nil
	}
	for i, word := range s.words {
		delta := map[string]any{"content": word}
		if i == 0 {
			delta["role"] = "assistant"
		}
		if !chunk([]any{map[string]any{"index": 0, "delta": delta, "finish_reason": nil}}, nil) {
			return
		}
		flusher.Flush()
	}
	if !chunk([]any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}}, nil) {
		return
	}
	if req.StreamOptions != nil && req.StreamOptions.IncludeUsage && !chunk([]any{}, &tokens) {
		return
	}
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

func (s *server) embeddings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	data := make([]any, len(req.Input))
	tokens := 0
	for i, text := range req.Input {
		data[i] = map[string]any{"object": "embedding", "index": i, "embedding": embed(text, s.dims)}
		tokens += (len(text) + 3) / 4
	}
	writeJSON(w, map[string]any{"object": "list", "model": req.Model, "data": data,
		"usage": map[string]int{"prompt_tokens": tokens, "total_tokens": tokens}})
}

// embed hashes the words of a text into a unit vector. It is deterministic,
// and texts that share words end up close, so the vector side of a hybrid
// search has something real to order.
func embed(text string, dims int) []float32 {
	vec := make([]float64, dims)
	// A constant component keeps a text without words off the zero vector,
	// which has no cosine distance.
	vec[0] = 0.01
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, word := range words {
		h := fnv.New64a()
		_, _ = h.Write([]byte(word))
		sum := h.Sum64()
		sign := 1.0
		if sum&(1<<63) != 0 {
			sign = -1.0
		}
		vec[sum%uint64(dims)] += sign //nolint:gosec // G115: dims is checked to be positive at startup
	}
	var norm float64
	for _, v := range vec {
		norm += v * v
	}
	norm = math.Sqrt(norm)
	out := make([]float32, dims)
	for i, v := range vec {
		if norm > 0 {
			out[i] = float32(v / norm)
		}
	}
	return out
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
