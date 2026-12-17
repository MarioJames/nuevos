package index_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"math"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/modules/knowledge/internal/index"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/store"
	"github.com/MarioJames/nuevos/platform/postgres"
	"github.com/MarioJames/nuevos/platform/testdb"
)

// basis returns the unit vector for dimension i, in the 1024 dimensions the
// index is built for.
func basis(i int) []float32 {
	v := make([]float32, 1024)
	v[i] = 1
	return v
}

// combo returns a unit vector with the given first two elements.
func combo(first, second float32) []float32 {
	v := make([]float32, 1024)
	v[0], v[1] = first, second
	return v
}

func opposite(i int) []float32 {
	v := basis(i)
	v[i] = -1
	return v
}

// openIndex also returns the pool that a publisher would use, and a tenant.
func openIndex(t *testing.T) (*index.Index, *pgxpool.Pool, string) {
	t.Helper()
	url := testdb.New(t)
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := postgres.Migrate(context.Background(), pool, "knowledge", store.Migrations); err != nil {
		t.Fatal(err)
	}
	return index.New(pool), pool, "test-" + rand.Text()
}

func publish(t *testing.T, pool *pgxpool.Pool, doc index.Document, chunks []index.Chunk) {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if err := index.Publish(context.Background(), tx, doc, chunks); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func search(t *testing.T, x *index.Index, q index.Query) []index.Hit {
	t.Helper()
	hits, err := x.Search(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

func query(tenant string, vector []float32) index.Query {
	return index.Query{Tenant: tenant, Collections: []string{"c"}, Vector: vector, Limit: 10}
}

func near(got, want float64) bool { return math.Abs(got-want) < 1e-5 }

func TestSearchRanksByCosineScore(t *testing.T) {
	x, pool, tenant := openIndex(t)
	// Published first but with the larger document id, so the exact tie on
	// "z-doc" must still come after the one on "a-doc".
	publish(t, pool, index.Document{Tenant: tenant, ID: "z-doc", Collection: "c", Title: "Zed"}, []index.Chunk{
		{Text: "exact", Vector: basis(0)},
		{Text: "close", Vector: combo(0.6, 0.8)},
		{Text: "orthogonal", Vector: basis(1)},
		{Text: "opposite", Vector: opposite(0)},
	})
	publish(t, pool, index.Document{Tenant: tenant, ID: "a-doc", Collection: "c", Title: "Aye"}, []index.Chunk{
		{Text: "exact-tie", Vector: basis(0)},
	})

	hits := search(t, x, query(tenant, basis(0)))
	want := []struct {
		text  string
		score float64
	}{
		{"exact-tie", 1},
		{"exact", 1},
		{"close", 0.6},
		{"orthogonal", 0},
		{"opposite", -1},
	}
	if len(hits) != len(want) {
		t.Fatalf("hits: got %+v, want %d hits", hits, len(want))
	}
	for i, w := range want {
		if hits[i].Text != w.text || !near(hits[i].Score, w.score) {
			t.Errorf("hit %d: got %+v, want text %q score %v", i, hits[i], w.text, w.score)
		}
	}
	if hits[0].DocumentID != "a-doc" || hits[0].Title != "Aye" {
		t.Errorf("first hit identity: %+v", hits[0])
	}

	for _, q := range []index.Query{
		{Tenant: tenant, Collections: []string{}, Vector: basis(0), Limit: 10},
		{Tenant: tenant, Collections: []string{"c"}, Vector: basis(0), Limit: 0},
	} {
		if hits := search(t, x, q); len(hits) != 0 {
			t.Errorf("query %+v: got %d hits, want none", q, len(hits))
		}
	}
}

func TestSearchKeepsTenantsAndCollectionsApart(t *testing.T) {
	x, pool, tenant := openIndex(t)
	other := tenant + "-other"
	// The same document id under another tenant, and a perfect match in
	// another collection: neither may leak into this tenant's "c" search.
	publish(t, pool, index.Document{Tenant: other, ID: "same", Collection: "c", Title: "Other tenant"}, []index.Chunk{
		{Text: "other-tenant", Vector: basis(0)},
	})
	publish(t, pool, index.Document{Tenant: tenant, ID: "same", Collection: "c", Title: "Mine"}, []index.Chunk{
		{Text: "mine", Vector: basis(0)},
	})
	publish(t, pool, index.Document{Tenant: tenant, ID: "elsewhere", Collection: "d", Title: "Other collection"}, []index.Chunk{
		{Text: "other-collection", Vector: basis(0)},
	})

	hits := search(t, x, query(tenant, basis(0)))
	if len(hits) != 1 || hits[0].Text != "mine" {
		t.Fatalf("own tenant, own collection: got %+v", hits)
	}
	hits = search(t, x, query(other, basis(0)))
	if len(hits) != 1 || hits[0].Text != "other-tenant" {
		t.Fatalf("other tenant: got %+v", hits)
	}
	both := search(t, x, index.Query{Tenant: tenant, Vector: basis(0), Limit: 10})
	texts := map[string]bool{}
	for _, h := range both {
		texts[h.Text] = true
	}
	if len(both) != 2 || !texts["mine"] || !texts["other-collection"] {
		t.Fatalf("both collections: got %+v", both)
	}
}

func TestReadPagesThroughOneDocument(t *testing.T) {
	x, pool, tenant := openIndex(t)
	doc := index.Document{Tenant: tenant, ID: "doc", Collection: "c", Title: "Mine"}
	publish(t, pool, doc, []index.Chunk{{Text: "one", Vector: basis(0)}, {Text: "two", Vector: basis(1)}, {Text: "three", Vector: basis(2)}})
	publish(t, pool, index.Document{Tenant: tenant + "-other", ID: "doc", Collection: "c", Title: "Foreign"},
		[]index.Chunk{{Text: "foreign", Vector: basis(0)}})

	read := func(tenant, collection, id string, from int) (string, bool) {
		t.Helper()
		out, found, err := x.Read(context.Background(), tenant, []string{collection}, id, from, 4)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(out.Title, out.Passages, out.Total), found
	}
	for from, want := range map[int]string{1: "Mine[one two] 3", 3: "Mine[three] 3", 4: "Mine[] 3"} {
		if got, found := read(tenant, "c", "doc", from); !found || got != want {
			t.Errorf("from %d: got %q %v, want %q", from, got, found, want)
		}
	}
	for _, q := range [][3]string{{tenant, "d", "doc"}, {tenant, "c", "nope"}, {tenant + "-none", "c", "doc"}} {
		if got, found := read(q[0], q[1], q[2], 1); found {
			t.Errorf("%v: got %q, want nothing", q, got)
		}
	}
	if hits := search(t, x, query(tenant, basis(1))); hits[0].Text != "two" || hits[0].Passage != 2 {
		t.Errorf("passage of a hit: %+v", hits[0])
	}
}

func TestRepublishDropsOldChunks(t *testing.T) {
	x, pool, tenant := openIndex(t)
	doc := index.Document{Tenant: tenant, ID: "doc", Collection: "c", Title: "First"}
	publish(t, pool, doc, []index.Chunk{
		{Text: "old-one", Vector: basis(0)},
		{Text: "old-two", Vector: basis(1)},
		{Text: "old-three", Vector: combo(0.6, 0.8)},
	})
	doc.Title = "Second"
	publish(t, pool, doc, []index.Chunk{{Text: "new-one", Vector: basis(0)}})

	hits := search(t, x, query(tenant, basis(0)))
	if len(hits) != 1 || hits[0].Text != "new-one" || hits[0].Title != "Second" {
		t.Fatalf("after republish: got %+v", hits)
	}
}

func TestSearchSeesWholeVersionsOnly(t *testing.T) {
	x, pool, tenant := openIndex(t)
	publish(t, pool, index.Document{Tenant: tenant, ID: "doc", Collection: "c", Title: "Old"}, []index.Chunk{
		{Text: "old-a", Vector: basis(0)},
		{Text: "old-b", Vector: basis(1)},
	})

	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if err := index.Publish(context.Background(), tx, index.Document{Tenant: tenant, ID: "doc", Collection: "c", Title: "New"}, []index.Chunk{
		{Text: "new-a", Vector: basis(0)},
	}); err != nil {
		t.Fatal(err)
	}

	// The transaction is still open: search must see the complete old version.
	hits := search(t, x, query(tenant, basis(0)))
	if len(hits) != 2 || hits[0].Text != "old-a" || hits[1].Text != "old-b" || hits[0].Title != "Old" {
		t.Fatalf("while publishing: got %+v", hits)
	}
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	hits = search(t, x, query(tenant, basis(0)))
	if len(hits) != 1 || hits[0].Text != "new-a" || hits[0].Title != "New" {
		t.Fatalf("after commit: got %+v", hits)
	}
}

func TestDeleteRemovesDocument(t *testing.T) {
	x, pool, tenant := openIndex(t)
	publish(t, pool, index.Document{Tenant: tenant, ID: "doc", Collection: "c", Title: "Doomed"}, []index.Chunk{
		{Text: "doomed text", Vector: basis(0)},
	})
	if hits := search(t, x, query(tenant, basis(0))); len(hits) != 1 {
		t.Fatalf("before delete: got %+v", hits)
	}

	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if err := index.Delete(context.Background(), tx, tenant, "doc"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	if hits := search(t, x, query(tenant, basis(0))); len(hits) != 0 {
		t.Fatalf("after delete: got %+v", hits)
	}

	// Deleting again, and deleting under another tenant, are not errors.
	tx, err = pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if err := index.Delete(context.Background(), tx, tenant+"-other", "doc"); err != nil {
		t.Fatal(err)
	}
	if err := index.Delete(context.Background(), tx, tenant, "doc"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
}
