package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/cdproto"
)

// NetworkCaptureOptions configures a CDP Network.* capture over an open
// session, mirroring ConsoleCaptureOptions without requiring page JS hooks.
type NetworkCaptureOptions struct {
	Navigate      string        `json:"navigate,omitempty"`
	Reload        bool          `json:"reload,omitempty"`
	Eval          string        `json:"eval,omitempty"`
	Duration      time.Duration `json:"duration,omitempty"`       // settle window (default 1.5s)
	FailOnStatus  int           `json:"fail_on_status,omitempty"` // e.g. 400 fails on any 4xx/5xx or failed request
	ResourceTypes []string      `json:"resource_types,omitempty"` // optional filter: XHR, Fetch, Document, Script, ...
	URLFilter     string        `json:"url_filter,omitempty"`     // case-insensitive substring match
	Timeout       time.Duration `json:"timeout,omitempty"`
}

// NetworkEntry summarizes one HTTP/network request observed via CDP.
type NetworkEntry struct {
	RequestID    string `json:"request_id"`
	Method       string `json:"method"`
	URL          string `json:"url"`
	ResourceType string `json:"resource_type,omitempty"`
	Status       int    `json:"status,omitempty"`
	StatusText   string `json:"status_text,omitempty"`
	MIMEType     string `json:"mime_type,omitempty"`
	OK           bool   `json:"ok"`
	Failed       bool   `json:"failed,omitempty"`
	ErrorText    string `json:"error_text,omitempty"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
	EncodedBytes int64  `json:"encoded_bytes,omitempty"`
}

// NetworkCaptureResult is the structured output of RemoteNetworkCapture.
type NetworkCaptureResult struct {
	Count     int            `json:"count"`
	Failed    int            `json:"failed"`
	Status4xx int            `json:"status_4xx"`
	Status5xx int            `json:"status_5xx"`
	Entries   []NetworkEntry `json:"entries"`
}

// NetworkStatusGateError marks a --fail-on-status / FailOnStatus assertion
// failure (page/API defect, ErrorClassAssertion).
type NetworkStatusGateError struct {
	Threshold int
	Failed    int
	Status4xx int
	Status5xx int
}

func (e *NetworkStatusGateError) Error() string {
	return fmt.Sprintf("assertion failed: network captured %d failed, %d 4xx, %d 5xx (threshold >=%d)", e.Failed, e.Status4xx, e.Status5xx, e.Threshold)
}

// RemoteNetworkCapture listens on CDP Network.* events while optionally
// navigating, reloading, or evaluating an interaction, then returns structured
// request/response summaries.
func RemoteNetworkCapture(ctx context.Context, s *Session, opts NetworkCaptureOptions) (*NetworkCaptureResult, error) {
	if opts.Navigate != "" && opts.Reload {
		return nil, errors.New("network: --navigate and --reload are mutually exclusive")
	}
	if opts.Duration <= 0 {
		opts.Duration = 1500 * time.Millisecond
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = opts.Duration + 30*time.Second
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

	if _, err := cdpCall(cctx, conn, next(), "Network.enable", nil); err != nil {
		return nil, err
	}
	if _, err := cdpCall(cctx, conn, next(), "Page.enable", nil); err != nil {
		return nil, err
	}

	type trackedReq struct {
		entry   NetworkEntry
		startTS float64
		order   int
	}
	tracked := map[string]*trackedReq{}
	orderSeq := 0

	handleEvent := func(msg *cdproto.Message) {
		switch string(msg.Method) {
		case "Network.requestWillBeSent":
			var p struct {
				RequestID string  `json:"requestId"`
				Timestamp float64 `json:"timestamp"`
				Type      string  `json:"type"`
				Request   struct {
					URL    string `json:"url"`
					Method string `json:"method"`
				} `json:"request"`
			}
			if json.Unmarshal(msg.Params, &p) == nil && p.RequestID != "" {
				if existing, ok := tracked[p.RequestID]; ok {
					existing.entry.URL = p.Request.URL
					existing.entry.Method = p.Request.Method
					if p.Type != "" {
						existing.entry.ResourceType = p.Type
					}
					return
				}
				orderSeq++
				tracked[p.RequestID] = &trackedReq{
					startTS: p.Timestamp,
					order:   orderSeq,
					entry: NetworkEntry{
						RequestID:    p.RequestID,
						Method:       p.Request.Method,
						URL:          p.Request.URL,
						ResourceType: p.Type,
						OK:           true,
					},
				}
			}
		case "Network.responseReceived":
			var p struct {
				RequestID string  `json:"requestId"`
				Timestamp float64 `json:"timestamp"`
				Type      string  `json:"type"`
				Response  struct {
					URL        string `json:"url"`
					Status     int    `json:"status"`
					StatusText string `json:"statusText"`
					MIMEType   string `json:"mimeType"`
				} `json:"response"`
			}
			if json.Unmarshal(msg.Params, &p) == nil && p.RequestID != "" {
				tr, ok := tracked[p.RequestID]
				if !ok {
					orderSeq++
					tr = &trackedReq{
						startTS: p.Timestamp,
						order:   orderSeq,
						entry: NetworkEntry{
							RequestID:    p.RequestID,
							URL:          p.Response.URL,
							ResourceType: p.Type,
						},
					}
					tracked[p.RequestID] = tr
				}
				tr.entry.Status = p.Response.Status
				tr.entry.StatusText = p.Response.StatusText
				tr.entry.MIMEType = p.Response.MIMEType
				if p.Type != "" && tr.entry.ResourceType == "" {
					tr.entry.ResourceType = p.Type
				}
				tr.entry.OK = p.Response.Status > 0 && p.Response.Status < 400
				if tr.startTS > 0 && p.Timestamp >= tr.startTS {
					tr.entry.DurationMS = int64((p.Timestamp - tr.startTS) * 1000)
				}
			}
		case "Network.loadingFinished":
			var p struct {
				RequestID         string  `json:"requestId"`
				Timestamp         float64 `json:"timestamp"`
				EncodedDataLength float64 `json:"encodedDataLength"`
			}
			if json.Unmarshal(msg.Params, &p) == nil {
				if tr, ok := tracked[p.RequestID]; ok {
					tr.entry.EncodedBytes = int64(p.EncodedDataLength)
					if tr.startTS > 0 && p.Timestamp >= tr.startTS {
						tr.entry.DurationMS = int64((p.Timestamp - tr.startTS) * 1000)
					}
				}
			}
		case "Network.loadingFailed":
			var p struct {
				RequestID string  `json:"requestId"`
				Timestamp float64 `json:"timestamp"`
				ErrorText string  `json:"errorText"`
				Canceled  bool    `json:"canceled"`
			}
			if json.Unmarshal(msg.Params, &p) == nil {
				if tr, ok := tracked[p.RequestID]; ok {
					tr.entry.Failed = true
					tr.entry.OK = false
					tr.entry.ErrorText = p.ErrorText
					if tr.startTS > 0 && p.Timestamp >= tr.startTS {
						tr.entry.DurationMS = int64((p.Timestamp - tr.startTS) * 1000)
					}
				}
			}
		}
	}

	callAndCollect := func(method string, params map[string]any) (json.RawMessage, error) {
		reqID := next()
		var pb []byte
		if params != nil {
			pb, _ = json.Marshal(params)
		}
		if err := conn.Write(cctx, &cdproto.Message{ID: reqID, Method: cdproto.MethodType(method), Params: pb}); err != nil {
			return nil, fmt.Errorf("send %s: %w", method, err)
		}
		for {
			in := new(cdproto.Message)
			if err := conn.Read(cctx, in); err != nil {
				return nil, fmt.Errorf("read %s response: %w", method, err)
			}
			if in.ID == 0 {
				handleEvent(in)
				continue
			}
			if in.ID != reqID {
				continue
			}
			if in.Error != nil {
				return nil, fmt.Errorf("%s: %s", method, in.Error.Message)
			}
			return json.RawMessage(in.Result), nil
		}
	}

	if opts.Navigate != "" {
		if _, err := callAndCollect("Page.navigate", map[string]any{"url": opts.Navigate}); err != nil {
			return nil, err
		}
	} else if opts.Reload {
		if _, err := callAndCollect("Page.reload", map[string]any{}); err != nil {
			return nil, err
		}
	}
	if opts.Eval != "" {
		if opts.Navigate != "" || opts.Reload {
			// Give the navigated page a short window before running the interaction.
			if err := sleepCtx(cctx, 300*time.Millisecond); err != nil {
				return nil, err
			}
		}
		res, err := callAndCollect("Runtime.evaluate", map[string]any{
			"expression":    opts.Eval,
			"returnByValue": true,
			"awaitPromise":  true,
			"userGesture":   true,
		})
		if err != nil {
			return nil, err
		}
		var r struct {
			ExceptionDetails *struct {
				Text string `json:"text"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(res, &r) == nil && r.ExceptionDetails != nil {
			return nil, &JavaScriptEvalError{Cause: fmt.Errorf("network eval threw: %s", r.ExceptionDetails.Text)}
		}
	}

	// Listen for opts.Duration using a bounded reader goroutine.
	listenCtx, listenCancel := context.WithTimeout(cctx, opts.Duration)
	defer listenCancel()
	stopListenClose := context.AfterFunc(listenCtx, func() { _ = conn.Close() })
	defer stopListenClose()

	for {
		in := new(cdproto.Message)
		if err := conn.Read(listenCtx, in); err != nil {
			break
		}
		if in.ID == 0 {
			handleEvent(in)
		}
	}

	// Build filtered, deterministically ordered result.
	wantTypes := map[string]bool{}
	for _, rt := range opts.ResourceTypes {
		if t := strings.ToLower(strings.TrimSpace(rt)); t != "" {
			wantTypes[t] = true
		}
	}
	urlFilter := strings.ToLower(strings.TrimSpace(opts.URLFilter))

	ordered := make([]*trackedReq, 0, len(tracked))
	for _, tr := range tracked {
		ordered = append(ordered, tr)
	}
	for i := 0; i < len(ordered); i++ {
		for j := i + 1; j < len(ordered); j++ {
			if ordered[j].order < ordered[i].order {
				ordered[i], ordered[j] = ordered[j], ordered[i]
			}
		}
	}

	out := &NetworkCaptureResult{Entries: []NetworkEntry{}}
	for _, tr := range ordered {
		e := tr.entry
		if len(wantTypes) > 0 && !wantTypes[strings.ToLower(e.ResourceType)] {
			continue
		}
		if urlFilter != "" && !strings.Contains(strings.ToLower(e.URL), urlFilter) {
			continue
		}
		out.Entries = append(out.Entries, e)
		out.Count++
		if e.Failed {
			out.Failed++
		}
		if e.Status >= 400 && e.Status < 500 {
			out.Status4xx++
		}
		if e.Status >= 500 {
			out.Status5xx++
		}
	}

	if opts.FailOnStatus > 0 {
		bad := out.Failed
		for _, e := range out.Entries {
			if e.Status >= opts.FailOnStatus {
				bad++
			}
		}
		if bad > 0 {
			return out, &NetworkStatusGateError{
				Threshold: opts.FailOnStatus,
				Failed:    out.Failed,
				Status4xx: out.Status4xx,
				Status5xx: out.Status5xx,
			}
		}
	}
	return out, nil
}
