package phron

import (
	"context"
	"fmt"
	"time"

	"github.com/phron-net/packer-plugin-phron/internal/client"
)

// waitFor calls check every pollInterval until it reports done, fails, the
// timeout passes or ctx ends.
func waitFor(ctx context.Context, what string, timeout time.Duration, check func(context.Context) (bool, error)) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	failures := 0
	for {
		done, err := check(ctx)
		if err != nil {
			// A few failed polls in a row are the network, not the answer.
			failures++
			if !client.Transient(err) || failures > 5 {
				return err
			}
		} else {
			failures = 0
			if done {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("timed out after %s waiting for %s", timeout, what)
		case <-time.After(pollInterval):
		}
	}
}

// cleanupContext is a context for cleanup, which must run after a cancel.
func cleanupContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 10*time.Minute)
}
