// Package kb holds the published knowledge index. The runtime only searches it.
// File management publishes to it. Neither needs the other to be running.
package index

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Index struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Index { return &Index{pool} }

type Query struct {
	Tenant      string
	Collections []string // nil means all, an empty list finds nothing
	Vector      []float32
	Limit       int
}

type Hit struct {
	DocumentID string  `json:"document_id"`
	Title      string  `json:"title"`
	Passage    int     `json:"passage"` // position in the document, from 1
	Text       string  `json:"text"`
	Score      float64 `json:"score"` // cosine similarity, higher is closer
}

func (x *Index) Search(ctx context.Context, q Query) ([]Hit, error) {
	if q.Collections != nil && len(q.Collections) == 0 || q.Limit <= 0 {
		return nil, nil
	}
	// No ANN index on purpose: the ordering below is exact, and ties fall
	// back to a stable document and chunk order.
	rows, err := x.pool.Query(ctx, `
		SELECT d.id, d.title, c.idx + 1, c.text, c.embedding <=> $1::public.vector
		FROM knowledge.chunks AS c
		JOIN knowledge.documents AS d ON d.tenant = c.tenant AND d.id = c.document_id
		WHERE c.tenant = $2 AND d.tenant = $2 AND ($3::text[] IS NULL OR d.collection = ANY($3))
		ORDER BY c.embedding <=> $1::public.vector, c.document_id, c.idx
		LIMIT $4`, vectorText(q.Vector), q.Tenant, q.Collections, q.Limit)
	if err != nil {
		return nil, fmt.Errorf("search knowledge index: %w", err)
	}
	defer rows.Close()
	var hits []Hit
	for rows.Next() {
		var hit Hit
		var distance float64
		if err := rows.Scan(&hit.DocumentID, &hit.Title, &hit.Passage, &hit.Text, &distance); err != nil {
			return nil, fmt.Errorf("search knowledge index: %w", err)
		}
		hit.Score = 1 - distance
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search knowledge index: %w", err)
	}
	return hits, nil
}

// Excerpt is a run of consecutive passages of one document.
type Excerpt struct {
	Title    string   `json:"title"`
	Passages []string `json:"passages"`
	Total    int      `json:"total_passages"`
}

// Read returns the passages of a document starting at passage from, which counts
// from 1, until they have size characters or more. Passages differ too much in
// length to count them. It reports false when the collections have no such document.
func (x *Index) Read(ctx context.Context, tenant string, collections []string, id string, from, size int) (Excerpt, bool, error) {
	var out Excerpt
	err := x.pool.QueryRow(ctx, `
		SELECT d.title,
			ARRAY(SELECT c.text FROM (
					SELECT idx, text, sum(length(text)) OVER (ORDER BY idx) - length(text) AS before
					FROM knowledge.chunks WHERE tenant = d.tenant AND document_id = d.id AND idx >= $4 - 1) AS c
				WHERE c.before < $5 ORDER BY c.idx),
			(SELECT count(*) FROM knowledge.chunks AS c WHERE c.tenant = d.tenant AND c.document_id = d.id)
		FROM knowledge.documents AS d
		WHERE d.tenant = $1 AND d.id = $2 AND ($3::text[] IS NULL OR d.collection = ANY($3))`,
		tenant, id, collections, from, size).Scan(&out.Title, &out.Passages, &out.Total)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, fmt.Errorf("read knowledge document: %w", err)
	}
	return out, true, nil
}

type Document struct{ Tenant, ID, Collection, Title string }

type Chunk struct {
	Text   string
	Vector []float32
}

// Publish replaces a document and all its chunks inside the caller's
// transaction, so a search sees either the old version or the new one.
func Publish(ctx context.Context, tx pgx.Tx, doc Document, chunks []Chunk) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO knowledge.documents (tenant, id, collection, title, updated_at)
		VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (tenant, id) DO UPDATE
		SET collection = EXCLUDED.collection, title = EXCLUDED.title, updated_at = now()`,
		doc.Tenant, doc.ID, doc.Collection, doc.Title)
	if err != nil {
		return fmt.Errorf("publish document: %w", err)
	}
	_, err = tx.Exec(ctx, `DELETE FROM knowledge.chunks WHERE tenant = $1 AND document_id = $2`, doc.Tenant, doc.ID)
	if err != nil {
		return fmt.Errorf("publish document: clear chunks: %w", err)
	}
	first := 0
	for batch := range slices.Chunk(chunks, 500) { // about 6 MB each
		texts := make([]string, len(batch))
		vectors := make([]string, len(batch))
		for i, chunk := range batch {
			texts[i], vectors[i] = chunk.Text, vectorText(chunk.Vector)
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO knowledge.chunks (tenant, document_id, idx, text, embedding)
			SELECT $1, $2, $3 + t.n - 1, t.text, t.embedding::public.vector
			FROM unnest($4::text[], $5::text[]) WITH ORDINALITY AS t(text, embedding, n)`,
			doc.Tenant, doc.ID, first, texts, vectors)
		if err != nil {
			return fmt.Errorf("publish document: insert chunks: %w", err)
		}
		first += len(batch)
	}
	return nil
}

// Delete removes a document. Deleting an unknown document is not an error.
func Delete(ctx context.Context, tx pgx.Tx, tenant, id string) error {
	_, err := tx.Exec(ctx, `DELETE FROM knowledge.documents WHERE tenant = $1 AND id = $2`, tenant, id)
	if err != nil {
		return fmt.Errorf("delete document: %w", err)
	}
	return nil
}

// vectorText renders v in the text form that Postgres casts to vector.
func vectorText(v []float32) string {
	b := append(make([]byte, 0, 12*len(v)), '[')
	for i, f := range v {
		if i > 0 {
			b = append(b, ',')
		}
		b = strconv.AppendFloat(b, float64(f), 'g', -1, 32)
	}
	return string(append(b, ']'))
}
