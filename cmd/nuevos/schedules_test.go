package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/platform/testdb"
)

type scheduleModel struct {
	mu    sync.Mutex
	asked []string
}

func (m *scheduleModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	if strings.HasSuffix(r.URL.Path, "/embeddings") {
		http.Error(w, "not part of this test", http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	m.asked = append(m.asked, string(b))
	m.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
}

func (m *scheduleModel) snapshot() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.asked...)
}

func (m *scheduleModel) reset() {
	m.mu.Lock()
	m.asked = nil
	m.mu.Unlock()
}

type scheduleDo func(who, method, path, body string, head ...string) (int, string)

func schedulesProgram(t *testing.T, modelURL string, instances int) ([]scheduleDo, string) {
	t.Helper()
	t.Setenv("K", "k")
	url := testdb.New(t)
	config := fmt.Sprintf(`{"runs":{"models":{"m":{"base_url":%q,"api_key_env":"K"}}},"access":{},"knowledge":{"embedding":{"base_url":%q,"api_key_env":"K","model":"e"}},"schedules":{}}`, modelURL, modelURL)
	var dos []scheduleDo
	for range instances {
		h, closeAll, err := build(context.Background(), url, "key", []byte(config), true)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(closeAll)
		dos = append(dos, func(who, method, path, body string, head ...string) (int, string) {
			r := httptest.NewRequest(method, path, strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer key")
			r.Header.Set("X-Tenant-ID", "t")
			r.Header.Set("X-Subject-ID", who)
			r.Header.Set("Content-Type", "text/plain")
			if strings.HasPrefix(body, "{") {
				r.Header.Set("Content-Type", "application/json")
			}
			for i := 0; i < len(head); i += 2 {
				r.Header.Set(head[i], head[i+1])
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			return w.Code, w.Body.String()
		})
	}
	sql(t, url, `INSERT INTO access.users SELECT p, 'test', p, p, '' FROM unnest('{ann,bob}'::text[]) p`,
		`INSERT INTO access.workspaces VALUES ('t', 'Ann'), ('w-bob', 'Bob')`,
		`INSERT INTO access.members VALUES ('t', 'ann', 'owner'), ('w-bob', 'bob', 'owner')`)
	return dos, url
}

type scheduleTask struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Cron         string          `json:"cron"`
	Timezone     string          `json:"timezone"`
	Request      json.RawMessage `json:"request"`
	Active       bool            `json:"active"`
	PausedReason string          `json:"paused_reason"`
	NextAt       *time.Time      `json:"next_at"`
	LastStart    *scheduleStart  `json:"last_start"`
	CreatedAt    time.Time       `json:"created_at"`
}

type scheduleStart struct {
	At    time.Time `json:"at"`
	RunID string    `json:"run_id"`
	Error string    `json:"error"`
}

type scheduleStarts struct {
	Items []scheduleStart `json:"items"`
	Total int             `json:"total"`
}

const scheduleRequest = `{"model":"m","messages":[{"role":"user","content":"hi"}]}`

func scheduleBody(request string) string {
	return fmt.Sprintf(`{"name":"Daily","cron":"* * * * *","timezone":"UTC","request":%s}`, request)
}

func createSchedule(t *testing.T, do scheduleDo, who, id, body string, head ...string) scheduleTask {
	t.Helper()
	code, b := do(who, "PUT", "/v1/schedules/tasks/"+id, body, head...)
	if code != 200 {
		t.Fatalf("PUT %s: %d %s", id, code, b)
	}
	if strings.Contains(b, `"identity"`) {
		t.Fatalf("PUT %s: answer carries identity: %s", id, b)
	}
	var task scheduleTask
	if err := json.Unmarshal([]byte(b), &task); err != nil {
		t.Fatal(err)
	}
	return task
}

func waitForStart(t *testing.T, do scheduleDo, who, id string, ok func(scheduleStart) bool) scheduleStart {
	t.Helper()
	var last string
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		code, b := do(who, "GET", "/v1/schedules/tasks/"+id+"/starts", "")
		last = fmt.Sprintf("%d %s", code, b)
		if code != 200 {
			continue
		}
		var list scheduleStarts
		if json.Unmarshal([]byte(b), &list) == nil && len(list.Items) > 0 && ok(list.Items[0]) {
			return list.Items[0]
		}
	}
	t.Fatalf("no start of %s: %s", id, last)
	return scheduleStart{}
}

func waitRunDone(t *testing.T, do scheduleDo, who, id string) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		code, b := do(who, "GET", "/v1/runs/"+id, "")
		if code == 200 && strings.Contains(b, `"completed"`) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("run %s: %d %s", id, code, b)
		}
	}
}

func TestSchedulesRunOnceAndPrivate(t *testing.T) {
	model := &scheduleModel{}
	srv := httptest.NewServer(model)
	defer srv.Close()
	dos, url := schedulesProgram(t, srv.URL, 1)
	do := dos[0]
	sql(t, url, `INSERT INTO access.members VALUES ('t', 'bob', 'owner')`) // a second owner

	for _, c := range []struct{ name, body string }{
		{"timezone in cron", `{"name":"x","cron":"TZ=UTC * * * * *","timezone":"UTC","request":` + scheduleRequest + `}`},
		{"never fires", `{"name":"x","cron":"0 0 31 2 *","timezone":"UTC","request":` + scheduleRequest + `}`},
		{"local timezone", `{"name":"x","cron":"* * * * *","timezone":"Local","request":` + scheduleRequest + `}`},
		{"no timezone", `{"name":"x","cron":"* * * * *","timezone":"","request":` + scheduleRequest + `}`},
		{"no name", `{"name":"","cron":"* * * * *","timezone":"UTC","request":` + scheduleRequest + `}`},
		{"bad request", `{"name":"x","cron":"* * * * *","timezone":"UTC","request":{"model":"nope","messages":[{"role":"user","content":"hi"}]}}`},
	} {
		if code, b := do("ann", "PUT", "/v1/schedules/tasks/bad", c.body); code != 400 {
			t.Errorf("%s: %d %s", c.name, code, b)
		}
	}

	task := createSchedule(t, do, "ann", "daily", scheduleBody(scheduleRequest))
	if !task.Active || task.NextAt == nil || task.LastStart != nil || task.PausedReason != "" {
		t.Fatalf("created task: %+v", task)
	}
	for _, c := range []struct {
		name, method, path, body string
		code                     int
		want                     string
	}{
		{"get", "GET", "/v1/schedules/tasks/daily", "", 404, "not found"},
		{"starts", "GET", "/v1/schedules/tasks/daily/starts", "", 404, "not found"},
		{"start", "POST", "/v1/schedules/tasks/daily/start", "", 404, "not found"},
		{"delete", "DELETE", "/v1/schedules/tasks/daily", "", 404, "not found"},
		{"put", "PUT", "/v1/schedules/tasks/daily", scheduleBody(scheduleRequest), 409, "this id is taken"},
		{"list", "GET", "/v1/schedules/tasks", "", 200, `"total":0`},
	} {
		if code, b := do("bob", c.method, c.path, c.body); code != c.code || !strings.Contains(b, c.want) {
			t.Errorf("bob %s: %d %s", c.name, code, b)
		}
	}

	// A backend replacing Ann's task keeps its owner and identity.
	if code, b := do("", "PUT", "/v1/schedules/tasks/daily", `{"name":"Renamed","cron":"* * * * *","timezone":"UTC","request":`+scheduleRequest+`}`); code != 200 {
		t.Fatalf("backend put: %d %s", code, b)
	}
	if code, b := do("ann", "GET", "/v1/schedules/tasks/daily", ""); code != 200 || !strings.Contains(b, `"name":"Renamed"`) {
		t.Fatalf("ann after backend put: %d %s", code, b)
	}
	if code, _ := do("bob", "GET", "/v1/schedules/tasks/daily", ""); code != 404 {
		t.Fatalf("bob after backend put: %d", code)
	}

	off := createSchedule(t, do, "ann", "daily", `{"name":"Renamed","cron":"* * * * *","timezone":"UTC","active":false,"request":`+scheduleRequest+`}`)
	if off.Active || off.NextAt != nil {
		t.Fatalf("inactive task: %+v", off)
	}
	createSchedule(t, do, "ann", "daily", scheduleBody(scheduleRequest))

	// Several minutes were missed while the program was down: one start only.
	sql(t, url, `UPDATE schedules.tasks SET next_at = now() - interval '10 minutes' WHERE tenant = 't' AND id = 'daily'`)
	start := waitForStart(t, do, "ann", "daily", func(s scheduleStart) bool { return s.RunID != "" })
	if !strings.HasPrefix(start.RunID, "run_") || len(start.RunID) != 30 {
		t.Fatalf("run id: %q", start.RunID)
	}
	waitRunDone(t, do, "ann", start.RunID)
	if code, b := do("bob", "GET", "/v1/runs/"+start.RunID, ""); code != 404 {
		t.Errorf("bob run: %d %s", code, b)
	}
	if code, b := do("ann", "GET", "/v1/schedules/tasks/daily", ""); code != 200 || !strings.Contains(b, `"run_id":"`+start.RunID+`"`) {
		t.Fatalf("task after start: %d %s", code, b)
	}
	if code, b := do("ann", "GET", "/v1/schedules/tasks/daily/starts", ""); code != 200 || !strings.Contains(b, `"total":1`) {
		t.Fatalf("starts: %d %s", code, b)
	}
	if asked := model.snapshot(); len(asked) != 1 {
		t.Fatalf("model called %d times, want 1", len(asked))
	}
	if code, b := do("ann", "DELETE", "/v1/schedules/tasks/daily", ""); code != 204 {
		t.Fatalf("delete: %d %s", code, b)
	}
	if code, _ := do("ann", "GET", "/v1/schedules/tasks/daily", ""); code != 404 {
		t.Fatalf("get after delete: %d", code)
	}
}

func TestSchedulesTwoInstancesOneRun(t *testing.T) {
	model := &scheduleModel{}
	srv := httptest.NewServer(model)
	defer srv.Close()
	dos, url := schedulesProgram(t, srv.URL, 2)
	createSchedule(t, dos[0], "ann", "daily", scheduleBody(scheduleRequest))
	sql(t, url, `UPDATE schedules.tasks SET next_at = now() - interval '10 minutes' WHERE tenant = 't' AND id = 'daily'`)
	start := waitForStart(t, dos[1], "ann", "daily", func(s scheduleStart) bool { return s.RunID != "" })
	waitRunDone(t, dos[1], "ann", start.RunID)
	if code, b := dos[1]("ann", "GET", "/v1/schedules/tasks/daily/starts", ""); code != 200 || !strings.Contains(b, `"total":1`) {
		t.Fatalf("starts: %d %s", code, b)
	}
	if asked := model.snapshot(); len(asked) != 1 {
		t.Fatalf("model called %d times, want 1", len(asked))
	}
}

func TestSchedulesPausedAndManualStart(t *testing.T) {
	model := &scheduleModel{}
	srv := httptest.NewServer(model)
	defer srv.Close()
	dos, url := schedulesProgram(t, srv.URL, 1)
	do := dos[0]
	createSchedule(t, do, "ann", "daily", scheduleBody(scheduleRequest))
	sql(t, url, `DELETE FROM access.members WHERE tenant = 't' AND subject = 'ann'`,
		`UPDATE schedules.tasks SET next_at = now() - interval '10 minutes' WHERE tenant = 't' AND id = 'daily'`)
	failed := waitForStart(t, do, "", "daily", func(s scheduleStart) bool {
		return strings.Contains(s.Error, "not a member")
	})
	if failed.RunID != "" {
		t.Fatalf("failed start carries a run: %+v", failed)
	}
	code, b := do("", "GET", "/v1/schedules/tasks/daily", "")
	var task scheduleTask
	if code != 200 || json.Unmarshal([]byte(b), &task) != nil {
		t.Fatalf("paused task: %d %s", code, b)
	}
	if task.Active || task.NextAt != nil || !strings.Contains(task.PausedReason, "not a member") {
		t.Fatalf("paused task: %+v", task)
	}

	sql(t, url, `INSERT INTO access.members VALUES ('t', 'ann', 'owner')`)
	model.reset()
	if code, b := do("ann", "POST", "/v1/schedules/tasks/daily/start", ""); code != 202 {
		t.Fatalf("manual start: %d %s", code, b)
	}
	start := waitForStart(t, do, "ann", "daily", func(s scheduleStart) bool { return s.RunID != "" })
	waitRunDone(t, do, "ann", start.RunID)
	if code, b := do("ann", "GET", "/v1/schedules/tasks/daily/starts", ""); code != 200 || !strings.Contains(b, `"total":2`) {
		t.Fatalf("starts: %d %s", code, b)
	}
	if asked := model.snapshot(); len(asked) != 1 {
		t.Fatalf("model called %d times, want 1", len(asked))
	}
	again := createSchedule(t, do, "ann", "daily", scheduleBody(scheduleRequest))
	if !again.Active || again.PausedReason != "" || again.NextAt == nil {
		t.Fatalf("reactivated task: %+v", again)
	}
}

func TestSchedulesLimitedKey(t *testing.T) {
	model := &scheduleModel{}
	srv := httptest.NewServer(model)
	defer srv.Close()
	dos, url := schedulesProgram(t, srv.URL, 1)
	do := dos[0]
	request := `{"model":"m","toolsets":{"knowledge":{"collections":["c"]}},"messages":[{"role":"user","content":"price?"}]}`
	limit := []string{"X-Limit", `{"schedules:write":"own","runs:write":"own"}`}
	createSchedule(t, do, "ann", "limited", scheduleBody(request), limit...)

	db, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	var identity string
	if err := db.QueryRow(context.Background(), `SELECT identity::text FROM schedules.tasks WHERE tenant = 't' AND id = 'limited'`).Scan(&identity); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(identity, `"schedules:write"`) || !strings.Contains(identity, `"runs:write"`) {
		t.Fatalf("stored identity lost the limit: %s", identity)
	}

	sql(t, url, `UPDATE schedules.tasks SET next_at = now() - interval '10 minutes' WHERE tenant = 't' AND id = 'limited'`)
	start := waitForStart(t, do, "ann", "limited", func(s scheduleStart) bool { return s.RunID != "" })
	waitRunDone(t, do, "ann", start.RunID)
	asked := model.snapshot()
	if len(asked) != 1 {
		t.Fatalf("model called %d times, want 1: %v", len(asked), asked)
	}
	if strings.Contains(asked[0], "knowledge__search") {
		t.Fatal("a tool that the key does not allow was offered")
	}
}
