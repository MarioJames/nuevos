package queue

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
	"github.com/MarioJames/nuevos/platform/testdb"
)

var ctx = context.Background()

func setup(t *testing.T) *pgxpool.Pool {
	pool, err := pgxpool.New(ctx, testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for range 2 { // the second time must change nothing
		if err := Migrate(ctx, pool); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `CREATE TABLE done (what text)`); err != nil {
		t.Fatal(err)
	}
	return pool
}

func start(t *testing.T, pool *pgxpool.Pool, name string, works map[string]module.Work) *Queue {
	q := New(pool)
	q.Retry = func(int) time.Duration { return 0 }
	if err := q.Register(name, works); err != nil {
		t.Fatal(err)
	}
	if err := q.Start(ctx, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c, cancel := context.WithTimeout(ctx, time.Second); defer cancel(); q.Stop(c) })
	return q
}

func count(t *testing.T, pool *pgxpool.Pool, q string) (n int) {
	if err := pool.QueryRow(ctx, q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}

func write(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `INSERT INTO done VALUES ('x')`)
	return err
}

func publish(t *testing.T, q *Queue, pool *pgxpool.Pool, fail error) {
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return errors.Join(q.Publish(ctx, tx, "chat.gone", "t", 1), fail)
	}); (err == nil) != (fail == nil) {
		t.Fatal(err)
	}
}

const jobs = `SELECT count(*) FROM platform.river_job`

func TestPublish(t *testing.T) {
	pool := setup(t)
	nobody := New(pool)
	if err := nobody.Start(ctx, false); err != nil {
		t.Fatal(err)
	}
	publish(t, nobody, pool, nil)
	q := start(t, pool, "knowledge", map[string]module.Work{"chat.gone": {Run: func(context.Context, module.Task) (module.Save, error) { return write, nil }}})
	publish(t, q, pool, errors.New("rolled back"))
	if n := count(t, pool, jobs); n != 0 {
		t.Fatalf("%d jobs without a receiver or a change", n)
	}
	publish(t, q, pool, nil)
	eventually(t, "done", func() bool { return count(t, pool, `SELECT count(*) FROM done`) == 1 })
}

// Errors, panics and a failed save leave nothing. The work takes effect once.
func TestOnce(t *testing.T) {
	pool := setup(t)
	var n atomic.Int32
	start(t, pool, "m", map[string]module.Work{"chat.gone": {Run: func(context.Context, module.Task) (module.Save, error) {
		switch n.Add(1) {
		case 1:
			return nil, errors.New("down")
		case 2:
			panic("bug")
		case 3:
			return func(ctx context.Context, tx pgx.Tx) error { return errors.Join(write(ctx, tx), errors.New("late")) }, nil
		}
		return write, nil
	}}})
	q := New(pool)
	_ = q.Register("m", map[string]module.Work{"chat.gone": {}})
	_ = q.Start(ctx, false)
	publish(t, q, pool, nil)
	eventually(t, "completed", func() bool { return count(t, pool, jobs+` WHERE state = 'completed'`) == 1 })
	if d := count(t, pool, `SELECT count(*) FROM done`); d != 1 || n.Load() != 4 {
		t.Fatal(d, n.Load())
	}
}

func TestGiveUp(t *testing.T) {
	pool := setup(t)
	var runs atomic.Int32
	w := module.Work{Attempts: 3, Run: func(context.Context, module.Task) (module.Save, error) { runs.Add(1); return nil, errors.New("down") },
		GaveUp: func(ctx context.Context, tx pgx.Tx, _ module.Task, _ error) error { return write(ctx, tx) }}
	q := start(t, pool, "m", map[string]module.Work{"chat.gone": w})
	publish(t, q, pool, nil)
	gone := func() bool { return count(t, pool, jobs+` WHERE state = 'cancelled' AND errors IS NOT NULL`) == 1 }
	eventually(t, "given up", gone)
	if d := count(t, pool, `SELECT count(*) FROM done`); d != 1 || runs.Load() != 3 {
		t.Fatal(d, runs.Load())
	}
}

// Every attempt ended with its process. The module must still hear about it.
func TestGiveUpAfterCrashes(t *testing.T) {
	pool := setup(t)
	gaveUp := make(chan error, 1)
	w := map[string]module.Work{"chat.gone": {Attempts: 3, Run: func(context.Context, module.Task) (module.Save, error) { return write, nil },
		GaveUp: func(_ context.Context, _ pgx.Tx, _ module.Task, err error) error { gaveUp <- err; return nil }}}
	q := New(pool)
	_ = q.Register("m", w)
	_ = q.Start(ctx, false)
	publish(t, q, pool, nil)
	// As a process leaves it that died in the third attempt, eleven minutes ago.
	if _, err := pool.Exec(ctx, `UPDATE platform.river_job SET state = 'running', attempt = 3, attempted_at = now() - interval '11 minutes', attempted_by = '{gone}'`); err != nil {
		t.Fatal(err)
	}
	start(t, pool, "m", w)
	select {
	case err := <-gaveUp:
		t.Log(err)
	case <-time.After(20 * time.Second):
		t.Fatal("nobody told the module")
	}
}

// A process leaves the work of modules that are off in it to other processes.
func TestLeavesOthersAlone(t *testing.T) {
	pool := setup(t)
	w := map[string]module.Work{"chat.gone": {Run: func(context.Context, module.Task) (module.Save, error) { return write, nil }}}
	q := New(pool)
	_ = q.Register("knowledge", w)
	_ = q.Start(ctx, false)
	start(t, pool, "other", map[string]module.Work{"x": w["chat.gone"]})
	publish(t, q, pool, nil)
	time.Sleep(1500 * time.Millisecond)
	if n := count(t, pool, jobs+` WHERE attempt = 0`); n != 1 {
		t.Fatal("somebody took it")
	}
	start(t, pool, "knowledge", w)
	eventually(t, "done", func() bool { return count(t, pool, `SELECT count(*) FROM done`) == 1 })
}

func TestMany(t *testing.T) {
	pool := setup(t)
	w := map[string]module.Work{"chat.gone": {Run: func(context.Context, module.Task) (module.Save, error) { return write, nil }}}
	var q *Queue
	for range 2 {
		q = start(t, pool, "m", w)
	}
	began := time.Now()
	for range 1000 {
		publish(t, q, pool, nil)
	}
	in := time.Since(began)
	eventually(t, "all done", func() bool { return count(t, pool, jobs+` WHERE state <> 'completed'`) == 0 })
	if n := count(t, pool, `SELECT count(*) FROM done`); n != 1000 {
		t.Fatal(n)
	}
	t.Log(fmt.Sprintf("1,000 added in %s, all done after %s", in, time.Since(began)))
	began = time.Now()
	publish(t, q, pool, nil)
	for count(t, pool, `SELECT count(*) FROM done`) != 1001 {
	}
	t.Log("one, from publishing to done: ", time.Since(began))
}

// Work that comes back runs once per round, however many processes there are,
// and a slow round is not joined by a second one.
func TestEvery(t *testing.T) {
	pool := setup(t)
	var running, most, rounds atomic.Int32
	works := map[string]module.Work{"tick": {Every: 5 * time.Second, Run: func(context.Context, module.Task) (module.Save, error) {
		most.Store(max(most.Load(), running.Add(1)))
		defer running.Add(-1)
		if rounds.Add(1) == 1 {
			time.Sleep(7 * time.Second)
		}
		return nil, nil
	}}}
	for range 3 {
		start(t, pool, "m", works)
	}
	time.Sleep(17 * time.Second)
	if n := rounds.Load(); n < 2 || n > 4 || most.Load() != 1 {
		t.Fatalf("%d rounds in 17 seconds, %d at once", n, most.Load())
	}
	q := New(pool)
	if err := q.Register("m", map[string]module.Work{"tick": {Every: time.Second}}); err == nil {
		t.Fatal("a round shorter than the check was accepted")
	}
}
