package browser

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MinimumManagedIdleTimeout keeps a normal 30-second browser operation from
// racing its own watchdog. Core expiry tests may use shorter durations, but
// user-facing managed-session adapters should enforce this floor.
const MinimumManagedIdleTimeout = time.Minute

// ValidateManagedIdleTimeout applies the shared CLI lease floor.
func ValidateManagedIdleTimeout(idleTimeout time.Duration) error {
	if idleTimeout < MinimumManagedIdleTimeout {
		return fmt.Errorf("idle timeout must be at least %s (use explicit --keep-alive to disable expiry)", MinimumManagedIdleTimeout)
	}
	return nil
}

// IdleWatchOptions identifies one saved process generation and its lease.
// ExpectedPID prevents a stale watchdog from touching a newer session that
// reused the same name.
type IdleWatchOptions struct {
	Name         string
	ExpectedPID  int
	IdleTimeout  time.Duration
	PurgeProfile bool
	PollInterval time.Duration
}

// IdleWatchPollInterval bounds the lease-expiry wake-up frequency of detached
// watchdogs. They use no busy loop and wake at most once per second for very
// short test leases and at most once per minute for normal leases. Browser
// exit wakes a watchdog at once through watchProcessExit.
func IdleWatchPollInterval(idleTimeout time.Duration) time.Duration {
	poll := idleTimeout / 4
	if poll > time.Minute {
		poll = time.Minute
	}
	if poll < time.Second {
		poll = time.Second
	}
	return poll
}

// WatchIdleSession blocks until this session generation is missing, replaced,
// dead, unowned, expired, or the context is canceled. Expiry checks remain
// atomic inside ExpireIdleSession's cross-process lifecycle lock.
func WatchIdleSession(ctx context.Context, opts IdleWatchOptions) (IdleExpiryResult, error) {
	if ctx == nil {
		return IdleExpiryResult{}, errors.New("watch context is nil")
	}
	if err := ValidateSessionName(opts.Name); err != nil {
		return IdleExpiryResult{}, err
	}
	if opts.ExpectedPID <= 0 {
		return IdleExpiryResult{}, errors.New("expected PID must be positive")
	}
	if opts.IdleTimeout <= 0 {
		return IdleExpiryResult{}, errors.New("idle timeout must be positive")
	}
	poll := opts.PollInterval
	if poll <= 0 {
		poll = IdleWatchPollInterval(opts.IdleTimeout)
	}
	// Wake as soon as the browser exits (close, crash, or pressure stop), not
	// at the next lease poll, which is up to a minute away for normal leases.
	// 2026-11-17: watchers outlived a closed session by 19 to 60 s.
	exited, stopExitWatch := watchProcessExit(opts.ExpectedPID)
	defer stopExitWatch()
	busyRetries := 0
	for {
		result, err := ExpireIdleSession(
			opts.Name,
			opts.ExpectedPID,
			opts.IdleTimeout,
			opts.PurgeProfile,
			time.Now().UTC(),
		)
		if err != nil {
			if strings.Contains(err.Error(), "lifecycle is busy") && busyRetries < 4 {
				busyRetries++
				backoff := time.Duration(1<<uint(busyRetries-1)) * 200 * time.Millisecond
				if sleepErr := sleepCtx(ctx, backoff); sleepErr != nil {
					return IdleExpiryResult{}, sleepErr
				}
				continue
			}
			return result, err
		}
		busyRetries = 0
		if result.Done {
			return result, nil
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return IdleExpiryResult{}, ctx.Err()
		case <-timer.C:
		case <-exited:
			timer.Stop()
			// Recheck at once. Close may still hold the lifecycle lock; the
			// expiry check waits for it and then sees the session gone. A
			// nil channel never fires again.
			exited = nil
		}
	}
}
