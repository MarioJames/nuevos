package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/MarioJames/nuevos/module"
)

func call(t *testing.T, ts *Toolset, name, args string) (string, error) {
	t.Helper()
	return ts.Call(context.Background(), module.Scope{}, name, args)
}

func portOf(t *testing.T, raw string) string {
	t.Helper()
	p := urlPort(raw)
	if p == "" {
		t.Fatalf("no port in %q", raw)
	}
	return p
}

func urlPort(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Port()
}

// readToolset may also read from this machine, where the test servers are.
func readToolset(t *testing.T, serverURL string) *Toolset {
	t.Helper()
	return &Toolset{
		Provider: "searxng",
		Allow:    []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
	}
}

func readJSON(t *testing.T, ts *Toolset, args string) struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Text  string `json:"text"`
	Next  int    `json:"next"`
} {
	t.Helper()
	out, err := call(t, ts, "read", args)
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Title string `json:"title"`
		URL   string `json:"url"`
		Text  string `json:"text"`
		Next  int    `json:"next"`
	}
	if err := json.Unmarshal([]byte(out), &page); err != nil {
		t.Fatalf("result is not JSON: %v: %s", err, out)
	}
	return page
}

func TestSearchSearxng(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" || r.URL.Query().Get("q") != "nuevos widgets" ||
			r.URL.Query().Get("format") != "json" || r.URL.Query().Get("time_range") != "week" {
			t.Errorf("request: %s", r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		var b strings.Builder
		b.WriteString(`{"results":[`)
		for i := range 12 {
			if i > 0 {
				b.WriteString(",")
			}
			published := "null"
			if i == 0 {
				published = `"2026-12-01"`
			}
			fmt.Fprintf(&b, `{"title":"Result %d","url":"https://example.com/%d","content":"Snippet %d","publishedDate":%s}`, i, i, i, published)
		}
		b.WriteString(`]}`)
		_, _ = io.WriteString(w, b.String())
	}))
	defer srv.Close()
	ts := &Toolset{Provider: "searxng", BaseURL: srv.URL}
	out, err := call(t, ts, "search", `{"query":"nuevos widgets","time_range":"week"}`)
	if err != nil {
		t.Fatal(err)
	}
	var results []result
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 10 {
		t.Fatalf("got %d results, want the first 10", len(results))
	}
	if results[0] != (result{Title: "Result 0", URL: "https://example.com/0", Snippet: "Snippet 0", Published: "2026-12-01"}) {
		t.Errorf("first result: %+v", results[0])
	}
	if results[1].Published != "" {
		t.Errorf("second result has a published date: %+v", results[1])
	}
	if _, err := call(t, ts, "search", `{"query":"x","time_range":"hour"}`); err == nil || !strings.Contains(err.Error(), "time_range") {
		t.Errorf("bad time_range: got %v, want a time_range error", err)
	}
}

func TestSearchTavily(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/search" {
			t.Errorf("request: %s %s", r.Method, r.URL.Path)
		}
		if auth := r.Header.Get("Authorization"); auth != "Bearer test-key" {
			t.Errorf("authorization: %q", auth)
		}
		var body struct {
			Query       string `json:"query"`
			MaxResults  int    `json:"max_results"`
			TimeRange   string `json:"time_range"`
			PublishedOn bool   `json:"include_published_date"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Query != "nuevos widgets" || body.MaxResults != 10 || body.TimeRange != "day" || !body.PublishedOn {
			t.Errorf("body: %+v", body)
		}
		_, _ = io.WriteString(w, `{"results":[{"title":"One","url":"https://example.com/1","content":"First","published_date":"Mon, 01 Dec 2026 00:00:00 GMT"},{"title":"Two","url":"https://example.com/2","content":"Second","published_date":null}]}`)
	}))
	defer srv.Close()
	ts := &Toolset{Provider: "tavily", BaseURL: srv.URL, APIKey: "test-key"}
	out, err := call(t, ts, "search", `{"query":"nuevos widgets","time_range":"day"}`)
	if err != nil {
		t.Fatal(err)
	}
	var results []result
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatal(err)
	}
	want := []result{
		{Title: "One", URL: "https://example.com/1", Snippet: "First", Published: "Mon, 01 Dec 2026 00:00:00 GMT"},
		{Title: "Two", URL: "https://example.com/2", Snippet: "Second"},
	}
	if len(results) != len(want) {
		t.Fatalf("got %+v, want %+v", results, want)
	}
	for i := range want {
		if results[i] != want[i] {
			t.Errorf("result %d: got %+v, want %+v", i, results[i], want[i])
		}
	}
}

func TestReadGBKPage(t *testing.T) {
	enc := simplifiedchinese.GBK.NewEncoder()
	htmlText := `<html><head><title>中文标题</title><meta charset="GBK"></head><body><article>` +
		`<h1>中文标题</h1>` +
		strings.Repeat(`<p>这是一个中文页面的正文，用于验证 GBK 编码的页面也能正确读取出来。</p>`, 4) +
		`</article></body></html>`
	gbk, err := enc.String(htmlText)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=GBK")
		_, _ = io.WriteString(w, gbk)
	}))
	defer srv.Close()
	page := readJSON(t, readToolset(t, srv.URL), fmt.Sprintf(`{"url":%q}`, srv.URL+"/page"))
	if page.Title != "中文标题" {
		t.Errorf("title: got %q", page.Title)
	}
	if !strings.Contains(page.Text, "中文页面的正文") {
		t.Errorf("text lacks the decoded body: %.120q", page.Text)
	}
	if page.URL != srv.URL+"/page" {
		t.Errorf("url: got %q", page.URL)
	}
}

func TestReadRedirectToPrivateAddress(t *testing.T) {
	var secret atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/secret" {
			secret.Store(true)
			_, _ = io.WriteString(w, "secret")
			return
		}
		http.Redirect(w, r, "http://127.0.0.2:"+urlPort(srv.URL)+"/secret", http.StatusFound)
	}))
	defer srv.Close()
	_, err := call(t, readToolset(t, srv.URL), "read", fmt.Sprintf(`{"url":%q}`, srv.URL+"/"))
	if err == nil || !strings.Contains(err.Error(), "not a public address") {
		t.Fatalf("got %v, want a refusal for a non-public address", err)
	}
	if secret.Load() {
		t.Error("the private address was read")
	}
}

func TestReadRedirectLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/r"))
		if n >= 6 {
			_, _ = io.WriteString(w, "final")
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/r%d", n+1), http.StatusFound)
	}))
	defer srv.Close()
	ts := readToolset(t, srv.URL)
	// Five redirects reach the page.
	if page := readJSON(t, ts, fmt.Sprintf(`{"url":%q}`, srv.URL+"/r1")); !strings.Contains(page.Text, "final") {
		t.Errorf("five redirects: got %q", page.Text)
	}
	// Six do not.
	if _, err := call(t, ts, "read", fmt.Sprintf(`{"url":%q}`, srv.URL+"/r0")); err == nil || !strings.Contains(err.Error(), "redirects more than 5") {
		t.Errorf("six redirects: got %v, want a too-many-redirects error", err)
	}
}

func TestReadTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, strings.Repeat("a", maxPageBytes+1024))
	}))
	defer srv.Close()
	_, err := call(t, readToolset(t, srv.URL), "read", fmt.Sprintf(`{"url":%q}`, srv.URL+"/big"))
	if err == nil || !strings.Contains(err.Error(), "larger than 5 MB") {
		t.Fatalf("got %v, want a too-large refusal", err)
	}
}

func TestReadNextPage(t *testing.T) {
	body := strings.Repeat("abcdefghij", 2500) // 25,000 characters
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	ts := readToolset(t, srv.URL)
	first := readJSON(t, ts, fmt.Sprintf(`{"url":%q}`, srv.URL+"/long"))
	if n := len([]rune(first.Text)); n != readChars {
		t.Fatalf("first call: got %d characters, want %d", n, readChars)
	}
	if first.Next != readChars {
		t.Fatalf("first call: next = %d, want %d", first.Next, readChars)
	}
	second := readJSON(t, ts, fmt.Sprintf(`{"url":%q,"from":%d}`, srv.URL+"/long", first.Next))
	if second.Next != 0 {
		t.Errorf("second call: next = %d, want none", second.Next)
	}
	if first.Text+second.Text != body {
		t.Error("the two calls do not make up the whole page")
	}
	if _, err := call(t, ts, "read", fmt.Sprintf(`{"url":%q,"from":%d}`, srv.URL+"/long", len([]rune(body)))); err == nil || !strings.Contains(err.Error(), "ends at character") {
		t.Errorf("past the end: got %v, want an ends-at-character error", err)
	}
}

func TestReadOtherContentTypes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/data.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"answer":42}`)
		case "/doc.md":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = io.WriteString(w, "# Heading\n\nSome text.")
		case "/file.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = io.WriteString(w, "%PDF-1.4")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	ts := readToolset(t, srv.URL)
	if page := readJSON(t, ts, fmt.Sprintf(`{"url":%q}`, srv.URL+"/data.json")); !strings.Contains(page.Text, `"answer":42`) {
		t.Errorf("json text: %q", page.Text)
	}
	if page := readJSON(t, ts, fmt.Sprintf(`{"url":%q}`, srv.URL+"/doc.md")); page.Title != "Heading" || !strings.Contains(page.Text, "Some text.") {
		t.Errorf("markdown page: %+v", page)
	}
	if _, err := call(t, ts, "read", fmt.Sprintf(`{"url":%q}`, srv.URL+"/file.pdf")); err == nil || !strings.Contains(err.Error(), "application/pdf") {
		t.Errorf("pdf: got %v, want an error naming application/pdf", err)
	}
	if _, err := call(t, ts, "read", fmt.Sprintf(`{"url":%q}`, srv.URL+"/missing")); err == nil || !strings.Contains(err.Error(), "the page answered with 404") {
		t.Errorf("missing page: got %v, want a 404 error", err)
	}
}

func TestSearchDescriptionGuidesFollowUp(t *testing.T) {
	tools, err := (&Toolset{}).Tools(context.Background(), module.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	var search module.Tool
	for _, tool := range tools {
		if tool.Name == "search" {
			search = tool
		}
	}
	if search.Name == "" {
		t.Fatal("the toolset has no search tool")
	}
	for _, part := range []string{
		"web__read",
		"truncated",
		"multi-hop",
		"5xx",
		"timeout",
		"retry once",
		"rephrased query",
		"alternative source",
	} {
		if !strings.Contains(search.Description, part) {
			t.Errorf("search description does not contain %q: %q", part, search.Description)
		}
	}
}
