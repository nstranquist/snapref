package browser

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// SessionClose says how a session that is gone was closed, as recorded in the
// command event log.
type SessionClose struct {
	At time.Time
	// Command is "watchdog.close" when the idle lease expired, or "close"
	// when a caller closed the session.
	Command     string
	IdleTimeout string // the lease that expired (watchdog.close only)
	Reason      string // the watchdog's IdleExpiryReason (watchdog.close only)
}

// IdleExpired reports whether the idle watchdog closed the session.
func (c SessionClose) IdleExpired() bool { return c.Command == "watchdog.close" }

// SessionOpenCommand is the command that opens a session, quoted in
// missing-session errors. A host CLI that embeds this package sets its own.
var SessionOpenCommand = "snapref open"

// sessionCloseScanBytes bounds the tail of the live command log that
// LastSessionClose reads. It runs only on a missing-session failure path.
const sessionCloseScanBytes = 1 << 20

// LastSessionClose returns the newest close of session across the command log
// (or durable TelemetryStore), including rotated archives when the live log has
// rolled over. A later open means the close does not explain why the session is
// gone, so ok is false.
func LastSessionClose(session string) (SessionClose, bool) {
	if store := activeTelemetryStore(); store != nil {
		if c, ok, err := store.LastSessionClose(session); err == nil {
			return c, ok
		}
	}
	path, err := CommandEventLogPath()
	if err != nil {
		return SessionClose{}, false
	}
	files := jsonlFamily(path)
	if len(files) == 0 {
		return SessionClose{}, false
	}
	// Scan newest file first (live file is last in jsonlFamily), falling back
	// through rotated archives until we find the latest lifecycle event for
	// session. Bound total archive scan to at most 8 files so failure paths
	// stay fast.
	checked := 0
	for i := len(files) - 1; i >= 0 && checked < 8; i-- {
		checked++
		var last *ObserverEvent
		_ = forEachJSONLLine(files[i], func(line []byte) error {
			if !bytes.Contains(line, []byte(`"session":`)) {
				return nil
			}
			var ev ObserverEvent
			if json.Unmarshal(line, &ev) != nil || ev.Session != session || ev.Command == nil {
				return nil
			}
			switch ev.Command.Command {
			case "open", "close", "watchdog.close":
				copied := ev
				last = &copied
			}
			return nil
		})
		if last != nil {
			if last.Command.Command == "open" {
				return SessionClose{}, false
			}
			c := SessionClose{At: last.Timestamp, Command: last.Command.Command}
			if v, ok := last.Command.Data["idle_timeout"].(string); ok {
				c.IdleTimeout = v
			}
			if v, ok := last.Command.Data["reason"].(string); ok {
				c.Reason = v
			}
			return c, true
		}
	}
	return SessionClose{}, false
}

// SessionMissingError is a request for a session that is not open. It is the
// caller's input (class usage), whatever its text says.
type SessionMissingError struct {
	Session string
	msg     string
	cause   error
}

func (e *SessionMissingError) Error() string { return e.msg }
func (e *SessionMissingError) Unwrap() error { return e.cause }

// MissingSessionError explains why session cannot be used and how to get it
// back. cause is the LoadSession error, or nil when the record exists but the
// browser process is gone.
func MissingSessionError(session, openCommand string, cause error) error {
	reopen := fmt.Sprintf("%s %s", openCommand, session)
	e := &SessionMissingError{Session: session, cause: cause}
	if c, ok := LastSessionClose(session); ok {
		at := c.At.UTC().Format("15:04:05Z")
		if c.IdleExpired() {
			e.msg = fmt.Sprintf("no such session %q: it closed at %s after %s idle (idle lease expired). Reopen: %s (--idle-timeout <duration> or --keep-alive keeps a long run open)", session, at, c.IdleTimeout, reopen)
		} else {
			e.msg = fmt.Sprintf("no such session %q: it was closed at %s. Reopen: %s", session, at, reopen)
		}
		return e
	}
	switch {
	case cause == nil:
		e.msg = fmt.Sprintf("no such session %q: its browser is not running. Reopen: %s", session, reopen)
	case errors.Is(cause, os.ErrNotExist):
		e.msg = fmt.Sprintf("no such session %q. Open it: %s", session, reopen)
	default:
		e.msg = fmt.Sprintf("no such session %q: %v", session, cause)
	}
	return e
}
