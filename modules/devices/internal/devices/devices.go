// Package devices pairs a person's own computer with Nuevos and lets runs
// work on it through the nuevos-device client that connects out to here.
package devices

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

const (
	// pairAlphabet has 32 symbols, so a random byte taken modulo 32 is fair.
	pairAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	pairTTL      = 10 * time.Minute
	// onlineAge is how long seen_at may be old for a device to count as online.
	onlineAge = 45 * time.Second
	// devicesChannel carries the device id of a new call, or of a removal,
	// and "done:<call id>" when a call has its result.
	devicesChannel = "nuevos_devices"
)

const (
	timeoutError = "the device did not answer in time"
	removedError = "the device was removed"
)

var errInvalidCode = errors.New("invalid pairing code")

// Device is a paired computer as callers see it. It never carries identity.
type Device struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	OS        string     `json:"os"`
	Arch      string     `json:"arch"`
	Online    bool       `json:"online"`
	SeenAt    *time.Time `json:"seen_at"`
	CreatedAt time.Time  `json:"created_at"`
}

// Pairing is a code a person can give to a new device, and the command for it.
type Pairing struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
	Command   string    `json:"command"`
}

type deviceRow struct {
	Tenant    string
	ID        string
	Subject   string
	Name      string
	OS        string
	Arch      string
	SeenAt    *time.Time
	CreatedAt time.Time
	Online    bool
}

func (d deviceRow) out() Device {
	return Device{ID: d.ID, Name: d.Name, OS: d.OS, Arch: d.Arch, Online: d.Online, SeenAt: d.SeenAt, CreatedAt: d.CreatedAt}
}

const deviceColumns = `tenant, id, subject, name, os, arch, seen_at, created_at,
	(seen_at IS NOT NULL AND seen_at > now() - interval '45 seconds')`

type Service struct {
	DB     *pgxpool.Pool
	URL    string
	Signal func(ctx context.Context, tx pgx.Tx, tenant, subject string) error

	// ExtraWait is added to a run command's timeout for the deadline of its
	// call; 60 seconds when zero. Tests shorten it to time a call out fast.
	ExtraWait time.Duration

	// CancelTimeout is how long an agent turn may stay open after it was
	// cancelled before the server ends it itself; 30 seconds when zero.
	// Tests shorten it.
	CancelTimeout time.Duration

	mu      sync.Mutex
	hub     *hub
	limiter *pairLimiter
}

// extraWait is how long past a command's own timeout its call stays open.
func (s *Service) extraWait() time.Duration {
	if s.ExtraWait > 0 {
		return s.ExtraWait
	}
	return 60 * time.Second
}

func (s *Service) callsHub() *hub {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hub == nil {
		s.hub = newHub(s.DB)
	}
	return s.hub
}

func (s *Service) pairLimiter() *pairLimiter {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.limiter == nil {
		s.limiter = newPairLimiter()
	}
	return s.limiter
}

// StartHub listens for new calls on this instance until ctx ends. It returns
// once the connection listens, so a stream opened right after misses nothing.
func (s *Service) StartHub(ctx context.Context) error {
	h := s.callsHub()
	go h.Run(ctx)
	select {
	case <-h.ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(10 * time.Second):
		return errors.New("devices: not listening for new calls")
	}
}

func (s *Service) signal(ctx context.Context, tx pgx.Tx, tenant, subject string) error {
	if s.Signal == nil {
		return nil
	}
	return s.Signal(ctx, tx, tenant, subject)
}

// notifyDevice tells every instance that this device has a new call, or is gone.
func notifyDevice(ctx context.Context, tx pgx.Tx, deviceID string) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, devicesChannel, deviceID)
	return err
}

// doneKey is the payload that wakes a tool call waiting for its result.
func doneKey(id string) string { return "done:" + id }

// notifyDone tells every instance that a call has its result, so a tool call
// waiting on its row can answer. It runs in the transaction that stored it.
func notifyDone(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, devicesChannel, doneKey(id))
	return err
}

func hashOf(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

func newDeviceID() string { return "d_" + strings.ToLower(rand.Text()) }

// cleanName trims a device name and checks its length in characters.
func cleanName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if strings.ContainsRune(name, '\x00') {
		return "", server.Invalid("the name must not contain NUL characters")
	}
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		return "", server.Invalid("the name must have 1 to 64 characters")
	}
	return name, nil
}

func cleanShort(raw, what string) (string, error) {
	v := strings.TrimSpace(raw)
	if strings.ContainsRune(v, '\x00') || utf8.RuneCountInString(v) > 32 {
		return "", server.Invalid(what + " may have at most 32 characters")
	}
	return v, nil
}

// newPairing makes a pairing code of eight symbols, shown with a dash.
func newPairing() (display string, hash []byte, err error) {
	var b [8]byte
	if _, err = rand.Read(b[:]); err != nil {
		return "", nil, err
	}
	code := make([]byte, 0, 8)
	for _, x := range b {
		code = append(code, pairAlphabet[int(x)%len(pairAlphabet)])
	}
	return string(code[:4]) + "-" + string(code[4:]), hashOf(string(code)), nil
}

func normalizeCode(raw string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(raw), "-", ""))
}

func isConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// personOf returns the person a device belongs to. Devices are personal, so a
// caller without a person gets a 403 where one is needed to write, and an
// empty list where one is only read (their subject matches no device).
func personOf(me *server.Caller) (string, error) {
	if me.Subject == "" {
		return "", server.Fail(403, "forbidden", "a person is required")
	}
	return me.Subject, nil
}

func (s *Service) listDevices(ctx context.Context, tenant, subject string) ([]deviceRow, error) {
	rows, _ := s.DB.Query(ctx, `SELECT `+deviceColumns+` FROM devices.devices
		WHERE tenant = $1 AND subject = $2 ORDER BY created_at, id`, tenant, subject)
	devices, err := pgx.CollectRows(rows, pgx.RowToStructByPos[deviceRow])
	if devices == nil {
		devices = []deviceRow{}
	}
	return devices, err
}

func (s *Service) itemsList(ctx context.Context, me *server.Caller) (itemsOut, error) {
	out := itemsOut{Items: []Device{}}
	if me.Subject == "" {
		return out, nil
	}
	devices, err := s.listDevices(ctx, me.Tenant, me.Subject)
	for _, d := range devices {
		out.Items = append(out.Items, d.out())
	}
	return out, err
}

// pairings makes a one-time code for a new device of this person.
func (s *Service) pairings(ctx context.Context, me *server.Caller) (Pairing, error) {
	subject, err := personOf(me)
	if err != nil {
		return Pairing{}, err
	}
	if s.URL == "" {
		return Pairing{}, server.Fail(409, "no_url", "this server has no address configured for devices to connect to")
	}
	// A code collision is unlikely, but a fresh code then costs nothing.
	for range 5 {
		display, hash, err := newPairing()
		if err != nil {
			return Pairing{}, err
		}
		expires := time.Now().Add(pairTTL).UTC().Truncate(time.Second)
		err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO devices.pairings (code_hash, tenant, subject, expires_at)
				VALUES ($1, $2, $3, $4)`, hash, me.Tenant, subject, expires); err != nil {
				return err
			}
			return s.signal(ctx, tx, me.Tenant, subject)
		})
		if err == nil {
			return Pairing{
				Code:      display,
				ExpiresAt: expires,
				Command:   fmt.Sprintf("nuevos-device connect --server %s --code %s", s.URL, display),
			}, nil
		}
		if !isConflict(err) {
			return Pairing{}, err
		}
	}
	return Pairing{}, errors.New("devices: could not make a pairing code")
}

func (s *Service) rename(ctx context.Context, me *server.Caller, id, raw string) (Device, error) {
	if _, err := personOf(me); err != nil {
		return Device{}, err
	}
	name, err := cleanName(raw)
	if err != nil {
		return Device{}, err
	}
	var row deviceRow
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE devices.devices SET name = $4
			WHERE tenant = $1 AND subject = $2 AND id = $3 RETURNING `+deviceColumns,
			me.Tenant, me.Subject, id, name).Scan(&row.Tenant, &row.ID, &row.Subject, &row.Name, &row.OS, &row.Arch, &row.SeenAt, &row.CreatedAt, &row.Online)
		if errors.Is(err, pgx.ErrNoRows) {
			return server.NotFound("device")
		}
		if err != nil {
			return err
		}
		return s.signal(ctx, tx, me.Tenant, me.Subject)
	})
	if err != nil {
		return Device{}, err
	}
	return row.out(), nil
}

// removeDevice deletes a device, ends its token at once, and gives every call
// of it that is still open the removal as its result.
func (s *Service) removeDevice(ctx context.Context, me *server.Caller, id string) error {
	if _, err := personOf(me); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM devices.devices
			WHERE tenant = $1 AND subject = $2 AND id = $3`, me.Tenant, me.Subject, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return server.NotFound("device")
		}
		rows, _ := tx.Query(ctx, `UPDATE devices.calls SET output = '', error = $3, done_at = now()
			WHERE tenant = $1 AND device_id = $2 AND done_at IS NULL RETURNING id, kind`, me.Tenant, id, removedError)
		type removedCall struct {
			ID   string
			Kind string
		}
		calls, err := pgx.CollectRows(rows, pgx.RowToStructByPos[removedCall])
		if err != nil {
			return err
		}
		for _, call := range calls {
			if call.Kind == kindAgent {
				// An agent turn ends with an event, like any of its results.
				if _, err := insertNextAgentEventTx(ctx, tx, me.Tenant, call.ID, module.ExternalEvent{
					Type: module.ExternalError, Code: module.ExternalFailed, Message: removedError,
				}); err != nil {
					return err
				}
				if err := notifyAgentEvent(ctx, tx, call.ID); err != nil {
					return err
				}
			}
			if err := notifyDone(ctx, tx, call.ID); err != nil {
				return err
			}
		}
		if err := notifyDevice(ctx, tx, id); err != nil {
			return err
		}
		return s.signal(ctx, tx, me.Tenant, me.Subject)
	})
}

// Expire ends open calls that passed their deadline and removes old pairings.
// A tool call that is still waiting ends its own call on time, so this is for
// rows whose waiting call is gone, such as after this instance crashed.
// Agent turns have no deadline of their own: they end when the device answers,
// when they are cancelled, or when the device stays offline, all checked here
// and while their events are read.
func (s *Service) Expire(ctx context.Context, _ module.Task) (module.Save, error) {
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		rows, _ := tx.Query(ctx, `UPDATE devices.calls
			SET output = '', error = $1, done_at = now()
			WHERE done_at IS NULL AND kind <> $2 AND deadline <= now() RETURNING id`, timeoutError, kindAgent)
		calls, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, id := range calls {
			if err := notifyDone(ctx, tx, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM devices.pairings WHERE expires_at <= now()`); err != nil {
			return err
		}
		// The events of a finished turn are only a transport record; the run
		// keeps its own. Drop them once the turn has been over for 30 days.
		if _, err := tx.Exec(ctx, `DELETE FROM devices.agent_events e WHERE EXISTS
			(SELECT FROM devices.calls c WHERE c.tenant = e.tenant AND c.id = e.call_id
				AND c.done_at IS NOT NULL AND c.done_at < now() - interval '30 days')`); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM devices.agent_decisions d WHERE EXISTS
			(SELECT FROM devices.calls c WHERE c.tenant = d.tenant AND c.id = d.call_id
				AND c.done_at IS NOT NULL AND c.done_at < now() - interval '30 days')`)
		return err
	})
	if err != nil {
		return nil, err
	}
	return nil, s.finishDueAgentTurns(ctx)
}
