package browser

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHotJSONLConcurrentAppendAndRotateNoDataLoss(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	t.Setenv("SNAPREF_JSONL_MAX_BYTES", "256")

	const goroutines = 8
	const perG = 25
	var wg sync.WaitGroup
	errs := make(chan error, goroutines*perG)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(gid int) {
			defer wg.Done()
			for i := 0; i < perG; i++ {
				body := []byte(fmt.Sprintf(`{"g":%d,"i":%d,"pad":"xxxxxxxxxxxxxxxx"}`, gid, i))
				if err := appendAndRotateJSONL(path, body, 0o600); err != nil {
					errs <- err
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("appendAndRotateJSONL error: %v", err)
	}

	seen := 0
	if err := forEachJSONLFamilyLine(path, func(line []byte) error {
		seen++
		return nil
	}); err != nil {
		t.Fatalf("forEachJSONLFamilyLine: %v", err)
	}
	want := goroutines * perG
	if seen != want {
		t.Fatalf("lost lines during concurrent rotation: got %d, want %d", seen, want)
	}
}

func TestTelemetrySanitizationStripsURLSecretsAndClampsVerbs(t *testing.T) {
	ev := ObserverEvent{
		Session: "http://127.0.0.1:4720",
		Command: &ObserverCommand{
			Command: "exec.(() => document.cookie)()",
			Data: map[string]any{
				"url":      "https://alice:secret@example.com/app?token=abc#frag",
				"navigate": "http://127.0.0.1:4173/screenings?cut=v3&key=123",
				"selector": strings.Repeat("a", 220),
			},
		},
	}
	SanitizeObserverEvent(&ev)
	if ev.Session != "invalid-session" {
		t.Fatalf("session = %q, want invalid-session", ev.Session)
	}
	if ev.Command.Command != "exec.unknown" {
		t.Fatalf("command = %q, want exec.unknown", ev.Command.Command)
	}
	if got := ev.Command.Data["url"]; got != "https://example.com/app" {
		t.Fatalf("url = %q, want https://example.com/app", got)
	}
	if got := ev.Command.Data["navigate"]; got != "http://127.0.0.1:4173/screenings" {
		t.Fatalf("navigate = %q, want http://127.0.0.1:4173/screenings", got)
	}
	if sel, _ := ev.Command.Data["selector"].(string); len(sel) > maxTelemetrySelectorLen+4 {
		t.Fatalf("selector not truncated: len=%d", len(sel))
	}

	snapEv := SnapshotEvent{Session: "ok-sess", URL: "https://user:pw@site.test/path?secret=1#top"}
	SanitizeSnapshotEvent(&snapEv)
	if snapEv.URL != "https://site.test/path" {
		t.Fatalf("snapshot url = %q, want https://site.test/path", snapEv.URL)
	}
}

func TestActionabilityAndAlreadyOpenErrorClassification(t *testing.T) {
	actErr := &ActionabilityError{
		Action:       "click",
		Selector:     "#btn",
		Precondition: "unoccluded",
		Reason:       "center point is covered by header",
		Timeout:      10 * time.Second,
	}
	if got := ClassifyError(actErr); got != ErrorClassSelector {
		t.Fatalf("ClassifyError(ActionabilityError) = %q, want %q", got, ErrorClassSelector)
	}
	if got := ErrorReason(actErr); got != "actionability_unoccluded" {
		t.Fatalf("ErrorReason(ActionabilityError) = %q, want actionability_unoccluded", got)
	}
	alreadyErr := &SessionAlreadyOpenError{Session: "s", PID: 1, Port: 2, Message: `session "s" is already running`}
	if got := ClassifyError(alreadyErr); got != ErrorClassUsage {
		t.Fatalf("ClassifyError(SessionAlreadyOpenError) = %q, want %q", got, ErrorClassUsage)
	}
	if got := ErrorReason(alreadyErr); got != "session_already_open" {
		t.Fatalf("ErrorReason(SessionAlreadyOpenError) = %q, want session_already_open", got)
	}
	if got := ErrorClassReason(ErrorClassCapacity); got != "capacity_unavailable" {
		t.Fatalf("ErrorClassReason(ErrorClassCapacity) = %q, want capacity_unavailable", got)
	}
}

func TestStatsExcludesCapacityRefusalsFromErrorRate(t *testing.T) {
	t.Setenv("SNAPREF_HOME", t.TempDir())
	for i := 0; i < 10; i++ {
		if err := AppendCommandEvent("s1", ObserverCommand{Command: "exec.click", OK: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := AppendCommandEvent("s1", ObserverCommand{
		Command: "exec.click", OK: false, ExitCode: 14,
		ErrorClass: ErrorClassPolicy, ReasonCode: "host_admission_denied",
	}); err != nil {
		t.Fatal(err)
	}
	if err := AppendCommandEvent("s1", ObserverCommand{
		Command: "open", OK: false, ExitCode: 14,
		ErrorClass: ErrorClassCapacity, ReasonCode: "capacity_unavailable",
	}); err != nil {
		t.Fatal(err)
	}
	st, err := ReadStats(StatsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if st.CapacityRefusals != 2 {
		t.Fatalf("CapacityRefusals = %d, want 2", st.CapacityRefusals)
	}
	if st.ErrorRatePct != 0 {
		t.Fatalf("ErrorRatePct = %.1f, want 0.0 (capacity refusals excluded)", st.ErrorRatePct)
	}
}

func TestLastSessionCloseFindsRotatedWatchdogClose(t *testing.T) {
	t.Setenv("SNAPREF_HOME", t.TempDir())
	t.Setenv("SNAPREF_JSONL_MAX_BYTES", "200")
	if err := AppendCommandEvent("rotated-sess", ObserverCommand{
		Command: "watchdog.close", OK: true,
		Data: map[string]any{"idle_timeout": "10m0s", "reason": "idle_lease_expired"},
	}); err != nil {
		t.Fatal(err)
	}
	// Force several rotations with unrelated session traffic.
	for i := 0; i < 20; i++ {
		if err := AppendCommandEvent("other-sess", ObserverCommand{Command: "exec.snapshot", OK: true}); err != nil {
			t.Fatal(err)
		}
	}
	c, ok := LastSessionClose("rotated-sess")
	if !ok || !c.IdleExpired() || c.IdleTimeout != "10m0s" {
		t.Fatalf("LastSessionClose after rotation = (%+v, %v), want watchdog.close 10m0s", c, ok)
	}
}

func TestSpecialTargetPrefixesAndKeyChords(t *testing.T) {
	expr, special, err := targetElementExpression("text=Sign in")
	if err != nil || !special || !strings.Contains(expr, "Sign in") {
		t.Fatalf("text= target = (%q, %v, %v)", expr, special, err)
	}
	expr, special, err = targetElementExpression("xpath=//button[@id='go']")
	if err != nil || !special || !strings.Contains(expr, "document.evaluate") {
		t.Fatalf("xpath= target = (%q, %v, %v)", expr, special, err)
	}
	mods, key := parseKeyChord("Cmd+Shift+K")
	if mods != (4|8) || key != "K" {
		t.Fatalf("parseKeyChord(Cmd+Shift+K) = (%d, %q), want (12, K)", mods, key)
	}
	if _, _, err := targetElementExpression("text="); err == nil {
		t.Fatal("expected error for empty text= target")
	}
}

func TestGCCleansOrphanedLocksAndArtifacts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SNAPREF_HOME", home)
	old := time.Now().Add(-48 * time.Hour)

	lockPath := filepath.Join(home, "sessions", "dead-one.json.lifecycle.lock")
	snapLast := filepath.Join(home, "snapshot-last", "dead-one.json")
	holderDir := filepath.Join(home, "holder-capture", "dead-one")
	for _, p := range []string{lockPath, snapLast, filepath.Join(holderDir, "req.json")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, old, old)
	}
	_ = os.Chtimes(holderDir, old, old)

	rep, err := GC(GCOptions{OlderThan: 24 * time.Hour, Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep.RemovedLocks != 1 {
		t.Fatalf("RemovedLocks = %d, want 1", rep.RemovedLocks)
	}
	if rep.RemovedArtifacts < 2 {
		t.Fatalf("RemovedArtifacts = %d, want >= 2", rep.RemovedArtifacts)
	}
	for _, p := range []string{lockPath, snapLast, holderDir} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s removed, stat err = %v", p, err)
		}
	}
}
