package browser

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHotJSONLPrefersSnapRefEnv(t *testing.T) {
	t.Setenv("SNAPREF_JSONL_MAX_BYTES", "12")
	t.Setenv("NDEV_JSONL_MAX_BYTES", "1048576")
	if got := hotJSONLMaxBytes(); got != 12 {
		t.Fatalf("hotJSONLMaxBytes = %d, want 12", got)
	}
}

func TestAppendEventFamilySurvivesRotate(t *testing.T) {
	t.Setenv("SNAPREF_HOME", t.TempDir())
	t.Setenv("SNAPREF_JSONL_MAX_BYTES", "80")
	for i := 0; i < 4; i++ {
		if err := AppendEvent(ObserverEvent{
			Kind:    KindCommand,
			Session: "s",
			Command: &ObserverCommand{Command: "exec.snapshot", OK: true},
		}); err != nil {
			t.Fatal(err)
		}
	}
	st, err := ReadStats(StatsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if st.TotalEvents != 4 {
		t.Fatalf("stats family events = %d, want 4", st.TotalEvents)
	}
	end, err := CommandEventLogSize()
	if err != nil {
		t.Fatal(err)
	}
	// Observe starts at live end after rotate: no archive replay.
	tail, next, err := ReadCommandEventsAfter(end)
	if err != nil {
		t.Fatal(err)
	}
	if len(tail) != 0 {
		t.Fatalf("live tail after rotate = %d, want 0", len(tail))
	}
	if next != end {
		t.Fatalf("live cursor = %d, want %d", next, end)
	}
	family, cursor, err := ReadCommandEventFamily()
	if err != nil {
		t.Fatal(err)
	}
	if len(family) != 4 {
		t.Fatalf("family replay = %d, want 4", len(family))
	}
	again, _, err := ReadCommandEventsAfter(cursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("tail after family cursor re-emitted %d", len(again))
	}
	// Give the clock a tick so a same-second dest is still unique if needed.
	time.Sleep(time.Millisecond)
}

func TestObserveStartAtEndAfterRotateDoesNotReplayFamily(t *testing.T) {
	t.Setenv("SNAPREF_HOME", t.TempDir())
	t.Setenv("SNAPREF_JSONL_MAX_BYTES", "80")
	for i := 0; i < 4; i++ {
		if err := AppendEvent(ObserverEvent{
			Kind:    KindCommand,
			Session: "s",
			Command: &ObserverCommand{Command: "exec.snapshot", OK: true},
		}); err != nil {
			t.Fatal(err)
		}
	}
	end, err := CommandEventLogSize()
	if err != nil {
		t.Fatal(err)
	}
	events, next, err := ObserveSnapshot("", end)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Kind == KindCommand {
			t.Fatalf("observe start-at-end after rotate replayed command %+v", ev)
		}
	}
	if next != end {
		t.Fatalf("observe cursor = %d, want live end %d", next, end)
	}
	t.Setenv("SNAPREF_JSONL_MAX_BYTES", "1048576")
	if err := AppendEvent(ObserverEvent{
		Kind:    KindCommand,
		Session: "s",
		Command: &ObserverCommand{Command: "exec.click", OK: true},
	}); err != nil {
		t.Fatal(err)
	}
	delta, _, err := ReadCommandEventsAfter(end)
	if err != nil {
		t.Fatal(err)
	}
	if len(delta) != 1 || delta[0].Command == nil || delta[0].Command.Command != "exec.click" {
		t.Fatalf("post-rotate live tail = %+v, want 1 exec.click", delta)
	}
}

func TestSnapshotStatsFamilySurvivesRotate(t *testing.T) {
	t.Setenv("SNAPREF_HOME", t.TempDir())
	t.Setenv("SNAPREF_JSONL_MAX_BYTES", "80")
	for i := 0; i < 4; i++ {
		if err := AppendSnapshotEvent("atlas", &PageSnapshot{URL: "x", Matched: 2, Returned: 2, DurationMS: 1}); err != nil {
			t.Fatal(err)
		}
	}
	st, err := ReadStats(StatsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if st.Snapshots.Count != 4 {
		t.Fatalf("snapshot family count = %d, want 4", st.Snapshots.Count)
	}
}

func TestGzipJSONLFileAtomicWriteAndNoTempResidue(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "events.jsonl.20261130T160000Z")
	want := "{\"ok\":true,\"seq\":1}\n{\"ok\":true,\"seq\":2}\n"
	if err := os.WriteFile(src, []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := gzipJSONLFile(src); err != nil {
		t.Fatalf("gzipJSONLFile: %v", err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("source file should be removed after atomic rename, err=%v", err)
	}
	dst := src + ".gz"
	f, err := os.Open(dst)
	if err != nil {
		t.Fatalf("open %s: %v", dst, err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer zr.Close()
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read gzip: %v", err)
	}
	if string(got) != want {
		t.Fatalf("decompressed = %q, want %q", string(got), want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file after gzipJSONLFile: %s", e.Name())
		}
	}
	if isJSONLRotationSibling(filepath.Join(dir, "events.jsonl"), src+".1234.gz.tmp") {
		t.Fatal("temp gzip sibling must be ignored by isJSONLRotationSibling")
	}
}

func TestGzipJSONLFilePreservesSourceOnRenameFailure(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "events.jsonl.20261130T160001Z")
	want := "{\"keep\":true}\n"
	if err := os.WriteFile(src, []byte(want), 0o600); err != nil {
		t.Fatal(err)
	}
	// Blocking non-empty directory at dst forces os.Rename to fail.
	blockingDst := src + ".gz"
	if err := os.MkdirAll(filepath.Join(blockingDst, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := gzipJSONLFile(src); err == nil {
		t.Fatal("expected gzipJSONLFile to fail when destination is a non-empty directory")
	}
	got, err := os.ReadFile(src)
	if err != nil || string(got) != want {
		t.Fatalf("source must remain intact on rename failure: got=%q err=%v", string(got), err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("temp file not cleaned up after rename failure: %s", e.Name())
		}
	}
}

func TestHotJSONLConcurrentAppendAndRotateAtomicNoDataLoss(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "events.jsonl")
	t.Setenv("SNAPREF_JSONL_MAX_BYTES", "120")

	const workers = 4
	const perWorker = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				if err := appendAndRotateJSONL(live, []byte(`{"ok":true,"payload":"atomic-rotation-check"}`), 0o600); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent appendAndRotateJSONL: %v", err)
	}
	count := 0
	if err := forEachJSONLFamilyLine(live, func([]byte) error {
		count++
		return nil
	}); err != nil {
		t.Fatalf("forEachJSONLFamilyLine: %v", err)
	}
	if count != workers*perWorker {
		t.Fatalf("total lines across rotated family = %d, want %d", count, workers*perWorker)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file after concurrent rotation: %s", e.Name())
		}
	}
}
