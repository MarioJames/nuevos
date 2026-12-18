// Package conversations stores conversations and the runs of their versions.
package conversations

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// Version is one run of a conversation.
type Version struct {
	RunID     string    `json:"run_id"`
	CreatedAt time.Time `json:"created_at"`
}

// Conversation is a conversation as callers see it. It never carries identity.
type Conversation struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Agent     string    `json:"agent"`
	RunID     string    `json:"run_id"`
	Status    string    `json:"status"`
	ActiveAt  time.Time `json:"active_at"`
	CreatedAt time.Time `json:"created_at"`
	Versions  []Version `json:"versions,omitempty"`
}

const selectConversations = `SELECT c.id, c.title, c.agent, c.run_id, v.status, c.active_at, c.created_at
	FROM chat.conversations c JOIN chat.versions v ON v.tenant = c.tenant AND v.conversation_id = c.id AND v.run_id = c.run_id `

func scan(r pgx.CollectableRow) (c Conversation, err error) {
	err = r.Scan(&c.ID, &c.Title, &c.Agent, &c.RunID, &c.Status, &c.ActiveAt, &c.CreatedAt)
	return c, err
}

type Service struct {
	DB     *pgxpool.Pool
	Offers *module.Offers
	Signal func(ctx context.Context, tx pgx.Tx, tenant, subject string) error
}

// signal tells the open pages of a person that their conversations changed.
// It does nothing when there is no one to tell.
func (s *Service) signal(ctx context.Context, tx pgx.Tx, tenant, subject string) error {
	if s.Signal == nil {
		return nil
	}
	return s.Signal(ctx, tx, tenant, subject)
}

func (s *Service) runner() (module.Runner, bool) {
	return module.Find[module.Runner](s.Offers)
}

func (s *Service) notices() (module.Notices, bool) {
	if s.Offers == nil {
		return nil, false
	}
	return module.Find[module.Notices](s.Offers)
}

type runMessage struct {
	Role    string   `json:"role"`
	Content string   `json:"content,omitempty"`
	Files   []string `json:"files,omitempty"`
}

type runFrom struct {
	Run   string `json:"run"`
	After int64  `json:"after"`
}

type runRequest struct {
	Agent    string       `json:"agent,omitempty"`
	Model    string       `json:"model,omitempty"`
	Approve  string       `json:"approve,omitempty"`
	Messages []runMessage `json:"messages,omitempty"`
	From     *runFrom     `json:"from,omitempty"`
}

// titleOf takes the first non-empty line, collapsed, and cuts it at a
// character border to at most 60 characters.
func titleOf(message string) string {
	for line := range strings.SplitSeq(message, "\n") {
		text := strings.Join(strings.Fields(line), " ")
		if text == "" {
			continue
		}
		runes := []rune(text)
		if len(runes) <= 60 {
			return text
		}
		return string(runes[:59]) + "…"
	}
	return ""
}

func checkInput(message string, files []string, approve string, needContent bool) error {
	if needContent && message == "" && len(files) == 0 {
		return server.Invalid("message or files is required")
	}
	for _, f := range files {
		if f == "" {
			return server.Invalid("files must not contain an empty id")
		}
	}
	if approve != "" && approve != "changes" {
		return server.Invalid(`approve must be "changes"`)
	}
	return nil
}

func encodeRequest(agent, model, approve, message string, files []string, from *runFrom) (json.RawMessage, error) {
	req := runRequest{Agent: agent, Model: model, Approve: approve, From: from}
	if message != "" || len(files) > 0 || from == nil {
		req.Messages = []runMessage{{Role: "user", Content: message, Files: files}}
	}
	return json.Marshal(req)
}

func (s *Service) get(ctx context.Context, me *server.Caller, id string) (Conversation, error) {
	rows, _ := s.DB.Query(ctx, selectConversations+`WHERE c.tenant = $1 AND c.id = $2 AND ($3 = '' OR c.created_by = $3)`, me.Tenant, id, me.Subject)
	c, err := pgx.CollectExactlyOneRow(rows, scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, server.NotFound("conversation")
	}
	if err != nil {
		return c, err
	}
	rows, _ = s.DB.Query(ctx, `SELECT run_id, created_at FROM chat.versions WHERE tenant = $1 AND conversation_id = $2 ORDER BY created_at, run_id`, me.Tenant, id)
	c.Versions, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Version])
	return c, err
}

func (s *Service) list(ctx context.Context, tenant, subject, search, agent string, p server.Page) (server.List[Conversation], error) {
	var l server.List[Conversation]
	const where = `WHERE c.tenant = $1 AND ($2 = '' OR c.created_by = $2) AND strpos(lower(c.title), lower($3)) > 0 AND ($4 = '' OR c.agent = $4)`
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM chat.conversations c `+where, tenant, subject, search, agent).Scan(&l.Total); err != nil {
		return l, err
	}
	rows, _ := s.DB.Query(ctx, selectConversations+where+` ORDER BY c.active_at DESC, c.id DESC LIMIT $5 OFFSET $6`, tenant, subject, search, agent, p.Size, p.Offset())
	var err error
	l.Items, err = pgx.CollectRows(rows, scan)
	return l, err
}

func (s *Service) create(ctx context.Context, me *server.Caller, in *createInput) (Conversation, error) {
	body := in.Body
	if err := checkInput(body.Message, body.Files, body.Approve, true); err != nil {
		return Conversation{}, err
	}
	runner, ok := s.runner()
	if !ok {
		return Conversation{}, errors.New("runs are not available")
	}
	request, err := encodeRequest(body.Agent, body.Model, body.Approve, body.Message, body.Files, nil)
	if err != nil {
		return Conversation{}, err
	}
	id := "c_" + strings.ToLower(rand.Text())
	run := "run_" + rand.Text()
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO chat.conversations (tenant, id, created_by, agent, title, run_id)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			me.Tenant, id, me.Subject, body.Agent, titleOf(body.Message), run); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO chat.versions (tenant, conversation_id, run_id) VALUES ($1, $2, $3)`,
			me.Tenant, id, run); err != nil {
			return err
		}
		return s.signal(ctx, tx, me.Tenant, me.Subject)
	})
	if err != nil {
		return Conversation{}, err
	}
	if err := runner.Start(ctx, me.Identity, run, request); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, cerr := s.DB.Exec(cleanup, `DELETE FROM chat.conversations WHERE tenant = $1 AND id = $2`, me.Tenant, id); cerr != nil {
			slog.ErrorContext(ctx, "chat: could not remove conversation after a failed start", "tenant", me.Tenant, "id", id, "error", cerr)
		}
		return Conversation{}, err
	}
	return s.get(ctx, me, id)
}

func (s *Service) createVersion(ctx context.Context, me *server.Caller, in *createVersionInput) (Conversation, error) {
	body := in.Body
	if err := checkInput(body.Message, body.Files, body.Approve, false); err != nil {
		return Conversation{}, err
	}
	var current struct {
		Agent     string
		RunID     string
		CreatedBy string
	}
	err := s.DB.QueryRow(ctx, `SELECT agent, run_id, created_by FROM chat.conversations WHERE tenant = $1 AND id = $2 AND ($3 = '' OR created_by = $3)`,
		me.Tenant, in.ID, me.Subject).Scan(&current.Agent, &current.RunID, &current.CreatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return Conversation{}, server.NotFound("conversation")
	}
	if err != nil {
		return Conversation{}, err
	}
	runner, ok := s.runner()
	if !ok {
		return Conversation{}, errors.New("runs are not available")
	}
	request, err := encodeRequest(current.Agent, body.Model, body.Approve, body.Message, body.Files,
		&runFrom{Run: current.RunID, After: body.After})
	if err != nil {
		return Conversation{}, err
	}
	run := "run_" + rand.Text()
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO chat.versions (tenant, conversation_id, run_id) VALUES ($1, $2, $3)`,
			me.Tenant, in.ID, run); err != nil {
			return err
		}
		return s.signal(ctx, tx, me.Tenant, current.CreatedBy)
	}); err != nil {
		return Conversation{}, err
	}
	if err := runner.Start(ctx, me.Identity, run, request); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, cerr := s.DB.Exec(cleanup, `DELETE FROM chat.versions WHERE tenant = $1 AND conversation_id = $2 AND run_id = $3`,
			me.Tenant, in.ID, run); cerr != nil {
			slog.ErrorContext(ctx, "chat: could not remove version after a failed start", "tenant", me.Tenant, "id", in.ID, "run", run, "error", cerr)
		}
		return Conversation{}, err
	}
	return s.show(ctx, me, in.ID, run, true)
}

// show makes one version the current one.
func (s *Service) show(ctx context.Context, me *server.Caller, id, run string, active bool) (Conversation, error) {
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var owner string
		err := tx.QueryRow(ctx, `UPDATE chat.conversations c SET run_id = v.run_id, active_at = CASE WHEN $5 THEN now() ELSE active_at END
			FROM chat.versions v
			WHERE c.tenant = $1 AND c.id = $2 AND ($3 = '' OR c.created_by = $3)
				AND v.tenant = c.tenant AND v.conversation_id = c.id AND v.run_id = $4
			RETURNING c.created_by`, me.Tenant, id, me.Subject, run, active).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return server.NotFound("version")
		}
		if err != nil {
			return err
		}
		return s.signal(ctx, tx, me.Tenant, owner)
	})
	if err != nil {
		return Conversation{}, err
	}
	return s.get(ctx, me, id)
}

func (s *Service) rename(ctx context.Context, me *server.Caller, in *renameInput) (Conversation, error) {
	if err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var owner string
		err := tx.QueryRow(ctx, `UPDATE chat.conversations SET title = $4 WHERE tenant = $1 AND id = $2 AND ($3 = '' OR created_by = $3)
			RETURNING created_by`, me.Tenant, in.ID, me.Subject, in.Body.Title).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return s.signal(ctx, tx, me.Tenant, owner)
	}); err != nil {
		return Conversation{}, err
	}
	return s.get(ctx, me, in.ID)
}

func (s *Service) remove(ctx context.Context, me *server.Caller, id string) error {
	var subject string
	err := s.DB.QueryRow(ctx, `SELECT created_by FROM chat.conversations WHERE tenant = $1 AND id = $2 AND ($3 = '' OR created_by = $3)`, me.Tenant, id, me.Subject).Scan(&subject)
	if errors.Is(err, pgx.ErrNoRows) {
		return server.NotFound("conversation")
	} else if err != nil {
		return err
	}
	rows, _ := s.DB.Query(ctx, `SELECT run_id FROM chat.versions WHERE tenant = $1 AND conversation_id = $2 ORDER BY created_at, run_id`, me.Tenant, id)
	runs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	runner, ok := s.runner()
	if !ok {
		return errors.New("runs are not available")
	}
	for _, run := range runs {
		if err := runner.Delete(ctx, me.Identity, run); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM chat.conversations WHERE tenant = $1 AND id = $2 AND ($3 = '' OR created_by = $3)`, me.Tenant, id, me.Subject)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return server.NotFound("conversation")
		}
		if err := s.signal(ctx, tx, me.Tenant, subject); err != nil {
			return err
		}
		if n, ok := s.notices(); ok {
			return n.Settle(ctx, tx, me.Tenant, subject, "chat/"+id)
		}
		return nil
	})
}

// Status handles the fact "runs.status". Facts can arrive out of order.
func (s *Service) Status(ctx context.Context, t module.Task) (module.Save, error) {
	var fact module.RunStatus
	if err := json.Unmarshal(t.Data, &fact); err != nil {
		return nil, err
	}
	if fact.RunID == "" {
		return nil, nil
	}
	return func(ctx context.Context, tx pgx.Tx) error {
		var id, title, subject string
		err := tx.QueryRow(ctx, `SELECT c.id, c.title, c.created_by
			FROM chat.versions v JOIN chat.conversations c ON c.tenant = v.tenant AND c.id = v.conversation_id
			WHERE v.tenant = $1 AND v.run_id = $2`, t.Tenant, fact.RunID).Scan(&id, &title, &subject)
		known := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE chat.versions SET status = $3, seq = $4
			WHERE tenant = $1 AND run_id = $2 AND seq < $4`, t.Tenant, fact.RunID, fact.Status, fact.Seq)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE chat.conversations SET active_at = now() WHERE tenant = $1 AND run_id = $2`, t.Tenant, fact.RunID); err != nil {
			return err
		}
		if !known {
			return nil
		}
		if err := s.signal(ctx, tx, t.Tenant, subject); err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return nil // an older fact does not overwrite a newer one
		}
		n, ok := s.notices()
		if !ok {
			return nil
		}
		key := "chat/" + id
		if fact.Status == "waiting" {
			return n.Notify(ctx, tx, t.Tenant, module.Notice{Subject: subject, Key: key, Kind: "waiting", Title: title, Href: "/chat/" + id})
		}
		return n.Settle(ctx, tx, t.Tenant, subject, key)
	}, nil
}
