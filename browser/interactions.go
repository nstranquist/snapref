package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ScrollOptions configures a typed scroll operation.
type ScrollOptions struct {
	Selector  string        // optional container or target element to scroll into view
	Direction string        // up | down | left | right | top | bottom
	DeltaX    int           // explicit horizontal delta in CSS px
	DeltaY    int           // explicit vertical delta in CSS px
	Timeout   time.Duration // default 30s
}

// ScrollResult reports the post-scroll viewport/container position.
type ScrollResult struct {
	ScrollX      float64 `json:"scroll_x"`
	ScrollY      float64 `json:"scroll_y"`
	ScrollWidth  float64 `json:"scroll_width"`
	ScrollHeight float64 `json:"scroll_height"`
}

// RemoteScroll scrolls the page or a resolved target element without requiring
// ad-hoc eval calls.
func RemoteScroll(ctx context.Context, s *Session, opts ScrollOptions) (*ScrollResult, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	dir := strings.ToLower(strings.TrimSpace(opts.Direction))
	dx, dy := opts.DeltaX, opts.DeltaY
	if dx == 0 && dy == 0 {
		switch dir {
		case "", "down":
			dy = 600
		case "up":
			dy = -600
		case "right":
			dx = 400
		case "left":
			dx = -400
		case "top", "bottom":
		default:
			return nil, fmt.Errorf("invalid scroll direction %q (want up|down|left|right|top|bottom)", opts.Direction)
		}
	}
	var js string
	if strings.TrimSpace(opts.Selector) != "" {
		expr, _, err := targetElementExpression(opts.Selector)
		if err != nil {
			return nil, err
		}
		dirJSON, _ := json.Marshal(dir)
		js = fmt.Sprintf(`(() => {
  const el = %s;
  if (!el) return {__err: "selector matched no element"};
  const dir = %s;
  if (dir === "" && %d === 0 && %d === 0) {
    el.scrollIntoView({block: "center", inline: "center", behavior: "instant"});
  } else if (dir === "top") {
    el.scrollTop = 0;
  } else if (dir === "bottom") {
    el.scrollTop = el.scrollHeight;
  } else {
    el.scrollBy({left: %d, top: %d, behavior: "instant"});
  }
  return {scroll_x: el.scrollLeft || window.scrollX || 0, scroll_y: el.scrollTop || window.scrollY || 0, scroll_width: el.scrollWidth || document.documentElement.scrollWidth, scroll_height: el.scrollHeight || document.documentElement.scrollHeight};
})()`, expr, string(dirJSON), opts.DeltaX, opts.DeltaY, dx, dy)
	} else {
		dirJSON, _ := json.Marshal(dir)
		js = fmt.Sprintf(`(() => {
  const dir = %s;
  if (dir === "top") {
    window.scrollTo({left: 0, top: 0, behavior: "instant"});
  } else if (dir === "bottom") {
    window.scrollTo({left: 0, top: document.documentElement.scrollHeight, behavior: "instant"});
  } else {
    window.scrollBy({left: %d, top: %d, behavior: "instant"});
  }
  return {scroll_x: window.scrollX || 0, scroll_y: window.scrollY || 0, scroll_width: document.documentElement.scrollWidth, scroll_height: document.documentElement.scrollHeight};
})()`, string(dirJSON), dx, dy)
	}
	var raw struct {
		Err          string  `json:"__err"`
		ScrollX      float64 `json:"scroll_x"`
		ScrollY      float64 `json:"scroll_y"`
		ScrollWidth  float64 `json:"scroll_width"`
		ScrollHeight float64 `json:"scroll_height"`
	}
	if err := rawEvalInto(ctx, s, "", js, &raw, opts.Timeout); err != nil {
		return nil, err
	}
	if raw.Err != "" {
		return nil, &ActionabilityError{Action: "scroll", Selector: opts.Selector, Precondition: "present", Reason: raw.Err}
	}
	return &ScrollResult{
		ScrollX:      raw.ScrollX,
		ScrollY:      raw.ScrollY,
		ScrollWidth:  raw.ScrollWidth,
		ScrollHeight: raw.ScrollHeight,
	}, nil
}

// RemoteHover scrolls a target element into view and moves the CDP pointer to
// its center so :hover styles, tooltips, and hover menus open reliably.
func RemoteHover(ctx context.Context, s *Session, selector string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	expr, _, err := targetElementExpression(selector)
	if err != nil {
		return err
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

	probeJS := fmt.Sprintf(`(() => {
  const el = %s;
  if (!el) return {ok: false, reason: "selector matched no element"};
  el.scrollIntoView({block: "center", inline: "center", behavior: "instant"});
  const r = el.getBoundingClientRect();
  if (r.width <= 0 || r.height <= 0) return {ok: false, reason: "element has zero size"};
  return {ok: true, x: r.left + r.width / 2, y: r.top + r.height / 2};
})()`, expr)
	res, err := cdpCall(cctx, conn, next(), "Runtime.evaluate", map[string]any{
		"expression":    probeJS,
		"returnByValue": true,
	})
	if err != nil {
		return err
	}
	var evalOut struct {
		Result struct {
			Value struct {
				OK     bool    `json:"ok"`
				Reason string  `json:"reason"`
				X      float64 `json:"x"`
				Y      float64 `json:"y"`
			} `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(res, &evalOut); err != nil {
		return fmt.Errorf("decode hover geometry: %w", err)
	}
	if !evalOut.Result.Value.OK {
		return &ActionabilityError{Action: "hover", Selector: selector, Precondition: "visible", Reason: evalOut.Result.Value.Reason}
	}
	_, err = cdpCall(cctx, conn, next(), "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved",
		"x":    evalOut.Result.Value.X,
		"y":    evalOut.Result.Value.Y,
	})
	return err
}

// RemotePressWithModifiers focuses an optional selector and dispatches a key or
// modifier chord (e.g. "Cmd+K", "Ctrl+Shift+P", "Shift+Tab", "Alt+Enter") via
// CDP Input.dispatchKeyEvent. When selector is empty and keyCombo has no "+"
// modifiers, it delegates to RemotePress for backward compatibility.
func RemotePressWithModifiers(ctx context.Context, s *Session, selector, keyCombo string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	keyCombo = strings.TrimSpace(keyCombo)
	if keyCombo == "" {
		return errors.New("press: key is required")
	}
	if selector == "" && !strings.Contains(keyCombo, "+") {
		return RemotePress(ctx, s, keyCombo, timeout)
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

	if selector != "" {
		expr, _, err := targetElementExpression(selector)
		if err != nil {
			return err
		}
		focusJS := fmt.Sprintf(`(() => { const el = %s; if (!el) return false; el.focus(); return true; })()`, expr)
		res, err := cdpCall(cctx, conn, next(), "Runtime.evaluate", map[string]any{
			"expression":    focusJS,
			"returnByValue": true,
		})
		if err != nil {
			return err
		}
		var focused struct {
			Result struct {
				Value bool `json:"value"`
			} `json:"result"`
		}
		if json.Unmarshal(res, &focused) != nil || !focused.Result.Value {
			return &ActionabilityError{Action: "press", Selector: selector, Precondition: "present", Reason: "selector matched no element"}
		}
	}

	modifiers, mainKey := parseKeyChord(keyCombo)
	if mainKey == "" {
		return fmt.Errorf("press: invalid key chord %q", keyCombo)
	}
	keyDef := resolveCDPKey(mainKey)
	downParams := map[string]any{
		"type":                  "keyDown",
		"modifiers":             modifiers,
		"key":                   keyDef.Key,
		"code":                  keyDef.Code,
		"windowsVirtualKeyCode": keyDef.KeyCode,
	}
	if keyDef.Text != "" && (modifiers&(2|4)) == 0 {
		downParams["text"] = keyDef.Text
	}
	if _, err := cdpCall(cctx, conn, next(), "Input.dispatchKeyEvent", downParams); err != nil {
		return err
	}
	upParams := map[string]any{
		"type":                  "keyUp",
		"modifiers":             modifiers,
		"key":                   keyDef.Key,
		"code":                  keyDef.Code,
		"windowsVirtualKeyCode": keyDef.KeyCode,
	}
	_, err = cdpCall(cctx, conn, next(), "Input.dispatchKeyEvent", upParams)
	return err
}

func parseKeyChord(combo string) (modifiers int, mainKey string) {
	parts := strings.Split(combo, "+")
	if len(parts) == 1 {
		return 0, strings.TrimSpace(parts[0])
	}
	for _, raw := range parts[:len(parts)-1] {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "alt", "option", "opt":
			modifiers |= 1
		case "ctrl", "control":
			modifiers |= 2
		case "meta", "cmd", "command", "super":
			modifiers |= 4
		case "shift":
			modifiers |= 8
		}
	}
	return modifiers, strings.TrimSpace(parts[len(parts)-1])
}

type cdpKeyDef struct {
	Key     string
	Code    string
	Text    string
	KeyCode int
}

func resolveCDPKey(k string) cdpKeyDef {
	switch strings.ToLower(k) {
	case "enter", "return":
		return cdpKeyDef{Key: "Enter", Code: "Enter", Text: "\r", KeyCode: 13}
	case "tab":
		return cdpKeyDef{Key: "Tab", Code: "Tab", KeyCode: 9}
	case "escape", "esc":
		return cdpKeyDef{Key: "Escape", Code: "Escape", KeyCode: 27}
	case "backspace":
		return cdpKeyDef{Key: "Backspace", Code: "Backspace", KeyCode: 8}
	case "delete":
		return cdpKeyDef{Key: "Delete", Code: "Delete", KeyCode: 46}
	case "space", " ":
		return cdpKeyDef{Key: " ", Code: "Space", Text: " ", KeyCode: 32}
	case "arrowup", "up":
		return cdpKeyDef{Key: "ArrowUp", Code: "ArrowUp", KeyCode: 38}
	case "arrowdown", "down":
		return cdpKeyDef{Key: "ArrowDown", Code: "ArrowDown", KeyCode: 40}
	case "arrowleft", "left":
		return cdpKeyDef{Key: "ArrowLeft", Code: "ArrowLeft", KeyCode: 37}
	case "arrowright", "right":
		return cdpKeyDef{Key: "ArrowRight", Code: "ArrowRight", KeyCode: 39}
	case "home":
		return cdpKeyDef{Key: "Home", Code: "Home", KeyCode: 36}
	case "end":
		return cdpKeyDef{Key: "End", Code: "End", KeyCode: 35}
	case "pageup":
		return cdpKeyDef{Key: "PageUp", Code: "PageUp", KeyCode: 33}
	case "pagedown":
		return cdpKeyDef{Key: "PageDown", Code: "PageDown", KeyCode: 34}
	}
	if len(k) == 1 {
		ch := k[0]
		upper := strings.ToUpper(k)
		code := ""
		kc := int(upper[0])
		if upper[0] >= 'A' && upper[0] <= 'Z' {
			code = "Key" + upper
		} else if ch >= '0' && ch <= '9' {
			code = "Digit" + k
		}
		return cdpKeyDef{Key: k, Code: code, Text: k, KeyCode: kc}
	}
	return cdpKeyDef{Key: k, Code: k}
}

// ElementOverflow reports element or page scroll overflow geometry.
type ElementOverflow struct {
	Horizontal   bool    `json:"horizontal"`
	Vertical     bool    `json:"vertical"`
	ScrollWidth  float64 `json:"scroll_width"`
	ClientWidth  float64 `json:"client_width"`
	ScrollHeight float64 `json:"scroll_height"`
	ClientHeight float64 `json:"client_height"`
}

// ElementInspection is the structured read-only inspection of one element's
// text, attributes, bounding box, computed styles, and overflow state.
type ElementInspection struct {
	Tag      string            `json:"tag"`
	Role     string            `json:"role,omitempty"`
	Text     string            `json:"text,omitempty"`
	Value    string            `json:"value,omitempty"`
	Visible  bool              `json:"visible"`
	Disabled bool              `json:"disabled,omitempty"`
	Rect     Rect              `json:"rect"`
	Styles   map[string]string `json:"styles"`
	Attrs    map[string]string `json:"attrs,omitempty"`
	Overflow ElementOverflow   `json:"overflow"`
}

// RemoteInspectElement returns structured geometry, styles, attributes, and
// overflow metrics for selector (or document.documentElement when selector is
// empty), replacing routine layout/style eval snippets.
func RemoteInspectElement(ctx context.Context, s *Session, selector string, timeout time.Duration) (*ElementInspection, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	expr := "document.documentElement"
	if strings.TrimSpace(selector) != "" {
		var err error
		expr, _, err = targetElementExpression(selector)
		if err != nil {
			return nil, err
		}
	}
	js := fmt.Sprintf(`(() => {
  const el = %s;
  if (!el) return {__err: "selector matched no element"};
  const st = getComputedStyle(el);
  const r = el.getBoundingClientRect();
  const visible = el.getClientRects().length > 0 && r.width > 0 && r.height > 0 && st.visibility !== "hidden" && st.display !== "none" && parseFloat(st.opacity || "1") > 0.01;
  const attrs = {};
  for (const name of ["id","class","href","src","name","type","placeholder","aria-label","aria-expanded","aria-selected","aria-disabled","data-testid","data-test","data-state"]) {
    const v = el.getAttribute(name);
    if (v !== null && v !== "") attrs[name] = v.slice(0, 240);
  }
  const styles = {
    display: st.display,
    visibility: st.visibility,
    opacity: st.opacity,
    position: st.position,
    zIndex: st.zIndex,
    color: st.color,
    backgroundColor: st.backgroundColor,
    fontSize: st.fontSize,
    fontWeight: st.fontWeight,
    fontFamily: st.fontFamily,
    overflowX: st.overflowX,
    overflowY: st.overflowY,
    pointerEvents: st.pointerEvents
  };
  const isSensitive = el.type === "password" || /pass|token|secret|cvv|card/i.test((el.name || "") + " " + (el.id || ""));
  const val = (typeof el.value === "string" && !isSensitive) ? el.value.slice(0, 200) : "";
  return {
    tag: el.tagName.toLowerCase(),
    role: el.getAttribute("role") || "",
    text: (el.innerText || el.textContent || "").replace(/\s+/g, " ").trim().slice(0, 400),
    value: val,
    visible,
    disabled: el.disabled === true || el.getAttribute("aria-disabled") === "true",
    rect: {x: Math.round(r.x*10)/10, y: Math.round(r.y*10)/10, w: Math.round(r.width*10)/10, h: Math.round(r.height*10)/10},
    styles,
    attrs,
    overflow: {
      horizontal: el.scrollWidth > el.clientWidth + 1,
      vertical: el.scrollHeight > el.clientHeight + 1,
      scroll_width: el.scrollWidth,
      client_width: el.clientWidth,
      scroll_height: el.scrollHeight,
      client_height: el.clientHeight
    }
  };
})()`, expr)
	var out struct {
		Err string `json:"__err"`
		ElementInspection
	}
	if err := rawEvalInto(ctx, s, "", js, &out, timeout); err != nil {
		return nil, err
	}
	if out.Err != "" {
		return nil, &ActionabilityError{Action: "inspect-el", Selector: selector, Precondition: "present", Reason: out.Err}
	}
	res := out.ElementInspection
	return &res, nil
}

// TabInfo describes one open page target in a session.
type TabInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// RemoteTabs lists, activates, or closes page targets on a session.
func RemoteTabs(ctx context.Context, s *Session, action, targetID string, timeout time.Duration) ([]TabInfo, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	action = strings.ToLower(strings.TrimSpace(action))
	if action == "" {
		action = "list"
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	switch action {
	case "list":
		entries, ok := fetchTargetListContext(cctx, s.Port)
		if !ok {
			return nil, fmt.Errorf("list tabs on port %d: target list unreachable", s.Port)
		}
		out := []TabInfo{}
		for _, e := range entries {
			if e.Type == "page" {
				out = append(out, TabInfo{ID: e.ID, Title: e.Title, URL: e.URL})
			}
		}
		return out, nil
	case "activate", "close":
		if strings.TrimSpace(targetID) == "" {
			return nil, fmt.Errorf("tabs %s: target ID is required", action)
		}
		conn, err := dialFirstPageNoEmulation(cctx, s)
		if err != nil {
			return nil, err
		}
		stopClose := context.AfterFunc(cctx, func() { _ = conn.Close() })
		defer func() {
			stopClose()
			_ = conn.Close()
		}()
		method := "Target.activateTarget"
		if action == "close" {
			method = "Target.closeTarget"
		}
		if _, err := cdpCall(cctx, conn, 1, method, map[string]any{"targetId": targetID}); err != nil {
			return nil, err
		}
		return RemoteTabs(cctx, s, "list", "", timeout)
	default:
		return nil, fmt.Errorf("tabs: unknown action %q (want list|activate|close)", action)
	}
}
