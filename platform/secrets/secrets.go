// Package secrets encrypts what modules must be able to read again, such as the
// key of a model provider. Keys that nuevos itself hands out do not belong
// here: for those a hash is enough.
package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/server"
)

// Vault holds the main keys in memory and everything else encrypted in the
// database, so a copy of the database alone is worth nothing.
type Vault struct {
	db      *pgxpool.Pool
	current string
	keys    map[string][]byte
}

// Open reads "name:base64,name:base64". The first key encrypts, the others can
// still decrypt. Whatever uses an older key is encrypted again here, so that
// the older key can be removed afterwards.
func Open(ctx context.Context, db *pgxpool.Pool, list string) (*Vault, error) {
	v := &Vault{db: db, keys: map[string][]byte{}}
	for i, item := range strings.Split(list, ",") {
		if list == "" {
			break
		}
		name, value, _ := strings.Cut(strings.TrimSpace(item), ":")
		key, err := base64.StdEncoding.DecodeString(value)
		if name == "" || err != nil || len(key) != 32 || v.keys[name] != nil { // never print the item
			return nil, fmt.Errorf("NUEVOS_SECRET_KEYS: entry %d must be a new name and 32 bytes in base64, as in k1:$(openssl rand -base64 32)", i+1)
		}
		v.keys[name] = key
		if i == 0 {
			v.current = name
		}
	}
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(46003)`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS platform.secrets (
			module text, tenant text, name text, key_name text NOT NULL, sealed bytea NOT NULL,
			updated_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (module, tenant, name))`); err != nil {
			return err
		}
		rows, _ := tx.Query(ctx, `SELECT DISTINCT key_name FROM platform.secrets`)
		used, err := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, k := range used {
			if v.keys[k] == nil {
				return fmt.Errorf("NUEVOS_SECRET_KEYS: stored secrets need the key %q, which is missing", k)
			}
		}
		return err
	})
	if err == nil {
		err = v.renew(ctx)
	}
	return v, err
}

// box uses a key of its own for every module and tenant. The name is part of the
// check, so a value copied to another row, tenant or module does not decrypt.
func (v *Vault) box(key, mod, tenant string) (cipher.AEAD, error) {
	k, err := hkdf.Key(sha256.New, v.keys[key], nil, fmt.Sprintf("nuevos secrets %q %q", mod, tenant), 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(b)
}

func (v *Vault) seal(mod, tenant, name string, plain []byte) ([]byte, error) {
	b, err := v.box(v.current, mod, tenant)
	if err != nil {
		return nil, err
	}
	return b.Seal(nil, nil, plain, []byte(name)), nil
}

func (v *Vault) open(key, mod, tenant, name string, sealed []byte) ([]byte, error) {
	if v.keys[key] == nil {
		return nil, fmt.Errorf("the key %q is missing", key)
	}
	b, err := v.box(key, mod, tenant)
	if err != nil {
		return nil, err
	}
	return b.Open(nil, nil, sealed, []byte(name))
}

// renew works in small steps: other instances keep reading and writing.
func (v *Vault) renew(ctx context.Context) error {
	for total := 0; v.current != ""; {
		n := 0
		err := pgx.BeginFunc(ctx, v.db, func(tx pgx.Tx) error {
			type row struct {
				Module, Tenant, Name, Key string
				Sealed                    []byte
			}
			rows, _ := tx.Query(ctx, `SELECT module, tenant, name, key_name, sealed FROM platform.secrets WHERE key_name <> $1 ORDER BY module, tenant, name LIMIT 500 FOR UPDATE`, v.current)
			old, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
			if err != nil {
				return err
			}
			n = len(old)
			b := &pgx.Batch{}
			for _, r := range old {
				plain, err := v.open(r.Key, r.Module, r.Tenant, r.Name, r.Sealed)
				if err != nil {
					return fmt.Errorf("secret %s/%s: %w", r.Module, r.Name, err)
				}
				sealed, err := v.seal(r.Module, r.Tenant, r.Name, plain)
				if err != nil {
					return err
				}
				b.Queue(`UPDATE platform.secrets SET key_name = $4, sealed = $5 WHERE module = $1 AND tenant = $2 AND name = $3`, r.Module, r.Tenant, r.Name, v.current, sealed)
			}
			return tx.SendBatch(ctx, b).Close()
		})
		if total += n; err != nil || n == 0 {
			if total > 0 {
				slog.Info("secrets use the new key", "key", v.current, "count", total)
			}
			return err
		}
	}
	return nil
}

func (v *Vault) For(mod string) module.Secrets { return &part{v, mod} }

type part struct {
	v   *Vault
	mod string
}

func (p *part) Put(ctx context.Context, tx pgx.Tx, tenant, name string, s server.Secret) error {
	if p.v.current == "" { // never fall back to plain text
		return server.Fail(503, "no_secret_key", "secrets cannot be saved: NUEVOS_SECRET_KEYS is not set on the server")
	}
	sealed, err := p.v.seal(p.mod, tenant, name, []byte(s.Reveal()))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO platform.secrets (module, tenant, name, key_name, sealed) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (module, tenant, name) DO UPDATE SET key_name = EXCLUDED.key_name, sealed = EXCLUDED.sealed, updated_at = now()`, p.mod, tenant, name, p.v.current, sealed)
	return err
}

func (p *part) Get(ctx context.Context, tenant, name string) (server.Secret, error) {
	var key string
	var sealed []byte
	err := p.v.db.QueryRow(ctx, `SELECT key_name, sealed FROM platform.secrets WHERE module = $1 AND tenant = $2 AND name = $3`, p.mod, tenant, name).Scan(&key, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return server.Secret{}, module.ErrNoSecret
	}
	if err != nil {
		return server.Secret{}, err
	}
	plain, err := p.v.open(key, p.mod, tenant, name, sealed)
	if err != nil {
		return server.Secret{}, fmt.Errorf("secret %s/%s: %w", p.mod, name, err)
	}
	return server.NewSecret(string(plain)), nil
}

func (p *part) Delete(ctx context.Context, tx pgx.Tx, tenant, name string) error {
	_, err := tx.Exec(ctx, `DELETE FROM platform.secrets WHERE module = $1 AND tenant = $2 AND name = $3`, p.mod, tenant, name)
	return err
}

// Entry names a secret of a section, never its value.
type Entry struct {
	Section, Name string
	UpdatedAt     time.Time
}

// Sections lists the secrets that sections name (tenant "").
func Sections(ctx context.Context, db *pgxpool.Pool) ([]Entry, error) {
	rows, _ := db.Query(ctx, `SELECT module, name, updated_at FROM platform.secrets WHERE tenant = '' ORDER BY module, name`)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Entry])
}
