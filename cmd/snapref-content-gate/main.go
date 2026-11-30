// Command snapref-content-gate checks the public text of this repository
// against its claims registry, docs/claims.json.
//
// Every tracked Markdown file is a page unless the registry excludes it with
// a reason. Every number, absolute ("never", "only", "all"), promise, comparison,
// status word or data-handling statement in a registered page must sit inside
// a registered claim. A claim names its source (a repository path, a test or
// command, or a release tag), the date it was verified and, unless it
// describes a tagged release, the date by which it must be checked again.
// Fenced code, inline code, link targets, URLs and HTML are not prose and are
// not checked.
//
// The denylist of private names is a separate check: scripts/public-hygiene-scan.
//
// Usage:
//
//	snapref-content-gate check [-limit N]     coverage and registry rules (CI)
//	snapref-content-gate fresh [-today DATE]  check-again dates and release
//	                                          tags (before a publish)
//	snapref-content-gate pin PAGE HEADING     print the record digest of a
//	                                          section
//
// Run it from the repository root, or set -root. -registry reads another
// registry file, for example a draft. Exit status: 0 clean,
// 1 finding, 2 usage or setup error.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: snapref-content-gate check | fresh [-today YYYY-MM-DD] | pin PAGE HEADING  [-root DIR]")
		return 2
	}
	mode := args[0]
	flags := flag.NewFlagSet("snapref-content-gate "+mode, flag.ContinueOnError)
	flags.SetOutput(stderr)
	root := flags.String("root", ".", "repository root")
	registry := flags.String("registry", "", "registry file (default: ROOT/"+RegistryPath+")")
	today := flags.String("today", "", "date for the fresh check (default: today, UTC)")
	limit := flags.Int("limit", 200, "most findings to print (0: all)")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if *registry == "" {
		*registry = filepath.Join(*root, filepath.FromSlash(RegistryPath))
	}
	switch mode {
	case "check":
		if flags.NArg() != 0 || *today != "" {
			fmt.Fprintln(stderr, "snapref-content-gate: check takes no arguments")
			return 2
		}
		reg, err := LoadRegistry(*registry)
		if err != nil {
			fmt.Fprintln(stderr, "snapref-content-gate:", err)
			return 2
		}
		listed, err := trackedMarkdown(*root)
		if err != nil {
			fmt.Fprintln(stderr, "snapref-content-gate: list tracked Markdown:", err)
			return 2
		}
		findings := Discover(reg, listed)
		findings = append(findings, Check(*root, reg)...)
		return report(stdout, *limit, "check", findings, fmt.Sprintf("%d pages, %d claims, %d records", len(reg.Pages), len(reg.Claims), len(reg.Records)))
	case "fresh":
		if flags.NArg() != 0 {
			fmt.Fprintln(stderr, "snapref-content-gate: fresh takes no arguments")
			return 2
		}
		day := time.Now().UTC()
		if *today != "" {
			parsed, err := parseDate(*today)
			if err != nil {
				fmt.Fprintln(stderr, "snapref-content-gate: -today:", err)
				return 2
			}
			day = parsed
		}
		reg, err := LoadRegistry(*registry)
		if err != nil {
			fmt.Fprintln(stderr, "snapref-content-gate:", err)
			return 2
		}
		return report(stdout, *limit, "fresh", Fresh(reg, day, gitTagExists(*root)), fmt.Sprintf("%d claims as of %s", len(reg.Claims), day.Format(time.DateOnly)))
	case "pin":
		if flags.NArg() != 2 {
			fmt.Fprintln(stderr, "usage: snapref-content-gate pin PAGE HEADING")
			return 2
		}
		page, heading := flags.Arg(0), flags.Arg(1)
		body, err := os.ReadFile(filepath.Join(*root, filepath.FromSlash(page)))
		if err != nil {
			fmt.Fprintln(stderr, "snapref-content-gate:", err)
			return 2
		}
		section, _, _, ok := Section(string(body), heading)
		if !ok {
			fmt.Fprintf(stderr, "snapref-content-gate: %s has no heading line %q\n", page, heading)
			return 2
		}
		fmt.Fprintln(stdout, Digest(section))
		return 0
	default:
		fmt.Fprintf(stderr, "snapref-content-gate: unknown mode %q (check, fresh, pin)\n", mode)
		return 2
	}
}

func report(w io.Writer, limit int, mode string, findings []Finding, summary string) int {
	for i, f := range findings {
		if limit > 0 && i == limit {
			fmt.Fprintf(w, "... %d more (-limit 0 prints all)\n", len(findings)-limit)
			break
		}
		fmt.Fprintln(w, f)
	}
	if len(findings) > 0 {
		fmt.Fprintf(w, "snapref-content-gate %s: %d finding(s); %s\n", mode, len(findings), summary)
		return 1
	}
	fmt.Fprintf(w, "snapref-content-gate %s: clean; %s\n", mode, summary)
	return 0
}

// trackedMarkdown lists the Markdown files Git tracks under root. The
// tracked files are what a publish makes public.
func trackedMarkdown(root string) ([]string, error) {
	cmd := exec.Command("git", "ls-files", "-z", "--", "*.md")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// gitTagExists asks Git in root whether refs/tags/<tag> exists.
func gitTagExists(root string) TagLookup {
	return func(tag string) (bool, error) {
		cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", "refs/tags/"+tag)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
				return false, nil
			}
			return false, err
		}
		return strings.TrimSpace(string(out)) != "", nil
	}
}
