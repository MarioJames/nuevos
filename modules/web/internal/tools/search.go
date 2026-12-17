package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const searchTimeout = 20 * time.Second

type result struct {
	Title     string `json:"title"`
	URL       string `json:"url"`
	Snippet   string `json:"snippet"`
	Published string `json:"published,omitempty"`
}

func (t *Toolset) searxng(ctx context.Context, query, timeRange string) ([]result, error) {
	u, err := url.Parse(strings.TrimRight(t.BaseURL, "/") + "/search")
	if err != nil {
		return nil, fmt.Errorf("the search service address is not valid: %v", err)
	}
	q := u.Query()
	q.Set("q", query)
	q.Set("format", "json")
	if timeRange != "" {
		q.Set("time_range", timeRange)
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("the search service could not be asked: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	var out struct {
		Results []struct {
			URL           string          `json:"url"`
			Title         string          `json:"title"`
			Content       string          `json:"content"`
			PublishedDate json.RawMessage `json:"publishedDate"`
			Pubdate       string          `json:"pubdate"`
		} `json:"results"`
	}
	if err := t.doSearch(req, &out); err != nil {
		return nil, err
	}
	results := make([]result, 0, len(out.Results))
	for _, r := range out.Results {
		if r.URL == "" {
			continue
		}
		published := r.Pubdate
		if len(r.PublishedDate) > 0 && string(r.PublishedDate) != "null" {
			var s string
			if json.Unmarshal(r.PublishedDate, &s) == nil && s != "" {
				published = s
			}
		}
		results = append(results, result{Title: r.Title, URL: r.URL, Snippet: r.Content, Published: published})
	}
	return results, nil
}

func (t *Toolset) tavily(ctx context.Context, query, timeRange string) ([]result, error) {
	body := struct {
		Query                string `json:"query"`
		MaxResults           int    `json:"max_results"`
		TimeRange            string `json:"time_range,omitempty"`
		IncludePublishedDate bool   `json:"include_published_date"`
	}{Query: query, MaxResults: searchResults, TimeRange: timeRange, IncludePublishedDate: true}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("the search could not be asked: %v", err)
	}
	u := strings.TrimRight(t.BaseURL, "/") + "/search"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("the search service could not be asked: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+t.APIKey)
	var out struct {
		Results []struct {
			Title         string  `json:"title"`
			URL           string  `json:"url"`
			Content       string  `json:"content"`
			PublishedDate *string `json:"published_date"`
		} `json:"results"`
	}
	if err := t.doSearch(req, &out); err != nil {
		return nil, err
	}
	results := make([]result, 0, len(out.Results))
	for _, r := range out.Results {
		if r.URL == "" {
			continue
		}
		published := ""
		if r.PublishedDate != nil {
			published = *r.PublishedDate
		}
		results = append(results, result{Title: r.Title, URL: r.URL, Snippet: r.Content, Published: published})
	}
	return results, nil
}

// doSearch sends one trusted request to the search service. Its address is
// configured by the operator, so it does not go through the public-address
// check that read uses, but it never uses a proxy from the environment.
func (t *Toolset) doSearch(req *http.Request, out any) error {
	ctx, cancel := context.WithTimeout(req.Context(), searchTimeout)
	defer cancel()
	req = req.WithContext(ctx)
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	defer tr.CloseIdleConnections()
	res, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("the search service did not answer within %s", searchTimeout)
		}
		return fmt.Errorf("the search service could not be reached: %v", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxPageBytes))
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the search service answered with %d", res.StatusCode)
	}
	if err != nil {
		return fmt.Errorf("the search service answer could not be read: %v", err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("the search service answered with text that could not be understood: %v", err)
	}
	return nil
}
