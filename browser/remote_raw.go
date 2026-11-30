package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/cdproto"
	"github.com/chromedp/chromedp/remote"
	"github.com/go-json-experiment/json/jsontext"
)

// Raw-CDP session operations connect directly to a target's websocket and
// release only that connection. They share remoteCtx's ownership rule: an
// operation does not own the persistent page. Eval, navigation and current-page
// screenshots use this path without creating a chromedp target context.

// cdpTransport is the subset of chromedp's dialed connection we use.
type cdpTransport interface {
	Write(context.Context, *cdproto.Message) error
	Read(context.Context, *cdproto.Message) error
}

// dialFirstPage opens a raw CDP connection to the session's first page target
// and re-applies the session's persisted device emulation, which Chrome drops
// whenever a previous connection closed. While a live holder serves the spec
// it applies nothing: closing a connection that set an override would clear
// the holder's override too.
func dialFirstPage(ctx context.Context, s *Session) (interface {
	cdpTransport
	Close() error
}, error) {
	conn, err := dialFirstPageNoEmulation(ctx, s)
	if err != nil {
		return nil, err
	}
	if s != nil && s.Emulation != nil && !holderServes(s) {
		if err := applyEmulationOnConn(ctx, conn, s.Emulation); err != nil {
			conn.Close()
			return nil, fmt.Errorf("re-apply session viewport %s: %w", s.Emulation, err)
		}
	}
	return conn, nil
}

// dialFirstPageNoEmulation is dialFirstPage without the emulation re-apply,
// for lifecycle calls (Browser.close) where page layout is irrelevant.
func dialFirstPageNoEmulation(ctx context.Context, s *Session) (interface {
	cdpTransport
	Close() error
}, error) {
	if err := checkSessionForegroundPolicy(s); err != nil {
		return nil, err
	}
	wsURL, ok := firstPageWebSocketURLContext(ctx, s.Port)
	if !ok {
		if _, ensured := ensurePageTargetID(ctx, s.Port); ensured {
			wsURL, ok = waitForPageWebSocketURL(ctx, s.Port, time.Second)
		}
		if !ok {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, errors.New("no page target on session — open or navigate first")
		}
	}
	conn, err := remote.DialContext(ctx, wsURL)
	if err != nil {
		return nil, fmt.Errorf("dial page websocket: %w", err)
	}
	return conn, nil
}

// cdpCall sends one CDP command and returns its result, draining interleaved
// events/other responses until the matching id arrives.
func cdpCall(ctx context.Context, t cdpTransport, id int64, method string, params map[string]any) (json.RawMessage, error) {
	var pb []byte
	if params != nil {
		pb, _ = json.Marshal(params)
	}
	msg := &cdproto.Message{ID: id, Method: cdproto.MethodType(method), Params: jsontext.Value(pb)}
	if err := t.Write(ctx, msg); err != nil {
		return nil, fmt.Errorf("send %s: %w", method, err)
	}
	for {
		in := new(cdproto.Message)
		if err := t.Read(ctx, in); err != nil {
			return nil, fmt.Errorf("read %s response: %w", method, err)
		}
		if in.ID != id {
			continue
		}
		if in.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, in.Error.Message)
		}
		return json.RawMessage(in.Result), nil
	}
}

// rawEvalValue runs a JS expression in the session's page (navigating first when
// url is non-empty) and returns the JSON value of the result. A returned
// Promise is awaited.
func rawEvalValue(ctx context.Context, s *Session, url, js string, timeout time.Duration) (json.RawMessage, error) {
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := dialFirstPage(cctx, s)
	if err != nil {
		return nil, err
	}
	stopClose := context.AfterFunc(cctx, func() { _ = conn.Close() })
	defer func() {
		stopClose()
		_ = conn.Close()
	}()

	var id int64
	next := func() int64 { id++; return id }

	if url != "" {
		if err := rawNavigateOnConn(cctx, conn, next, url, NavigateOptions{}, timeout); err != nil {
			return nil, err
		}
	}

	res, err := cdpCall(cctx, conn, next(), "Runtime.evaluate", map[string]any{
		"expression":    js,
		"returnByValue": true,
		"awaitPromise":  true,
		"userGesture":   true,
	})
	if err != nil {
		return nil, err
	}
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return nil, fmt.Errorf("decode eval result: %w", err)
	}
	if r.ExceptionDetails != nil {
		msg := r.ExceptionDetails.Text
		if r.ExceptionDetails.Exception != nil && r.ExceptionDetails.Exception.Description != "" {
			msg = r.ExceptionDetails.Exception.Description
		}
		return nil, &JavaScriptEvalError{Cause: fmt.Errorf("eval threw: %s", msg)}
	}
	return r.Result.Value, nil
}

// rawEvalInto runs rawEvalValue and decodes the JSON value into out.
func rawEvalInto(ctx context.Context, s *Session, url, js string, out any, timeout time.Duration) error {
	val, err := rawEvalValue(ctx, s, url, js, timeout)
	if err != nil {
		return err
	}
	if out == nil || len(val) == 0 {
		return nil // no value (undefined) — leave out at zero
	}
	return json.Unmarshal(val, out)
}

// rawEvalIntoTarget evaluates against an existing target selected by type and
// URL prefix through its own websocket. Releasing this connection preserves
// extension pages and service workers across multiple acceptance steps.
func rawEvalIntoTarget(ctx context.Context, s *Session, targetType, targetURLPrefix, js string, out any, timeout time.Duration) error {
	if err := checkSessionForegroundPolicy(s); err != nil {
		return err
	}
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	entries, ok := fetchTargetListContext(cctx, s.Port)
	if !ok {
		if err := cctx.Err(); err != nil {
			return err
		}
		return fmt.Errorf("list CDP targets on port %d", s.Port)
	}
	wsURL := ""
	for _, entry := range entries {
		if targetType != "" && entry.Type != targetType {
			continue
		}
		if strings.HasPrefix(entry.URL, targetURLPrefix) && entry.WebSocketDebuggerURL != "" {
			if err := validateCDPWebSocketURL(entry.WebSocketDebuggerURL, s.Port, "/devtools/"); err != nil {
				return fmt.Errorf("invalid target websocket: %w", err)
			}
			wsURL = entry.WebSocketDebuggerURL
			break
		}
	}
	if wsURL == "" {
		return fmt.Errorf("no %s target with URL prefix %q", targetType, targetURLPrefix)
	}
	conn, err := remote.DialContext(cctx, wsURL)
	if err != nil {
		return fmt.Errorf("dial target websocket: %w", err)
	}
	stopClose := context.AfterFunc(cctx, func() { _ = conn.Close() })
	defer func() {
		stopClose()
		_ = conn.Close()
	}()

	res, err := cdpCall(cctx, conn, 1, "Runtime.evaluate", map[string]any{
		"expression": js, "returnByValue": true, "awaitPromise": true, "userGesture": true,
	})
	if err != nil {
		return err
	}
	var result struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(res, &result); err != nil {
		return fmt.Errorf("decode target eval result: %w", err)
	}
	if result.ExceptionDetails != nil {
		msg := result.ExceptionDetails.Text
		if result.ExceptionDetails.Exception != nil && result.ExceptionDetails.Exception.Description != "" {
			msg = result.ExceptionDetails.Exception.Description
		}
		return &JavaScriptEvalError{Cause: fmt.Errorf("target eval threw: %s", msg)}
	}
	if out == nil || len(result.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(result.Result.Value, out)
}

// rawNavigate navigates the session's page and waits for body, via raw CDP.
func rawNavigate(ctx context.Context, s *Session, url string, timeout time.Duration, opts ...NavigateOptions) error {
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	var navOpts NavigateOptions
	if len(opts) > 0 {
		navOpts = opts[0]
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := dialFirstPage(cctx, s)
	if err != nil {
		return err
	}
	stopClose := context.AfterFunc(cctx, func() { _ = conn.Close() })
	defer func() {
		stopClose()
		_ = conn.Close()
	}()
	var id int64
	next := func() int64 { id++; return id }
	return rawNavigateOnConn(cctx, conn, next, url, navOpts, timeout)
}

func rawNavigateOnConn(ctx context.Context, conn cdpTransport, next func() int64, url string, opts NavigateOptions, timeout time.Duration) error {
	if opts.BypassCache {
		if _, err := cdpCall(ctx, conn, next(), "Network.enable", nil); err != nil {
			return err
		}
		if _, err := cdpCall(ctx, conn, next(), "Network.setCacheDisabled", map[string]any{"cacheDisabled": true}); err != nil {
			return err
		}
		defer func() {
			_, _ = cdpCall(ctx, conn, next(), "Network.setCacheDisabled", map[string]any{"cacheDisabled": false})
		}()
	}
	if url != "" {
		if _, err := cdpCall(ctx, conn, next(), "Page.navigate", map[string]any{"url": url}); err != nil {
			return err
		}
	}
	if err := waitForDocumentReady(ctx, conn, next, timeout); err != nil {
		return err
	}
	if opts.Reload {
		if _, err := cdpCall(ctx, conn, next(), "Page.reload", map[string]any{"ignoreCache": opts.BypassCache}); err != nil {
			return err
		}
		if err := waitForDocumentReady(ctx, conn, next, timeout); err != nil {
			return err
		}
	}
	return nil
}

func waitForDocumentReady(ctx context.Context, conn cdpTransport, next func() int64, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	last := error(nil)
	for time.Now().Before(deadline) {
		res, err := cdpCall(ctx, conn, next(), "Runtime.evaluate", map[string]any{
			"expression": "document.readyState", "returnByValue": true,
		})
		if err == nil {
			var r struct {
				Result struct {
					Value string `json:"value"`
				} `json:"result"`
			}
			if json.Unmarshal(res, &r) == nil && (r.Result.Value == "interactive" || r.Result.Value == "complete") {
				return nil
			}
		} else {
			last = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	if last != nil {
		return fmt.Errorf("document not ready within %s: %w", timeout, last)
	}
	return fmt.Errorf("document not ready within %s", timeout)
}
