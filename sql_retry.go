package reactivesql

import (
	"context"
	"errors"
	"time"

	"github.com/docup1/caddy-reactive-sql/internal/executor"
)

var errCommitOutcomeUnknown = errors.New("commit outcome unknown")

func runSQLWithRetries(ctx context.Context, retries int, attempt func() error, reset func(), onRetry func()) error {
	for number := 0; ; number++ {
		err := attempt()
		if err == nil {
			return nil
		}
		if reset != nil {
			reset()
		}
		if number >= retries || ctx.Err() != nil || !executor.IsRetryableError(err) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if onRetry != nil {
			onRetry()
		}
		delay := 10 * time.Millisecond << number
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
