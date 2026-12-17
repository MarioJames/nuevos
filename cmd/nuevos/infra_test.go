package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/platform/testdb"
)

// What every module gets without writing it.
func TestSharedRules(t *testing.T) {
	t.Setenv("K", "k")
	h, closeAll, err := build(context.Background(), testdb.New(t), "key", []byte(`{"runs":{"models":{"m":{"base_url":"http://127.0.0.1:1","api_key_env":"K"}}},
		"knowledge":{"embedding":{"base_url":"http://127.0.0.1:1","api_key_env":"K","model":"e"}}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll()
	for _, c := range []struct {
		name, method, path string
		head               []string
		code               int
		want               string
	}{
		{"no key", "GET", "/v1/knowledge/files", []string{"Authorization", ""}, 401, `"unauthorized"`},
		{"no tenant", "GET", "/v1/knowledge/files", []string{"X-Tenant-ID", ""}, 400, "X-Tenant-ID"},
		{"may read", "GET", "/v1/knowledge/files", []string{"X-Limit", `{"knowledge:read":"all"}`}, 200, `"items":[]`},
		{"may not write", "DELETE", "/v1/knowledge/files/a", []string{"X-Limit", `{"knowledge:read":"all"}`}, 403, "missing permission knowledge:write"},
		{"other permission", "GET", "/v1/knowledge/files", []string{"X-Limit", `{"knowledge:write":"all"}`}, 403, "knowledge:read"},
		{"wrong input", "GET", "/v1/knowledge/files?page=0", nil, 400, `"query.page"`},
		{"missing", "GET", "/v1/knowledge/files/nope", nil, 404, `"file not found"`},
		{"from another site", "DELETE", "/v1/knowledge/files/a", []string{"Sec-Fetch-Site", "cross-site"}, 403, ""},
		{"me", "GET", "/v1/system/me", []string{"X-Limit", `{"knowledge:read":"all"}`}, 200, `"modules":["knowledge"],"permissions":{"knowledge:read":"all"}`},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		r.Header.Set("Authorization", "Bearer key")
		r.Header.Set("X-Tenant-ID", "t")
		for i := 0; i < len(c.head); i += 2 {
			r.Header.Set(c.head[i], c.head[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
	}
}
