package browser

import (
	"errors"
	"github.com/chromedp/cdproto/runtime"
)

// JavaScriptEvalError marks a caller expression that threw. Page text is never
// used to decide its class or its safe telemetry reason.
type JavaScriptEvalError struct{ Cause error }

func (e *JavaScriptEvalError) Error() string { return "JavaScript evaluation: " + e.Cause.Error() }
func (e *JavaScriptEvalError) Unwrap() error { return e.Cause }

// SelectOptionError marks a failed selection in the browser. Transport and
// deadline errors retain their original type.
type SelectOptionError struct{ Cause error }

func (e *SelectOptionError) Error() string { return "select option: " + e.Cause.Error() }
func (e *SelectOptionError) Unwrap() error { return e.Cause }

func selectionError(err error) error {
	var exception *runtime.ExceptionDetails
	if errors.As(err, &exception) {
		return &SelectOptionError{Cause: err}
	}
	return err
}

// SessionAlreadyOpenError marks an open attempt for a session name that is
// already running.
type SessionAlreadyOpenError struct {
	Session string
	PID     int
	Port    int
	Message string
}

func (e *SessionAlreadyOpenError) Error() string { return e.Message }

// ErrorReason returns a bounded code; it never includes JavaScript, URLs,
// selectors, stderr, or page-provided exception text.
func ErrorReason(err error) string {
	if err == nil {
		return ""
	}
	var actErr *ActionabilityError
	if errors.As(err, &actErr) {
		return actionabilityReasonCode(actErr.Precondition)
	}
	var actVal ActionabilityError
	if errors.As(err, &actVal) {
		return actionabilityReasonCode(actVal.Precondition)
	}
	var eval *JavaScriptEvalError
	if errors.As(err, &eval) {
		return "javascript_exception"
	}
	var selection *SelectOptionError
	if errors.As(err, &selection) {
		return "select_option_failed"
	}
	// A command against a session that is not open is still caller usage, but
	// it is a different mistake from a malformed argument: the fix is to open
	// (or reopen) the session, not to change the call.
	var missing *SessionMissingError
	if errors.As(err, &missing) {
		return "session_not_open"
	}
	var alreadyOpen *SessionAlreadyOpenError
	if errors.As(err, &alreadyOpen) {
		return "session_already_open"
	}
	var runtime *RuntimeMissingError
	if errors.As(err, &runtime) {
		return "runtime_missing"
	}
	return ErrorClassReason(ClassifyError(err))
}

func actionabilityReasonCode(precondition string) string {
	switch precondition {
	case "selector_valid", "present", "visible", "enabled", "unoccluded", "stable", "in_view", "document_ready":
		return "actionability_" + precondition
	case "cdp_eval":
		return "transport_failed"
	default:
		return "selector_failed"
	}
}

func ErrorClassReason(class ErrorClass) string {
	switch class {
	case ErrorClassUsage:
		return "invalid_input"
	case ErrorClassPolicy:
		return "policy_denied"
	case ErrorClassCapacity:
		return "capacity_unavailable"
	case ErrorClassAssertion:
		return "gate_not_satisfied"
	case ErrorClassSelector:
		return "selector_failed"
	case ErrorClassTransport:
		return "transport_failed"
	case ErrorClassTimeout:
		return "deadline_exceeded"
	case ErrorClassProduct:
		return "product_failed"
	case ErrorClassInternal:
		return "command_failure"
	default:
		return ""
	}
}
