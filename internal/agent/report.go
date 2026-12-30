package agent

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Pradumnasaraf/elves/internal/bench"
	"github.com/Pradumnasaraf/elves/internal/github"
	"github.com/Pradumnasaraf/elves/internal/npm"
	"github.com/Pradumnasaraf/elves/internal/workspace"
)

// Verdict is what Elves decided about one upgrade.
type Verdict string

const (
	Passed      Verdict = "passed"      // tests pass as is
	Fixed       Verdict = "fixed"       // tests pass after Claude adapted the code
	Broken      Verdict = "broken"      // install or tests fail; rolled back
	Quarantined Verdict = "quarantined" // tried to reach the network or wrote outside the project; rolled back
)

// Ships reports whether the upgrade gets a pull request.
func (v Verdict) Ships() bool { return v == Passed || v == Fixed }

// Trial is one upgrade tried on the bench.
type Trial struct {
	Upgrade    npm.Upgrade
	Start, End time.Time
	Verdict    Verdict
	Denied     []bench.Attempt // connections the network policy refused
	Touched    []string        // files written outside the project
	Tampered   string          // how package.json changed beyond the upgrade
	Fix        string          // Claude's summary of its change
	Output     string          // the last failing output
	Files      map[string]workspace.File
	Diff       string
	PR         string
	PRError    string
}

// Report is the outcome of one run.
type Report struct {
	Repo, Base, Bench string
	Trials            []*Trial
}

// attribute gives each refused connection to every trial whose time window,
// widened by clockSlack, contains it, and quarantines those trials. When
// windows overlap, both trials are blamed rather than risk shipping the
// guilty one.
func (r *Report) attribute(denied []bench.Attempt) {
	for _, t := range r.Trials {
		seen := map[string]bool{}
		for _, d := range denied {
			if d.At.Before(t.Start.Add(-clockSlack)) || d.At.After(t.End.Add(clockSlack)) {
				continue
			}
			t.Verdict = Quarantined
			if key := fmt.Sprintf("%s %s:%d", d.Protocol, d.Host, d.Port); !seen[key] {
				seen[key] = true
				t.Denied = append(t.Denied, d)
			}
		}
	}
}

// change is the pull request for a shipped trial, based on the commit sha it
// was tested against.
func (t *Trial) change(base, sha string) github.Change {
	title := fmt.Sprintf("Upgrade %s from %s to %s", t.Upgrade.Name, t.Upgrade.Current, t.Upgrade.Latest)
	if t.Upgrade.Current == "" {
		title = fmt.Sprintf("Add %s %s", t.Upgrade.Name, t.Upgrade.Latest)
	}
	files := make(map[string]github.File, len(t.Files))
	for p, f := range t.Files {
		files[p] = github.File{Content: f.Content, Executable: f.Executable}
	}
	return github.Change{
		Base:          base,
		BaseSHA:       sha,
		Branch:        "elves/" + strings.TrimPrefix(strings.ReplaceAll(t.Upgrade.Name, "/", "-"), "@") + "-" + t.Upgrade.Latest,
		Title:         title,
		CommitMessage: title,
		Body:          t.markdown(),
		Files:         files,
	}
}

func (t *Trial) markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Elves tried `%s` on a locked-down Sprite: no secrets, outbound traffic limited to package registries, rolled back afterwards.\n\n", t.Upgrade.Spec())
	switch t.Verdict {
	case Passed:
		b.WriteString("- The tests pass with no code changes.\n")
	case Fixed:
		fmt.Fprintf(&b, "- The tests failed after the upgrade. Claude Code adapted the code, and they now pass: %s\n", t.Fix)
	}
	b.WriteString("- During install and tests no outbound connection was refused, no file outside the project changed, and package.json changed only in this dependency's entry.\n")
	return b.String()
}

// Markdown renders the report.
func (r *Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Elves report for %s@%s\n\nBench: Sprite `%s`, outbound traffic limited to package registries, rolled back after every upgrade.\n\n", r.Repo, r.Base, r.Bench)
	if len(r.Trials) == 0 {
		b.WriteString("Every dependency is up to date.\n")
		return b.String()
	}
	b.WriteString("| Change | Verdict | Details |\n|---|---|---|\n")
	trials := append([]*Trial(nil), r.Trials...)
	sort.SliceStable(trials, func(i, j int) bool { return rank(trials[i].Verdict) < rank(trials[j].Verdict) })
	for _, t := range trials {
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", t.Upgrade, t.Verdict, t.details())
	}
	return b.String()
}

func (t *Trial) details() string {
	var parts []string
	for _, d := range t.Denied {
		parts = append(parts, fmt.Sprintf("refused %s to `%s:%d` (%s)", d.Protocol, d.Host, d.Port, d.Reason))
	}
	for _, f := range t.Touched {
		parts = append(parts, fmt.Sprintf("wrote `%s`", f))
	}
	if t.Tampered != "" {
		parts = append(parts, t.Tampered)
	}
	switch {
	case t.Verdict == Fixed:
		parts = append(parts, "Claude: "+strings.TrimSuffix(t.Fix, "."))
	case t.Verdict == Broken:
		parts = append(parts, "tests fail")
	}
	if t.PR != "" {
		parts = append(parts, t.PR)
	}
	if t.PRError != "" {
		parts = append(parts, "pull request failed: "+t.PRError)
	}
	return strings.ReplaceAll(strings.Join(parts, "; "), "|", `\|`)
}

func rank(v Verdict) int {
	switch v {
	case Quarantined:
		return 0
	case Broken:
		return 1
	case Fixed:
		return 2
	}
	return 3
}
