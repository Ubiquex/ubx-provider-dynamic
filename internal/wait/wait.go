// Package wait asks an API again and again until its work is done.
package wait

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Limit is how long a create, a change or a delete can go on. A database, a
// cluster or a gateway can take more than an hour. The engine gives an apply
// that has begun three hours (begunLimit in core/executor/cancel.go), and has to
// hear from the provider before that.
const Limit = 2 * time.Hour

const first, most = 100 * time.Millisecond, 30 * time.Second

// ErrLimit is that the work wasn't done in time.
var ErrLimit = errors.New("it isn't done")

// Until calls ask until it is done or fails, or until the limit. ask can say how
// long to wait before the next time. Without that the pause starts small and
// grows to half a minute.
func Until(ctx context.Context, limit time.Duration, ask func() (done bool, pause time.Duration, err error)) error {
	if limit <= 0 {
		limit = Limit
	}
	end, own := time.Now().Add(limit), first
	for {
		done, pause, err := ask()
		if done || err != nil {
			return err
		}
		if pause <= 0 {
			pause, own = own, min(2*own, most)
		}
		if time.Now().Add(pause).After(end) {
			return fmt.Errorf("%w after %s", ErrLimit, limit)
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
