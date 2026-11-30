package browser

import (
	"net/url"
	"strings"
	"sync"

	browsercontract "github.com/nstranquist/snapref/contract"
)

// TelemetryRedactor is an optional host-provided scrubber (for example a
// centralized secret redactor) applied to free-text telemetry fields after
// SnapRef's built-in URL and cardinality hygiene.
var (
	telemetryRedactorMu sync.RWMutex
	telemetryRedactor   func(string) string
)

// SetTelemetryRedactor installs (or clears when nil) a host text redactor used
// by SanitizeObserverEvent, SanitizeSnapshotEvent, and SanitizeFinding.
func SetTelemetryRedactor(fn func(string) string) {
	telemetryRedactorMu.Lock()
	telemetryRedactor = fn
	telemetryRedactorMu.Unlock()
}

func applyHostRedactor(v string) string {
	if v == "" {
		return ""
	}
	telemetryRedactorMu.RLock()
	fn := telemetryRedactor
	telemetryRedactorMu.RUnlock()
	if fn != nil {
		return fn(v)
	}
	return v
}

// RedactTelemetryURL strips userinfo, query parameters, and fragments from a
// URL before persisting it to telemetry sinks. Non-URL strings are returned
// scrubbed without query/fragment tails.
func RedactTelemetryURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "data:") {
		if comma := strings.IndexByte(raw, ','); comma > 0 {
			return raw[:comma] + ",[redacted]"
		}
		return "data:[redacted]"
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme == "" && u.Host == "") {
		// Fall back to stripping query/fragment and applying host redactor.
		clean := raw
		if i := strings.IndexAny(clean, "?#"); i >= 0 {
			clean = clean[:i]
		}
		return applyHostRedactor(clean)
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return applyHostRedactor(u.String())
}

var allowedTopLevelTelemetryCommands = map[string]bool{
	"open":           true,
	"close":          true,
	"watchdog.close": true,
	"watch":          true,
	"screenshot":     true,
	"eval":           true,
	"shot":           true,
	"record":         true,
	"list":           true,
	"status":         true,
	"gc":             true,
	"doctor":         true,
	"stats":          true,
	"findings":       true,
	"mcp":            true,
	"script":         true,
	"queue":          true,
	"runtime":        true,
	"self-test":      true,
	"pack":           true,
	"inspect":        true,
	"observe":        true,
}

var allowedExtraExecTelemetryVerbs = map[string]bool{
	"screenshot-current": true,
	"diff":               true,
	"network":            true,
	"scroll":             true,
	"hover":              true,
	"inspect-el":         true,
	"tabs":               true,
	"help":               true,
}

// SanitizeCommandName enforces a bounded, closed command vocabulary for
// telemetry so malformed CLI args or raw JavaScript never leak into command
// cardinality or event logs.
func SanitizeCommandName(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return "unknown"
	}
	if allowedTopLevelTelemetryCommands[command] {
		return command
	}
	if strings.HasPrefix(command, "exec.") {
		verb := strings.TrimPrefix(command, "exec.")
		if _, ok := browsercontract.ByCLIVerb(verb); ok {
			return "exec." + verb
		}
		if allowedExtraExecTelemetryVerbs[verb] {
			return "exec." + verb
		}
		return "exec.unknown"
	}
	if strings.HasPrefix(command, "script:") {
		verb := strings.TrimPrefix(command, "script:")
		if verb == "start" || verb == "end" {
			return command
		}
		if _, ok := browsercontract.ByScript(verb); ok {
			return command
		}
		return "script:unknown"
	}
	if _, ok := browsercontract.ByID(browsercontract.OperationID(command)); ok {
		return command
	}
	return "unknown"
}

const maxTelemetrySelectorLen = 160

// RedactTelemetrySelector keeps selector diagnostics bounded and scrubbed of
// secret literals or giant payloads.
func RedactTelemetrySelector(sel string) string {
	sel = strings.TrimSpace(sel)
	if sel == "" {
		return ""
	}
	if strings.ContainsAny(sel, "\r\n") {
		sel = strings.ReplaceAll(strings.ReplaceAll(sel, "\r", " "), "\n", " ")
	}
	sel = applyHostRedactor(sel)
	if len(sel) > maxTelemetrySelectorLen {
		sel = sel[:maxTelemetrySelectorLen] + "…"
	}
	return sel
}

// SanitizeObserverEvent scrubs sensitive fields and enforces bounded
// cardinality on an ObserverEvent in place before persistence.
func SanitizeObserverEvent(ev *ObserverEvent) {
	if ev == nil {
		return
	}
	if ev.Session != "" && ValidateSessionName(ev.Session) != nil {
		// Prevent URLs or arbitrary caller strings passed as session names
		// from leaking secrets into telemetry.
		ev.Session = "invalid-session"
	}
	if ev.Error != "" {
		ev.Error = applyHostRedactor(ev.Error)
	}
	if ev.Command == nil {
		return
	}
	ev.Command.Command = SanitizeCommandName(ev.Command.Command)
	if ev.Command.Data == nil {
		return
	}
	cleaned := make(map[string]any, len(ev.Command.Data))
	for k, v := range ev.Command.Data {
		switch k {
		case "url", "navigate":
			if s, ok := v.(string); ok {
				cleaned[k] = RedactTelemetryURL(s)
				continue
			}
		case "selector", "wait_for_selector", "filter":
			if s, ok := v.(string); ok {
				cleaned[k] = RedactTelemetrySelector(s)
				continue
			}
		default:
			if s, ok := v.(string); ok {
				cleaned[k] = applyHostRedactor(s)
				continue
			}
		}
		cleaned[k] = v
	}
	ev.Command.Data = cleaned
}

// SanitizeSnapshotEvent scrubs the URL and session fields of a SnapshotEvent.
func SanitizeSnapshotEvent(ev *SnapshotEvent) {
	if ev == nil {
		return
	}
	if ev.Session != "" && ValidateSessionName(ev.Session) != nil {
		ev.Session = "invalid-session"
	}
	ev.URL = RedactTelemetryURL(ev.URL)
}

// SanitizeFinding scrubs URLs and free-text fields in a FindingRecord before
// persistence.
func SanitizeFinding(rec *FindingRecord) {
	if rec == nil {
		return
	}
	rec.URL = RedactTelemetryURL(rec.URL)
	rec.Finding = applyHostRedactor(rec.Finding)
	rec.Action = applyHostRedactor(rec.Action)
	rec.Before = applyHostRedactor(rec.Before)
	rec.After = applyHostRedactor(rec.After)
	rec.Evidence.Console = applyHostRedactor(rec.Evidence.Console)
	rec.Evidence.Selector = RedactTelemetrySelector(rec.Evidence.Selector)
}
