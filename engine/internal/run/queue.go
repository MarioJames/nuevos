package run

import "context"

// acquire waits for a slot of the named model. A nil or missing gate means no limit.
// Go serves blocked senders in arrival order, so waiters are served first come, first served.
func (e *Engine) acquire(ctx context.Context, name string) (func(), error) {
	gate := e.slots[name]
	if gate == nil {
		return func() {}, nil
	}
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
