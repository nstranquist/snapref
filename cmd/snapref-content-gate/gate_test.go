package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExtractSkipsCodeAndJoinsParagraphs(t *testing.T) {
	md := strings.Join([]string{
		"# Title",
		"",
		"A paragraph that",
		"wraps onto a second line.",
		"",
		"```sh",
		"snapref open --viewport 1440x900 # never prose",
		"```",
		"",
		"- item one",
		"  continues here",
		"- item two",
		"",
		"Schema version",
		"3. The wrap starts with a number.",
		"1. A list can start here.",
		"",
		"| a | b |",
		"|---|---|",
		"| 1 | 2 |",
		"<!-- a comment with 99 -->",
		"[ref]: https://example.com/10",
		"---",
	}, "\n")
	got := Extract(md)
	want := []Line{
		{1, "# Title"},
		{3, "A paragraph that wraps onto a second line."},
		{10, "- item one continues here"},
		{12, "- item two"},
		{14, "Schema version 3. The wrap starts with a number."},
		{16, "1. A list can start here."},
		{18, "| a | b |"},
		{20, "| 1 | 2 |"},
	}
	if len(got) != len(want) {
		t.Fatalf("Extract = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d = %#v, want %#v", i, got[i], want[i])
		}
	}
}

func TestTriggersMaskCodeLinksAndNames(t *testing.T) {
	line := "Tagged `v0.3.2` is v0.3.2 on go1.26; see [the docs](https://x.test/99) at a 1440x900 viewport, and all of it is stable."
	var tokens []string
	for _, tr := range Triggers(line) {
		tokens = append(tokens, tr.Kind+":"+tr.Token)
	}
	got := strings.Join(tokens, " ")
	want := "number:1440x absolute:all status:stable"
	if got != want {
		t.Fatalf("Triggers = %q, want %q", got, want)
	}
}

func TestTriggersFindEachKind(t *testing.T) {
	cases := map[string]string{
		"It never clears":          "absolute",
		"in three steps":           "number-word",
		"support will follow":      "promise",
		"it is faster":             "comparison",
		"the unsigned release":     "status",
		"telemetry keeps counts":   "data-handling",
		"the CLI sends the label":  "data-handling",
		"a 10-minute lease":        "number",
		"under 6% of runs":         "number",
		"third-party sites differ": "data-handling",
	}
	for text, kind := range cases {
		found := false
		for _, tr := range Triggers(text) {
			if tr.Kind == kind {
				found = true
			}
		}
		if !found {
			t.Errorf("Triggers(%q) has no %s trigger: %#v", text, kind, Triggers(text))
		}
	}
	if got := Triggers("The `ColorScheme` field is set by the caller."); len(got) != 0 {
		t.Fatalf("plain prose has triggers: %#v", got)
	}
}

func TestTriggersTellASignInFromASignature(t *testing.T) {
	got := Triggers("A signed-in session, a session signed out, and a Signed-In probe ship a signed build.")
	if len(got) != 1 || got[0].Kind != "status" || got[0].Token != "signed" || got[0].Start != strings.LastIndex("A signed-in session, a session signed out, and a Signed-In probe ship a signed build.", "signed") {
		t.Fatalf("want one status trigger on the signed build, got %#v", got)
	}
	if got := Triggers("signed"); len(got) != 1 {
		t.Fatalf("a bare signed at the end of a line is a status word: %#v", got)
	}
}

func writePage(t *testing.T, root, name, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func stableClaim(id, page, text string) Claim {
	return Claim{ID: id, Pages: []string{page}, Text: text, Kind: "capability", Source: "browser/x.go; go test ./browser -run TestX", Verified: "2026-11-30", RecheckBy: "2027-05-29"}
}

func TestCheckCoversTriggersOnlyInsideClaims(t *testing.T) {
	root := t.TempDir()
	writePage(t, root, "README.md", "SnapRef never searches the personal browser.\nIt waits up to\none second.\n\nIt retries 3 times.\n")
	reg := &Registry{Pages: []string{"README.md"}, Claims: []Claim{
		stableClaim("readme.never-searches", "README.md", "never searches the personal browser"),
		// Wrapped across two source lines; matches the joined paragraph.
		stableClaim("readme.waits", "README.md", "It waits up to one second."),
		stableClaim("readme.gone", "README.md", "a sentence that is not on the page"),
	}}
	findings := Check(root, reg)
	var got []string
	for _, f := range findings {
		got = append(got, f.String())
	}
	joined := strings.Join(got, "\n")
	if len(findings) != 2 ||
		!strings.Contains(joined, `README.md:5: unregistered number "3"`) ||
		!strings.Contains(joined, "claim readme.gone: text not found in the prose of README.md") {
		t.Fatalf("Check findings:\n%s", joined)
	}
}

func TestCheckRejectsAClaimThatCoversOnlyPartOfAToken(t *testing.T) {
	root := t.TempDir()
	writePage(t, root, "README.md", "Telemetry keeps 64KiB.\n")
	reg := &Registry{Pages: []string{"README.md"}, Claims: []Claim{stableClaim("readme.part", "README.md", "Telemetry keeps 6")}}
	findings := Check(root, reg)
	if len(findings) != 1 || !strings.Contains(findings[0].Message, `unregistered number "64"`) {
		t.Fatalf("Check findings: %v", findings)
	}
}

func TestRecordPinsASectionUntilItChanges(t *testing.T) {
	root := t.TempDir()
	changelog := "# Changelog\n\n## 0.2.0 - 2026-11-16\n\n- Every ref is checked 2 times.\n\n```\n## not a heading\n```\n\n## 0.1.0 - 2026-07-12\n\n- First.\n"
	writePage(t, root, "CHANGELOG.md", changelog)
	section, first, last, ok := Section(changelog, "## 0.2.0 - 2026-11-16")
	if !ok || first != 3 || last != 9 || !strings.HasSuffix(section, "```\n") {
		t.Fatalf("Section = %q, %d, %d, %v", section, first, last, ok)
	}
	record := func(sum string) []Record {
		return []Record{{Page: "CHANGELOG.md", Heading: "## 0.2.0 - 2026-11-16", SHA256: sum, Source: "tag v0.2.0", Verified: "2026-11-30"}}
	}
	reg := &Registry{Pages: []string{"CHANGELOG.md"}, Records: record(Digest(section)), Claims: []Claim{
		{ID: "changelog.0-1-0", Pages: []string{"CHANGELOG.md"}, Text: "## 0.1.0 - 2026-07-12", Kind: "release", Source: "tag v0.1.0", Verified: "2026-11-30"},
	}}
	if findings := Check(root, reg); len(findings) != 0 {
		t.Fatalf("pinned section: %v", findings)
	}

	writePage(t, root, "CHANGELOG.md", strings.Replace(changelog, "2 times", "3 times", 1))
	findings := Check(root, reg)
	var joined []string
	for _, f := range findings {
		joined = append(joined, f.String())
	}
	got := strings.Join(joined, "\n")
	if !strings.Contains(got, "record changed") || !strings.Contains(got, `unregistered number "3"`) {
		t.Fatalf("edited section findings:\n%s", got)
	}
}

func TestValidateRejectsMalformedEntries(t *testing.T) {
	reg := &Registry{
		Pages: []string{"README.md"},
		Records: []Record{
			{Page: "OTHER.md", Heading: "0.1.0", SHA256: "abc", Source: "", Verified: "30/11/2026"},
		},
		Claims: []Claim{
			{ID: "release-no-tag", Pages: []string{"README.md"}, Text: "x", Kind: "release", Source: "commit abc", Verified: "2026-11-30"},
			{ID: "release-recheck", Pages: []string{"README.md"}, Text: "x", Kind: "release", Source: "tag v0.3.2", Verified: "2026-11-30", RecheckBy: "2027-01-01"},
			{ID: "slow-measurement", Pages: []string{"README.md"}, Text: "x", Kind: "measurement", Source: "make bench", Verified: "2026-11-30", RecheckBy: "2027-01-30"},
			{ID: "long-recheck", Pages: []string{"README.md"}, Text: "x", Kind: "capability", Source: "a.go", Verified: "2026-11-30", RecheckBy: "2028-01-01"},
			{ID: "private-path", Pages: []string{"README.md"}, Text: "x", Kind: "capability", Source: "see /home/someone/notes.md", Verified: "2026-11-30", RecheckBy: "2027-01-01"},
			{ID: "home-path", Pages: []string{"README.md"}, Text: "x", Kind: "capability", Source: "~/notes.md", Verified: "2026-11-30", RecheckBy: "2027-01-01"},
			{ID: "wording-no-reason", Pages: []string{"README.md"}, Text: "x", Kind: "wording", Source: "fine", Verified: "2026-11-30", RecheckBy: "2027-01-01"},
			{ID: "odd-kind", Pages: []string{"README.md"}, Text: "x", Kind: "marketing", Source: "a.go", Verified: "2026-11-30", RecheckBy: "2027-01-01"},
			{ID: "odd-kind", Pages: []string{"NOPE.md"}, Text: "", Kind: "capability", Source: "a.go", Verified: "2026-11-30", RecheckBy: "2027-01-01"},
			{ID: "no-recheck", Pages: []string{"README.md"}, Text: "x", Kind: "status", Source: "a.go", Verified: "2026-11-30"},
		},
	}
	var got []string
	for _, f := range validate(reg) {
		got = append(got, f.String())
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{
		`record OTHER.md "0.1.0": page is not in pages`,
		`record OTHER.md "0.1.0": heading must be a Markdown heading line`,
		`record OTHER.md "0.1.0": sha256 must be 64 hex digits`,
		`record OTHER.md "0.1.0": missing source`,
		`record OTHER.md "0.1.0": verified: "30/11/2026" is not YYYY-MM-DD`,
		`claim release-no-tag: a release claim's source starts with "tag vX.Y.Z"`,
		`claim release-recheck: a release claim has no recheck_by`,
		`claim slow-measurement: recheck_by is 61 days after verified; a measurement claim allows 0 to 30`,
		`claim long-recheck: recheck_by is 397 days after verified; a capability claim allows 0 to 180`,
		`claim private-path: source names a private machine path`,
		`claim home-path: source names a private machine path`,
		`claim wording-no-reason: a wording entry's source starts with "not a claim:"`,
		`claim odd-kind: unknown kind "marketing"`,
		`claim odd-kind: duplicate id`,
		`claim odd-kind: missing text`,
		`claim odd-kind: page NOPE.md is not in pages`,
		`claim no-recheck: recheck_by: "" is not YYYY-MM-DD`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("validate is missing %q in:\n%s", want, joined)
		}
	}
}

func TestDiscoverNeedsAReasonForEachExclusion(t *testing.T) {
	reg := &Registry{Exclude: []Exclude{
		{Path: "NOTES.md", Reason: "maintainer scratch file"},
		{Path: "DRAFT.md"},
		{Path: "GONE.md", Reason: "deleted"},
	}}
	findings := Discover(reg, []string{"README.md", "NOTES.md", "DRAFT.md", "docs/A.md"})
	if strings.Join(reg.Pages, ",") != "README.md,docs/A.md" {
		t.Fatalf("Pages = %v", reg.Pages)
	}
	var got []string
	for _, f := range findings {
		got = append(got, f.String())
	}
	if strings.Join(got, "\n") != "exclude DRAFT.md: an exclusion needs a reason\nexclude GONE.md: not a tracked Markdown file; remove the exclusion" {
		t.Fatalf("Discover findings: %v", got)
	}
}

func TestFreshFailsOnPassedDatesAndMissingTags(t *testing.T) {
	reg := &Registry{Claims: []Claim{
		{ID: "due", Kind: "capability", Source: "a.go", RecheckBy: "2026-11-29"},
		{ID: "today", Kind: "capability", Source: "a.go", RecheckBy: "2026-11-30"},
		{ID: "tagged", Kind: "release", Source: "tag v0.3.2; a.go"},
		{ID: "untagged", Kind: "release", Source: "tag v9.9.9"},
	}}
	tags := func(tag string) (bool, error) { return tag == "v0.3.2", nil }
	var got []string
	for _, f := range Fresh(reg, time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), tags) {
		got = append(got, f.String())
	}
	joined := strings.Join(got, "\n")
	if len(got) != 2 || !strings.Contains(joined, "claim due: recheck_by 2026-11-29 has passed") || !strings.Contains(joined, "claim untagged: tag v9.9.9 does not exist") {
		t.Fatalf("Fresh findings:\n%s", joined)
	}
}

func TestRunExitCodes(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(nil, &out, &errOut); code != 2 {
		t.Fatalf("no mode: exit %d", code)
	}
	if code := run([]string{"bogus"}, &out, &errOut); code != 2 {
		t.Fatalf("unknown mode: exit %d", code)
	}
	if code := run([]string{"check", "-root", t.TempDir()}, &out, &errOut); code != 2 {
		t.Fatalf("missing registry: exit %d", code)
	}
	if code := run([]string{"fresh", "-today", "30/11/2026"}, &out, &errOut); code != 2 {
		t.Fatalf("bad -today: exit %d", code)
	}
}

// TestReleasePublicTextIsRegistered runs the claims gate on this repository,
// so `make release-check` and CI fail on an unregistered claim. Check-again
// dates are not tested here: they belong to the publish step (`make
// public-gate`), not to every build.
func TestReleasePublicTextIsRegistered(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"check", "-root", "../..", "-limit", "0"}, &out, &errOut); code != 0 {
		t.Fatalf("snapref-content-gate check exit %d\n%s%s", code, out.String(), errOut.String())
	}
}
