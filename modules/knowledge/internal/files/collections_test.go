package files

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/modules/knowledge/internal/store"
	"github.com/MarioJames/nuevos/platform/postgres"
	"github.com/MarioJames/nuevos/platform/testdb"
)

type testCollection struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Files       int       `json:"files"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func putCollectionAPI(t *testing.T, base, tenant, subject, id, name, description string) (int, testCollection, []byte) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name, "description": description})
	code, raw := doReqAs(t, http.MethodPut, base+"/v1/knowledge/collections/"+id, tenant, subject, "application/json", body)
	var c testCollection
	_ = json.Unmarshal(raw, &c)
	return code, c, raw
}

func listCollections(t *testing.T, base, tenant, subject string) []testCollection {
	t.Helper()
	code, raw := doReqAs(t, http.MethodGet, base+"/v1/knowledge/collections", tenant, subject, "", nil)
	if code != 200 {
		t.Fatalf("list collections: got %d: %s", code, raw)
	}
	var items []testCollection
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("decode collections: %v", err)
	}
	return items
}

func uploadAs(t *testing.T, base, tenant, subject, id, collection string, body []byte) (int, []byte) {
	t.Helper()
	return doReqAs(t, http.MethodPut, putURL(base, id, collection, "Title "+id), tenant, subject, "text/plain", body)
}

func TestCollectionsCreateRenameListAndDelete(t *testing.T) {
	base, svc := startService(t, newFakeEmbed(false))
	tenant := "t-coll"

	if code, c, raw := putCollectionAPI(t, base, tenant, "", "kb-beta", "Beta", "second"); code != 200 || c.Name != "Beta" || c.Files != 0 {
		t.Fatalf("create beta: %d %+v %s", code, c, raw)
	}
	if code, _, raw := putCollectionAPI(t, base, tenant, "", "kb-alpha", "Alpha", "first"); code != 200 {
		t.Fatalf("create alpha: %d %s", code, raw)
	}
	if code, c, raw := putCollectionAPI(t, base, tenant, "", "kb-beta", "Beta renamed", "second updated"); code != 200 || c.Name != "Beta renamed" || c.Description != "second updated" {
		t.Fatalf("rename beta: %d %+v %s", code, c, raw)
	}
	if code, raw := uploadAs(t, base, tenant, "", "doc-one", "kb-beta", []byte("Searchable collection text.\n")); code != http.StatusAccepted {
		t.Fatalf("upload: got %d: %s", code, raw)
	}
	waitForFile(t, base, tenant, "doc-one", 30*time.Second, func(f testFile) bool { return f.Status == "ready" })
	if n := chunkCount(t, svc, tenant, "doc-one"); n == 0 {
		t.Fatal("no chunks published")
	}

	items := listCollections(t, base, tenant, "")
	if len(items) != 2 || items[0].ID != "kb-alpha" || items[0].Files != 0 || items[1].ID != "kb-beta" || items[1].Name != "Beta renamed" || items[1].Files != 1 {
		t.Fatalf("list ordered by name with counts: %+v", items)
	}

	for query, want := range map[string]int{"?collection=kb-beta": 1, "?collection=kb-alpha": 0, "": 1} {
		code, raw := doReq(t, "GET", base+"/v1/knowledge/files"+query, tenant, "", nil)
		var l struct {
			Total int `json:"total"`
		}
		_ = json.Unmarshal(raw, &l)
		if code != 200 || l.Total != want {
			t.Errorf("files %q: got %d total %d, want %d: %s", query, code, l.Total, want, raw)
		}
	}

	code, raw := doReq(t, http.MethodDelete, base+"/v1/knowledge/collections/kb-beta", tenant, "", nil)
	if code != http.StatusNoContent {
		t.Fatalf("delete collection: got %d, want 204: %s", code, raw)
	}
	if code, _, _ := getFile(t, base, tenant, "doc-one"); code != http.StatusNotFound {
		t.Errorf("file after collection delete: got %d, want 404", code)
	}
	if n := chunkCount(t, svc, tenant, "doc-one"); n != 0 {
		t.Errorf("chunks after collection delete: %d, want 0", n)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var docs int
	if err := svc.DB.QueryRow(ctx, `SELECT count(*) FROM knowledge.documents WHERE tenant = $1 AND id = $2`, tenant, "doc-one").Scan(&docs); err != nil {
		t.Fatalf("count documents: %v", err)
	}
	if docs != 0 {
		t.Errorf("documents after collection delete: %d, want 0", docs)
	}
	items = listCollections(t, base, tenant, "")
	if len(items) != 1 || items[0].ID != "kb-alpha" {
		t.Fatalf("list after delete: %+v", items)
	}
}

func TestCollectionsOwnership(t *testing.T) {
	base, _ := startService(t, newFakeEmbed(false))
	tenant := "t-own"

	if code, c, raw := putCollectionAPI(t, base, tenant, "ann", "kb-ann", "Ann KB", ""); code != 200 || c.CreatedBy != "ann" {
		t.Fatalf("ann create: %d %+v %s", code, c, raw)
	}
	if code, _, raw := putCollectionAPI(t, base, tenant, "boss", "kb-boss", "Boss KB", ""); code != 200 {
		t.Fatalf("boss create: %d %s", code, raw)
	}

	// ann has write for her own things only.
	if code, raw := func() (int, []byte) {
		body, _ := json.Marshal(map[string]string{"name": "Stolen", "description": ""})
		return doReqAs(t, http.MethodPut, base+"/v1/knowledge/collections/kb-boss", tenant, "ann", "application/json", body)
	}(); code != http.StatusNotFound {
		t.Errorf("ann rename foreign: got %d, want 404: %s", code, raw)
	}
	if code, raw := doReqAs(t, http.MethodDelete, base+"/v1/knowledge/collections/kb-boss", tenant, "ann", "", nil); code != http.StatusNotFound {
		t.Errorf("ann delete foreign: got %d, want 404: %s", code, raw)
	}
	if code, raw := uploadAs(t, base, tenant, "ann", "doc-foreign", "kb-boss", []byte("x\n")); code != http.StatusNotFound {
		t.Errorf("ann upload into foreign: got %d, want 404: %s", code, raw)
	}
	if code, raw := uploadAs(t, base, tenant, "ann", "doc-unknown", "kb-missing", []byte("x\n")); code != http.StatusBadRequest || !strings.Contains(string(raw), "unknown knowledge base") {
		t.Errorf("ann upload into unknown: got %d, want 400: %s", code, raw)
	}
	if code, raw := uploadAs(t, base, tenant, "ann", "doc-ann", "kb-ann", []byte("ann text\n")); code != http.StatusAccepted {
		t.Errorf("ann upload into own: got %d, want 202: %s", code, raw)
	}

	// boss reaches everything, and renaming keeps the creator.
	if code, c, raw := putCollectionAPI(t, base, tenant, "boss", "kb-ann", "Ann KB renamed", "by boss"); code != 200 || c.CreatedBy != "ann" || c.Name != "Ann KB renamed" {
		t.Fatalf("boss rename ann: %d %+v %s", code, c, raw)
	}
	if code, raw := uploadAs(t, base, tenant, "boss", "doc-by-boss", "kb-ann", []byte("boss text\n")); code != http.StatusAccepted {
		t.Errorf("boss upload into ann: got %d, want 202: %s", code, raw)
	}
	if code, raw := doReqAs(t, http.MethodDelete, base+"/v1/knowledge/collections/kb-ann", tenant, "boss", "", nil); code != http.StatusNoContent {
		t.Errorf("boss delete ann: got %d, want 204: %s", code, raw)
	}
}

func TestBackfillCollections(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// Apply every migration except the backfill, then seed files as they
	// were before knowledge bases existed.
	entries, err := fs.ReadDir(store.Migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	partial := fstest.MapFS{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "_backfill_collections.sql") {
			continue
		}
		data, err := fs.ReadFile(store.Migrations, "migrations/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		partial["migrations/"+e.Name()] = &fstest.MapFile{Data: data}
	}
	if err := postgres.Migrate(ctx, pool, "knowledge", partial); err != nil {
		t.Fatalf("migrate without backfill: %v", err)
	}
	for _, row := range []struct{ id, collection string }{{"f1", "default"}, {"f2", "default"}, {"f3", "docs"}} {
		if _, err := pool.Exec(ctx, `INSERT INTO knowledge.files (tenant, id, collection, title, content_type, created_by, content, version, status)
			VALUES ('t', $1, $2, 'Title', 'text/plain', '', 'x', 1, 'ready')`, row.id, row.collection); err != nil {
			t.Fatalf("seed file: %v", err)
		}
	}

	if err := postgres.Migrate(ctx, pool, "knowledge", store.Migrations); err != nil {
		t.Fatalf("migrate with backfill: %v", err)
	}

	rows, _ := pool.Query(ctx, `SELECT id, name, created_by FROM knowledge.collections WHERE tenant = 't' ORDER BY id`)
	got, err := pgxCollectCollections(rows)
	if err != nil {
		t.Fatal(err)
	}
	want := []testCollection{
		{ID: "default", Name: "默认知识库", CreatedBy: ""},
		{ID: "docs", Name: "默认知识库", CreatedBy: ""},
	}
	if len(got) != len(want) {
		t.Fatalf("backfilled collections: %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].Name != want[i].Name || got[i].CreatedBy != want[i].CreatedBy {
			t.Errorf("collection %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}

func pgxCollectCollections(rows interface {
	Close()
	Err() error
	Next() bool
	Scan(...any) error
}) ([]testCollection, error) {
	defer rows.Close()
	var out []testCollection
	for rows.Next() {
		var c testCollection
		if err := rows.Scan(&c.ID, &c.Name, &c.CreatedBy); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
