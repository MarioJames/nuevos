package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"os/exec"

	"github.com/MarioJames/nuevos/module"
)

// Upload a document, ask about it, and look at what the model was sent.
func TestUploadAndAsk(t *testing.T) {
	var asked []string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			var in struct{ Input []string }
			_ = json.Unmarshal(b, &in)
			v := make([]float32, 1024)
			v[0] = 1
			var data []any
			for i := range in.Input {
				data = append(data, map[string]any{"index": i, "embedding": v})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			return
		}
		asked = append(asked, string(b))
		w.Header().Set("Content-Type", "text/event-stream")
		if len(asked) == 1 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"knowledge__search","arguments":"{\"query\":\"price\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"42"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	h, closeAll, err := build(context.Background(), withSecrets(t), "key", fmt.Appendf(nil, `{
		"runs":{"models":{"m":{"base_url":%q,"api_key_secret":"k"}}},
		"knowledge":{"embedding":{"base_url":%q,"api_key_secret":"k","model":"e"}}}`, model.URL, model.URL), true)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll()
	do := func(method, path, body string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer key")
		r.Header.Set("X-Tenant-ID", "t")
		r.Header.Set("Content-Type", "text/plain")
		if strings.HasPrefix(body, "{") {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	wait := func(path, want string) {
		for end := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if _, b := do("GET", path, ""); strings.Contains(b, want) {
				return
			} else if time.Now().After(end) {
				t.Fatalf("%s: %s", path, b)
			}
		}
	}
	if code, b := do("PUT", "/v1/knowledge/collections/c", `{"name":"C","description":""}`); code != 200 {
		t.Fatal(code, b)
	}
	if code, b := do("PUT", "/v1/knowledge/files/f1?collection=c&title=Prices", "The price is 42."); code != http.StatusAccepted {
		t.Fatal(code, b)
	}
	wait("/v1/knowledge/files/f1", `"ready"`)
	code, b := do("POST", "/v1/runs", `{"model":"m","toolsets":{"knowledge":{"collections":["c"]}},"messages":[{"role":"user","content":"price?"}]}`)
	var run struct{ ID string }
	if json.Unmarshal([]byte(b), &run); code != http.StatusCreated {
		t.Fatal(code, b)
	}
	wait("/v1/runs/"+run.ID, `"completed"`)
	if len(asked) != 2 || !strings.Contains(asked[1], "The price is 42.") {
		t.Fatalf("%d calls: %v", len(asked), asked)
	}
}

func TestMissingRequirement(t *testing.T) {
	err := check([]module.Definition{{Name: "archive", Manifest: module.Manifest{Requires: []string{"knowledge"}}}})
	if err == nil || !strings.Contains(err.Error(), `"archive" needs module "knowledge"`) {
		t.Fatal(err)
	}
}

// The layout rules that the compiler does not check.
func TestLayout(t *testing.T) {
	const root = "github.com/MarioJames/nuevos/"
	out, err := exec.Command("go", "list", "-f", `{{.ImportPath}}:{{join .Imports " "}} {{join .TestImports " "}} {{join .XTestImports " "}}`, root+"...").Output()
	if err != nil {
		t.Fatal(err)
	}
	layer := func(p string) (layer, name string) {
		part := strings.Split(strings.TrimPrefix(p, root), "/")
		if part[0] == "modules" && len(part) > 1 {
			return "modules", part[1]
		}
		return part[0], part[0]
	}
	may := map[string]string{ // who may use which layers besides its own
		"module": "server", "server": "", "platform": "module server", "engine": "module server platform", "modules": "module server platform", "plugins": "module server", "models": "platform", "cmd": "engine modules plugins models module server platform",
	}
	for line := range strings.Lines(string(out)) {
		pkg, imports, _ := strings.Cut(line, ":")
		from, name := layer(pkg)
		if _, known := may[from]; !known {
			continue
		}
		for _, p := range strings.Fields(imports) {
			if !strings.HasPrefix(p, root) {
				continue
			}
			to, other := layer(p)
			if to == from && name == other {
				continue
			}
			if to == "platform" && strings.HasSuffix(p, "testdb") || strings.Contains(" "+may[from]+" ", " "+to+" ") {
				continue
			}
			t.Errorf("%s must not import %s", strings.TrimPrefix(pkg, root), strings.TrimPrefix(p, root))
		}
	}
	// Every table a module names must be in its own schema.
	owners := map[string]string{"runs": "../../engine"}
	for _, m := range modules {
		name := m.Name
		owners[name] = "../../modules/" + name
	}
	table := regexp.MustCompile(`(?i)\b(?:FROM|JOIN|INTO|UPDATE|REFERENCES|TABLE)\s+"?([a-z_]+)"?\."?[a-z_]+`)
	for name, dir := range owners {
		_ = filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
			if err != nil || !strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, ".sql") {
				return err
			}
			b, _ := os.ReadFile(path)
			for _, m := range table.FindAllStringSubmatch(string(b), -1) {
				if _, schema := owners[m[1]]; schema && m[1] != name {
					t.Errorf("%s uses a table of %q", path, m[1])
				}
			}
			return nil
		})
	}
}
