package api

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/MarioJames/nuevos/engine/internal/store"
)

const (
	// relayHeader marks a stream that one instance reads for a client of its own.
	// It is never passed on again, and it ends when the run works elsewhere.
	relayHeader = "X-Nuevos-Relay"
	relayIdle   = heartbeat + 5*time.Second // the other side sends a heartbeat
)

var relayClient = &http.Client{Transport: &http.Transport{
	// No proxy: the address belongs to another instance of this program.
	DialContext:           (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
	TLSHandshakeTimeout:   2 * time.Second,
	ResponseHeaderTimeout: 5 * time.Second,
	DisableCompression:    true,
}}

// relay reads the live events of a run from the instance that works on it. The
// channel closes when that stream ends, whatever the reason: the caller then
// reads the log and looks again who works on the run. It is nil when nobody is
// known who could be asked.
func (s *service) relay(ctx context.Context, tenant, id string, after int64) <-chan store.Event {
	if s.engine.URL == "" {
		return nil
	}
	at, err := s.engine.WorksAt(ctx, id)
	if err != nil || at == "" || at == s.engine.URL {
		return nil
	}
	out := make(chan store.Event)
	go func() {
		defer close(out)
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		idle := time.AfterFunc(relayIdle, cancel)
		defer idle.Stop()
		req, err := http.NewRequestWithContext(ctx, "GET", at+"/v1/runs/"+id+"/events?after="+strconv.FormatInt(after, 10), nil)
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+s.key)
		req.Header.Set("X-Tenant-ID", tenant)
		req.Header.Set(relayHeader, "1")
		res, err := relayClient.Do(req)
		if err != nil {
			return
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return
		}
		var e store.Event
		for lines := bufio.NewReader(res.Body); ; {
			line, err := lines.ReadBytes('\n')
			if err != nil {
				return
			}
			idle.Reset(relayIdle)
			name, value, _ := bytes.Cut(bytes.TrimSuffix(line, []byte("\n")), []byte(": "))
			switch string(name) {
			case "id":
				e.Seq, _ = strconv.ParseInt(string(value), 10, 64)
			case "event":
				e.Type = string(value)
			case "data":
				e.Data = value
			case "":
				if e.Type != "" {
					select {
					case out <- e:
					case <-ctx.Done():
						return
					}
				}
				e = store.Event{}
			}
		}
	}()
	return out
}
