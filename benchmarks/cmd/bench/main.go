// Command bench seeds a fresh Ragmux instance through its admin API, loads it
// and writes results.json and results.md. It measures proxy overhead against
// the mock upstream in ../mockupstream and the latency of POST /v1/retrieve.
//
// Footprint figures (memory, image sizes) come from the container engine, which
// this program cannot see: benchmarks/run.sh passes them in as -fact flags.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	modeNonStream = "non_stream"
	modeStream    = "stream_ttfb"

	targetDirect  = "direct"
	targetGateway = "gateway"

	// The headline figures of the report: what one request at a time pays.
	headlineConcurrency = 1

	uploadBatch    = 50
	queryCount     = 512
	vocabularySize = 4000
	// The gateway refuses an upload once this many documents are waiting
	// (MAX_PENDING_DOCUMENTS), and the benchmark runs with the default.
	maxDocuments = 1000
)

type config struct {
	gateway     string
	upstream    string
	adminUser   string
	adminPass   string
	out         string
	duration    time.Duration
	warmup      time.Duration
	concurrency []int
	retrieve    []int
	documents   int
	facts       map[string]string
}

type latency struct {
	Requests int     `json:"requests"`
	Errors   int     `json:"errors"`
	RPS      float64 `json:"requests_per_second"`
	P50      float64 `json:"p50_ms"`
	P95      float64 `json:"p95_ms"`
	P99      float64 `json:"p99_ms"`
}

type percentiles struct {
	P50 float64 `json:"p50"`
	P95 float64 `json:"p95"`
	P99 float64 `json:"p99"`
}

type proxyRow struct {
	Mode        string      `json:"mode"`
	Concurrency int         `json:"concurrency"`
	Direct      latency     `json:"direct"`
	Gateway     latency     `json:"gateway"`
	Overhead    percentiles `json:"overhead_ms"`
}

type retrieveRow struct {
	Concurrency int `json:"concurrency"`
	latency
}

type report struct {
	SchemaVersion int    `json:"schema_version"`
	GeneratedAt   string `json:"generated_at"`
	Ragmux        struct {
		Version string `json:"version,omitempty"`
		Commit  string `json:"commit,omitempty"`
	} `json:"ragmux"`
	Environment struct {
		HostCPU           string `json:"host_cpu,omitempty"`
		Arch              string `json:"arch,omitempty"`
		EngineCPUs        int64  `json:"engine_cpus,omitempty"`
		EngineMemoryBytes int64  `json:"engine_memory_bytes,omitempty"`
		EngineVersion     string `json:"engine_version,omitempty"`
		EngineOS          string `json:"engine_os,omitempty"`
		StorageDriver     string `json:"storage_driver,omitempty"`
	} `json:"environment"`
	Config struct {
		DurationSeconds     float64 `json:"duration_seconds"`
		WarmupSeconds       float64 `json:"warmup_seconds"`
		IdleSeconds         float64 `json:"idle_settle_seconds,omitempty"`
		UpstreamDelayMS     float64 `json:"upstream_delay_ms"`
		EmbeddingDimensions int     `json:"embedding_dimensions"`
		Documents           int     `json:"documents"`
		Chunks              int     `json:"chunks"`
		SearchMode          string  `json:"search_mode"`
	} `json:"config"`

	IdleRSSMB   float64            `json:"idle_rss_mb,omitempty"`
	MemoryMB    map[string]float64 `json:"idle_memory_mb,omitempty"`
	ImageSizeMB map[string]float64 `json:"image_size_mb,omitempty"`

	Headline struct {
		ProxyOverhead string `json:"proxy_overhead_ms"`
		Retrieve      string `json:"retrieve_ms"`
	} `json:"headline_definition"`
	ProxyOverheadMS percentiles `json:"proxy_overhead_ms"`
	RetrieveMS      struct {
		P50 float64 `json:"p50"`
		P99 float64 `json:"p99"`
	} `json:"retrieve_ms"`

	Proxy    []proxyRow    `json:"proxy"`
	Retrieve []retrieveRow `json:"retrieve"`
}

// operation performs one request and returns the latency being measured, which
// for a stream is the time to the first content and not to the last byte.
type operation func(ctx context.Context) (time.Duration, error)

func main() {
	log.SetFlags(log.Ltime)
	cfg, err := parseConfig()
	if err != nil {
		log.Fatal(err)
	}
	if err := run(context.Background(), cfg); err != nil {
		log.Fatal(err)
	}
}

func parseConfig() (config, error) {
	cfg := config{facts: map[string]string{}}
	duration := flag.String("duration", cmp.Or(os.Getenv("BENCH_DURATION"), "30s"), "measured time per scenario")
	warmup := flag.String("warmup", cmp.Or(os.Getenv("BENCH_WARMUP"), "3s"), "discarded time before each scenario")
	concurrency := flag.String("concurrency", cmp.Or(os.Getenv("BENCH_CONCURRENCY"), "1,16,64"), "proxy concurrency levels")
	retrieve := flag.String("retrieve-concurrency", cmp.Or(os.Getenv("BENCH_RETRIEVE_CONCURRENCY"), "1,16"), "retrieve concurrency levels")
	documents := flag.String("documents", cmp.Or(os.Getenv("BENCH_DOCS"), "500"), "documents seeded into the RAG store")
	flag.StringVar(&cfg.gateway, "gateway", "http://ragmux:8765", "gateway base URL")
	flag.StringVar(&cfg.upstream, "upstream", "http://mockupstream:9100", "mock upstream base URL, as both this program and the gateway reach it")
	flag.StringVar(&cfg.adminUser, "admin-user", "admin", "administrator user name")
	flag.StringVar(&cfg.out, "out", "/out", "directory for results.json and results.md")
	flag.Func("fact", "key=value measured outside this program (repeatable)", func(s string) error {
		k, v, ok := strings.Cut(s, "=")
		if !ok {
			return fmt.Errorf("want key=value, got %q", s)
		}
		if v = strings.TrimSpace(v); v != "" {
			cfg.facts[k] = v
		}
		return nil
	})
	flag.Parse()

	// Read from the environment only, so the password is not on a command line.
	cfg.adminPass = os.Getenv("BENCH_ADMIN_PASSWORD")
	if cfg.adminPass == "" {
		return cfg, errors.New("BENCH_ADMIN_PASSWORD is required")
	}
	var err error
	if cfg.duration, err = time.ParseDuration(*duration); err != nil || cfg.duration <= 0 {
		return cfg, fmt.Errorf("invalid duration %q", *duration)
	}
	if cfg.warmup, err = time.ParseDuration(*warmup); err != nil || cfg.warmup < 0 {
		return cfg, fmt.Errorf("invalid warmup %q", *warmup)
	}
	if cfg.concurrency, err = parseLevels(*concurrency); err != nil {
		return cfg, err
	}
	if cfg.retrieve, err = parseLevels(*retrieve); err != nil {
		return cfg, err
	}
	if cfg.documents, err = strconv.Atoi(*documents); err != nil || cfg.documents < 1 || cfg.documents > maxDocuments {
		return cfg, fmt.Errorf("invalid document count %q (1 to %d)", *documents, maxDocuments)
	}
	return cfg, nil
}

// parseLevels reads "1,16,64". The headline level must be part of it, since the
// top-level figures of the report are taken from it.
func parseLevels(s string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 1 || n > 1024 {
			return nil, fmt.Errorf("invalid concurrency list %q", s)
		}
		out = append(out, n)
	}
	if !slices.Contains(out, headlineConcurrency) {
		return nil, fmt.Errorf("concurrency list %q must include %d", s, headlineConcurrency)
	}
	return out, nil
}

func run(ctx context.Context, cfg config) error {
	client := &client{http: &http.Client{
		Timeout: 5 * time.Minute,
		Transport: &http.Transport{
			Proxy:               nil,
			MaxIdleConns:        2048,
			MaxIdleConnsPerHost: 1024,
			DisableCompression:  true,
		},
	}}

	var rep report
	rep.SchemaVersion = 1
	rep.GeneratedAt = time.Now().UTC().Format(time.RFC3339)
	rep.Config.DurationSeconds = cfg.duration.Seconds()
	rep.Config.WarmupSeconds = cfg.warmup.Seconds()
	rep.Config.Documents = cfg.documents
	if err := applyFacts(&rep, cfg.facts); err != nil {
		return err
	}

	var mock struct {
		DelayMS float64 `json:"delay_ms"`
		Dims    int     `json:"embedding_dims"`
	}
	if err := client.waitFor(ctx, cfg.upstream+"/healthz", &mock); err != nil {
		return fmt.Errorf("mock upstream: %w", err)
	}
	rep.Config.UpstreamDelayMS, rep.Config.EmbeddingDimensions = mock.DelayMS, mock.Dims
	if err := client.waitFor(ctx, cfg.gateway+"/healthz", nil); err != nil {
		return fmt.Errorf("gateway: %w", err)
	}

	gen := newCorpus()
	seeded, err := seed(ctx, client, cfg, gen)
	if err != nil {
		return fmt.Errorf("seeding: %w", err)
	}
	rep.Config.Chunks, rep.Config.SearchMode = seeded.chunks, "hybrid"

	// Failed requests do not stop the run: the report is still written, with
	// the error counts, and the exit status says the figures are not usable.
	var failures []string
	measure := func(name string, concurrency int, op operation) latency {
		stats, firstErr := load(ctx, concurrency, cfg.warmup, cfg.duration, op)
		log.Printf("%s c=%d: %d requests, %d errors, p50 %.2f ms, p99 %.2f ms",
			name, concurrency, stats.Requests, stats.Errors, stats.P50, stats.P99)
		if stats.Errors > 0 || stats.Requests == 0 {
			failures = append(failures, fmt.Sprintf("%s c=%d: %d errors in %d requests (%v)",
				name, concurrency, stats.Errors, stats.Requests, firstErr))
		}
		return stats
	}

	for _, mode := range []string{modeNonStream, modeStream} {
		for _, concurrency := range cfg.concurrency {
			row := proxyRow{Mode: mode, Concurrency: concurrency}
			for _, target := range []string{targetDirect, targetGateway} {
				url, key := cfg.upstream+"/v1/chat/completions", "bench-upstream-key"
				if target == targetGateway {
					url, key = cfg.gateway+"/v1/chat/completions", seeded.proxyKey
				}
				stats := measure(mode+" "+target, concurrency, client.chat(url, key, mode == modeStream))
				if target == targetDirect {
					row.Direct = stats
				} else {
					row.Gateway = stats
				}
			}
			row.Overhead = percentiles{
				P50: round(row.Gateway.P50 - row.Direct.P50),
				P95: round(row.Gateway.P95 - row.Direct.P95),
				P99: round(row.Gateway.P99 - row.Direct.P99),
			}
			rep.Proxy = append(rep.Proxy, row)
			if mode == modeNonStream && concurrency == headlineConcurrency {
				rep.ProxyOverheadMS = row.Overhead
			}
		}
	}

	queries := gen.queries(queryCount)
	for _, concurrency := range cfg.retrieve {
		op := client.retrieve(cfg.gateway+"/v1/retrieve", seeded.retrieveKey, queries)
		row := retrieveRow{Concurrency: concurrency, latency: measure("retrieve", concurrency, op)}
		rep.Retrieve = append(rep.Retrieve, row)
		if concurrency == headlineConcurrency {
			rep.RetrieveMS.P50, rep.RetrieveMS.P99 = row.P50, row.P99
		}
	}

	rep.Headline.ProxyOverhead = fmt.Sprintf("gateway percentile minus direct percentile, non-streaming, concurrency %d", headlineConcurrency)
	rep.Headline.Retrieve = fmt.Sprintf("POST /v1/retrieve, concurrency %d", headlineConcurrency)

	if err := writeReport(cfg.out, &rep); err != nil {
		return err
	}
	if len(failures) > 0 {
		return fmt.Errorf("results are not usable:\n  %s", strings.Join(failures, "\n  "))
	}
	return nil
}

// ---- load ------------------------------------------------------------------

// load runs a closed loop of the given concurrency: every worker sends its next
// request when the previous one has finished. A request in flight at the end of
// the window is completed and counted, so nothing is cancelled mid-way.
func load(ctx context.Context, concurrency int, warmup, duration time.Duration, op operation) (latency, error) {
	type sample struct {
		took []time.Duration
		errs int
		err  error
	}
	phase := func(window time.Duration) ([]sample, time.Duration) {
		samples := make([]sample, concurrency)
		start := time.Now()
		deadline := start.Add(window)
		var wg sync.WaitGroup
		for i := range samples {
			wg.Add(1)
			go func(s *sample) {
				defer wg.Done()
				for time.Now().Before(deadline) {
					took, err := op(ctx)
					if err != nil {
						s.errs++
						if s.err == nil {
							s.err = err
						}
						// A broken target must not turn into a busy loop.
						time.Sleep(10 * time.Millisecond)
						continue
					}
					s.took = append(s.took, took)
				}
			}(&samples[i])
		}
		wg.Wait()
		return samples, time.Since(start)
	}

	if warmup > 0 {
		phase(warmup)
	}
	samples, elapsed := phase(duration)

	var all []time.Duration
	var out latency
	var firstErr error
	for _, s := range samples {
		all = append(all, s.took...)
		out.Errors += s.errs
		if firstErr == nil {
			firstErr = s.err
		}
	}
	slices.Sort(all)
	out.Requests = len(all) + out.Errors
	out.RPS = round(float64(len(all)) / elapsed.Seconds())
	out.P50, out.P95, out.P99 = percentile(all, 50), percentile(all, 95), percentile(all, 99)
	return out, firstErr
}

// percentile is the nearest-rank percentile of sorted samples, in milliseconds.
func percentile(sorted []time.Duration, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	rank = max(1, min(rank, len(sorted)))
	return round(float64(sorted[rank-1]) / float64(time.Millisecond))
}

func round(v float64) float64 { return math.Round(v*1000) / 1000 }

// ---- requests --------------------------------------------------------------

type client struct {
	http *http.Client
}

// do sends a request with a bearer token and fails on any status outside 2xx.
// The caller closes the body.
func (c *client) do(ctx context.Context, method, url, token, contentType string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%s %s: status %d: %s", method, url, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return resp, nil
}

// call sends a JSON request and decodes the JSON answer into out, if given.
func (c *client) call(ctx context.Context, method, url, token string, in, out any) error {
	var body []byte
	var contentType string
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
		contentType = "application/json"
	}
	resp, err := c.do(ctx, method, url, token, contentType, body)
	if err != nil {
		return err
	}
	return decodeAndClose(resp, out)
}

// decodeAndClose reads the whole body, so the connection can be reused.
func decodeAndClose(resp *http.Response, out any) error {
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(body, out)
}

func (c *client) waitFor(ctx context.Context, url string, out any) error {
	deadline := time.Now().Add(time.Minute)
	for {
		err := c.call(ctx, http.MethodGet, url, "", nil, out)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

type completion struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
}

func (c *client) chat(url, key string, stream bool) operation {
	body, err := json.Marshal(map[string]any{
		"model":  "bench-chat",
		"stream": stream,
		"messages": []map[string]string{
			{"role": "user", "content": "Summarise the deployment notes in one paragraph."},
		},
	})
	return func(ctx context.Context) (time.Duration, error) {
		if err != nil {
			return 0, err
		}
		start := time.Now()
		resp, err := c.do(ctx, http.MethodPost, url, key, "application/json", body)
		if err != nil {
			return 0, err
		}
		if stream {
			return readStream(resp, start)
		}
		var out completion
		if err := decodeAndClose(resp, &out); err != nil {
			return 0, err
		}
		took := time.Since(start)
		if len(out.Choices) == 0 || out.Choices[0].Message.Content == "" {
			return 0, errors.New("completion without content")
		}
		return took, nil
	}
}

// readStream returns the time to the first chunk that carries content, and
// requires the stream to end with [DONE].
func readStream(resp *http.Response, start time.Time) (time.Duration, error) {
	defer func() { _ = resp.Body.Close() }()
	reader := bufio.NewReader(resp.Body)
	var first time.Duration
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return 0, fmt.Errorf("stream ended without [DONE]: %w", err)
		}
		data, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "data: ")
		if !ok {
			continue
		}
		if data == "[DONE]" {
			break
		}
		if first != 0 {
			continue
		}
		took := time.Since(start)
		var chunk completion
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return 0, fmt.Errorf("bad stream chunk: %w", err)
		}
		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
			first = took
		}
	}
	// Read to the end so the connection goes back to the pool.
	if _, err := io.Copy(io.Discard, reader); err != nil {
		return 0, err
	}
	if first == 0 {
		return 0, errors.New("stream without content")
	}
	return first, nil
}

func (c *client) retrieve(url, key string, queries []string) operation {
	var next atomic.Uint64
	return func(ctx context.Context) (time.Duration, error) {
		query := queries[next.Add(1)%uint64(len(queries))]
		var out struct {
			Mode string            `json:"mode"`
			Hits []json.RawMessage `json:"hits"`
		}
		start := time.Now()
		if err := c.call(ctx, http.MethodPost, url, key, map[string]string{"query": query}, &out); err != nil {
			return 0, err
		}
		took := time.Since(start)
		if out.Mode != "hybrid" || len(out.Hits) == 0 {
			return 0, fmt.Errorf("retrieve answered mode %q with %d hits", out.Mode, len(out.Hits))
		}
		return took, nil
	}
}

// ---- seeding ---------------------------------------------------------------

type seeded struct {
	proxyKey    string
	retrieveKey string
	chunks      int
}

// seed creates, through the admin API, a chat and an embedding connection to
// the mock, a hybrid RAG store with cfg.documents documents, a project without
// a store (proxy scenarios) and one with it (retrieve scenarios).
func seed(ctx context.Context, c *client, cfg config, gen *corpus) (seeded, error) {
	var out seeded
	api := cfg.gateway + "/admin/api"

	var session struct {
		Token string `json:"token"`
	}
	login := map[string]any{"username": cfg.adminUser, "password": cfg.adminPass, "bearer": true}
	if err := c.call(ctx, http.MethodPost, api+"/login", "", login, &session); err != nil {
		return out, err
	}
	token := session.Token

	create := func(path string, in any) (int64, error) {
		var row struct {
			ID int64 `json:"id"`
		}
		err := c.call(ctx, http.MethodPost, api+path, token, in, &row)
		return row.ID, err
	}
	connection := func(name, model string) (int64, error) {
		return create("/models", map[string]string{"name": name, "provider_type": "custom_openai",
			"base_url": cfg.upstream + "/v1", "api_key": "bench-upstream-key", "model_name": model})
	}
	chatID, err := connection("bench-chat", "bench-chat")
	if err != nil {
		return out, err
	}
	embedID, err := connection("bench-embed", "bench-embed")
	if err != nil {
		return out, err
	}
	storeID, err := create("/rag-stores", map[string]any{"name": "bench-store",
		"embedding_connection_id": embedID, "search_mode": "hybrid"})
	if err != nil {
		return out, err
	}

	storePath := fmt.Sprintf("%s/rag-stores/%d", api, storeID)
	log.Printf("uploading %d documents", cfg.documents)
	for first := 0; first < cfg.documents; first += uploadBatch {
		body, contentType, err := gen.upload(first, min(first+uploadBatch, cfg.documents))
		if err != nil {
			return out, err
		}
		resp, err := c.do(ctx, http.MethodPost, storePath+"/documents", token, contentType, body)
		if err != nil {
			return out, err
		}
		if err := decodeAndClose(resp, nil); err != nil {
			return out, err
		}
	}
	if err := waitIngested(ctx, c, storePath, token, cfg.documents); err != nil {
		return out, err
	}
	var store struct {
		ChunkCount int `json:"chunk_count"`
	}
	if err := c.call(ctx, http.MethodGet, storePath, token, nil, &store); err != nil {
		return out, err
	}
	if store.ChunkCount == 0 {
		return out, errors.New("the store has no chunks")
	}
	out.chunks = store.ChunkCount
	log.Printf("store ready with %d chunks", out.chunks)

	project := func(in map[string]any) (string, error) {
		var res struct {
			APIKey string `json:"api_key"`
		}
		err := c.call(ctx, http.MethodPost, api+"/projects", token, in, &res)
		if err == nil && res.APIKey == "" {
			err = errors.New("project created without an API key")
		}
		return res.APIKey, err
	}
	if out.proxyKey, err = project(map[string]any{"name": "bench-proxy", "model_connection_id": chatID}); err != nil {
		return out, err
	}
	out.retrieveKey, err = project(map[string]any{"name": "bench-retrieve", "model_connection_id": chatID,
		"rag_store_id": storeID})
	return out, err
}

func waitIngested(ctx context.Context, c *client, storePath, token string, want int) error {
	deadline := time.Now().Add(10 * time.Minute)
	for {
		var docs []struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if err := c.call(ctx, http.MethodGet, storePath+"/documents", token, nil, &docs); err != nil {
			return err
		}
		ready := 0
		for _, d := range docs {
			switch d.Status {
			case "ready":
				ready++
			case "failed":
				return fmt.Errorf("ingestion failed: %s", d.Error)
			}
		}
		if ready == want {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("ingestion timed out with %d of %d documents ready", ready, want)
		}
		time.Sleep(time.Second)
	}
}

// ---- synthetic corpus ------------------------------------------------------

// corpus generates the same documents and queries on every run. Word
// frequencies follow a Zipf distribution, as in natural text, so the full-text
// side of the search has both common and rare terms.
type corpus struct {
	words []string
}

func newCorpus() *corpus {
	syllables := []string{"ba", "ce", "di", "fo", "gu", "ka", "le", "mi", "no", "pu", "ra", "se", "ti", "vo", "zu", "lan"}
	words := make([]string, vocabularySize)
	for i := range words {
		// The base-16 digits of i+256 spell a distinct word for every index.
		for n := i + len(syllables)*len(syllables); n > 0; n /= len(syllables) {
			words[i] += syllables[n%len(syllables)]
		}
	}
	return &corpus{words: words}
}

func (g *corpus) document(index int) string {
	r := rand.New(rand.NewPCG(1, uint64(index))) //nolint:gosec // G115: a document index is never negative
	zipf := rand.NewZipf(r, 1.1, 8, vocabularySize-1)
	var b strings.Builder
	fmt.Fprintf(&b, "# Document %d\n", index)
	for section := 1; section <= 5; section++ {
		fmt.Fprintf(&b, "\n## Section %d\n\n", section)
		for sentence := 0; sentence < 8; sentence++ {
			for word := 0; word < 14; word++ {
				if word > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(g.words[zipf.Uint64()])
			}
			b.WriteString(". ")
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// upload builds the multipart body of documents [first, last).
func (g *corpus) upload(first, last int) ([]byte, string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for i := first; i < last; i++ {
		part, err := w.CreateFormFile("file", fmt.Sprintf("bench-%04d.md", i))
		if err != nil {
			return nil, "", err
		}
		if _, err := io.WriteString(part, g.document(i)); err != nil {
			return nil, "", err
		}
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}

// queries draws six mid-frequency words each: common enough to be in the
// corpus, rare enough not to match every chunk.
func (g *corpus) queries(n int) []string {
	r := rand.New(rand.NewPCG(2, 2))
	out := make([]string, n)
	for i := range out {
		words := make([]string, 6)
		for j := range words {
			words[j] = g.words[20+r.IntN(1000)]
		}
		out[i] = strings.Join(words, " ")
	}
	return out
}

// ---- report ----------------------------------------------------------------

func applyFacts(rep *report, facts map[string]string) error {
	rep.Ragmux.Version, rep.Ragmux.Commit = facts["version"], facts["commit"]
	env := &rep.Environment
	env.HostCPU, env.Arch = facts["host_cpu"], facts["engine_arch"]
	env.EngineVersion, env.EngineOS = facts["engine_version"], facts["engine_os"]
	env.StorageDriver = facts["storage_driver"]

	var errs []error
	number := func(key string) (float64, bool) {
		raw, ok := facts[key]
		if !ok {
			return 0, false
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			errs = append(errs, fmt.Errorf("fact %s: %w", key, err))
		}
		return v, err == nil
	}
	if v, ok := number("engine_cpus"); ok {
		env.EngineCPUs = int64(v)
	}
	if v, ok := number("engine_memory_bytes"); ok {
		env.EngineMemoryBytes = int64(v)
	}
	if v, ok := number("idle_seconds"); ok {
		rep.Config.IdleSeconds = v
	}
	if v, ok := number("gateway_rss_kb"); ok {
		rep.IdleRSSMB = round(v / 1024)
	}

	rep.MemoryMB, rep.ImageSizeMB = map[string]float64{}, map[string]float64{}
	for key, name := range map[string]string{"gateway_mem": "gateway_container",
		"postgres_mem": "postgres_container", "aio_mem": "all_in_one_container"} {
		if raw, ok := facts[key]; ok {
			v, err := mebibytes(raw)
			if err != nil {
				errs = append(errs, fmt.Errorf("fact %s: %w", key, err))
				continue
			}
			rep.MemoryMB[name] = v
		}
	}
	for key, name := range map[string]string{"gateway_image_bytes": "gateway",
		"aio_image_bytes": "all_in_one", "postgres_image_bytes": "postgres"} {
		if v, ok := number(key); ok {
			rep.ImageSizeMB[name] = round(v / (1 << 20))
		}
	}
	return errors.Join(errs...)
}

// mebibytes reads the used part of a `docker stats` memory column, such as
// "23.5MiB / 7.66GiB".
func mebibytes(s string) (float64, error) {
	used, _, _ := strings.Cut(s, "/")
	used = strings.TrimSpace(used)
	for _, u := range []struct {
		suffix string
		bytes  float64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"B", 1}} {
		if number, ok := strings.CutSuffix(used, u.suffix); ok {
			v, err := strconv.ParseFloat(number, 64)
			if err != nil {
				return 0, err
			}
			return round(v * u.bytes / (1 << 20)), nil
		}
	}
	return 0, fmt.Errorf("unknown memory unit in %q", s)
}

func writeReport(dir string, rep *report) error {
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	for name, content := range map[string][]byte{
		"results.json": append(data, '\n'),
		"results.md":   []byte(markdown(rep)),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil { //nolint:gosec // G306: a report meant to be read and shared
			return err
		}
	}
	log.Printf("wrote results.json and results.md to %s", dir)
	return nil
}

func markdown(rep *report) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	orDash := func(m map[string]float64, key string) string {
		if v, ok := m[key]; ok {
			return fmt.Sprintf("%.1f", v)
		}
		return "-"
	}

	line("# Ragmux benchmark")
	line("")
	line("- Date: %s", rep.GeneratedAt)
	line("- Version: %s (`%s`)", rep.Ragmux.Version, rep.Ragmux.Commit)
	env := rep.Environment
	line("- Hardware: %s, %d CPUs and %.1f GiB available to the container engine (%s)",
		cmp.Or(env.HostCPU, "unknown CPU"), env.EngineCPUs, float64(env.EngineMemoryBytes)/(1<<30), env.Arch)
	line("- Engine: Docker %s on %s, storage driver %s", env.EngineVersion, env.EngineOS, env.StorageDriver)
	line("- Run: %.0f s per scenario after %.0f s warm-up; upstream delay %.0f ms; %d documents, %d chunks, %d dimensions",
		rep.Config.DurationSeconds, rep.Config.WarmupSeconds, rep.Config.UpstreamDelayMS,
		rep.Config.Documents, rep.Config.Chunks, rep.Config.EmbeddingDimensions)
	line("")
	line("## Footprint")
	line("")
	line("| Component | Idle memory (MiB) | Image size (MiB) |")
	line("| --- | ---: | ---: |")
	rss := "-"
	if rep.IdleRSSMB > 0 {
		rss = fmt.Sprintf("%.1f", rep.IdleRSSMB)
	}
	line("| Gateway process (RSS) | %s | - |", rss)
	line("| Gateway container | %s | %s |", orDash(rep.MemoryMB, "gateway_container"), orDash(rep.ImageSizeMB, "gateway"))
	line("| PostgreSQL container | %s | %s |", orDash(rep.MemoryMB, "postgres_container"), orDash(rep.ImageSizeMB, "postgres"))
	line("| All-in-one container | %s | %s |", orDash(rep.MemoryMB, "all_in_one_container"), orDash(rep.ImageSizeMB, "all_in_one"))
	line("")
	line("## Proxy overhead")
	line("")
	line("Latency against the mock upstream, called directly and through the gateway, in milliseconds.")
	line("The added columns are the difference of the two percentiles. For streams the latency is the time to the first content.")
	line("")
	line("| Mode | Concurrency | Direct p50 / p95 / p99 | Gateway p50 / p95 / p99 | Added p50 | Added p95 | Added p99 | Gateway req/s |")
	line("| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |")
	for _, r := range rep.Proxy {
		line("| %s | %d | %.2f / %.2f / %.2f | %.2f / %.2f / %.2f | %.2f | %.2f | %.2f | %.0f |",
			strings.ReplaceAll(r.Mode, "_", " "), r.Concurrency,
			r.Direct.P50, r.Direct.P95, r.Direct.P99, r.Gateway.P50, r.Gateway.P95, r.Gateway.P99,
			r.Overhead.P50, r.Overhead.P95, r.Overhead.P99, r.Gateway.RPS)
	}
	line("")
	line("## Hybrid retrieval (`POST /v1/retrieve`)")
	line("")
	line("| Concurrency | p50 (ms) | p95 (ms) | p99 (ms) | req/s | Requests | Errors |")
	line("| ---: | ---: | ---: | ---: | ---: | ---: | ---: |")
	for _, r := range rep.Retrieve {
		line("| %d | %.2f | %.2f | %.2f | %.0f | %d | %d |",
			r.Concurrency, r.P50, r.P95, r.P99, r.RPS, r.Requests, r.Errors)
	}
	return b.String()
}
