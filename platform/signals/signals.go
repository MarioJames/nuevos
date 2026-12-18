// Package signals tells the open pages of a person that something of theirs has
// changed, so that they read it again. A signal carries no data, only which
// module it is about: what counts stays in the tables of the module, and a
// signal that is lost costs only a later refresh.
//
// A module sends a signal in the transaction of its change; PostgreSQL delivers
// it to every instance when the transaction commits, and every instance hands it
// to the pages of that person that it serves (GET /v1/system/events).
package signals

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
)

const channel = "nuevos_signals"

// note is a signal as it is sent: the tenant and person it is for, and the
// module whose data changed.
type note struct {
	Tenant  string `json:"t"`
	Subject string `json:"s"`
	Topic   string `json:"m"`
}

// Send records a signal in tx. Without a person there is nobody to tell.
func Send(ctx context.Context, tx pgx.Tx, tenant, subject, topic string) error {
	if tenant == "" || subject == "" {
		return nil
	}
	b, err := json.Marshal(note{tenant, subject, topic})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `SELECT pg_notify($1, $2)`, channel, string(b))
	return err
}
