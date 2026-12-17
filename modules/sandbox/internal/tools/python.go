package tools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/MarioJames/nuevos/module"
)

// The file tools are small python3 scripts, sent through the same command
// channel with their arguments as base64 JSON, so there is one way in.

const scriptHead = "import sys,json,base64,os\na=json.loads(base64.b64decode(sys.argv[1]))\n"

const readScript = scriptHead + `
p=a["path"]
if not os.path.exists(p):
    sys.stderr.write("no such file: "+p); sys.exit(1)
if os.path.isdir(p):
    sys.stderr.write(p+" is a directory, not a file"); sys.exit(1)
with open(p,"rb") as f:
    head=f.read(8192)
if b"\x00" in head:
    print(json.dumps({"binary":True,"size":os.path.getsize(p)})); sys.exit(0)
out=[]
with open(p,encoding="utf-8",errors="replace") as f:
    for i,line in enumerate(f,1):
        if i<a["from_line"]: continue
        if len(out)>=a["lines"]: break
        out.append(str(i)+": "+line.rstrip("\n").rstrip("\r"))
print("\n".join(out))
`

const writeScript = scriptHead + `
p=a["path"]
parent=os.path.dirname(p)
if parent: os.makedirs(parent,exist_ok=True)
with open(p,a["mode"],encoding="utf-8") as f: f.write(a["content"])
print(json.dumps({"path":p,"size":os.path.getsize(p)}))
`

const editScript = scriptHead + `
p=a["path"]
if not os.path.exists(p):
    sys.stderr.write("no such file: "+p); sys.exit(1)
if os.path.isdir(p):
    sys.stderr.write(p+" is a directory, not a file"); sys.exit(1)
try:
    with open(p,encoding="utf-8") as f: text=f.read()
except UnicodeDecodeError:
    sys.stderr.write(p+" is not valid UTF-8 text; use the run tool for it"); sys.exit(1)
old,new=a["old"],a["new"]
count=text.count(old)
if count==0:
    sys.stderr.write("the old text was not found in "+p+": it occurs 0 times; read the file first and copy the text exactly"); sys.exit(1)
if count>1 and not a["all"]:
    sys.stderr.write("the old text occurs %d times in %s; make it longer so it occurs once, or set all to true"% (count,p)); sys.exit(1)
done=count if a["all"] else 1
text=text.replace(old,new) if a["all"] else text.replace(old,new,1)
with open(p,"w",encoding="utf-8") as f: f.write(text)
print(json.dumps({"path":p,"replacements":done}))
`

const existsScript = scriptHead + `
print(json.dumps([p for p in a["paths"] if os.path.exists(p)]))
`

const statScript = scriptHead + `
out=[]
for p in a["paths"]:
    if os.path.isdir(p): out.append({"path":p,"exists":True,"is_dir":True,"size":0})
    elif os.path.exists(p): out.append({"path":p,"exists":True,"is_dir":False,"size":os.path.getsize(p)})
    else: out.append({"path":p,"exists":False,"is_dir":False,"size":0})
print(json.dumps(out))
`

const sliceScript = scriptHead + `
with open(a["path"],"rb") as f:
    f.seek(a["start"]); data=f.read(a["end"]-a["start"])
sys.stdout.write(base64.b64encode(data).decode())
`

// python sends one script with base64 JSON arguments and returns its result.
// A non-zero exit becomes an error with the script's own words.
func (t *Toolset) python(ctx context.Context, s module.Scope, script string, args any, timeoutMS int) (Result, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return Result{}, err
	}
	command := "python3 -c " + shQuote(script) + " " + shQuote(base64.StdEncoding.EncodeToString(raw))
	r, err := t.exec(ctx, s, command, timeoutMS)
	if err != nil {
		return r, err
	}
	if r.TimedOut {
		return r, errors.New("the command timed out in the sandbox")
	}
	if r.ExitCode != 0 {
		msg := strings.TrimSpace(r.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(r.Stdout)
		}
		if msg == "" {
			msg = fmt.Sprintf("exit code %d", r.ExitCode)
		}
		return r, errors.New(cutText(msg, 2000))
	}
	return r, nil
}

// existing asks the sandbox which of the wanted paths are already there.
func (t *Toolset) existing(ctx context.Context, s module.Scope, want []want) (map[string]bool, error) {
	paths := make([]string, len(want))
	for i, w := range want {
		paths[i] = w.dest
	}
	r, err := t.python(ctx, s, existsScript, map[string]any{"paths": paths}, 30_000)
	if err != nil {
		return nil, fmt.Errorf("checking the sandbox files: %w", err)
	}
	var have []string
	if err := json.Unmarshal([]byte(r.Stdout), &have); err != nil {
		return nil, fmt.Errorf("checking the sandbox files: bad answer: %w", err)
	}
	out := map[string]bool{}
	for _, p := range have {
		out[p] = true
	}
	return out, nil
}

type fileStat struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	IsDir  bool   `json:"is_dir"`
	Size   int64  `json:"size"`
}

// stat asks the sandbox for the size of each path for export.
func (t *Toolset) stat(ctx context.Context, s module.Scope, paths []string) (map[string]fileStat, error) {
	r, err := t.python(ctx, s, statScript, map[string]any{"paths": paths}, 30_000)
	if err != nil {
		return nil, err
	}
	var list []fileStat
	if err := json.Unmarshal([]byte(r.Stdout), &list); err != nil {
		return nil, fmt.Errorf("checking the files to export: bad answer: %w", err)
	}
	out := map[string]fileStat{}
	for _, st := range list {
		out[st.Path] = st
	}
	return out, nil
}

// download reads one file back in slices whose base64 answers stay far below
// every limit on the way.
func (t *Toolset) download(ctx context.Context, s module.Scope, dest string, size int64) ([]byte, error) {
	const slice = 90_000
	var out []byte
	for start := int64(0); start < size; start += slice {
		end := min(start+slice, size)
		r, err := t.python(ctx, s, sliceScript, map[string]any{
			"path": dest, "start": start, "end": end,
		}, 60_000)
		if err != nil {
			return nil, err
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(r.Stdout))
		if err != nil {
			return nil, fmt.Errorf("reading %s back: %w", dest, err)
		}
		if int64(len(data)) != end-start {
			return nil, fmt.Errorf("reading %s back: expected %d bytes, got %d", dest, end-start, len(data))
		}
		out = append(out, data...)
	}
	if int64(len(out)) != size {
		return nil, fmt.Errorf("reading %s back: expected %d bytes, got %d", dest, size, len(out))
	}
	return out, nil
}

// upload packs the files into one tar.gz, sends it base64 in commands well
// below maxCommand and unpacks it at the root of the sandbox.
func (t *Toolset) upload(ctx context.Context, s module.Scope, want []want) error {
	if len(want) == 0 {
		return nil
	}
	type entry struct {
		name string // relative to the sandbox root, e.g. work/a.txt
		data []byte
	}
	entries := make([]entry, 0, len(want))
	for _, w := range want {
		data := w.data
		if w.fileID != "" {
			if files, ok := t.files(); ok {
				_, got, err := files.Get(ctx, identity(s), w.fileID)
				if err != nil {
					return fmt.Errorf("reading the file %s for the sandbox: %w", w.dest, err)
				}
				data = got
			}
		}
		entries = append(entries, entry{name: strings.TrimPrefix(w.dest, "/"), data: data})
	}
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{
			Name: e.name, Mode: 0o644, Size: int64(len(e.data)), ModTime: time.Unix(0, 0),
		}); err != nil {
			return fmt.Errorf("packing the sandbox files: %w", err)
		}
		if _, err := tw.Write(e.data); err != nil {
			return fmt.Errorf("packing the sandbox files: %w", err)
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString(buf.Bytes())
	const chunk = 90_000
	const staging = "/tmp/.nuevos-up.b64"
	for i := 0; i < len(encoded); i += chunk {
		end := min(i+chunk, len(encoded))
		cmd := "printf %s '" + encoded[i:end] + "' >> " + staging
		if i == 0 {
			cmd = "rm -f " + staging + " && " + cmd
		}
		if _, err := t.execOK(ctx, s, cmd, 30_000); err != nil {
			return fmt.Errorf("sending the files to the sandbox: %w", err)
		}
	}
	if _, err := t.execOK(ctx, s,
		"base64 -d "+staging+" | tar -xzf - -C / && rm -f "+staging, 120_000); err != nil {
		return fmt.Errorf("unpacking the files in the sandbox: %w", err)
	}
	return nil
}

// shQuote puts s into one shell word.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
