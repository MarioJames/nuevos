package connect

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/MarioJames/nuevos/modules/plugins/internal/token"
	"github.com/MarioJames/nuevos/platform/mcp"
	"github.com/MarioJames/nuevos/platform/public"
)

const idle = 5 * time.Minute

// live is an open session of one person. Some servers keep a state in it, so
// it is used again until nobody has needed it for a while.
type live struct {
	who
	sess *mcp.Session
	http *transport
	to   endpoint
	busy int
	end  *time.Timer
}

// session returns the open session or a new one. The caller releases it.
func (s *Service) session(t target, e endpoint) (*live, error) {
	u, err := url.Parse(e.url)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("the address of the service is not valid")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.open[t.who]; l != nil {
		if l.to.url == e.url && maps.Equal(l.to.headers, e.headers) {
			l.busy++
			return l, nil
		}
		s.close(l)
	}
	h := &transport{base: public.Transport(s.Allow), origin: u.Scheme + "://" + u.Host, headers: e.headers, mint: s.mintFor(t, e)}
	if !authorization(e.headers) {
		h.token = func(ctx context.Context, old string) (string, error) { return s.token(ctx, t.who, old) }
	}
	l := &live{who: t.who, http: h, to: e, busy: 1, sess: mcp.New(mcp.Endpoint{URL: e.url, SSE: t.server.SSE, HTTP: &http.Client{Transport: h, CheckRedirect: stay}})}
	if s.open == nil {
		s.open = map[who]*live{}
	}
	s.open[t.who] = l
	return l, nil
}

func (s *Service) release(l *live) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.busy--; l.busy > 0 || s.open[l.who] != l {
		return
	}
	if l.end != nil {
		l.end.Stop()
	}
	l.end = time.AfterFunc(idle, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if l.busy == 0 && s.open[l.who] == l {
			s.close(l)
		}
	})
}

func (s *Service) drop(w who) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.open[w]; l != nil {
		s.close(l)
	}
}

// close requires s.mu. Saying goodbye to a server takes time.
func (s *Service) close(l *live) {
	delete(s.open, l.who)
	if l.end != nil {
		l.end.Stop()
	}
	go l.sess.Close()
}

func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.open {
		s.close(l)
	}
}

// stay follows redirects only within the server.
func stay(r *http.Request, via []*http.Request) error {
	if from := via[0].URL; r.URL.Scheme != from.Scheme || r.URL.Host != from.Host {
		return fmt.Errorf("the service sent us on to %s, which is not allowed", r.URL.Host)
	}
	if len(via) > 5 {
		return errors.New("too many redirects")
	}
	return nil
}

func authorization(headers map[string]string) bool {
	for name := range headers {
		if strings.EqualFold(name, "Authorization") {
			return true
		}
	}
	return false
}

// mintFor makes the plugin token for a server that asks for it, nil when it
// does not. Tokens is read on every request, so that it counts when it is
// not set.
func (s *Service) mintFor(t target, e endpoint) func(ctx context.Context, write bool) (string, error) {
	if !t.server.Token {
		return nil
	}
	audience := token.Origin(e.url)
	return func(ctx context.Context, write bool) (string, error) {
		if s.Tokens == nil {
			return "", nil
		}
		got, _, err := s.Tokens.Mint(ctx, t.who.tenant, t.who.subject, t.who.plugin, audience, write)
		return got, err
	}
}

// writeKey marks the context of a tool call that changes something: only
// then may the plugin token hold the write permissions.
type writeKey struct{}

// transport adds what belongs to the person, and only for their server.
type transport struct {
	base    *http.Transport
	origin  string
	headers map[string]string
	// token returns the bearer token. When old is not empty the server has
	// refused that one. Nil when the plugin brings its own Authorization.
	token func(ctx context.Context, old string) (string, error)

	// mint makes the plugin token for a server that asks for it. Nil mint:
	// no token is handed out.
	mint func(ctx context.Context, write bool) (string, error)

	mu   sync.Mutex
	last []string // WWW-Authenticate of the last refusal
}

func (t *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if o := r.URL.Scheme + "://" + r.URL.Host; o != t.origin {
		return nil, fmt.Errorf("the service wants to use %s, which is not allowed", r.URL.Host)
	}
	plugin := ""
	if t.mint != nil {
		write, _ := r.Context().Value(writeKey{}).(bool)
		got, err := t.mint(r.Context(), write)
		switch {
		case errors.Is(err, token.ErrOff):
		case err != nil:
			return nil, err
		default:
			plugin = got
		}
	}
	old := ""
	for {
		bearer := ""
		if t.token != nil {
			var err error
			if bearer, err = t.token(r.Context(), old); err != nil {
				return nil, err
			}
		}
		again := old != "" // only once, and only with another token
		if again && (bearer == "" || bearer == old) {
			bearer = old
		}
		c := r.Clone(r.Context())
		for k, v := range t.headers {
			c.Header.Set(k, v)
		}
		// The plugin token is ours: a plugin may not set it itself.
		c.Header.Del(token.Header)
		if plugin != "" {
			c.Header.Set(token.Header, plugin)
		}
		if bearer != "" {
			c.Header.Set("Authorization", "Bearer "+bearer)
		}
		if again && r.GetBody != nil {
			body, err := r.GetBody()
			if err != nil {
				return nil, err
			}
			c.Body = body
		}
		resp, err := t.base.RoundTrip(c)
		if err != nil || resp.StatusCode != http.StatusUnauthorized {
			return resp, err
		}
		if !again && bearer != "" && (r.Body == nil || r.GetBody != nil) {
			_ = resp.Body.Close()
			old = bearer
			continue
		}
		t.mu.Lock()
		t.last = append([]string{}, resp.Header.Values("WWW-Authenticate")...)
		t.mu.Unlock()
		return resp, nil
	}
}

func (t *transport) CloseIdleConnections() { t.base.CloseIdleConnections() }

// refused returns the challenges of the last refusal, nil when there was none.
func (t *transport) refused() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.last
}
