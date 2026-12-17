// Command nuevos runs the engine and the modules it was started with.
//
//	nuevos          serve, after bringing the database up to date
//	nuevos migrate  only bring the database up to date
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/MarioJames/nuevos/engine"
	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/config"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/server"
)

var nameRule = regexp.MustCompile(`^[a-z][a-z0-9]{1,20}$`)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := serve(); err != nil {
		slog.Error("nuevos stopped", "error", err)
		os.Exit(1)
	}
}

// check finds mistakes in the list itself, before anything is opened.
func check(list []module.Definition) error {
	names := map[string]bool{engine.Name: true}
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

// build opens every module that has a section in the configuration. Background
// work runs only when work is set.
func build(ctx context.Context, databaseURL, apiKey string, file []byte, work bool) (http.Handler, func(), error) {
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(file, &sections); err != nil {
		return nil, nil, err
	}
	var on []module.Definition
	for _, m := range modules {
		if sections[m.Name] != nil {
			on = append(on, m)
		}
	}
	for name := range sections {
		if name != engine.Name && !slices.ContainsFunc(modules, func(m module.Definition) bool { return m.Name == name }) {
			return nil, nil, fmt.Errorf("configuration: there is no module %q in this build", name)
		}
	}
	if err := check(on); err != nil {
		return nil, nil, fmt.Errorf("configuration: %w", err)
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
	for _, m := range on {
		if err := h.Open(ctx, m, sections[m.Name]); err != nil {
			h.Close()
			return nil, nil, err
		}
	}
	runs, stop, err := engine.Open(ctx, h.DB, h.Server, sections[engine.Name], h.Tools, h.Offers, h.Queue.Publish, engine.Peers{URL: internal, Key: apiKey})
	if err != nil {
		h.Close()
		return nil, nil, fmt.Errorf("engine: %w", err)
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

func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	databaseURL, apiKey := os.Getenv("DATABASE_URL"), os.Getenv("NUEVOS_API_KEY")
	if databaseURL == "" || apiKey == "" {
		return errors.New("DATABASE_URL and NUEVOS_API_KEY are required")
	}
	file, err := os.ReadFile(config.Env("NUEVOS_CONFIG", "nuevos.json"))
	if err != nil {
		return err
	}
	migrate := len(os.Args) > 1 && os.Args[1] == "migrate"
	if len(os.Args) > 1 && !migrate {
		return fmt.Errorf("unknown command %q", os.Args[1])
	}
	h, closeAll, err := build(ctx, databaseURL, apiKey, file, !migrate)
	if err != nil {
		return err
	}
	if migrate {
		closeAll()
		return nil
	}
	srv := &http.Server{Addr: config.Env("NUEVOS_LISTEN", "127.0.0.1:3011"), Handler: serveWeb(os.Getenv("NUEVOS_WEB"), h), ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	closeAll()
	last, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return errors.Join(err, srv.Shutdown(last))
}
