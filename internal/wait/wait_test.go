package wait

import (
	"context"
	"errors"
	"testing"
	"time"
)

// The engine stops an apply after three hours. The provider has to say before
// that what it knows.
func TestLimit(t *testing.T) {
	if Limit >= 3*time.Hour || Limit < time.Hour {
		t.Errorf("the limit is %s", Limit)
	}
}

func TestUntil(t *testing.T) {
	n := 0
	third := func() (bool, time.Duration, error) { n++; return n == 3, time.Millisecond, nil }
	if err := Until(context.Background(), 0, third); err != nil || n != 3 {
		t.Errorf("asked %d times: %v", n, err)
	}
	never := func() (bool, time.Duration, error) { return false, 0, nil }
	if err := Until(context.Background(), 50*time.Millisecond, never); !errors.Is(err, ErrLimit) {
		t.Errorf("got %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := Until(ctx, 0, never); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	broken := errors.New("broken")
	if err := Until(context.Background(), 0, func() (bool, time.Duration, error) { return false, 0, broken }); err != broken {
		t.Errorf("got %v", err)
	}
}
