package main

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPercentile(t *testing.T) {
	hundred := make([]time.Duration, 100)
	for i := range hundred {
		hundred[i] = time.Duration(i+1) * time.Millisecond
	}
	four := []time.Duration{time.Millisecond, 2 * time.Millisecond, 3 * time.Millisecond, 4 * time.Millisecond}
	for _, c := range []struct {
		name    string
		samples []time.Duration
		p, want float64
	}{
		{"no samples", nil, 99, 0},
		{"one sample", []time.Duration{1500 * time.Microsecond}, 50, 1.5},
		{"p50 of 100", hundred, 50, 50},
		{"p95 of 100", hundred, 95, 95},
		{"p99 of 100", hundred, 99, 99},
		{"p50 of an even count", four, 50, 2},
		{"p99 of a short list", four, 99, 4},
	} {
		if got := percentile(c.samples, c.p); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMebibytes(t *testing.T) {
	for in, want := range map[string]float64{
		"23.5MiB / 7.66GiB": 23.5,
		"1.5GiB / 7.66GiB":  1536,
		"512KiB / 7.66GiB":  0.5,
		"1048576B / 1GiB":   1,
	} {
		got, err := mebibytes(in)
		if err != nil || got != want {
			t.Errorf("%q: got %v, %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "12MB / 1GiB", "23.5 / 1GiB", "--"} {
		if got, err := mebibytes(in); err == nil {
			t.Errorf("%q: got %v, want an error", in, got)
		}
	}
}

func TestParseLevels(t *testing.T) {
	got, err := parseLevels("1, 16,64")
	if err != nil || !slices.Equal(got, []int{1, 16, 64}) {
		t.Fatalf("got %v, %v", got, err)
	}
	// Without the headline level the top-level figures would be left at zero.
	for _, in := range []string{"", "16,64", "0,1", "1,2000", "1,a", "1,"} {
		if got, err := parseLevels(in); err == nil {
			t.Errorf("%q: got %v, want an error", in, got)
		}
	}
}

// delayedReader makes its first read wait.
type delayedReader struct {
	delay time.Duration
	r     io.Reader
}

func (d *delayedReader) Read(p []byte) (int, error) {
	time.Sleep(d.delay)
	d.delay = 0
	return d.r.Read(p)
}

func sseResponse(body io.Reader) *http.Response {
	return &http.Response{Body: io.NopCloser(body)}
}

const (
	roleChunk    = `data: {"choices":[{"delta":{"role":"assistant"}}]}` + "\n\n"
	contentChunk = `data: {"choices":[{"delta":{"content":"a"}}]}` + "\n\n"
	doneEvent    = "data: [DONE]\n\n"
)

// The measured time is that of the first content, not of an earlier chunk
// which carries none.
func TestReadStreamTimesTheFirstContent(t *testing.T) {
	const delay = 30 * time.Millisecond
	body := io.MultiReader(strings.NewReader(roleChunk),
		&delayedReader{delay: delay, r: strings.NewReader(contentChunk + doneEvent)})
	took, err := readStream(sseResponse(body), time.Now())
	if err != nil || took < delay {
		t.Fatalf("got %v, %v, want at least %v", took, err, delay)
	}
}

func TestReadStreamRejectsBrokenStreams(t *testing.T) {
	for name, body := range map[string]string{
		"no [DONE]":  contentChunk,
		"no content": roleChunk + doneEvent,
		"bad chunk":  "data: {\n\n" + doneEvent,
		"empty body": "",
	} {
		if took, err := readStream(sseResponse(strings.NewReader(body)), time.Now()); err == nil {
			t.Errorf("%s: got %v, want an error", name, took)
		}
	}
}
