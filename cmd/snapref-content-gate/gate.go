package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// RegistryPath is the claims registry, relative to the repository root.
const RegistryPath = "docs/claims.json"

const (
	// maxRecheckDays bounds the check-again window of a stable claim.
	maxRecheckDays = 180
	// maxMeasurementDays bounds a volatile number (a timing, a size, a count).
	maxMeasurementDays = 30
)

// claimKinds names the kinds a claim may have. A release claim describes what
// a tagged release changed: its source is the tag, and it has no check-again
// date because the tag does not change. Every other kind needs one.
var claimKinds = map[string]bool{
	"capability":    true,
	"compatibility": true,
	"measurement":   true,
	"policy":        true,
	"release":       true,
	"security":      true,
	"status":        true,
	// wording covers a trigger word that states no fact ("the smallest safe
	// reproduction"). Its source starts with "not a claim:" and says why.
	"wording": true,
}

// Registry is docs/claims.json. The pages are every tracked Markdown file
// except Exclude, so a new page is checked from its first commit.
type Registry struct {
	SchemaVersion int       `json:"schema_version"`
	Exclude       []Exclude `json:"exclude"`
	Records       []Record  `json:"records"`
	Claims        []Claim   `json:"claims"`

	// Pages is filled by Discover, not read from the file.
	Pages []string `json:"-"`
}

// Exclude takes one tracked Markdown file out of the claims check. The
// reason is required, because an exclusion is a decision a reviewer reads.
type Exclude struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Record pins one section of a page by the SHA-256 of its bytes. A record
// covers every trigger in the section while the section is unchanged. It is
// for release notes published before this gate existed: they are dated
// history, so they have a source but no check-again date. An edit to the
// section fails the gate until someone reviews it and pins it again.
type Record struct {
	Page     string `json:"page"`
	Heading  string `json:"heading"`
	SHA256   string `json:"sha256"`
	Source   string `json:"source"`
	Verified string `json:"verified"`
}

// Claim is one registered statement. Text must occur, after whitespace is
// collapsed, in the prose of every page it names, and it covers the triggers
// inside it.
type Claim struct {
	ID        string   `json:"id"`
	Pages     []string `json:"pages"`
	Text      string   `json:"text"`
	Kind      string   `json:"kind"`
	Source    string   `json:"source"`
	Verified  string   `json:"verified"`
	RecheckBy string   `json:"recheck_by,omitempty"`
}

// Line is one logical line of prose: a paragraph, list item, table row or
// heading, with its soft line breaks joined. N is its first source line.
type Line struct {
	N    int
	Text string
}

// Trigger is a word or number in prose that makes a statement a claim.
type Trigger struct {
	Kind  string
	Token string
	Start int
	End   int
}

// Finding is one gate failure.
type Finding struct {
	Place   string
	Message string
}

func (f Finding) String() string {
	if f.Place == "" {
		return f.Message
	}
	return f.Place + ": " + f.Message
}

// LoadRegistry reads and decodes a registry file. Unknown fields are errors,
// so a misspelt field cannot silently drop a check.
func LoadRegistry(path string) (*Registry, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	var reg Registry
	if err := dec.Decode(&reg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if reg.SchemaVersion != 1 {
		return nil, fmt.Errorf("%s: schema_version %d, want 1", path, reg.SchemaVersion)
	}
	return &reg, nil
}

// Discover sets reg.Pages to the tracked Markdown files, minus Exclude.
// listed returns the tracked Markdown paths, slash-separated and relative to
// the repository root.
func Discover(reg *Registry, listed []string) []Finding {
	var findings []Finding
	excluded := make(map[string]bool, len(reg.Exclude))
	for _, e := range reg.Exclude {
		switch {
		case excluded[e.Path]:
			findings = append(findings, Finding{Place: "exclude " + e.Path, Message: "duplicate exclusion"})
		case strings.TrimSpace(e.Reason) == "":
			findings = append(findings, Finding{Place: "exclude " + e.Path, Message: "an exclusion needs a reason"})
		}
		excluded[e.Path] = true
	}
	tracked := make(map[string]bool, len(listed))
	reg.Pages = reg.Pages[:0]
	for _, p := range listed {
		tracked[p] = true
		if !excluded[p] {
			reg.Pages = append(reg.Pages, p)
		}
	}
	sort.Strings(reg.Pages)
	for _, e := range reg.Exclude {
		if !tracked[e.Path] {
			findings = append(findings, Finding{Place: "exclude " + e.Path, Message: "not a tracked Markdown file; remove the exclusion"})
		}
	}
	return findings
}

var (
	reFence      = regexp.MustCompile("^\\s*(`{3,}|~{3,})")
	reHeading    = regexp.MustCompile(`^#{1,6}(\s|$)`)
	reListItem   = regexp.MustCompile(`^([-*+]|\d{1,9}[.)])\s`)
	reRule       = regexp.MustCompile(`^(?:(?:-\s*){3,}|(?:\*\s*){3,}|(?:_\s*){3,})$`)
	reTableDelim = regexp.MustCompile(`^\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$`)
	reLinkDef    = regexp.MustCompile(`^\[[^\]]+\]:\s`)
	reATXHeading = regexp.MustCompile(`^(#{1,6})\s`)
	reSpace      = regexp.MustCompile(`\s+`)
)

// Extract returns the prose of a Markdown page. Fenced code blocks, HTML
// comments and link definitions are not prose and are left out. Each
// paragraph, list item, table row and heading becomes one line, so a claim
// still matches after the paragraph is wrapped again.
func Extract(markdown string) []Line {
	var out []Line
	var cur *Line
	paragraph := false // cur is a plain paragraph, not a list item, table row or quote
	flush := func() {
		if cur != nil {
			cur.Text = strings.TrimSpace(cur.Text)
			if cur.Text != "" {
				out = append(out, *cur)
			}
			cur = nil
		}
	}
	fence := ""
	inComment := false
	for i, raw := range strings.Split(markdown, "\n") {
		n := i + 1
		line := strings.TrimRight(raw, "\r")
		if fence != "" {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		line, inComment = stripComments(line, inComment)
		trimmed := strings.TrimSpace(line)
		if m := reFence.FindStringSubmatch(line); m != nil {
			flush()
			fence = m[1]
			continue
		}
		if trimmed == "" {
			flush()
			continue
		}
		text := reSpace.ReplaceAllString(trimmed, " ")
		switch {
		case reLinkDef.MatchString(trimmed):
			flush()
			continue
		case reRule.MatchString(trimmed) || reTableDelim.MatchString(trimmed) && strings.Contains(trimmed, "-"):
			flush()
			continue
		case reHeading.MatchString(trimmed):
			flush()
			out = append(out, Line{N: n, Text: text})
			continue
		case reListItem.MatchString(trimmed) && !(paragraph && cur != nil && continuesParagraph(trimmed)),
			strings.HasPrefix(trimmed, "|"), strings.HasPrefix(trimmed, ">"):
			flush()
			cur = &Line{N: n, Text: text}
			paragraph = false
			continue
		}
		if cur == nil {
			cur = &Line{N: n, Text: text}
			paragraph = true
		} else {
			cur.Text += " " + text
		}
	}
	flush()
	return out
}

// continuesParagraph reports whether an ordered-list marker continues an
// open paragraph instead of starting a list. In CommonMark only an ordered
// item numbered 1 can interrupt a paragraph, so a wrapped line that starts
// with "3." is still prose.
func continuesParagraph(trimmed string) bool {
	if trimmed == "" || trimmed[0] < '0' || trimmed[0] > '9' {
		return false
	}
	end := strings.IndexAny(trimmed, ".)")
	return end > 0 && strings.TrimLeft(trimmed[:end], "0") != "1"
}

// stripComments removes HTML comments from one line. inComment carries an
// open comment across lines.
func stripComments(line string, inComment bool) (string, bool) {
	var b strings.Builder
	for line != "" {
		if inComment {
			end := strings.Index(line, "-->")
			if end < 0 {
				return b.String(), true
			}
			line = line[end+3:]
			inComment = false
			continue
		}
		start := strings.Index(line, "<!--")
		if start < 0 {
			b.WriteString(line)
			break
		}
		b.WriteString(line[:start])
		line = line[start+4:]
		inComment = true
	}
	return b.String(), inComment
}

var (
	reInlineCode = regexp.MustCompile("(`+)[^`]*?(`+)")
	reLinkTarget = regexp.MustCompile(`\]\([^)]*\)`)
	reURL        = regexp.MustCompile(`(?i)\bhttps?://[^\s)>\]]+`)
	reHTMLTag    = regexp.MustCompile(`</?[A-Za-z][^>]*>`)

	reNumber     = regexp.MustCompile(`\$?\d(?:[\d,]*\d)?(?:\.\d+)?`)
	reNumberWord = regexp.MustCompile(`(?i)\b(?:two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|dozens?|hundreds?|thousands?|millions?|billions?)\b`)
	reAbsolute   = regexp.MustCompile(`(?i)\b(?:never|always|guarantee\w*|zero|nothing|every|only|all)\b`)
	rePromise    = regexp.MustCompile(`(?i)\b(?:will|won't|planned|coming|soon|in progress|roadmap)\b`)
	reComparison = regexp.MustCompile(`(?i)\b(?:faster|fastest|quicker|smaller|smallest|cheaper|cheapest|better|best|leading|superior|unmatched)\b`)
	reStatus     = regexp.MustCompile(`(?i)\b(?:stable|beta|alpha|experimental|deprecated|production|unsigned|signed|notarized|certified|compliant|audited|supported|unsupported)\b`)
	reData       = regexp.MustCompile(`(?i)\b(?:collect\w*|track\w*|telemetry|analytics|diagnostics|upload\w*|transmit\w*|third[- ]part\w*|encrypt\w*|retain\w*|retention|phones? home|sends?|shares?|stor(?:e|es|ed))\b`)

	// reSignInRest matches what follows "signed" in "signed in", "signed-in",
	// "signed out" and "signed-out". Those describe a login, not a code
	// signature, so they are not a status claim.
	reSignInRest = regexp.MustCompile(`(?i)^[- ](?:in|out)\b`)
)

// mask blanks the parts of a prose line that are not statements: inline
// code, link targets, URLs and HTML tags. It keeps byte offsets.
func mask(text string) string {
	blank := func(s string) string { return strings.Repeat(" ", len(s)) }
	out := reInlineCode.ReplaceAllStringFunc(text, blank)
	out = reLinkTarget.ReplaceAllStringFunc(out, func(s string) string { return "]" + blank(s[1:]) })
	out = reURL.ReplaceAllStringFunc(out, blank)
	out = reHTMLTag.ReplaceAllStringFunc(out, blank)
	return out
}

// Triggers finds the claim triggers in one prose line.
func Triggers(text string) []Trigger {
	masked := mask(text)
	var out []Trigger
	nameEnd := -1
	for _, loc := range reNumber.FindAllStringIndex(masked, -1) {
		start, end := loc[0], loc[1]
		// A digit inside a word is part of a name (v0.3.2, go1.26, x86), and
		// so is a number that a dot or hyphen joins to that name (the .2 of
		// v0.3.2).
		if start > 0 && (isWordByte(masked[start-1]) || start-1 == nameEnd && (masked[start-1] == '.' || masked[start-1] == '-')) {
			nameEnd = end
			continue
		}
		if end < len(masked) && (masked[end] == '%' || masked[end] == '+' || masked[end] == 'x' || masked[end] == 'X') {
			end++
		}
		out = append(out, Trigger{Kind: "number", Token: text[start:end], Start: start, End: end})
	}
	for _, rule := range []struct {
		kind string
		re   *regexp.Regexp
	}{
		{"number-word", reNumberWord},
		{"absolute", reAbsolute},
		{"promise", rePromise},
		{"comparison", reComparison},
		{"status", reStatus},
		{"data-handling", reData},
	} {
		for _, loc := range rule.re.FindAllStringIndex(masked, -1) {
			if rule.kind == "status" && strings.EqualFold(masked[loc[0]:loc[1]], "signed") && reSignInRest.MatchString(masked[loc[1]:]) {
				continue
			}
			out = append(out, Trigger{Kind: rule.kind, Token: text[loc[0]:loc[1]], Start: loc[0], End: loc[1]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

func isWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// Section returns the bytes of the section that starts at heading: the
// heading line through the line before the next heading of the same or a
// higher level, with trailing blank lines removed. It also returns the first
// and last line numbers.
func Section(markdown, heading string) (body string, first, last int, ok bool) {
	lines := strings.Split(markdown, "\n")
	level := strings.IndexFunc(heading, func(r rune) bool { return r != '#' })
	if level <= 0 {
		return "", 0, 0, false
	}
	start := -1
	for i, line := range lines {
		if strings.TrimRight(line, "\r") == heading {
			start = i
			break
		}
	}
	if start < 0 {
		return "", 0, 0, false
	}
	end := len(lines)
	fence := false
	for i := start + 1; i < len(lines); i++ {
		if reFence.MatchString(lines[i]) {
			fence = !fence
		}
		if fence {
			continue
		}
		if m := reATXHeading.FindStringSubmatch(lines[i]); m != nil && len(m[1]) <= level {
			end = i
			break
		}
	}
	for end > start+1 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return strings.Join(lines[start:end], "\n") + "\n", start + 1, end, true
}

// Digest is the record digest of a section body.
func Digest(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// Check runs the coverage gate: every trigger in every page lies inside a
// registered claim or an unchanged record, every claim occurs on each page it
// names, and every entry is well formed. Dates are not compared with today;
// Fresh does that before a publish.
func Check(root string, reg *Registry) []Finding {
	var findings []Finding
	findings = append(findings, validate(reg)...)

	pages := make(map[string]string, len(reg.Pages))
	for _, page := range reg.Pages {
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(page)))
		if err != nil {
			findings = append(findings, Finding{Place: page, Message: "page unreadable: " + err.Error()})
			continue
		}
		pages[page] = string(body)
	}

	used := make(map[string]bool)
	for _, page := range reg.Pages {
		body, ok := pages[page]
		if !ok {
			continue
		}
		// Records: line ranges whose triggers are covered while the digest holds.
		type span struct{ first, last int }
		var pinned []span
		for _, rec := range reg.Records {
			if rec.Page != page {
				continue
			}
			section, first, last, found := Section(body, rec.Heading)
			place := fmt.Sprintf("%s %q", page, rec.Heading)
			switch {
			case !found:
				findings = append(findings, Finding{Place: place, Message: "record heading not found"})
			case Digest(section) != rec.SHA256:
				findings = append(findings, Finding{Place: place, Message: fmt.Sprintf("record changed (sha256 %s, pinned %s); review the section, then pin it again", Digest(section), rec.SHA256)})
			default:
				pinned = append(pinned, span{first, last})
			}
		}

		for _, line := range Extract(body) {
			inRecord := false
			for _, s := range pinned {
				if line.N >= s.first && line.N <= s.last {
					inRecord = true
					break
				}
			}
			if inRecord {
				continue
			}
			var covers [][2]int
			for _, c := range reg.Claims {
				if !claimOnPage(c, page) {
					continue
				}
				text := reSpace.ReplaceAllString(strings.TrimSpace(c.Text), " ")
				if text == "" {
					continue
				}
				for from := 0; ; {
					at := strings.Index(line.Text[from:], text)
					if at < 0 {
						break
					}
					covers = append(covers, [2]int{from + at, from + at + len(text)})
					used[c.ID+"\x00"+page] = true
					from += at + 1
				}
			}
			for _, t := range Triggers(line.Text) {
				covered := false
				for _, c := range covers {
					if t.Start >= c[0] && t.End <= c[1] {
						covered = true
						break
					}
				}
				if covered {
					continue
				}
				lo, hi := max(0, t.Start-60), min(len(line.Text), t.End+60)
				findings = append(findings, Finding{
					Place:   fmt.Sprintf("%s:%d", page, line.N),
					Message: fmt.Sprintf("unregistered %s %q in %q", t.Kind, t.Token, line.Text[lo:hi]),
				})
			}
		}
	}

	for _, c := range reg.Claims {
		for _, page := range c.Pages {
			if _, ok := pages[page]; ok && !used[c.ID+"\x00"+page] {
				findings = append(findings, Finding{Place: "claim " + c.ID, Message: fmt.Sprintf("text not found in the prose of %s; update the claim or remove it", page)})
			}
		}
	}
	return findings
}

func claimOnPage(c Claim, page string) bool {
	for _, p := range c.Pages {
		if p == page {
			return true
		}
	}
	return false
}

var (
	reDate       = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	reReleaseTag = regexp.MustCompile(`^tag (v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)\b`)
	// A public source names a repository path, a command or a tag. It never
	// names a private machine path.
	rePrivatePath = regexp.MustCompile(`(?:^|[\s(])(?:/Users/|/home/|~/|[A-Za-z]:\\)`)
)

func validate(reg *Registry) []Finding {
	var out []Finding
	bad := func(place, format string, args ...any) {
		out = append(out, Finding{Place: place, Message: fmt.Sprintf(format, args...)})
	}
	pageSet := make(map[string]bool, len(reg.Pages))
	for _, p := range reg.Pages {
		if pageSet[p] {
			bad("pages", "duplicate page %s", p)
		}
		pageSet[p] = true
	}
	for _, rec := range reg.Records {
		place := fmt.Sprintf("record %s %q", rec.Page, rec.Heading)
		if !pageSet[rec.Page] {
			bad(place, "page is not in pages")
		}
		if !strings.HasPrefix(rec.Heading, "#") {
			bad(place, "heading must be a Markdown heading line")
		}
		if len(rec.SHA256) != 64 {
			bad(place, "sha256 must be 64 hex digits")
		}
		if strings.TrimSpace(rec.Source) == "" {
			bad(place, "missing source")
		}
		if rePrivatePath.MatchString(rec.Source) {
			bad(place, "source names a private machine path")
		}
		if _, err := parseDate(rec.Verified); err != nil {
			bad(place, "verified: %v", err)
		}
	}
	seen := make(map[string]bool)
	for _, c := range reg.Claims {
		place := "claim " + c.ID
		if c.ID == "" {
			bad("claim ?", "missing id (text %q)", c.Text)
			continue
		}
		if seen[c.ID] {
			bad(place, "duplicate id")
		}
		seen[c.ID] = true
		if strings.TrimSpace(c.Text) == "" {
			bad(place, "missing text")
		}
		if len(c.Pages) == 0 {
			bad(place, "names no page")
		}
		for _, p := range c.Pages {
			if !pageSet[p] {
				bad(place, "page %s is not in pages", p)
			}
		}
		if !claimKinds[c.Kind] {
			bad(place, "unknown kind %q", c.Kind)
		}
		if strings.TrimSpace(c.Source) == "" {
			bad(place, "missing source")
		}
		if rePrivatePath.MatchString(c.Source) {
			bad(place, "source names a private machine path")
		}
		verified, err := parseDate(c.Verified)
		if err != nil {
			bad(place, "verified: %v", err)
		}
		if c.Kind == "wording" && !strings.HasPrefix(c.Source, "not a claim:") {
			bad(place, "a wording entry's source starts with \"not a claim:\" and says why")
		}
		if c.Kind == "release" {
			if !reReleaseTag.MatchString(c.Source) {
				bad(place, "a release claim's source starts with \"tag vX.Y.Z\"")
			}
			if c.RecheckBy != "" {
				bad(place, "a release claim has no recheck_by; its tag does not change")
			}
			continue
		}
		recheck, err := parseDate(c.RecheckBy)
		if err != nil {
			bad(place, "recheck_by: %v", err)
			continue
		}
		if verified.IsZero() {
			continue
		}
		limit := maxRecheckDays
		if c.Kind == "measurement" {
			limit = maxMeasurementDays
		}
		if days := int(recheck.Sub(verified).Hours() / 24); days < 0 || days > limit {
			bad(place, "recheck_by is %d days after verified; a %s claim allows 0 to %d", days, c.Kind, limit)
		}
	}
	return out
}

func parseDate(s string) (time.Time, error) {
	if !reDate.MatchString(s) {
		return time.Time{}, fmt.Errorf("%q is not YYYY-MM-DD", s)
	}
	return time.Parse(time.DateOnly, s)
}

// TagLookup reports whether a release tag exists.
type TagLookup func(tag string) (bool, error)

// Fresh is the publish-time check: no claim is past its check-again date,
// and the tag behind each release claim exists.
func Fresh(reg *Registry, today time.Time, tagExists TagLookup) []Finding {
	var out []Finding
	day := today.Format(time.DateOnly)
	for _, c := range reg.Claims {
		place := "claim " + c.ID
		if c.Kind == "release" {
			m := reReleaseTag.FindStringSubmatch(c.Source)
			if m == nil {
				out = append(out, Finding{Place: place, Message: "release source has no tag"})
				continue
			}
			ok, err := tagExists(m[1])
			switch {
			case err != nil:
				out = append(out, Finding{Place: place, Message: "tag lookup: " + err.Error()})
			case !ok:
				out = append(out, Finding{Place: place, Message: fmt.Sprintf("tag %s does not exist; a release claim describes a tagged release", m[1])})
			}
			continue
		}
		if c.RecheckBy != "" && c.RecheckBy < day {
			out = append(out, Finding{Place: place, Message: fmt.Sprintf("recheck_by %s has passed; check it against its source (%s), then set verified and recheck_by", c.RecheckBy, c.Source)})
		}
	}
	return out
}
