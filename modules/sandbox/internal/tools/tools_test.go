package tools

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

func TestToken(t *testing.T) {
	got := token("test-key", "tenant-a", "ann", 1_700_000_000_000)
	parts := strings.Split(got, ".")
	if len(parts) != 3 {
		t.Fatalf("token has %d parts, want 3: %q", len(parts), got)
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
		Exp int64  `json:"exp"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Iss != "nuevos" || payload.Sub != "tenant-a/ann" || payload.Exp != 1_700_000_000_000 {
		t.Fatalf("payload = %+v", payload)
	}
	mac := hmac.New(sha256.New, []byte("test-key"))
	mac.Write([]byte("obx_jit_v1." + parts[1]))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if parts[2] != want {
		t.Fatalf("signature = %q, want %q", parts[2], want)
	}
}

func TestCutText(t *testing.T) {
	if cutText("short", 30_000) != "short" {
		t.Fatal("short text changed")
	}
	long := "START" + strings.Repeat("a", 40_000) + "END"
	got := cutText(long, 30_000)
	if utf8.RuneCountInString(got) > 30_000 {
		t.Fatalf("cut text has %d characters", utf8.RuneCountInString(got))
	}
	if !strings.HasPrefix(got, "START") || !strings.HasSuffix(got, "END") {
		t.Fatal("cut text lost its head or tail")
	}
	if !strings.Contains(got, "truncated") {
		t.Fatalf("cut text has no note: %q", got[:80])
	}
}

func TestAddNote(t *testing.T) {
	got := addNote(`{"exit_code":0,"stdout":"hi"}`)
	if !strings.Contains(got, `"note":"The sandbox was created again`) || !strings.Contains(got, `"exit_code":0`) {
		t.Fatalf("json note: %s", got)
	}
	if got := addNote("plain text"); !strings.HasPrefix(got, "The sandbox was created again") || !strings.Contains(got, "plain text") {
		t.Fatalf("plain note: %s", got)
	}
}

func TestMediaType(t *testing.T) {
	for name, want := range map[string]string{
		"a.docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"a.xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		"a.pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		"a.csv":  "text/csv",
		"a.md":   "text/markdown",
		"a.txt":  "text/plain",
		"a.bin":  "application/octet-stream",
		"a":      "application/octet-stream",
	} {
		if got := mediaType(name); got != want {
			t.Errorf("mediaType(%q) = %q, want %q", name, got, want)
		}
	}
}

type memberAccess struct{}

func (memberAccess) Grants(context.Context, string, string) (server.Grants, error) {
	return server.Grants{"sandbox:read": server.All, "sandbox:write": server.Own}, nil
}
func (memberAccess) Name(context.Context, string) (string, error) { return "", nil }

func TestTools(t *testing.T) {
	wantWhere := "Files that the person sent are in /work. Files of plugins are in " + module.PluginRoot + ". " +
		"There is no internet and no internal network access, so nothing can be installed. " +
		"Installed: python3 with pandas, numpy, scipy, matplotlib (Chinese text renders), openpyxl, " +
		"xlsxwriter, python-docx, python-pptx, pypdf, pdfplumber, reportlab, Pillow, lxml and pytest; " +
		"node with pptxgenjs and tsx; LibreOffice (soffice --headless --convert-to pdf), pandoc, " +
		"poppler-utils (pdftotext, pdftoppm), git, gcc, make, rg, jq."
	if where != wantWhere {
		t.Fatalf("where = %q, want %q", where, wantWhere)
	}
	var briefer module.Briefer = &Toolset{}
	brief, err := briefer.Brief(context.Background(), module.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		where, deliver, "sandbox__export", "before the final answer", "without asking first",
		"verbatim", "filenames", "sheet", "slide titles", "column", "header", "formats",
		"recalculate", "soffice --headless --convert-to xlsx/pdf", "data_only=True",
		"#NAME?", "#REF!", "#VALUE!", "#DIV/0!", "#N/A", "FILTER", "XLOOKUP",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("Brief does not contain %q: %q", want, brief)
		}
	}
	list, err := (&Toolset{}).Tools(context.Background(), module.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"run": "write", "read": "read", "write": "write", "edit": "write", "export": "write"}
	wantDesc := map[string]string{
		"run":    "Run a bash command in /work. Returns exit_code, stdout and stderr (each cut to 30,000 characters in the middle if longer). A timeout returns timed_out true and exit_code -1, not an error.",
		"read":   "Read a text file with line numbers (paths relative to /work unless absolute; plugin files live under " + module.PluginRoot + "). Reports binary files instead of printing raw bytes.",
		"write":  "Write UTF-8 text to a file (relative to /work unless absolute), creating parent directories. Use run or python3 for binary files.",
		"edit":   "Replace exact text in a file (relative to /work unless absolute). By default old must match once; set all true to replace every match.",
		"export": "Deliver up to 10 files (each <= 20 MB) from /work or absolute sandbox paths to the person. Returns {\"files\":[{id,name,type,size}]}.",
	}
	if len(list) != len(want) {
		t.Fatalf("got %d tools, want %d", len(list), len(want))
	}
	// A member-like scope (write range own) gets the tools that act only in the
	// run's own sandbox, so they are marked Owned.
	srv := &server.Server{Access: memberAccess{}}
	member, err := srv.Rights(context.Background(), server.Identity{Tenant: "t", Subject: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list {
		need, ok := want[tool.Name]
		if !ok {
			t.Errorf("unexpected tool %q", tool.Name)
			continue
		}
		if tool.Needs != need {
			t.Errorf("%s needs %q, want %q", tool.Name, tool.Needs, need)
		}
		owned := tool.Name != "read"
		if tool.Owned != owned {
			t.Errorf("%s owned = %v, want %v", tool.Name, tool.Owned, owned)
		}
		if _, ok := member.Allow("sandbox:"+tool.Needs, tool.Owned); !ok {
			t.Errorf("a member (range own) does not get sandbox__%s", tool.Name)
		}
		if tool.Changes {
			t.Errorf("%s is marked Changes", tool.Name)
		}
		if repeatable := tool.Name == "read"; tool.Repeatable != repeatable {
			t.Errorf("%s repeatable = %v, want %v", tool.Name, tool.Repeatable, repeatable)
		}
		if !strings.Contains(tool.Description, "/work") {
			t.Errorf("%s does not mention /work", tool.Name)
		}
		if tool.Description != wantDesc[tool.Name] {
			t.Errorf("%s description = %q, want %q", tool.Name, tool.Description, wantDesc[tool.Name])
		}
		if strings.Contains(tool.Description, where) {
			t.Errorf("%s duplicates the where block", tool.Name)
		}
		if strings.Contains(tool.Description, deliver) {
			t.Errorf("%s duplicates the deliver block", tool.Name)
		}
	}
}
