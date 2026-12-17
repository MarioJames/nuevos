package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	readability "codeberg.org/readeck/go-readability/v2"
	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"

	"github.com/MarioJames/nuevos/platform/public"
)

const (
	readChars    = 20_000           // characters per call
	maxPageBytes = 5 << 20          // at most 5 MB
	readTimeout  = 20 * time.Second // for the whole fetch, body included
	maxRedirects = 5
)

var (
	errTooMany        = errors.New("the page redirects more than 5 times")
	errNoReadableText = errors.New("the page has no readable text")
)

func (t *Toolset) read(ctx context.Context, arguments string) (string, error) {
	var args struct {
		URL  string `json:"url"`
		From int    `json:"from"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil || strings.TrimSpace(args.URL) == "" {
		return "", errors.New("url is required, and from must be a whole number")
	}
	if args.From < 0 {
		return "", errors.New("from must not be negative")
	}
	u, err := url.Parse(strings.TrimSpace(args.URL))
	if err != nil {
		return "", errors.New("url is not a valid http or https address")
	}
	if err := validate(u); err != nil {
		return "", err
	}
	title, finalURL, text, err := t.fetch(ctx, u)
	if err != nil {
		return "", err
	}
	runes := []rune(text)
	if args.From >= len(runes) {
		return "", fmt.Errorf("the page ends at character %d", len(runes))
	}
	end := min(args.From+readChars, len(runes))
	out := struct {
		Title string `json:"title"`
		URL   string `json:"url"`
		Text  string `json:"text"`
		Next  int    `json:"next,omitempty"`
	}{Title: title, URL: finalURL, Text: string(runes[args.From:end])}
	if end < len(runes) {
		out.Next = end
	}
	return string(mustJSON(out)), nil
}

// validate rejects what fetch must not even try. Where an address leads is checked by package public.
func validate(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("only http and https addresses can be read")
	}
	if u.Host == "" {
		return errors.New("the address has no host")
	}
	if u.User != nil {
		return errors.New("the address may not contain user information")
	}
	return nil
}

func (t *Toolset) fetch(ctx context.Context, u *url.URL) (string, string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", "", "", errors.New("url is not a valid http or https address")
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.8,text/markdown;q=0.8,application/json;q=0.5")
	req.Header.Set("User-Agent", "nuevos-web/1.0")
	tr := public.Transport(t.Allow)
	defer tr.CloseIdleConnections()
	// The client has no cookie jar, so no cookies are kept or sent.
	client := &http.Client{Transport: tr, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return errTooMany
		}
		return validate(next.URL)
	}}
	res, err := client.Do(req)
	if err != nil {
		return "", "", "", fetchError(ctx, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", "", "", fmt.Errorf("the page answered with %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxPageBytes+1))
	if err != nil {
		return "", "", "", fetchError(ctx, err)
	}
	if len(body) > maxPageBytes {
		return "", "", "", errors.New("the page is larger than 5 MB and cannot be read")
	}
	finalURL := res.Request.URL.String()
	title, text, err := t.pageText(body, res.Header.Get("Content-Type"), res.Request.URL)
	if err != nil {
		return "", "", "", err
	}
	return title, finalURL, text, nil
}

// fetchError turns a failed fetch into one short sentence for the model.
func fetchError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, public.ErrAddress):
		return public.ErrAddress
	case errors.Is(err, public.ErrPort):
		return public.ErrPort
	case errors.Is(err, errTooMany):
		return errTooMany
	case errors.Is(err, context.Canceled), errors.Is(ctx.Err(), context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errors.New("the page did not answer within 20 seconds; try again, or choose another page")
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("the page could not be read: %v", err)
}

func (t *Toolset) pageText(body []byte, contentType string, finalURL *url.URL) (string, string, error) {
	media := mediaType(contentType, body)
	decoded, err := decode(body, contentType)
	if err != nil {
		return "", "", fmt.Errorf("the page could not be understood: %v", err)
	}
	switch {
	case media == "text/html" || media == "application/xhtml+xml":
		return htmlText(decoded, finalURL)
	case media == "text/plain", media == "text/markdown", media == "text/x-markdown",
		media == "application/markdown", media == "application/json", media == "text/json",
		strings.HasSuffix(media, "+json"):
		text := strings.TrimSpace(string(decoded))
		if text == "" {
			return "", "", errNoReadableText
		}
		title := ""
		if strings.Contains(media, "markdown") {
			title = markdownTitle(text)
		}
		return title, text, nil
	default:
		return "", "", fmt.Errorf("the page is %q, which cannot be read as text; only HTML, plain text, Markdown and JSON are supported", media)
	}
}

func mediaType(contentType string, body []byte) string {
	if contentType == "" {
		contentType = http.DetectContentType(body)
	}
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		media = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	return strings.ToLower(media)
}

func decode(body []byte, contentType string) ([]byte, error) {
	r, err := charset.NewReader(bytes.NewReader(body), contentType)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func htmlText(decoded []byte, finalURL *url.URL) (string, string, error) {
	article, err := readability.FromReader(bytes.NewReader(decoded), finalURL)
	if err == nil && article.Node != nil {
		if md, err := htmltomarkdown.ConvertNode(article.Node, converter.WithDomain(finalURL.String())); err == nil {
			if text := strings.TrimSpace(string(md)); text != "" {
				title := article.Title()
				if title == "" {
					title = pageTitle(decoded)
				}
				return title, text, nil
			}
		}
	}
	md, err := htmltomarkdown.ConvertString(string(decoded), converter.WithDomain(finalURL.String()))
	if err != nil {
		return "", "", errors.New("the page could not be understood as HTML")
	}
	text := strings.TrimSpace(md)
	if text == "" {
		return "", "", errNoReadableText
	}
	return pageTitle(decoded), text, nil
}

func pageTitle(decoded []byte) string {
	doc, err := html.Parse(bytes.NewReader(decoded))
	if err != nil {
		return ""
	}
	var title string
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if title != "" {
			return
		}
		if n.Type == html.ElementNode && n.Data == "title" {
			var b strings.Builder
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.TextNode {
					b.WriteString(c.Data)
				}
			}
			title = strings.TrimSpace(b.String())
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return title
}

func markdownTitle(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			return strings.TrimSpace(strings.Trim(line, "#"))
		}
		if line != "" {
			return ""
		}
	}
	return ""
}
