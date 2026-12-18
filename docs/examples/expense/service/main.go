// Command expense is a small complete plugin service: an MCP server with
// two tools, a page for the interface, and two API endpoints for the page.
// Every request it accepts carries a plugin token from nuevos, which it
// checks before doing anything. Expenses live only in memory.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

//go:embed page.html
var pageHTML string

const (
	tokenType   = "nuevos-plugin+jwt"
	tokenHeader = "X-Nuevos-Token"
	bearer      = "Bearer "
)

// audience is the "aud" claim: one origin, or a list of them.
type audience []string

func (a *audience) UnmarshalJSON(data []byte) error {
	var one string
	if json.Unmarshal(data, &one) == nil {
		*a = []string{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

func (a audience) has(want string) bool { return slices.Contains(a, want) }

// claims is the payload of a plugin token.
type claims struct {
	Issuer      string            `json:"iss"`
	Audience    audience          `json:"aud"`
	Subject     string            `json:"sub"`
	Name        string            `json:"name,omitempty"`
	Email       string            `json:"email,omitempty"`
	Workspace   string            `json:"workspace"`
	Plugin      string            `json:"plugin"`
	Permissions map[string]string `json:"permissions"`
	Expires     int64             `json:"exp"`
}

// hasWrite reports whether the token holds any permission ending in ":write".
func (c *claims) hasWrite() bool {
	for permission, reach := range c.Permissions {
		if strings.HasSuffix(permission, ":write") && reach != "" && reach != "none" {
			return true
		}
	}
	return false
}

// expense is one submitted claim.
type expense struct {
	Number     int     `json:"number"`
	Subject    string  `json:"subject"`
	Name       string  `json:"name"`
	Amount     float64 `json:"amount"`
	Reason     string  `json:"reason"`
	WriteToken bool    `json:"write_token"`
}

type service struct {
	self   string // our own origin: the audience a token must name
	nuevos string // the address of nuevos: the issuer, and where keys are

	client *http.Client

	keysMu sync.Mutex
	keys   map[string]jose.JSONWebKey

	mu       sync.Mutex
	expenses []expense
	next     int
}

func newService(self, nuevos string) *service {
	return &service{
		self:   strings.TrimSuffix(self, "/"),
		nuevos: strings.TrimSuffix(nuevos, "/"),
		client: &http.Client{Timeout: 30 * time.Second},
		keys:   map[string]jose.JSONWebKey{},
	}
}

// --- checking a plugin token, the one way used everywhere ---

// verify checks a compact plugin token: ES256, the nuevos type, signed by a
// key of nuevos, issued by -nuevos for -self, and not expired.
func (s *service) verify(ctx context.Context, raw string) (*claims, error) {
	parsed, err := jose.ParseSignedCompact(raw, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil {
		return nil, fmt.Errorf("not a compact ES256 token: %w", err)
	}
	if len(parsed.Signatures) != 1 {
		return nil, errors.New("a plugin token has exactly one signature")
	}
	header := parsed.Signatures[0].Header
	if header.Algorithm != string(jose.ES256) {
		return nil, errors.New("a plugin token is signed ES256")
	}
	if typ, ok := header.ExtraHeaders["typ"].(string); !ok || typ != tokenType {
		return nil, errors.New("a plugin token has typ " + tokenType)
	}
	key, err := s.keyFor(ctx, header.KeyID)
	if err != nil {
		return nil, err
	}
	payload, err := parsed.Verify(key)
	if err != nil {
		return nil, fmt.Errorf("the signature does not check: %w", err)
	}
	var c claims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, fmt.Errorf("the token payload: %w", err)
	}
	if c.Issuer != s.nuevos {
		return nil, errors.New("the token was not issued by this nuevos")
	}
	if !c.Audience.has(s.self) {
		return nil, errors.New("the token was not made for this service")
	}
	if c.Expires <= time.Now().Unix() {
		return nil, errors.New("the token has expired")
	}
	if c.Subject == "" {
		return nil, errors.New("the token names nobody")
	}
	if c.Permissions == nil {
		c.Permissions = map[string]string{}
	}
	return &c, nil
}

// keyFor returns the public key for kid, fetching the set from nuevos when
// the kid is not cached (and again on an unknown kid).
func (s *service) keyFor(ctx context.Context, kid string) (jose.JSONWebKey, error) {
	s.keysMu.Lock()
	key, ok := s.keys[kid]
	s.keysMu.Unlock()
	if ok {
		return key, nil
	}
	if err := s.fetchKeys(ctx); err != nil {
		return jose.JSONWebKey{}, err
	}
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	key, ok = s.keys[kid]
	if !ok {
		return jose.JSONWebKey{}, fmt.Errorf("nuevos has no key %q", kid)
	}
	return key, nil
}

func (s *service) fetchKeys(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.nuevos+"/v1/plugins/keys", nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("asking nuevos for its keys: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("asking nuevos for its keys: status %d", resp.StatusCode)
	}
	var set jose.JSONWebKeySet
	if err := json.NewDecoder(resp.Body).Decode(&set); err != nil {
		return fmt.Errorf("the keys of nuevos: %w", err)
	}
	keys := make(map[string]jose.JSONWebKey, len(set.Keys))
	for _, key := range set.Keys {
		if key.KeyID != "" {
			keys[key.KeyID] = key
		}
	}
	s.keysMu.Lock()
	s.keys = keys
	s.keysMu.Unlock()
	return nil
}

// --- the token of a tool call ---

type authenticated struct {
	claims *claims
	raw    string
}

// requireToken refuses a request to the MCP server without a good token.
func (s *service) requireToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := s.verify(r.Context(), r.Header.Get(tokenHeader)); err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// callToken checks the token of this very call. Nuevos sends a new token with
// every request, and a session lives longer than one request: the token that
// opened the session is read-only and may be of another moment, so a handler
// must not keep it.
func (s *service) callToken(ctx context.Context, req *sdk.CallToolRequest) (*authenticated, error) {
	if req == nil || req.Extra == nil {
		return nil, errors.New("the call came without its request")
	}
	raw := req.Extra.Header.Get(tokenHeader)
	c, err := s.verify(ctx, raw)
	if err != nil {
		return nil, err
	}
	return &authenticated{c, raw}, nil
}

// bearerToken checks an "Authorization: Bearer <token>" header.
func (s *service) bearerToken(r *http.Request) (*claims, string, error) {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), bearer)
	if !ok || raw == "" {
		return nil, "", errors.New("an Authorization Bearer token is required")
	}
	c, err := s.verify(r.Context(), raw)
	return c, raw, err
}

// --- expenses ---

func (s *service) mine(subject string) []expense {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []expense{}
	for _, e := range s.expenses {
		if e.Subject == subject {
			out = append(out, e)
		}
	}
	return out
}

// knowledgeCount calls nuevos back with the very token of this request and
// counts the files the person may see there.
func (s *service) knowledgeCount(ctx context.Context, raw string) (count *int, status int, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.nuevos+"/v1/knowledge/files", nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", bearer+raw)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, resp.StatusCode, nil
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	var list []json.RawMessage
	if json.Unmarshal(body, &list) == nil {
		n := len(list)
		return &n, resp.StatusCode, nil
	}
	var page struct {
		Items []json.RawMessage `json:"items"`
		Total *int              `json:"total"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("the files of nuevos: %w", err)
	}
	n := len(page.Items)
	if page.Total != nil {
		n = *page.Total
	}
	return &n, resp.StatusCode, nil
}

// saveReceipt writes the expense into the knowledge base of nuevos, as the
// person: a change, so it works only with the token of a tool call that
// changes something, and only when the plugin was allowed knowledge:write.
func (s *service) saveReceipt(ctx context.Context, raw string, e expense) (status int, err error) {
	query := url.Values{"collection": {"expenses"}, "title": {fmt.Sprintf("报销单 %d", e.Number)}}
	address := s.nuevos + "/v1/knowledge/files/" + url.PathEscape(fmt.Sprintf("expense-%s-%d", e.Subject, e.Number)) + "?" + query.Encode()
	text := fmt.Sprintf("报销单 %d\n申请人：%s\n金额：%.2f 元\n理由：%s\n", e.Number, e.Name, e.Amount, e.Reason)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, address, strings.NewReader(text))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", bearer+raw)
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}

// --- the MCP server ---

type listOut struct {
	Expenses        []expense `json:"expenses"`
	KnowledgeFiles  *int      `json:"knowledge_files,omitempty"`
	KnowledgeStatus int       `json:"knowledge_status"`
	KnowledgeError  string    `json:"knowledge_error,omitempty"`
}

type submitIn struct {
	Amount float64 `json:"amount" jsonschema:"the amount of the expense"`
	Reason string  `json:"reason" jsonschema:"why the expense was made"`
}

type submitOut struct {
	Number     int     `json:"number"`
	Amount     float64 `json:"amount"`
	Reason     string  `json:"reason"`
	WriteToken bool    `json:"write_token"`
	// ReceiptStatus is what nuevos answered when the receipt was saved in the
	// knowledge base with the token of the call: 202 when it was taken.
	ReceiptStatus int    `json:"receipt_status"`
	ReceiptError  string `json:"receipt_error,omitempty"`
}

func textResult(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

func errorResult(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: text}}}
}

func jsonText(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(data)
}

func (s *service) listExpenses(ctx context.Context, req *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, listOut, error) {
	auth, err := s.callToken(ctx, req)
	if err != nil {
		return errorResult("no checked plugin token"), listOut{}, nil
	}
	out := listOut{Expenses: s.mine(auth.claims.Subject)}
	count, status, err := s.knowledgeCount(ctx, auth.raw)
	out.KnowledgeStatus = status
	switch {
	case err != nil:
		out.KnowledgeError = err.Error()
	case count != nil:
		out.KnowledgeFiles = count
	}
	if out.Expenses == nil {
		out.Expenses = []expense{}
	}
	return textResult(jsonText(out)), out, nil
}

func (s *service) submitExpense(ctx context.Context, req *sdk.CallToolRequest, in submitIn) (*sdk.CallToolResult, submitOut, error) {
	auth, err := s.callToken(ctx, req)
	if err != nil {
		return errorResult("no checked plugin token"), submitOut{}, nil
	}
	s.mu.Lock()
	s.next++
	e := expense{
		Number:     s.next,
		Subject:    auth.claims.Subject,
		Name:       auth.claims.Name,
		Amount:     in.Amount,
		Reason:     in.Reason,
		WriteToken: auth.claims.hasWrite(),
	}
	s.expenses = append(s.expenses, e)
	s.mu.Unlock()

	out := submitOut{Number: e.Number, Amount: e.Amount, Reason: e.Reason, WriteToken: e.WriteToken}
	status, err := s.saveReceipt(ctx, auth.raw, e)
	out.ReceiptStatus = status
	if err != nil {
		out.ReceiptError = err.Error()
	}
	return textResult(jsonText(out)), out, nil
}

// mcpServer is the one MCP server, over streamable HTTP. Every request must
// carry a good token, and every tool checks the token of its own call.
func (s *service) mcpServer() http.Handler {
	server := sdk.NewServer(&sdk.Implementation{Name: "expense", Version: "1.0.0"}, nil)
	sdk.AddTool(server, &sdk.Tool{
		Name:        "list_expenses",
		Description: "List the expenses of the person in the token, and how many knowledge base files the person can see in nuevos.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
	}, s.listExpenses)
	sdk.AddTool(server, &sdk.Tool{
		Name:        "submit_expense",
		Description: "Submit an expense for the person in the token, save its receipt in the knowledge base of nuevos, and return its number.",
	}, s.submitExpense)
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{
		JSONResponse:               true,
		DisableLocalhostProtection: true,
	})
	return s.requireToken(handler)
}

// --- the page and its API ---

func (s *service) page(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, strings.ReplaceAll(pageHTML, "__NUEVOS__", s.nuevos))
}

// cors lets the page, which runs in a frame without an origin, call this API.
func (s *service) cors(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *service) apiMe(w http.ResponseWriter, r *http.Request) {
	c, _, err := s.bearerToken(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sub":         c.Subject,
		"name":        c.Name,
		"email":       c.Email,
		"workspace":   c.Workspace,
		"plugin":      c.Plugin,
		"permissions": c.Permissions,
	})
}

func (s *service) apiExpenses(w http.ResponseWriter, r *http.Request) {
	c, _, err := s.bearerToken(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"expenses": s.mine(c.Subject)})
}

func (s *service) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/mcp", s.mcpServer())
	mux.HandleFunc("/page", s.page)
	mux.HandleFunc("/api/me", s.cors(s.apiMe))
	mux.HandleFunc("/api/expenses", s.cors(s.apiExpenses))
	return mux
}

func main() {
	listen := flag.String("listen", "127.0.0.1:46390", "address to listen on")
	self := flag.String("self", "http://127.0.0.1:46390", "our own origin, as tokens name it in aud")
	nuevos := flag.String("nuevos", "http://127.0.0.1:46321", "the address of nuevos: token issuer and keys")
	flag.Parse()

	s := newService(*self, *nuevos)
	log.Printf("expense plugin on %s (nuevos at %s)", *listen, s.nuevos)
	log.Fatal(http.ListenAndServe(*listen, s.handler()))
}
