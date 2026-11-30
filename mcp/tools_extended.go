package browsermcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nstranquist/snapref/browser"
)

func parseViewportWxH(raw string) (int, int, error) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(raw)), "x")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid viewport %q (want WxH, e.g. 1280x800)", raw)
	}
	w, err1 := strconv.Atoi(parts[0])
	h, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("invalid viewport %q (want positive WxH)", raw)
	}
	return w, h, nil
}

func (s *server) runViewport(ctx context.Context, tool, session string, args map[string]any) (string, bool) {
	reset, _ := args["reset"].(bool)
	widthF, _ := args["width"].(float64)
	heightF, _ := args["height"].(float64)
	mobile, _ := args["mobile"].(bool)
	dpr, _ := args["dpr"].(float64)
	touch, _ := args["touch"].(bool)
	scheme, _ := args["color_scheme"].(string)
	scheme = strings.TrimSpace(scheme)
	motion, _ := args["reduced_motion"].(string)
	motion = strings.TrimSpace(motion)

	if reset {
		emDrv, ok := s.opts.Driver.(browser.EmulationDriver)
		if !ok {
			return "driver does not support viewport reset", true
		}
		return s.runDrive(tool, session, "viewport=reset", func() error {
			return emDrv.SetEmulation(ctx, session, nil)
		})
	}

	if scheme != "" {
		norm, err := browser.ValidateColorScheme(scheme)
		if err != nil {
			return err.Error(), true
		}
		scheme = norm
	}
	if motion != "" {
		norm, err := browser.ValidateReducedMotion(motion)
		if err != nil {
			return err.Error(), true
		}
		motion = norm
	}

	w, h := int(widthF), int(heightF)
	if w <= 0 && h <= 0 && scheme == "" && motion == "" {
		return "browser_viewport requires width+height, color_scheme, reduced_motion, or reset=true", true
	}
	if (w > 0) != (h > 0) {
		return "browser_viewport requires both width and height when setting size", true
	}

	if emDrv, ok := s.opts.Driver.(browser.EmulationDriver); ok && (mobile || dpr > 0 || touch || scheme != "" || motion != "") {
		spec := &browser.DeviceEmulation{
			Width:             w,
			Height:            h,
			Mobile:            mobile,
			DeviceScaleFactor: dpr,
			Touch:             touch,
			ColorScheme:       scheme,
			ReducedMotion:     motion,
		}
		if mobile && spec.DeviceScaleFactor == 0 {
			spec.DeviceScaleFactor = 2
			spec.Touch = true
		}
		return s.runDrive(tool, session, fmt.Sprintf("viewport=%dx%d", w, h), func() error {
			return emDrv.SetEmulation(ctx, session, spec)
		})
	}
	if w <= 0 || h <= 0 {
		return "driver does not support color_scheme or reduced_motion without width and height", true
	}
	return s.runDrive(tool, session, fmt.Sprintf("viewport=%dx%d", w, h), func() error {
		return s.opts.Driver.Viewport(ctx, session, w, h)
	})
}

func (s *server) runNetwork(ctx context.Context, tool, session string, args map[string]any) (string, bool) {
	netDrv, ok := s.opts.Driver.(browser.NetworkDriver)
	if !ok {
		return "driver does not support network capture", true
	}
	nav, _ := args["navigate"].(string)
	reload, _ := args["reload"].(bool)
	evalJS, _ := args["eval"].(string)
	if nav != "" {
		if blocked := s.checkOrigin(tool, session, nav); blocked != "" {
			return blocked, true
		}
	}
	var dur time.Duration
	if rawD, _ := args["duration"].(string); strings.TrimSpace(rawD) != "" {
		parsed, err := time.ParseDuration(strings.TrimSpace(rawD))
		if err != nil || parsed <= 0 {
			return fmt.Sprintf("invalid duration %q", rawD), true
		}
		dur = parsed
	}
	failOnStatusF, _ := args["fail_on_status"].(float64)
	urlFilter, _ := args["url_filter"].(string)

	res, err := netDrv.Network(ctx, session, browser.NetworkCaptureOptions{
		Navigate:     nav,
		Reload:       reload,
		Eval:         evalJS,
		Duration:     dur,
		FailOnStatus: int(failOnStatusF),
		URLFilter:    urlFilter,
	})
	actuated := strings.TrimSpace(nav) != "" || reload || strings.TrimSpace(evalJS) != ""
	if err != nil {
		if actuated {
			s.audit(tool, session, true, false, err.Error())
		}
		if res != nil {
			payload := map[string]any{"error": err.Error(), "network": res}
			b, _ := json.MarshalIndent(payload, "", "  ")
			return string(b), true
		}
		return err.Error(), true
	}
	if actuated {
		s.audit(tool, session, true, true, fmt.Sprintf("count=%d", res.Count))
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	return string(b), false
}

func (s *server) runScroll(ctx context.Context, tool, session string, args map[string]any) (string, bool) {
	intDrv, ok := s.opts.Driver.(browser.InteractionDriver)
	if !ok {
		return "driver does not support scroll", true
	}
	sel := ""
	if s1, _ := args["selector"].(string); strings.TrimSpace(s1) != "" {
		v, err := targetArgument(args)
		if err != nil {
			return err.Error(), true
		}
		sel = v
	} else if r1, _ := args["ref"].(string); strings.TrimSpace(r1) != "" {
		v, err := targetArgument(args)
		if err != nil {
			return err.Error(), true
		}
		sel = v
	}
	dir, _ := args["direction"].(string)
	dx, _ := args["delta_x"].(float64)
	dy, _ := args["delta_y"].(float64)
	res, err := intDrv.Scroll(ctx, session, browser.ScrollOptions{
		Selector:  sel,
		Direction: dir,
		DeltaX:    int(dx),
		DeltaY:    int(dy),
	})
	if err != nil {
		s.audit(tool, session, true, false, err.Error())
		return err.Error(), true
	}
	s.audit(tool, session, true, true, "scroll")
	b, _ := json.MarshalIndent(res, "", "  ")
	return string(b), false
}

func (s *server) runAssert(ctx context.Context, session string, args map[string]any) (string, bool) {
	target, err := targetArgument(args)
	if err != nil {
		return err.Error(), true
	}
	if wantText, ok := args["text"].(string); ok && wantText != "" {
		got, err := s.opts.Driver.Text(ctx, session, target)
		if err != nil {
			return err.Error(), true
		}
		if !strings.Contains(got, wantText) {
			return fmt.Sprintf("assertion failed: element text %q does not contain %q", got, wantText), true
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "assertion": "text", "text": got})
		return string(b), false
	}
	if wantCount, ok := args["count"].(float64); ok {
		resolved, err := s.opts.Driver.ResolveTarget(ctx, session, target)
		if err != nil {
			return err.Error(), true
		}
		expr, err := browser.TargetCountExpression(resolved)
		if err != nil {
			return err.Error(), true
		}
		raw, err := s.opts.Driver.Eval(ctx, session, expr)
		if err != nil {
			return err.Error(), true
		}
		var got int
		if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &got); err != nil {
			return fmt.Sprintf("decode count: %v", err), true
		}
		if got != int(wantCount) {
			return fmt.Sprintf("assertion failed: count=%d, want %d", got, int(wantCount)), true
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "assertion": "count", "count": got})
		return string(b), false
	}
	if err := s.opts.Driver.WaitVisible(ctx, session, target); err != nil {
		return err.Error(), true
	}
	b, _ := json.Marshal(map[string]any{"ok": true, "assertion": "visible"})
	return string(b), false
}
