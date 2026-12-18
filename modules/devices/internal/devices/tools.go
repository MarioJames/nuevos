package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MarioJames/nuevos/module"
)

const (
	toolList  = "list"
	toolRun   = "run"
	toolRead  = "read"
	toolWrite = "write"
	toolEdit  = "edit"
)

// where is the brief of this toolset. It says what these tools are not: they
// work on the person's own computer, not in a sandbox.
const where = "These tools work on the person's own computer, not in a sandbox: paths and commands are of that machine and its system, " +
	"and commands run with the person's own rights on it. Call devices__list first to see which devices are online and their system (os/arch). " +
	"Prefer devices__read, devices__write and devices__edit for files; use devices__run only for commands."

const deviceParam = `"device":{"type":"string","description":"Name or id of one of the person's devices; use list to see them"}`

var _ module.Briefer = (*Service)(nil)

// Brief tells the model where these tools work before it starts.
func (s *Service) Brief(_ context.Context, sc module.Scope) (string, error) {
	if sc.Subject == "" {
		return "", nil
	}
	return where, nil
}

// run, write and edit are Repeatable although they change things: a repeated
// call has the same id, finds the existing call row and waits for its result
// instead of making a second one, and the client never runs one call id
// twice. So a call that may have run already can safely be sent again.
func (s *Service) Tools(_ context.Context, sc module.Scope) ([]module.Tool, error) {
	if sc.Subject == "" {
		return nil, nil
	}
	return []module.Tool{
		{
			Name:        toolList,
			Description: "List the computers the person has paired, with their name, id, system (os/arch) and whether each is online.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{}}`),
			Needs:       "read", Owned: true, Repeatable: true,
		},
		{
			Name:        toolRun,
			Description: "Run a command on one of the person's devices. The answer is the command's output, then a line [exit code N]; output over 30,000 bytes is cut in the middle.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` + deviceParam + `,"command":{"type":"string","description":"The command to run on that machine"},"cwd":{"type":"string","description":"Working directory on that machine; absolute or starting with ~"},"timeout_ms":{"type":"integer","minimum":1,"maximum":600000,"description":"How long the command may run, in milliseconds; 120000 by default"}},"required":["device","command"]}`),
			Needs:       "write", Owned: true, Changes: true, Repeatable: true,
		},
		{
			Name:        toolRead,
			Description: "Read a text file on one of the person's devices, with line numbers as cat -n prints them; output over 30,000 bytes is cut in the middle. Paths are absolute or start with ~, else they are relative to the person's home directory on that machine.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` + deviceParam + `,"path":{"type":"string","description":"File to read on that machine; absolute, starting with ~, or relative to the home directory"},"offset":{"type":"integer","minimum":1,"description":"First line to read, 1-based; 1 by default"},"limit":{"type":"integer","minimum":1,"description":"How many lines to read; 2000 by default"}},"required":["device","path"]}`),
			Needs:       "read", Owned: true, Repeatable: true,
		},
		{
			Name:        toolWrite,
			Description: "Write text to a file on one of the person's devices, creating missing parent directories. Paths are absolute or start with ~, else they are relative to the person's home directory on that machine.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` + deviceParam + `,"path":{"type":"string","description":"File to write on that machine; absolute, starting with ~, or relative to the home directory"},"content":{"type":"string","description":"The full text content"}},"required":["device","path","content"]}`),
			Needs:       "write", Owned: true, Changes: true, Repeatable: true,
		},
		{
			Name:        toolEdit,
			Description: "Replace exact text in a file on one of the person's devices; old must occur exactly once, and errors say how often it was found. Paths are absolute or start with ~, else they are relative to the person's home directory on that machine.",
			Parameters:  json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` + deviceParam + `,"path":{"type":"string","description":"File to edit on that machine; absolute, starting with ~, or relative to the home directory"},"old":{"type":"string","description":"The exact text to replace"},"new":{"type":"string","description":"The text to put in its place"}},"required":["device","path","old","new"]}`),
			Needs:       "write", Owned: true, Changes: true, Repeatable: true,
		},
	}, nil
}

func (s *Service) Call(ctx context.Context, sc module.Scope, name, arguments string) (string, error) {
	if sc.Subject == "" {
		return "", errors.New("device tools are only available when working for a person")
	}
	switch name {
	case toolList:
		return s.listCall(ctx, sc)
	case toolRun, toolRead, toolWrite, toolEdit:
		return s.deviceCall(ctx, sc, name, arguments)
	default:
		return "", fmt.Errorf("there is no device tool %q", name)
	}
}

func (s *Service) listCall(ctx context.Context, sc module.Scope) (string, error) {
	devices, err := s.listDevices(ctx, sc.Tenant, sc.Subject)
	if err != nil {
		return "", err
	}
	if len(devices) == 0 {
		return "No devices are paired for this person yet. Ask the person to pair a computer with nuevos-device.", nil
	}
	var b strings.Builder
	for i, d := range devices {
		status := "offline"
		if d.Online {
			status = "online"
		}
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "- %s (%s, %s/%s, %s)", d.Name, d.ID, d.OS, d.Arch, status)
	}
	return b.String(), nil
}

// resolveDevice finds one device of the person by id, or by name without
// regard to case. A name that several devices share is not enough.
func resolveDevice(devices []deviceRow, want string) (deviceRow, error) {
	for _, d := range devices {
		if d.ID == want || strings.EqualFold(d.ID, want) {
			return d, nil
		}
	}
	var matches []deviceRow
	for _, d := range devices {
		if strings.EqualFold(d.Name, want) {
			matches = append(matches, d)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		if len(devices) == 0 {
			return deviceRow{}, fmt.Errorf("there is no device %q for this person; this person has no paired devices", want)
		}
		names := make([]string, len(devices))
		for i, d := range devices {
			names[i] = d.Name
		}
		return deviceRow{}, fmt.Errorf("there is no device %q for this person; paired devices: %s", want, strings.Join(names, ", "))
	default:
		var b strings.Builder
		for i, d := range matches {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s (%s)", d.Name, d.ID)
		}
		return deviceRow{}, fmt.Errorf("several devices are called %q; use the id of one of them: %s", want, b.String())
	}
}

// absoluteOrHome reports whether a directory is absolute or starts with ~, on
// the machine of the person (which may not be a linux machine like this one).
func absoluteOrHome(p string) bool {
	if strings.HasPrefix(p, "~") || filepath.IsAbs(p) || strings.HasPrefix(p, `\\`) {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '/' || p[2] == '\\') &&
		(('a' <= p[0] && p[0] <= 'z') || ('A' <= p[0] && p[0] <= 'Z'))
}

type runCall struct {
	Command   string `json:"command"`
	Cwd       string `json:"cwd,omitempty"`
	TimeoutMS *int   `json:"timeout_ms,omitempty"`
}

type readCall struct {
	Path   string `json:"path"`
	Offset *int   `json:"offset,omitempty"`
	Limit  *int   `json:"limit,omitempty"`
}

type writeCall struct {
	Path    string  `json:"path"`
	Content *string `json:"content"`
}

type editCall struct {
	Path string  `json:"path"`
	Old  *string `json:"old"`
	New  *string `json:"new"`
}

// deviceCall creates one call on a device and waits for its answer itself:
// once a call has waited for approval, answering later is no longer possible,
// so the result is read back here instead of being delivered to the run.
// A repeated call has the same id: it finds the existing row (the insert
// below does nothing on conflict) and waits for that row's result, whichever
// call instance is waiting, and the client never runs one call id twice.
func (s *Service) deviceCall(ctx context.Context, sc module.Scope, kind, arguments string) (string, error) {
	var base struct {
		Device string `json:"device"`
	}
	if err := json.Unmarshal([]byte(arguments), &base); err != nil {
		return "", errors.New("device is required, and the other inputs must have the right types")
	}
	want := strings.TrimSpace(base.Device)
	if want == "" {
		return "", errors.New("device is required: name or id of one of the person's devices; use list to see them")
	}
	if sc.RunID == "" || sc.CallID == "" {
		return "", errors.New("device tools need a run and a call")
	}
	devices, err := s.listDevices(ctx, sc.Tenant, sc.Subject)
	if err != nil {
		return "", err
	}
	dev, err := resolveDevice(devices, want)
	if err != nil {
		return "", err
	}
	id := sc.RunID + ":" + sc.CallID
	// A call that already exists is waited on as it is, even if its device has
	// since gone offline; only a new call needs the device to be there.
	exists, err := s.callExists(ctx, sc.Tenant, id)
	if err != nil {
		return "", err
	}
	if exists {
		return s.waitResult(ctx, sc.Tenant, id)
	}
	if !dev.Online {
		return fmt.Sprintf("Error: the device %s is offline. Ask the person to start nuevos-device on it.", dev.Name), nil
	}
	input, deadline, err := s.validateCall(kind, arguments)
	if err != nil {
		return "", err
	}
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// A repeated call has the same id, so it makes no second call.
		if _, err := tx.Exec(ctx, `INSERT INTO devices.calls (tenant, id, device_id, run_id, call_id, subject, kind, input, deadline)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (id) DO NOTHING`,
			sc.Tenant, id, dev.ID, sc.RunID, sc.CallID, sc.Subject, kind, input, deadline); err != nil {
			return err
		}
		return notifyDevice(ctx, tx, dev.ID)
	})
	if err != nil {
		return "", err
	}
	return s.waitResult(ctx, sc.Tenant, id)
}

func (s *Service) callExists(ctx context.Context, tenant, id string) (bool, error) {
	var exists bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT FROM devices.calls WHERE tenant = $1 AND id = $2)`, tenant, id).Scan(&exists)
	return exists, err
}

// pollEvery is how often a waiting call re-reads its row when no note came,
// so a lost notification only delays the answer by this much.
const pollEvery = 5 * time.Second

// resultText is what the model sees for a finished call.
func resultText(output, errText string) string {
	if errText != "" {
		return "Error: " + errText
	}
	return output
}

// waitResult waits until the call row has a result, its deadline passes, or
// ctx ends. A result stored by the device, by expiry, or by the device being
// removed wakes it through this instance's hub; the row is also re-read every
// pollEvery as a fallback. Past the deadline the waiting call stores the
// timeout error itself, unless the row has a result already. When ctx ends
// the row stays open, and the device may still answer it later.
func (s *Service) waitResult(ctx context.Context, tenant, id string) (string, error) {
	// Subscribe before the first read, so a result stored meanwhile is either
	// read here or heard of through the hub.
	sub := s.callsHub().subscribe(doneKey(id))
	defer func() { s.callsHub().unsubscribe(sub) }()
	poll := time.NewTicker(pollEvery)
	defer poll.Stop()
	for {
		var output, errText string
		var doneAt *time.Time
		var deadline time.Time
		err := s.DB.QueryRow(ctx, `SELECT output, error, done_at, deadline FROM devices.calls
			WHERE tenant = $1 AND id = $2`, tenant, id).Scan(&output, &errText, &doneAt, &deadline)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", fmt.Errorf("devices: the call %s is gone", id)
		}
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", err
		}
		if doneAt != nil {
			return resultText(output, errText), nil
		}
		if !deadline.After(time.Now()) {
			if err := s.finishTimeout(ctx, tenant, id); err != nil {
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				return "", err
			}
			continue // read back whichever result won
		}
		timer := time.NewTimer(time.Until(deadline))
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case _, open := <-sub.c:
			timer.Stop()
			if !open {
				// The hub lost its listener; subscribe again and read the row.
				sub = s.callsHub().subscribe(doneKey(id))
			}
		case <-poll.C:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// finishTimeout gives a call its timeout result, unless it has one already:
// the first result wins, as everywhere else replies are stored.
func (s *Service) finishTimeout(ctx context.Context, tenant, id string) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE devices.calls SET output = '', error = $3, done_at = now()
			WHERE tenant = $1 AND id = $2 AND done_at IS NULL`, tenant, id, timeoutError)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return notifyDone(ctx, tx, id)
	})
}

// validateCall checks the inputs of one kind as the model sent them and makes
// the input that the device receives, with its deadline.
func (s *Service) validateCall(kind, arguments string) (json.RawMessage, time.Time, error) {
	now := time.Now()
	switch kind {
	case toolRun:
		var in runCall
		if err := json.Unmarshal([]byte(arguments), &in); err != nil {
			return nil, time.Time{}, errors.New("command must be a string, cwd a string and timeout_ms a whole number")
		}
		if strings.TrimSpace(in.Command) == "" {
			return nil, time.Time{}, errors.New("command is required")
		}
		if in.Cwd != "" && !absoluteOrHome(in.Cwd) {
			return nil, time.Time{}, errors.New("cwd must be absolute or start with ~")
		}
		timeout := 120_000
		if in.TimeoutMS != nil {
			if *in.TimeoutMS < 1 || *in.TimeoutMS > 600_000 {
				return nil, time.Time{}, errors.New("timeout_ms must be between 1 and 600000")
			}
			timeout = *in.TimeoutMS
		}
		b, err := json.Marshal(in)
		return b, now.Add(time.Duration(timeout)*time.Millisecond + s.extraWait()), err
	case toolRead:
		var in readCall
		if err := json.Unmarshal([]byte(arguments), &in); err != nil {
			return nil, time.Time{}, errors.New("path must be a string, and offset and limit whole numbers")
		}
		if strings.TrimSpace(in.Path) == "" {
			return nil, time.Time{}, errors.New("path is required")
		}
		if in.Offset != nil && *in.Offset < 1 {
			return nil, time.Time{}, errors.New("offset must be at least 1")
		}
		if in.Limit != nil && *in.Limit < 1 {
			return nil, time.Time{}, errors.New("limit must be at least 1")
		}
		b, err := json.Marshal(in)
		return b, now.Add(120 * time.Second), err
	case toolWrite:
		var in writeCall
		if err := json.Unmarshal([]byte(arguments), &in); err != nil || strings.TrimSpace(in.Path) == "" || in.Content == nil {
			return nil, time.Time{}, errors.New("path and content are required, and both must be strings")
		}
		out := struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}{Path: in.Path, Content: *in.Content}
		b, err := json.Marshal(out)
		return b, now.Add(120 * time.Second), err
	case toolEdit:
		var in editCall
		if err := json.Unmarshal([]byte(arguments), &in); err != nil || strings.TrimSpace(in.Path) == "" || in.Old == nil || in.New == nil {
			return nil, time.Time{}, errors.New("path, old and new are required, and all must be strings")
		}
		if *in.Old == "" {
			return nil, time.Time{}, errors.New("old must not be empty")
		}
		out := struct {
			Path string `json:"path"`
			Old  string `json:"old"`
			New  string `json:"new"`
		}{Path: in.Path, Old: *in.Old, New: *in.New}
		b, err := json.Marshal(out)
		return b, now.Add(120 * time.Second), err
	default:
		return nil, time.Time{}, fmt.Errorf("there is no device tool %q", kind)
	}
}
