// Package tools is the toolset that searches and reads the published index.
// It works without file management, and the engine does not know it.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/embed"
	"github.com/MarioJames/nuevos/modules/knowledge/internal/index"
)

const (
	searchTool  = "search"
	searchLimit = 8
	readTool    = "read"
	readSize    = 12_000 // characters per call
)

type Toolset struct {
	Index *index.Index
	Embed *embed.Client
}

// Grant says what one run may read: everything when it names no collections.
type Grant struct {
	Collections []string `json:"collections"`
}

func (k *Toolset) Search(ctx context.Context, tenant string, collections []string, query string, limit int) ([]index.Hit, error) {
	vectors, err := k.Embed.Embed(ctx, []string{query})
	if err != nil {
		return nil, err
	}
	return k.Index.Search(ctx, index.Query{Tenant: tenant, Collections: collections, Vector: vectors[0], Limit: limit})
}

func (k *Toolset) Tools(context.Context, module.Scope) ([]module.Tool, error) {
	return []module.Tool{{
		Name: searchTool,
		Description: "Search the knowledge base for passages related to a question. " +
			"Returns the closest passages with their document title, document_id and passage number. " +
			"The search sees only the query, not the conversation, so write the concrete names in place of " +
			"pronouns and references. If the passages do not answer the question, search again in other words " +
			"before you conclude that the knowledge base has no answer. In your answer, name the documents it is based on.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string",` +
			`"description":"What to look for, as a full sentence or question"}},"required":["query"]}`),
		Needs: "read", Repeatable: true}, {
		Name: readTool,
		Description: "Read a knowledge base document in order, about 12,000 characters per call. " +
			"Use it when the answer needs the whole document or the text around a search result. " +
			"When next_passage is returned, the document continues there.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"document_id":{"type":"string",` +
			`"description":"The document_id of a search result"},"from_passage":{"type":"integer","minimum":1,` +
			`"description":"First passage to read, 1 by default"}},"required":["document_id"]}`),
		Needs: "read", Repeatable: true}}, nil
}

func (k *Toolset) Call(ctx context.Context, s module.Scope, name, arguments string) (string, error) {
	var g Grant
	if err := json.Unmarshal(s.Grant, &g); err != nil {
		return "", err
	}
	if name == searchTool {
		return k.search(ctx, s.Tenant, g.Collections, arguments)
	}
	return k.read(ctx, s.Tenant, g.Collections, arguments)
}

func (k *Toolset) search(ctx context.Context, tenant string, collections []string, arguments string) (string, error) {
	var args struct{ Query string }
	if err := json.Unmarshal([]byte(arguments), &args); err != nil || strings.TrimSpace(args.Query) == "" {
		return "", errors.New("query is required")
	}
	hits, err := k.Search(ctx, tenant, collections, args.Query, searchLimit)
	if err != nil {
		return "", err
	}
	if len(hits) == 0 {
		return "No matching passages.", nil
	}
	return string(mustJSON(hits)), nil
}

func (k *Toolset) read(ctx context.Context, tenant string, collections []string, arguments string) (string, error) {
	var args struct {
		DocumentID  string `json:"document_id"`
		FromPassage int    `json:"from_passage"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil || args.DocumentID == "" {
		return "", errors.New("document_id is required, and from_passage must be a whole number")
	}
	from := max(args.FromPassage, 1)
	doc, found, err := k.Index.Read(ctx, tenant, collections, args.DocumentID, from, readSize)
	switch {
	case err != nil:
		return "", err
	case !found:
		return "", errors.New("there is no document with this document_id; use one from a search result")
	case len(doc.Passages) == 0:
		return "", fmt.Errorf("the document ends at passage %d", doc.Total)
	}
	out := struct {
		index.Excerpt
		From int `json:"from_passage"`
		Next int `json:"next_passage,omitempty"`
	}{Excerpt: doc, From: from}
	if next := from + len(doc.Passages); next <= doc.Total {
		out.Next = next
	}
	return string(mustJSON(out)), nil
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }
