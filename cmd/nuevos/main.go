// Command nuevos runs the engine and the modules that are on.
//
//	nuevos                               serve, after bringing the database up to date
//	nuevos migrate                       only bring the database up to date
//	nuevos settings get [section]        print the settings
//	nuevos settings set <file|->         save the sections of a JSON object, after checking them with the rest
//	nuevos settings unset <section>...   switch modules off; their data stays
//	nuevos secret list                   the names of the secrets that sections use, never a value
//	nuevos secret set <section> <name>   save the standard input as a secret of the section
//	nuevos secret unset <section> <name>
//
// The environment holds only what is needed before the database is reached or
// what differs between processes: DATABASE_URL, NUEVOS_SECRET_KEYS,
// NUEVOS_LISTEN, NUEVOS_WEB and NUEVOS_INTERNAL_URL. Everything else is in the
// database, and a running process switches to a change within seconds.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/engine"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/config"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/public"
	"github.com/MarioJames/nuevos/platform/secrets"
	"github.com/MarioJames/nuevos/platform/settings"
	"github.com/MarioJames/nuevos/server"
)

var nameRule = regexp.MustCompile(`^[a-z][a-z0-9]{1,20}$`)

// apiKey is the secret of the section platform that trusted backends and the
// instances among themselves use.
const apiKey = "api_key"

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		slog.Error("nuevos stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := settings.Migrate(ctx, db); err != nil {
		return err
	}
	vault, err := secrets.Open(ctx, db, os.Getenv("NUEVOS_SECRET_KEYS"))
	if err != nil {
		return err
	}
	c := &cli{databaseURL: databaseURL, db: db, vault: vault, out: os.Stdout, in: os.Stdin}
	switch {
	case len(args) == 0:
		return c.serve(ctx)
	case len(args) == 1 && args[0] == "migrate":
		return c.migrate(ctx)
	case args[0] == "settings":
		return c.settings(ctx, args[1:])
	case args[0] == "secret":
		return c.secret(ctx, args[1:])
	}
	return fmt.Errorf("unknown command %q", strings.Join(args, " "))
}

// check finds mistakes in the list itself, before anything is opened.
func check(list []module.Definition) error {
	names := map[string]bool{engine.Name: true, settings.Platform: true}
	for _, m := range list {
		if !nameRule.MatchString(m.Name) || names[m.Name] {
			return fmt.Errorf("module name %q is invalid or taken", m.Name)
		}
		names[m.Name] = true
	}
	for _, m := range list {
		for _, r := range m.Requires {
			if !names[r] {
				return fmt.Errorf("module %q needs module %q", m.Name, r)
			}
		}
	}
	return nil
}

// section is a name that settings and secrets may have in this build.
func section(name string) error {
	if name == engine.Name || name == settings.Platform || slices.ContainsFunc(modules, func(m module.Definition) bool { return m.Name == name }) {
		return nil
	}
	return fmt.Errorf("there is no section %q in this build", name)
}

// build opens every module that has a section in the settings. Background work
// runs only when work is set.
func build(ctx context.Context, databaseURL, apiKey string, file []byte, work bool) (http.Handler, func(), error) {
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(file, &sections); err != nil {
		return nil, nil, err
	}
	if sections[engine.Name] == nil {
		return nil, nil, fmt.Errorf("the section %q is missing; write it with: nuevos settings set <file>", engine.Name)
	}
	var on []module.Definition
	for _, m := range modules {
		if sections[m.Name] != nil {
			on = append(on, m)
		}
	}
	for name := range sections {
		if err := section(name); err != nil {
			return nil, nil, fmt.Errorf("settings: %w", err)
		}
	}
	if err := check(on); err != nil {
		return nil, nil, fmt.Errorf("settings: %w", err)
	}
	var platform struct {
		AllowNetworks []string `json:"allow_networks"`
	}
	if raw := sections[settings.Platform]; raw != nil {
		if err := config.Read(raw, &platform); err != nil {
			return nil, nil, fmt.Errorf("platform: %w", err)
		}
	}
	networks, err := public.Networks(platform.AllowNetworks)
	if err != nil {
		return nil, nil, fmt.Errorf("platform: %w", err)
	}
	internal := strings.TrimSuffix(os.Getenv("NUEVOS_INTERNAL_URL"), "/")
	if internal != "" {
		if err := config.HTTPURL(internal); err != nil {
			return nil, nil, fmt.Errorf("NUEVOS_INTERNAL_URL: %w", err)
		}
	}
	h, err := host.New(ctx, databaseURL, server.Backend(apiKey))
	if err != nil {
		return nil, nil, err
	}
	h.Networks = networks
	for _, m := range on {
		if err := h.Open(ctx, m, sections[m.Name]); err != nil {
			h.Close()
			return nil, nil, err
		}
	}
	runs, stop, err := engine.Open(ctx, h.DB, h.Server, sections[engine.Name], h.Secrets(engine.Name), h.Tools, h.Offers, h.Queue.Publish, engine.Peers{URL: internal, Key: apiKey})
	if err != nil {
		h.Close()
		return nil, nil, fmt.Errorf("%s: %w", engine.Name, err)
	}
	mux := h.Server.Mux()
	mux.Handle("/v1/runs", runs)
	mux.Handle("/v1/runs/", runs)
	mux.Handle("GET /health", runs)
	all, err := h.Start(ctx, work)
	closeAll := func() { stop(); h.Close() }
	if err != nil {
		closeAll()
	}
	return all, closeAll, err
}

type cli struct {
	databaseURL string
	db          *pgxpool.Pool
	vault       *secrets.Vault
	out         io.Writer
	in          io.Reader
}

// current reads what build needs from the database.
func (c *cli) current(ctx context.Context) (map[string]json.RawMessage, string, error) {
	sections, err := settings.All(ctx, c.db)
	if err != nil {
		return nil, "", err
	}
	key, err := config.Secret(ctx, c.vault.For(settings.Platform), apiKey)
	if err != nil {
		return nil, "", fmt.Errorf("platform: %w; save one with: nuevos secret set %s %s", err, settings.Platform, apiKey)
	}
	return sections, key, nil
}

// try builds with these sections and closes again: what passes here starts.
func (c *cli) try(ctx context.Context, sections map[string]json.RawMessage, key string) error {
	file, err := json.Marshal(sections)
	if err != nil {
		return err
	}
	_, closeAll, err := build(ctx, c.databaseURL, key, file, false)
	if err == nil {
		closeAll()
	}
	return err
}

// migrate brings the tables of the modules that are on up to date. The tables
// of the program itself are already there.
func (c *cli) migrate(ctx context.Context) error {
	if sections, err := settings.All(ctx, c.db); err != nil || len(sections) == 0 {
		return err
	}
	sections, key, err := c.current(ctx)
	if err != nil {
		return err
	}
	return c.try(ctx, sections, key)
}

func (c *cli) serve(ctx context.Context) error {
	load := func() (http.Handler, func(), error) {
		sections, key, err := c.current(ctx)
		if err != nil {
			return nil, nil, err
		}
		file, err := json.Marshal(sections)
		if err != nil {
			return nil, nil, err
		}
		return build(ctx, c.databaseURL, key, file, true)
	}
	h, closeH, err := load()
	if err != nil {
		return err
	}
	var live atomic.Pointer[http.Handler]
	live.Store(&h)
	var mu sync.Mutex // guards closeH
	watching := make(chan struct{})
	watch, stopWatching := context.WithCancel(ctx)
	go func() {
		defer close(watching)
		settings.Watch(watch, c.db, func() {
			next, closeNext, err := load()
			if err != nil {
				slog.Error("the settings have changed but cannot be used; this process keeps the previous ones", "error", err)
				return
			}
			live.Store(&next)
			mu.Lock()
			old := closeH
			closeH = closeNext
			mu.Unlock()
			go old() // requests that have begun finish on the previous settings
			slog.Info("this process uses the changed settings")
		})
	}()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*live.Load()).ServeHTTP(w, r) })
	srv := &http.Server{Addr: env("NUEVOS_LISTEN", "127.0.0.1:3011"), Handler: serveWeb(os.Getenv("NUEVOS_WEB"), handler), ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	stopWatching()
	<-watching
	mu.Lock()
	closeH()
	mu.Unlock()
	last, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return errors.Join(err, srv.Shutdown(last))
}

func (c *cli) settings(ctx context.Context, args []string) error {
	switch {
	case len(args) >= 1 && len(args) <= 2 && args[0] == "get":
		sections, err := settings.All(ctx, c.db)
		if err != nil {
			return err
		}
		var v any = sections
		if len(args) == 2 {
			if sections[args[1]] == nil {
				return fmt.Errorf("the section %q is not set", args[1])
			}
			v = sections[args[1]]
		}
		b, err := json.MarshalIndent(v, "", "  ")
		if err == nil {
			_, err = fmt.Fprintf(c.out, "%s\n", b)
		}
		return err
	case len(args) == 2 && args[0] == "set":
		var b []byte
		var err error
		if args[1] == "-" {
			b, err = io.ReadAll(c.in)
		} else {
			b, err = os.ReadFile(args[1])
		}
		if err != nil {
			return err
		}
		var patch map[string]json.RawMessage
		if err := json.Unmarshal(b, &patch); err != nil {
			return fmt.Errorf("the settings must be a JSON object of sections: %w", err)
		}
		return c.change(ctx, patch, nil)
	case len(args) >= 2 && args[0] == "unset":
		return c.change(ctx, nil, args[1:])
	}
	return errors.New("usage: nuevos settings get [section] | set <file|-> | unset <section>...")
}

// change checks the settings as they will be and saves them in one transaction.
func (c *cli) change(ctx context.Context, set map[string]json.RawMessage, unset []string) error {
	sections, key, err := c.current(ctx)
	if err != nil {
		return err
	}
	names := slices.Sorted(maps.Keys(set))
	for _, n := range names {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(set[n], &object); err != nil || object == nil {
			return fmt.Errorf("the section %q must be a JSON object", n)
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, set[n]); err != nil {
			return err
		}
		set[n] = compact.Bytes()
		sections[n] = set[n]
	}
	for _, n := range append(slices.Clone(names), unset...) {
		if err := section(n); err != nil {
			return err
		}
	}
	for _, n := range unset {
		if sections[n] == nil {
			return fmt.Errorf("the section %q is not set", n)
		}
		delete(sections, n)
	}
	if err := c.try(ctx, sections, key); err != nil {
		return fmt.Errorf("nothing was saved: %w", err)
	}
	err = pgx.BeginFunc(ctx, c.db, func(tx pgx.Tx) error {
		for _, n := range names {
			if err := settings.Set(ctx, tx, n, set[n]); err != nil {
				return err
			}
		}
		for _, n := range unset {
			if _, err := settings.Unset(ctx, tx, n); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		_, err = fmt.Fprintf(c.out, "saved %s; running processes switch to it within seconds\n", strings.Join(append(names, unset...), ", "))
	}
	return err
}

func (c *cli) secret(ctx context.Context, args []string) error {
	switch {
	case len(args) == 1 && args[0] == "list":
		list, err := secrets.Sections(ctx, c.db)
		for _, e := range list {
			fmt.Fprintf(c.out, "%s\t%s\t%s\n", e.Section, e.Name, e.UpdatedAt.UTC().Format(time.RFC3339))
		}
		return err
	case len(args) == 3 && (args[0] == "set" || args[0] == "unset"):
		if err := section(args[1]); err != nil {
			return err
		}
		if args[2] == "" || len(args[2]) > 200 {
			return errors.New("the name of a secret must have 1 to 200 characters")
		}
		var value string
		if args[0] == "set" {
			b, err := io.ReadAll(io.LimitReader(c.in, 64<<10))
			if err != nil {
				return err
			}
			if value = strings.TrimRight(string(b), "\r\n"); value == "" {
				return errors.New("the standard input is empty; pass the secret there, as in: nuevos secret set runs openai < key.txt")
			}
		}
		s := c.vault.For(args[1])
		err := pgx.BeginFunc(ctx, c.db, func(tx pgx.Tx) error {
			var err error
			if args[0] == "set" {
				err = s.Put(ctx, tx, "", args[2], server.NewSecret(value))
			} else {
				err = s.Delete(ctx, tx, "", args[2])
			}
			return errors.Join(err, settings.Changed(ctx, tx))
		})
		if err == nil {
			_, err = fmt.Fprintf(c.out, "%s %s/%s\n", map[string]string{"set": "saved", "unset": "removed"}[args[0]], args[1], args[2])
		}
		return err
	}
	return errors.New("usage: nuevos secret list | set <section> <name> (value on standard input) | unset <section> <name>")
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
