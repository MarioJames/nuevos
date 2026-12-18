package files

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/embed"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/store"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
)

// fakeEmbed is a real HTTP embedding endpoint with the OpenAI wire shape the
// client speaks. gate blocks requests until released, fail answers 500.
type fakeEmbed struct {
	mu        sync.Mutex
	fail      bool
	gate      chan struct{}
	entered   chan struct{}
	responded chan struct{}
	released  bool
}

func newFakeEmbed(gated bool) *fakeEmbed {
	f := &fakeEmbed{
		entered:   make(chan struct{}, 16),
		responded: make(chan struct{}, 16),
	}
	if gated {
		f.gate = make(chan struct{})
	}
	return f
}

func (f *fakeEmbed) setFail(fail bool) {
	f.mu.Lock()
	f.fail = fail
	f.mu.Unlock()
}

func (f *fakeEmbed) release() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gate != nil && !f.released {
		f.released = true
		close(f.gate)
	}
}

func (f *fakeEmbed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Input []string `json:"input"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)

	f.mu.Lock()
	fail, gate := f.fail, f.gate
	f.mu.Unlock()

	if gate != nil {
		select {
		case f.entered <- struct{}{}:
		default:
		}
		<-gate
		select {
		case f.responded <- struct{}{}:
		default:
		}
	}
	if fail {
		http.Error(w, "embedding unavailable", http.StatusInternalServerError)
		return
	}
	type item struct {
		Index     int       `json:"index"`
		Embedding []float64 `json:"embedding"`
	}
	resp := struct {
		Data []item `json:"data"`
	}{}
	for i, text := range req.Input {
		vec := make([]float64, embed.Dimensions)
		h := fnv.New32a()
		_, _ = h.Write([]byte(text))
		seed := h.Sum32()
		for j := range vec {
			seed = seed*1664525 + 1013904223
			vec[j] = float64(int32(seed%2000)) / 1000.0
		}
		resp.Data = append(resp.Data, item{Index: i, Embedding: vec})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

type testFile struct {
	ID         string    `json:"id"`
	Collection string    `json:"collection"`
	Title      string    `json:"title"`
	Status     string    `json:"status"`
	Version    int64     `json:"version"`
	Error      *string   `json:"error,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

const testKey = "test-files-key"

// testAccess gives the subject "boss" every right and every other person
// read for everything and write only for their own things.
type testAccess struct{}

func (testAccess) Grants(_ context.Context, _, subject string) (server.Grants, error) {
	if subject == "boss" {
		return server.Grants{"*:read": server.All, "*:write": server.All}, nil
	}
	return server.Grants{"*:read": server.All, "*:write": server.Own}, nil
}

func (testAccess) Name(_ context.Context, subject string) (string, error) { return subject, nil }

func startService(t *testing.T, emb *fakeEmbed) (string, *Service) {
	t.Helper()
	ctx := context.Background()
	embSrv := httptest.NewServer(emb)
	t.Cleanup(embSrv.Close)
	h, err := host.New(ctx, testdb.New(t), func(r *http.Request) (*server.Identity, error) {
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			return nil, nil
		}
		return &server.Identity{Tenant: r.Header.Get("X-Tenant-ID"), Subject: r.Header.Get("X-Subject-ID")}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	h.Queue.Retry = func(int) time.Duration { return 0 }
	h.Offers.Add(testAccess{})
	var svc *Service
	if err := h.Open(ctx, module.Definition{Name: "knowledge", Open: func(ctx context.Context, d module.Deps) (module.Parts, error) {
		svc = &Service{DB: d.DB, Embed: &embed.Client{BaseURL: embSrv.URL, APIKey: "test-embedding-key", Model: "test-model"}, Enqueue: d.Enqueue, Signal: d.Signal}
		svc.Routes(d.API)
		return module.Parts{Work: map[string]module.Work{"embed": {Run: svc.Process, GaveUp: svc.GaveUp, Attempts: 2}}}, d.Migrate(ctx, store.Migrations)
	}}, nil); err != nil {
		t.Fatal(err)
	}
	api, err := h.Start(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	return srv.URL, svc
}

func doReq(t *testing.T, method, rawURL, tenant, contentType string, body []byte) (int, []byte) {
	t.Helper()
	return doReqKey(t, method, rawURL, tenant, testKey, contentType, body)
}

func doReqAs(t *testing.T, method, rawURL, tenant, subject, contentType string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, rawURL, strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+testKey)
	if tenant != "" {
		req.Header.Set("X-Tenant-ID", tenant)
	}
	if subject != "" {
		req.Header.Set("X-Subject-ID", subject)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, rawURL, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw
}

func doReqKey(t *testing.T, method, rawURL, tenant, key, contentType string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, rawURL, strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if tenant != "" {
		req.Header.Set("X-Tenant-ID", tenant)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, rawURL, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, raw
}

func putURL(base, id, collection, title string) string {
	q := url.Values{"collection": {collection}, "title": {title}}
	return base + "/v1/knowledge/files/" + url.PathEscape(id) + "?" + q.Encode()
}

func putFile(t *testing.T, base, tenant, id, contentType string, body []byte) (int, testFile, []byte) {
	t.Helper()
	if code, raw := doReq(t, http.MethodPut, base+"/v1/knowledge/collections/docs", tenant, "application/json",
		[]byte(`{"name":"Docs","description":""}`)); code != 200 {
		t.Fatalf("create collection docs: got %d: %s", code, raw)
	}
	code, raw := doReq(t, http.MethodPut, putURL(base, id, "docs", "Title "+id), tenant, contentType, body)
	var f testFile
	_ = json.Unmarshal(raw, &f)
	return code, f, raw
}

func getFile(t *testing.T, base, tenant, id string) (int, testFile, []byte) {
	t.Helper()
	code, raw := doReq(t, http.MethodGet, base+"/v1/knowledge/files/"+url.PathEscape(id), tenant, "", nil)
	var f testFile
	_ = json.Unmarshal(raw, &f)
	return code, f, raw
}

func waitForFile(t *testing.T, base, tenant, id string, timeout time.Duration, cond func(testFile) bool) testFile {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last testFile
	var lastCode int
	var lastRaw []byte
	for time.Now().Before(deadline) {
		code, f, raw := getFile(t, base, tenant, id)
		if code == http.StatusOK && cond(f) {
			return f
		}
		last, lastCode, lastRaw = f, code, raw
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for file %s: last status code %d file %+v body %s", id, lastCode, last, lastRaw)
	return last
}

func errorCode(t *testing.T, raw []byte) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode error body %q: %v", raw, err)
	}
	return body.Error.Code
}

func chunkCount(t *testing.T, svc *Service, tenant, id string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var n int
	err := svc.DB.QueryRow(ctx,
		`SELECT count(*) FROM knowledge.chunks WHERE tenant = $1 AND document_id = $2`, tenant, id).Scan(&n)
	if err != nil {
		t.Fatalf("count chunks: %v", err)
	}
	return n
}

func chunkText(t *testing.T, svc *Service, tenant, id string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var s *string
	err := svc.DB.QueryRow(ctx,
		`SELECT string_agg(text, E'\n') FROM knowledge.chunks WHERE tenant = $1 AND document_id = $2`, tenant, id).Scan(&s)
	if err != nil {
		t.Fatalf("read chunks: %v", err)
	}
	if s == nil {
		return ""
	}
	return *s
}

func TestFilesUploadReady(t *testing.T) {
	base, svc := startService(t, newFakeEmbed(false))
	tenant, id := "t-upload", "doc-upload"

	code, f, raw := putFile(t, base, tenant, id, "text/markdown; charset=utf-8",
		[]byte("# Guide\n\nHello searchable world. This paragraph embeds.\n"))
	if code != http.StatusAccepted {
		t.Fatalf("PUT: got %d, want 202: %s", code, raw)
	}
	if f.Version != 1 {
		t.Errorf("version = %d, want 1", f.Version)
	}
	ready := waitForFile(t, base, tenant, id, 30*time.Second, func(f testFile) bool {
		return f.Status == "ready"
	})
	if ready.Error != nil {
		t.Errorf("ready file carries error %q", *ready.Error)
	}
	if n := chunkCount(t, svc, tenant, id); n == 0 {
		t.Error("no chunks published")
	}
	if text := chunkText(t, svc, tenant, id); !strings.Contains(text, "Hello searchable world") {
		t.Errorf("chunk text missing upload: %q", text)
	}
}

func TestFilesDocumentConversion(t *testing.T) {
	base, svc := startService(t, newFakeEmbed(false))
	tenant := "t-convert"

	pdf := makePDF(t, "Uploaded PDF has enough readable text to be embedded and found again.")
	code, _, raw := putFile(t, base, tenant, "doc-pdf", "application/pdf", pdf)
	if code != http.StatusAccepted {
		t.Fatalf("PDF PUT: got %d, want 202: %s", code, raw)
	}
	ready := waitForFile(t, base, tenant, "doc-pdf", 30*time.Second, func(f testFile) bool {
		return f.Status == "ready"
	})
	if ready.Error != nil {
		t.Errorf("ready PDF carries error %q", *ready.Error)
	}
	if text := chunkText(t, svc, tenant, "doc-pdf"); !strings.Contains(text, "Uploaded PDF has enough readable text") {
		t.Errorf("PDF chunk text missing extracted text: %q", text)
	}

	code, _, raw = putFile(t, base, tenant, "doc-legacy", "application/msword", []byte("legacy binary"))
	if code != http.StatusAccepted {
		t.Fatalf("legacy PUT: got %d, want 202: %s", code, raw)
	}
	waitForFile(t, base, tenant, "doc-legacy", 30*time.Second, func(f testFile) bool {
		return f.Status == "failed" && f.Error != nil && *f.Error == "unsupported_type"
	})

	code, _, raw = putFile(t, base, tenant, "doc-broken", mediaDOCX, []byte("not a zip"))
	if code != http.StatusAccepted {
		t.Fatalf("broken DOCX PUT: got %d, want 202: %s", code, raw)
	}
	waitForFile(t, base, tenant, "doc-broken", 30*time.Second, func(f testFile) bool {
		return f.Status == "failed" && f.Error != nil && *f.Error == "unreadable"
	})
}

func TestFilesReplaceDuringProcessing(t *testing.T) {
	emb := newFakeEmbed(true)
	base, svc := startService(t, emb)
	tenant, id := "t-replace", "doc-replace"

	code, _, raw := putFile(t, base, tenant, id, "text/markdown",
		[]byte("# Doc\n\nOLDONLY version one must never be published.\n"))
	if code != http.StatusAccepted {
		t.Fatalf("PUT v1: got %d: %s", code, raw)
	}
	waitForFile(t, base, tenant, id, 15*time.Second, func(f testFile) bool {
		return f.Status == "processing"
	})
	select {
	case <-emb.entered:
	case <-time.After(15 * time.Second):
		t.Fatal("embedding request never arrived")
	}

	code, f, raw := putFile(t, base, tenant, id, "text/markdown",
		[]byte("# Doc\n\nNEWONLY version two is the one to publish.\n"))
	if code != http.StatusAccepted {
		t.Fatalf("PUT v2: got %d: %s", code, raw)
	}
	if f.Version != 2 {
		t.Errorf("v2 version = %d, want 2", f.Version)
	}
	emb.release()

	ready := waitForFile(t, base, tenant, id, 30*time.Second, func(f testFile) bool {
		return f.Status == "ready" && f.Version == 2
	})
	if ready.Version != 2 {
		t.Errorf("ready version = %d, want 2", ready.Version)
	}
	text := chunkText(t, svc, tenant, id)
	if !strings.Contains(text, "NEWONLY") {
		t.Errorf("newest version not published: %q", text)
	}
	if strings.Contains(text, "OLDONLY") {
		t.Errorf("superseded version was published: %q", text)
	}
}

func TestFilesGiveUpThenUploadAgain(t *testing.T) {
	emb := newFakeEmbed(false)
	emb.setFail(true)
	base, svc := startService(t, emb)
	tenant, id := "t-retry", "doc-retry"
	text := []byte("Text that embeds once the endpoint recovers.\n")
	if code, _, raw := putFile(t, base, tenant, id, "text/plain", text); code != http.StatusAccepted {
		t.Fatalf("PUT: got %d: %s", code, raw)
	}
	waitForFile(t, base, tenant, id, 60*time.Second, func(f testFile) bool {
		return f.Status == "failed" && f.Error != nil && *f.Error != ""
	})
	emb.setFail(false)
	putFile(t, base, tenant, id, "text/plain", text)
	ready := waitForFile(t, base, tenant, id, 30*time.Second, func(f testFile) bool { return f.Status == "ready" })
	if ready.Error != nil || chunkCount(t, svc, tenant, id) == 0 {
		t.Errorf("after recovery: %+v", ready)
	}
}

func TestFilesList(t *testing.T) {
	base, _ := startService(t, newFakeEmbed(false))
	for _, id := range []string{"a", "b", "c"} {
		putFile(t, base, "t", id, "text/plain", []byte("x"))
	}
	putFile(t, base, "other", "z", "text/plain", []byte("x"))
	for query, want := range map[string][2]int{"": {3, 3}, "?size=2&page=2": {1, 3}, "?search=TITLE%20b": {1, 1}, "?search=%25": {0, 0}} {
		code, raw := doReq(t, "GET", base+"/v1/knowledge/files"+query, "t", "", nil)
		var l server.List[File]
		if _ = json.Unmarshal(raw, &l); code != 200 || len(l.Items) != want[0] || l.Total != want[1] {
			t.Errorf("%s: %d %s", query, code, raw)
		}
	}
	if code, raw := doReq(t, "GET", base+"/v1/knowledge/files?size=1000", "t", "", nil); code != 400 || !strings.Contains(string(raw), "query.size") {
		t.Errorf("%d %s", code, raw)
	}
}

func TestFilesDeleteDuringProcessing(t *testing.T) {
	emb := newFakeEmbed(true)
	base, svc := startService(t, emb)
	tenant, id := "t-delete", "doc-delete"

	code, _, raw := putFile(t, base, tenant, id, "text/plain",
		[]byte("Text whose publish must not survive a delete.\n"))
	if code != http.StatusAccepted {
		t.Fatalf("PUT: got %d: %s", code, raw)
	}
	waitForFile(t, base, tenant, id, 15*time.Second, func(f testFile) bool {
		return f.Status == "processing"
	})
	select {
	case <-emb.entered:
	case <-time.After(15 * time.Second):
		t.Fatal("embedding request never arrived")
	}

	code, raw = doReq(t, http.MethodDelete, base+"/v1/knowledge/files/"+id, tenant, "", nil)
	if code != http.StatusNoContent {
		t.Fatalf("DELETE: got %d, want 204: %s", code, raw)
	}
	if code, _, _ := getFile(t, base, tenant, id); code != http.StatusNotFound {
		t.Errorf("GET after delete: got %d, want 404", code)
	}

	emb.release()
	select {
	case <-emb.responded:
	case <-time.After(15 * time.Second):
		t.Fatal("embedding response never sent")
	}
	// The worker attempts its publish right after the response arrives; give
	// that attempt time to (not) land before asserting on the index.
	time.Sleep(2 * time.Second)

	if n := chunkCount(t, svc, tenant, id); n != 0 {
		t.Errorf("knowledge.chunks holds %d chunks for deleted file", n)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var docs int
	if err := svc.DB.QueryRow(ctx,
		`SELECT count(*) FROM knowledge.documents WHERE tenant = $1 AND id = $2`, tenant, id).Scan(&docs); err != nil {
		t.Fatalf("count documents: %v", err)
	}
	if docs != 0 {
		t.Errorf("knowledge.documents holds %d rows for deleted file", docs)
	}
}

func TestFilesWhitespaceBecomesReady(t *testing.T) {
	base, svc := startService(t, newFakeEmbed(false))
	tenant, id := "t-blank", "doc-blank"

	code, _, raw := putFile(t, base, tenant, id, "text/plain", []byte("  \n\n\t\n"))
	if code != http.StatusAccepted {
		t.Fatalf("PUT: got %d: %s", code, raw)
	}
	waitForFile(t, base, tenant, id, 30*time.Second, func(f testFile) bool {
		return f.Status == "ready"
	})
	if n := chunkCount(t, svc, tenant, id); n != 0 {
		t.Errorf("whitespace file published %d chunks, want 0", n)
	}
}

func TestFilesErrors(t *testing.T) {
	base, _ := startService(t, newFakeEmbed(false))
	tenant, id := "t-errors", "doc-errors"

	code, _, raw := putFile(t, base, tenant, id, "text/plain", []byte("owned by another tenant\n"))
	if code != http.StatusAccepted {
		t.Fatalf("PUT: got %d: %s", code, raw)
	}
	waitForFile(t, base, tenant, id, 30*time.Second, func(f testFile) bool {
		return f.Status == "ready"
	})

	code, _, raw = getFile(t, base, "t-someone-else", id)
	if code != http.StatusNotFound {
		t.Fatalf("other tenant GET: got %d, want 404: %s", code, raw)
	}
	if got := errorCode(t, raw); got != "not_found" {
		t.Errorf("other tenant error code = %q, want not_found", got)
	}

	// A type that is not ours counts as octet-stream: the name decides, and a
	// name we cannot read either fails the file with unsupported_type.
	code, raw = doReq(t, http.MethodPut, putURL(base, "bad-type", "docs", "Bad"),
		tenant, "application/json", []byte(`{"not":"text"}`))
	if code != http.StatusAccepted {
		t.Fatalf("unknown type: got %d, want 202: %s", code, raw)
	}
	waitForFile(t, base, tenant, "bad-type", 30*time.Second, func(f testFile) bool {
		return f.Status == "failed" && f.Error != nil && *f.Error == "unsupported_type"
	})
	// WPS registers its own types for Office files; the name still decides.
	code, raw = doReq(t, http.MethodPut, putURL(base, "wps-docx", "docs", "report.docx"),
		tenant, "application/wps-office.docx", makeDOCX(t))
	if code != http.StatusAccepted {
		t.Fatalf("WPS type: got %d, want 202: %s", code, raw)
	}
	waitForFile(t, base, tenant, "wps-docx", 30*time.Second, func(f testFile) bool {
		return f.Status == "ready"
	})

	code, raw = doReq(t, http.MethodPut, putURL(base, "bad-charset", "docs", "Bad"),
		tenant, "text/plain; charset=iso-8859-1", []byte("text"))
	if code != http.StatusUnsupportedMediaType {
		t.Fatalf("unsupported charset: got %d, want 415: %s", code, raw)
	}

	code, raw = doReq(t, http.MethodPut, putURL(base, "bad-utf8", "docs", "Bad"),
		tenant, "text/plain", []byte{0xff, 0x41, 0xfe})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid UTF-8: got %d, want 400: %s", code, raw)
	}
	if got := errorCode(t, raw); got != "invalid_request" {
		t.Errorf("invalid UTF-8 error code = %q, want invalid_request", got)
	}

	code, raw = doReqKey(t, http.MethodGet, base+"/v1/knowledge/files/"+id, tenant, "wrong-key", "", nil)
	if code != http.StatusUnauthorized {
		t.Errorf("wrong key: got %d, want 401: %s", code, raw)
	}
}
