package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ragmux/ragmux/internal/store"
	"github.com/ragmux/ragmux/internal/testdb"
	"github.com/ragmux/ragmux/internal/tracing"
)

// TestRequestIDHeaderNeverReachesASpan is the wired-up half of
// obs.TestRequestIDIgnoresTheClientHeader: that one proves the middleware
// generates its own id, this one proves the middleware is the one main.go
// and this harness actually install, and that the id which lands on the
// http.server span is therefore not the client's.
//
// The secret is shaped exactly like a Ragmux gateway key, which is the value
// a charset filter could not tell from a generated id.
func TestRequestIDHeaderNeverReachesASpan(t *testing.T) {
	secret := "sk-user-" + strings.Repeat("Z", 43)

	col := newCollector(t)
	tracer := tracing.New(tracing.Config{Endpoint: col.URL, ServiceName: "ragmux-test",
		SampleRatio: 1, Timeout: 5 * time.Second})
	e := newEnvOpts(t, testdb.Config(t), envOpts{bootstrap: true, tracer: tracer})

	// An /admin/api route on purpose: admin.requestIDHeader is mounted only
	// there, so this is the one path where the id is written back to the
	// client and the echo assertion below can actually fail.
	req, err := http.NewRequest("GET", e.srv.URL+"/admin/api/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Request-Id", secret)
	req.Header.Set("Authorization", "Bearer "+e.session)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /admin/api/models: %v", err)
	}
	echoed := resp.Header.Get("X-Request-Id")
	resp.Body.Close()
	if echoed == "" {
		t.Fatal("no X-Request-Id came back; the echo assertion below would prove nothing")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tracer.Shutdown(ctx); err != nil {
		t.Fatalf("flush spans: %v", err)
	}

	payload := col.payload()
	if payload == "" {
		t.Fatal("the collector received no spans at all; the test proves nothing")
	}
	if names := col.spanNames(); names["http.server"] == 0 {
		t.Fatalf("no http.server span was exported; got %v", names)
	}
	if strings.Contains(payload, secret) {
		t.Error("the client's X-Request-Id reached a span; PRD rule 10 keeps a header off a span")
	}
	if echoed == secret {
		t.Error("the client's X-Request-Id was echoed back in the response header")
	}
}

// TestIngestFailureSpanCarriesNoFilename is the failing-ingest half of the
// tracing rule. TestSpansCarryNoSecrets covers a document that ingests
// cleanly; this covers the other path, where the pipeline fails and
// ingest.document records why.
//
// The document is created in the store rather than uploaded, because the
// upload handler rejects an unsupported extension before ingestion ever
// sees it. That is a second line of defence, not the one under test: a
// document can also arrive from an older release, a restored backup or a
// future upload path, and the ingester must not export its filename either
// way.
func TestIngestFailureSpanCarriesNoFilename(t *testing.T) {
	// The secret is the extension, which is what the error message used to
	// quote back: fmt.Errorf("unsupported file type %q", filepath.Ext(name)).
	const secretExt = "SECRETEXT-hunter2-do-not-export"
	filename := "quarterly-payroll." + secretExt

	up := mockUpstream(t)
	defer up.Close()
	col := newCollector(t)
	tracer := tracing.New(tracing.Config{Endpoint: col.URL, ServiceName: "ragmux-test",
		SampleRatio: 1, Timeout: 5 * time.Second})
	e := newEnvOpts(t, testdb.Config(t), envOpts{bootstrap: true, tracer: tracer})

	conn := e.call("POST", "/admin/api/models", map[string]any{"name": "mock", "provider_type": "custom_openai",
		"base_url": up.URL + "/v1", "api_key": "secret", "model_name": "mock-model"}, "")
	if conn["_status"] != float64(201) {
		t.Fatalf("create connection: %v", conn)
	}
	rs := e.call("POST", "/admin/api/rag-stores", map[string]any{"name": "fruit",
		"embedding_connection_id": int64(conn["id"].(float64)),
		"chunk_size":              200, "chunk_overlap": 0, "top_k": 1}, "")
	if rs["_status"] != float64(201) {
		t.Fatalf("create store: %v", rs)
	}
	storeID := int64(rs["id"].(float64))

	doc, err := e.store.CreateDocument(context.Background(),
		&store.Document{RAGStoreID: storeID, Filename: filename, SizeBytes: 3}, []byte("abc"))
	if err != nil {
		t.Fatalf("create document: %v", err)
	}

	// The ingester polls; wait for it to give up on this one.
	deadline := time.Now().Add(20 * time.Second)
	var status string
	for time.Now().Before(deadline) {
		d := e.call("GET", fmt.Sprintf("/admin/api/documents/%d", doc.ID), nil, "")
		if status, _ = d["status"].(string); status == "failed" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if status != "failed" {
		t.Fatalf("document status is %q, want failed; the ingest error path was never taken", status)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tracer.Shutdown(ctx); err != nil {
		t.Fatalf("flush spans: %v", err)
	}

	payload := col.payload()
	if payload == "" {
		t.Fatal("the collector received no spans at all; the test proves nothing")
	}
	// Not vacuous: the span whose RecordError carries the failure did arrive.
	if names := col.spanNames(); names["ingest.document"] == 0 {
		t.Fatalf("no ingest.document span was exported; got %v", names)
	}
	for _, secret := range []string{secretExt, filename} {
		if strings.Contains(payload, secret) {
			t.Errorf("a span carried %q; a filename must never reach a collector (PRD rule 10)", secret)
		}
	}
}

// TestIngestEmbedFailureSpanCarriesNoPassage: an embedding upstream that quotes
// the input it refused must not put the passage on ingest.document. The document
// row keeps the full message; the span gets the reason only.
func TestIngestEmbedFailureSpanCarriesNoPassage(t *testing.T) {
	const passage = "PASSAGE-hunter2-do-not-export"

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
			"message": "cannot embed input: " + string(body), "type": "invalid_request_error"}})
	}))
	defer up.Close()
	col := newCollector(t)
	tracer := tracing.New(tracing.Config{Endpoint: col.URL, ServiceName: "ragmux-test",
		SampleRatio: 1, Timeout: 5 * time.Second})
	e := newEnvOpts(t, testdb.Config(t), envOpts{bootstrap: true, tracer: tracer})
	ctx := context.Background()

	conn, err := e.store.CreateConnection(ctx, &store.ModelConnection{Name: "mock",
		ProviderType: "custom_openai", BaseURL: up.URL + "/v1", ModelName: "mock-model"})
	if err != nil {
		t.Fatalf("create connection: %v", err)
	}
	rs, err := e.store.CreateRAGStore(ctx, &store.RAGStore{Name: "fruit", EmbeddingConnectionID: conn.ID, ChunkSize: 200})
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	doc, err := e.store.CreateDocument(ctx,
		&store.Document{RAGStoreID: rs.ID, Filename: "a.txt", SizeBytes: int64(len(passage))}, []byte(passage))
	if err != nil {
		t.Fatalf("create document: %v", err)
	}

	deadline := time.Now().Add(20 * time.Second)
	var d map[string]any
	for time.Now().Before(deadline) {
		if d = e.call("GET", fmt.Sprintf("/admin/api/documents/%d", doc.ID), nil, ""); d["status"] == "failed" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Not vacuous: the upstream did quote the passage, and the operator sees it.
	if msg, _ := d["error"].(string); d["status"] != "failed" || !strings.Contains(msg, passage) {
		t.Fatalf("document = %v, want failed with the upstream's message", d)
	}

	flush, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := tracer.Shutdown(flush); err != nil {
		t.Fatalf("flush spans: %v", err)
	}
	payload := col.payload()
	if names := col.spanNames(); names["ingest.document"] == 0 {
		t.Fatalf("no ingest.document span was exported; got %v", names)
	}
	if !strings.Contains(payload, "embed_failed") {
		t.Error("the span does not say why the ingestion failed, want embed_failed")
	}
	if strings.Contains(payload, passage) {
		t.Error("a span carried passage text; it must never reach a collector (PRD rule 10)")
	}
}

// TestCondenseSpanCarriesNoQueryText is the tracing rule for query condense
// (ADR-024, PRD rule 10): the rag.condense span names the provider and the
// outcome and nothing else. A marker is pushed through every slot the call
// touches -- the conversation, the model's reply and the failure body of a
// model that errors -- and none may reach the exported spans, on either path.
func TestCondenseSpanCarriesNoQueryText(t *testing.T) {
	const (
		secretHistory = "SECRETHISTORY-hunter2-do-not-export"
		secretAnswer  = "SECRETANSWER-marzipan-do-not-export"
		secretLast    = "SECRETLAST-quarterly-payroll"
		secretQuery   = "SECRETQUERY-banana-condensed-9471"
	)
	backend := mockUpstream(t)
	defer backend.Close()
	up := newCondenseUpstream(t, backend, secretQuery)
	col := newCollector(t)
	tracer := tracing.New(tracing.Config{Endpoint: col.URL, ServiceName: "ragmux-test",
		SampleRatio: 1, Timeout: 5 * time.Second})
	e := newEnvOpts(t, testdb.Config(t), envOpts{bootstrap: true, tracer: tracer})

	conn := e.call("POST", "/admin/api/models", map[string]any{"name": "mock", "provider_type": "custom_openai",
		"base_url": up.URL + "/v1", "api_key": "secret", "model_name": "mock-model"}, "")
	if conn["_status"] != float64(201) {
		t.Fatalf("create connection: %v", conn)
	}
	connID := int64(conn["id"].(float64))
	rs := e.call("POST", "/admin/api/rag-stores", map[string]any{"name": "fruit", "embedding_connection_id": connID,
		"chunk_size": 200, "chunk_overlap": 0, "top_k": 1}, "")
	if rs["_status"] != float64(201) {
		t.Fatalf("create store: %v", rs)
	}
	storeID := int64(rs["id"].(float64))
	doc := e.upload(storeID, "fruits.md", "# Banana\n\nBananas are yellow and soft.")
	if doc["_status"] != float64(202) {
		t.Fatalf("upload: %v", doc)
	}
	e.waitReady(int64(doc["id"].(float64)))
	proj := e.call("POST", "/admin/api/projects", map[string]any{"name": "app", "model_connection_id": connID,
		"rag_store_id": storeID, "query_strategy": "condense"}, "")
	if proj["_status"] != float64(201) {
		t.Fatalf("create project: %v", proj)
	}
	apiKey := proj["api_key"].(string)

	conversation := []map[string]string{{"role": "user", "content": "banana " + secretHistory},
		{"role": "assistant", "content": secretAnswer}, {"role": "user", "content": secretLast}}
	for _, failing := range []bool{false, true} {
		up.failing.Store(failing)
		chat := e.call("POST", "/v1/chat/completions", map[string]any{"messages": conversation}, apiKey)
		if chat["_status"] != float64(200) {
			t.Fatalf("chat (failing=%v): %v", failing, chat)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := tracer.Shutdown(ctx); err != nil {
		t.Fatalf("flush spans: %v", err)
	}
	payload := col.payload()
	if payload == "" {
		t.Fatal("the collector received no spans at all; the test proves nothing")
	}
	// Not vacuous: both calls were condensed and their spans exported.
	if n := col.spanNames()["rag.condense"]; n != 2 {
		t.Fatalf("%d rag.condense spans exported, want 2; got %v", n, col.spanNames())
	}
	for _, want := range []string{"ragmux.condense.outcome", `"ok"`, `"error"`} {
		if !strings.Contains(payload, want) {
			t.Errorf("the spans lack %s", want)
		}
	}
	for _, secret := range []string{secretHistory, secretAnswer, secretLast, secretQuery, condenseFailureBody,
		"SECRET-CONDENSE-FAILURE-BODY", "standalone search query"} {
		if strings.Contains(payload, secret) {
			t.Errorf("a span carried %q; the condense span names the provider and the outcome only", secret)
		}
	}
}
