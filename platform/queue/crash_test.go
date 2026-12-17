package queue

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MarioJames/nuevos/module"
)

// slow is work that takes a while and leaves the name of its process.
func slow(who string, d time.Duration) map[string]module.Work {
	return map[string]module.Work{"chat.gone": {Attempts: 3, Run: func(context.Context, module.Task) (module.Save, error) {
		fmt.Println("running")
		time.Sleep(d)
		return func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO done VALUES ($1)`, who)
			return err
		}, nil
	}}}
}

// TestChild is the other process of the tests below.
func TestChild(t *testing.T) {
	if os.Getenv("CHILD") == "" {
		t.Skip("started by the tests below")
	}
	d, _ := time.ParseDuration(os.Getenv("CHILD"))
	pool, err := pgxpool.New(ctx, os.Getenv("CHILD_DATABASE"))
	if err != nil {
		t.Fatal(err)
	}
	start(t, pool, "m", slow("child", d))
	time.Sleep(2 * time.Minute)
}

func child(t *testing.T, url string, d time.Duration) *os.Process {
	c := exec.Command(os.Args[0], "-test.run=^TestChild$")
	c.Env = append(os.Environ(), "CHILD="+d.String(), "CHILD_DATABASE="+url)
	out, _ := c.StdoutPipe()
	c.Stderr = os.Stderr
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	s := bufio.NewScanner(out)
	for s.Scan() && !strings.Contains(s.Text(), "running") {
	}
	go func() {
		for s.Scan() {
		}
	}()
	return c.Process
}

func add(t *testing.T, pool *pgxpool.Pool) {
	q := New(pool)
	_ = q.Register("m", slow("", 0))
	if err := q.Start(ctx, false); err != nil {
		t.Fatal(err)
	}
	publish(t, q, pool, nil)
}

func finished(t *testing.T, pool *pgxpool.Pool) (s string) {
	if err := pool.QueryRow(ctx, `SELECT coalesce(string_agg(what, ','), '') FROM done`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestKilledProcess(t *testing.T) {
	t.Parallel()
	pool := setup(t)
	add(t, pool)
	p := child(t, pool.Config().ConnString(), time.Minute)
	start(t, pool, "m", slow("other", 0))
	time.Sleep(time.Second)
	_ = p.Kill()
	killed := time.Now()
	for finished(t, pool) != "other" {
		if time.Since(killed) > 40*time.Second {
			t.Fatal("nobody took over")
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Log("taken over and done after", time.Since(killed).Round(100*time.Millisecond))
}

// The process freezes, others take over, and then it comes back and finishes too.
func TestFrozenProcess(t *testing.T) {
	t.Parallel()
	pool := setup(t)
	add(t, pool)
	p := child(t, pool.Config().ConnString(), 5*time.Second)
	_ = p.Signal(syscall.SIGSTOP)
	start(t, pool, "m", slow("other", 12*time.Second))
	eventuallyIn(t, 40*time.Second, "taken over", func() bool {
		return count(t, pool, jobs+` WHERE state = 'running' AND attempt = 2`) == 1
	})
	_ = p.Signal(syscall.SIGCONT) // finishes at once, while the other one is still running
	eventuallyIn(t, 40*time.Second, "done", func() bool { return finished(t, pool) != "" })
	time.Sleep(15 * time.Second)
	if got := finished(t, pool); got != "other" || count(t, pool, jobs) != 1 || count(t, pool, jobs+` WHERE state = 'completed'`) != 1 {
		t.Fatalf("took effect by %q", got)
	}
}

func eventuallyIn(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(d); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}
