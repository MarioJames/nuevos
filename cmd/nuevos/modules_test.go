package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/MarioJames/nuevos/engine"
	"github.com/MarioJames/nuevos/platform/host"
	"github.com/MarioJames/nuevos/platform/testdb"
	"github.com/MarioJames/nuevos/server"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestModules checks every module of this build. It names no module, table or route of its own, except the access tables people() inserts (access_test.go).
func TestModules(t *testing.T) {
	sections := example(t) // fails when a module has no section in settings.example.json
	url := withSecrets(t)
	handler, h, closeAll := openEveryModule(t, url, sections)
	defer closeAll()
	// Ann's e-mail is the owner the example settings name; Bob belongs only to
	// an old workspace, never to the company.
	sql(t, url, `INSERT INTO access.users (id, issuer, external_id, name, email) VALUES ('ann', 'test', 'ann', 'Ann', 'boss@example.com'), ('bob', 'test', 'bob', 'Bob', 'bob@example.com')`, `INSERT INTO access.workspaces VALUES ('t', 'Ann'), ('w-bob', 'Bob')`, `INSERT INTO access.members VALUES ('t', 'ann', 'member'), ('w-bob', 'bob', 'member')`)
	doc, err := h.Server.Document()
	must(t, err)
	ops, perms := suiteOps(t, doc)
	if len(perms) == 0 {
		t.Fatal("the document has no operation with a permission: this suite would check nothing")
	}
	t.Run("Access", func(t *testing.T) {
		param := regexp.MustCompile(`\{[^}]+\}`)
		send := func(op suiteOp, head map[string]string) (int, string) {
			r := httptest.NewRequest(op.Method, param.ReplaceAllString(op.Path, "x"), strings.NewReader("{}"))
			r.Header.Set("Content-Type", "application/json")
			for k, v := range head {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			return w.Code, w.Body.String()
		}
		limit := func(grants map[string]string) map[string]string {
			b, _ := json.Marshal(grants)
			return map[string]string{"Authorization": "Bearer key", "X-Tenant-ID": "t", "X-Subject-ID": "ann", "X-Limit": string(b)}
		}
		for _, op := range ops {
			if op.Permission == "" {
				continue
			}
			t.Run(op.Method+" "+op.Path, func(t *testing.T) {
				what := op.Method + " " + op.Path
				check := func(name string, head map[string]string, code int, has string) {
					if got, b := send(op, head); got != code || (has != "" && !strings.Contains(b, has)) {
						t.Errorf("%s %s: %d %s, want %d containing %q", what, name, got, b, code, has)
					}
				}
				without := map[string]string{}
				for _, p := range perms {
					if p != op.Permission {
						without[p] = "all"
					}
				}
				check("without credentials", nil, 401, "")
				check("as a non-member", map[string]string{"Authorization": "Bearer key", "X-Tenant-ID": "t", "X-Subject-ID": "bob"}, 403, "not_a_member")
				check("limited to everything but "+op.Permission, limit(without), 403, "missing permission")
				code, b := send(op, limit(map[string]string{op.Permission: "own"}))
				switch {
				case !op.Owned && code != 403:
					t.Errorf("%s limited to own %s, not x-owned: %d %s, want 403", what, op.Permission, code, b)
				case op.Owned && code == 403 && strings.Contains(b, "missing permission"):
					t.Errorf("%s limited to own %s, x-owned: %d %s, want no missing permission", what, op.Permission, code, b)
				}
				if _, b := send(op, limit(map[string]string{op.Permission: "all"})); strings.Contains(b, "missing permission") {
					t.Errorf("%s limited to all %s: %s, want no missing permission", what, op.Permission, b)
				}
				check("as a backend without X-Tenant-ID", map[string]string{"Authorization": "Bearer key"}, 400, "")
			})
		}
	})
	t.Run("Database", func(t *testing.T) {
		allowed := map[string]bool{"platform": true, "public": true, engine.Name: true}
		own := []string{engine.Name}
		for _, m := range modules {
			allowed[m.Name] = true
			own = append(own, m.Name)
		}
		for _, s := range queryLines(t, h.DB, `SELECT nspname FROM pg_namespace WHERE nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast') ORDER BY 1`) {
			if !allowed[s] {
				t.Errorf("schema %q belongs to no module, the engine or the platform", s)
			}
		}
		exceptions := map[string]string{"access.users": "a person can belong to several workspaces", "access.workspaces": "its own id is the tenant"}
		for _, line := range queryLines(t, h.DB, `SELECT n.nspname || '.' || c.relname || '|' || (CASE WHEN EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped AND a.attname = 'tenant' AND a.attnotnull) THEN '1' ELSE '0' END) || '|' || (CASE WHEN EXISTS (SELECT 1 FROM pg_constraint k JOIN pg_class r ON r.oid = k.confrelid JOIN pg_namespace rn ON rn.oid = r.relnamespace WHERE k.conrelid = c.oid AND k.contype = 'f' AND rn.nspname = n.nspname AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = r.oid AND a.attnum > 0 AND NOT a.attisdropped AND a.attname = 'tenant' AND a.attnotnull)) THEN '1' ELSE '0' END) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r', 'p') AND n.nspname = ANY ($1) AND c.relname NOT LIKE 'schema_version_%' ORDER BY 1`, own) {
			p := strings.Split(line, "|")
			reason, known := exceptions[p[0]]
			pass := p[1] == "1" || p[2] == "1"
			if known {
				delete(exceptions, p[0])
			}
			switch {
			case known && pass:
				t.Errorf("%s: exception (%s) is no longer needed", p[0], reason)
			case !known && !pass:
				t.Errorf("%s: no NOT NULL tenant column and no foreign key to a table of the same schema that has one", p[0])
			}
		}
		for table, reason := range exceptions {
			t.Errorf("%s: exception (%s) is no longer needed: the table is not there", table, reason)
		}
		for _, fk := range queryLines(t, h.DB, `SELECT cn.nspname || '.' || c.relname || ' -> ' || rn.nspname || '.' || r.relname FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid JOIN pg_namespace cn ON cn.oid = c.relnamespace JOIN pg_class r ON r.oid = k.confrelid JOIN pg_namespace rn ON rn.oid = r.relnamespace WHERE k.contype = 'f' AND cn.nspname <> rn.nspname ORDER BY 1`) {
			t.Errorf("%s: foreign key crosses schemas", fk)
		}
	})
	t.Run("Migrations", func(t *testing.T) {
		before := schemaListing(t, h.DB, nil, false)
		_, second, closeSecond := openEveryModule(t, url, sections)
		defer closeSecond()
		if after := schemaListing(t, second.DB, nil, false); after != before {
			t.Errorf("opening every module a second time changed the schema\nbefore:\n%s\nafter:\n%s", before, after)
		}
		dirs, _ := filepath.Glob("../../modules/*/internal/store/migrations")
		for _, dir := range dirs {
			_, mod, _ := strings.Cut(dir, "/modules/")
			name, _, _ := strings.Cut(mod, "/")
			if _, err := os.Stat(strings.TrimSuffix(dir, "/migrations") + "/schema.sql"); err != nil {
				t.Errorf("module %s has migrations but no internal/store/schema.sql", name)
			}
		}
		files, _ := filepath.Glob("../../modules/*/internal/store/schema.sql")
		for _, file := range append(files, "../../engine/internal/store/schema.sql") {
			schema := engine.Name
			if _, mod, ok := strings.Cut(file, "/modules/"); ok {
				schema, _, _ = strings.Cut(mod, "/")
			}
			t.Run(schema, func(t *testing.T) {
				want := schemaListing(t, h.DB, []string{schema}, true)
				cfg, _ := pgxpool.ParseConfig(testdb.New(t))
				cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
				pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
				must(t, err)
				defer pool.Close()
				for _, ext := range queryLines(t, h.DB, `SELECT e.extname || '|' || n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname <> 'plpgsql' ORDER BY 1`) {
					name, at, _ := strings.Cut(ext, "|")
					_, err := pool.Exec(context.Background(), fmt.Sprintf("CREATE EXTENSION IF NOT EXISTS %s SCHEMA %s", pgx.Identifier{name}.Sanitize(), pgx.Identifier{at}.Sanitize()))
					must(t, err)
				}
				b, err := os.ReadFile(file)
				must(t, err)
				_, err = pool.Exec(context.Background(), string(b))
				must(t, err)
				if got := schemaListing(t, pool, []string{schema}, true); got != want {
					t.Errorf("schema %s: internal/store/schema.sql differs from the migrations\nmigrations:\n%s\nschema.sql:\n%s", schema, want, got)
				}
			})
		}
	})
}

// openEveryModule is build (main.go) with the host kept, for its document.
func openEveryModule(t *testing.T, url string, sections map[string]json.RawMessage) (http.Handler, *host.Host, func()) {
	t.Helper()
	ctx := context.Background()
	h, err := host.New(ctx, url, server.Backend("key"))
	must(t, err)
	for _, m := range modules {
		must(t, h.Open(ctx, m, sections[m.Name]))
	}
	runs, stop, err := engine.Open(ctx, h.DB, h.Server, sections[engine.Name], h.Secrets(engine.Name), h.Tools, h.Offers, h.Queue.Publish)
	must(t, err)
	h.Server.Mux().Handle("/v1/runs", runs)
	h.Server.Mux().Handle("/v1/runs/", runs)
	h.Server.Mux().Handle("GET /health", runs)
	handler, err := h.Start(ctx, false)
	must(t, err)
	return handler, h, func() { stop(); h.Close() }
}

type suiteOp struct {
	Method, Path, Permission string
	Owned                    bool
}

// suiteOps reads the operations and permissions of the document, in order, and checks their names.
func suiteOps(t *testing.T, doc []byte) ([]suiteOp, []string) {
	t.Helper()
	var d struct {
		Paths map[string]map[string]struct {
			Permission string `json:"x-permission"`
			Owned      bool   `json:"x-owned"`
		} `json:"paths"`
	}
	must(t, json.Unmarshal(doc, &d))
	names := map[string]bool{}
	for _, m := range modules {
		names[m.Name] = true
	}
	var ops []suiteOp
	var perms []string
	for _, path := range slices.Sorted(maps.Keys(d.Paths)) {
		for _, method := range []string{"get", "post", "put", "patch", "delete"} {
			o, ok := d.Paths[path][method]
			if !ok {
				continue
			}
			op := suiteOp{strings.ToUpper(method), path, o.Permission, o.Owned}
			ops = append(ops, op)
			if o.Permission != "" && !slices.Contains(perms, o.Permission) {
				perms = append(perms, o.Permission)
			}
			if method == "get" && path == "/v1/system/me" {
				continue
			}
			rest, _ := strings.CutPrefix(path, "/v1/")
			mod, _, _ := strings.Cut(rest, "/")
			switch {
			case !strings.HasPrefix(path, "/v1/"+mod+"/") || !names[mod]:
				t.Errorf("%s %s: path is not below /v1/<module>/", op.Method, op.Path)
			case op.Permission == "":
				t.Errorf("%s %s: no x-permission", op.Method, op.Path)
			case !strings.HasPrefix(op.Permission, mod+":") || !slices.Contains([]string{"read", "write", "manage"}, strings.TrimPrefix(op.Permission, mod+":")):
				t.Errorf("%s %s: x-permission %q is not a permission of module %q", op.Method, op.Path, op.Permission, mod)
			}
		}
	}
	slices.Sort(perms)
	return ops, perms
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func queryLines(t *testing.T, q *pgxpool.Pool, query string, args ...any) []string {
	t.Helper()
	rows, err := q.Query(context.Background(), query, args...)
	must(t, err)
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	must(t, err)
	return out
}

// schemaListing lists tables, columns and indexes; nil schemas means every non-system schema.
func schemaListing(t *testing.T, q *pgxpool.Pool, schemas []string, skipGoose bool) string {
	t.Helper()
	if schemas == nil {
		schemas = queryLines(t, q, `SELECT nspname FROM pg_namespace WHERE nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast') ORDER BY 1`)
	}
	goose, gooseIndex := "", ""
	if skipGoose {
		goose, gooseIndex = ` AND c.relname NOT LIKE 'schema_version_%'`, ` AND tablename NOT LIKE 'schema_version_%'`
	}
	out := queryLines(t, q, `SELECT 'table ' || n.nspname || '.' || c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r', 'p') AND n.nspname = ANY ($1)`+goose+` ORDER BY 1`, schemas)
	out = append(out, queryLines(t, q, `SELECT n.nspname || '.' || c.relname || '.' || a.attname || ' ' || pg_catalog.format_type(a.atttypid, a.atttypmod) || ' null=' || (NOT a.attnotnull) || ' default=' || coalesce(pg_get_expr(d.adbin, d.adrelid), '') FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace JOIN pg_attribute a ON a.attrelid = c.oid LEFT JOIN pg_attrdef d ON d.adrelid = c.oid AND d.adnum = a.attnum WHERE c.relkind IN ('r', 'p') AND a.attnum > 0 AND NOT a.attisdropped AND n.nspname = ANY ($1)`+goose+` ORDER BY n.nspname, c.relname, a.attnum`, schemas)...)
	out = append(out, queryLines(t, q, `SELECT schemaname || '.' || tablename || '.' || indexname || ' ' || indexdef FROM pg_indexes WHERE schemaname = ANY ($1)`+gooseIndex+` ORDER BY 1`, schemas)...)
	return strings.Join(out, "\n")
}
