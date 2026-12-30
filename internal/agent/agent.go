// Package agent runs Elves: it tries each outdated dependency of a project on
// the bench, repairs what breaks, rejects what misbehaves, and opens a pull
// request for every upgrade that comes out clean and passing.
package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Pradumnasaraf/elves/internal/bench"
	"github.com/Pradumnasaraf/elves/internal/fix"
	"github.com/Pradumnasaraf/elves/internal/github"
	"github.com/Pradumnasaraf/elves/internal/npm"
	"github.com/Pradumnasaraf/elves/internal/workspace"
)

const (
	baseline = "elves-baseline"
	// clockSlack absorbs clock differences between the brain and the audit.
	clockSlack = 2 * time.Second
	npmTimeout = 10 * time.Minute
)

// manifests are the files an upgrade itself changes.
var manifests = []string{"package.json", "package-lock.json"}

// Agent holds what one run needs.
type Agent struct {
	Repo     string
	Bench    *bench.Bench
	GitHub   *github.Client
	Try      []npm.Upgrade // packages to try adding, after the outdated ones
	Fixer    func(context.Context, fix.Request) (string, error)
	Dir      string // where the brain keeps its copy of the source
	MaxFixes int
	OpenPRs  bool
	Log      io.Writer
}

// Run tries every outdated dependency of the repository and returns what
// happened to each.
func (a *Agent) Run(ctx context.Context) (*Report, error) {
	repo, err := a.GitHub.Repo(ctx, a.Repo)
	if err != nil {
		return nil, err
	}
	sha, err := a.GitHub.Head(ctx, repo.FullName, repo.DefaultBranch)
	if err != nil {
		return nil, err
	}
	a.logf("Fetching %s@%s through the GitHub connector", repo.FullName, repo.DefaultBranch)
	tarball, err := a.download(ctx, repo.FullName, sha)
	if err != nil {
		return nil, err
	}
	ws, err := workspace.Create(ctx, a.Dir, bytes.NewReader(tarball))
	if err != nil {
		return nil, err
	}
	pkg, err := os.ReadFile(filepath.Join(ws.Dir, "package.json"))
	if err != nil {
		return nil, err
	}

	a.logf("Locking down bench %s: package registries only, no secrets", a.Bench.Name())
	if err := a.Bench.Lockdown(ctx); err != nil {
		return nil, err
	}
	if err := a.Bench.Load(ctx, bytes.NewReader(tarball)); err != nil {
		return nil, err
	}
	if err := a.npm(ctx, "ci", "install the current dependencies"); err != nil {
		return nil, err
	}
	if err := a.npm(ctx, "test", "run the tests before any upgrade"); err != nil {
		return nil, err
	}
	res, err := a.Bench.Run(ctx, "cd project && npm outdated --json", npmTimeout)
	if err != nil {
		return nil, err
	}
	// npm outdated exits 1 when something is outdated; more means it failed.
	if res.Code > 1 {
		return nil, fmt.Errorf("npm outdated failed:\n%s", tail(res.Output, 4000))
	}
	upgrades, err := npm.ParseOutdated([]byte(res.Stdout))
	if err != nil {
		return nil, err
	}
	upgrades = append(upgrades, a.Try...)
	report := &Report{Repo: repo.FullName, Base: repo.DefaultBranch, Bench: a.Bench.Name()}
	if len(upgrades) == 0 {
		a.logf("Every dependency is up to date and there is nothing to try")
		return report, nil
	}
	a.logf("To try: %s", joinUpgrades(upgrades))
	if err := a.Bench.Checkpoint(ctx, baseline); err != nil {
		return nil, err
	}

	for _, up := range upgrades {
		t, err := a.trial(ctx, ws, pkg, up)
		// Whatever happened, the next trial starts clean.
		if rerr := a.rollBack(ctx, ws); rerr != nil && err == nil {
			err = rerr
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", up, err)
		}
		report.Trials = append(report.Trials, t)
	}

	a.logf("Reading the bench's egress audit")
	first, last := report.Trials[0], report.Trials[len(report.Trials)-1]
	denied, err := a.Bench.Denied(ctx, first.Start.Add(-clockSlack), last.End.Add(clockSlack))
	if err != nil {
		return nil, err
	}
	report.attribute(denied)

	if a.OpenPRs {
		for _, t := range report.Trials {
			if !t.Verdict.Ships() {
				continue
			}
			t.PR, err = a.GitHub.OpenPullRequest(ctx, repo.FullName, t.change(repo.DefaultBranch, sha))
			if err != nil {
				t.PRError = err.Error()
				a.logf("Could not open a pull request for %s: %v", t.Upgrade, err)
				continue
			}
			a.logf("Opened %s", t.PR)
		}
	}
	return report, nil
}

// trial tries one upgrade on the bench, which starts at the baseline. pkg is
// the baseline package.json.
func (a *Agent) trial(ctx context.Context, ws *workspace.Workspace, pkg []byte, up npm.Upgrade) (*Trial, error) {
	t := &Trial{Upgrade: up}
	a.logf("%s", up)
	t.Start = time.Now()
	defer func() { t.End = time.Now() }()

	res, err := a.Bench.Run(ctx, "cd project && npm install "+bench.Quote([]string{up.Spec()}), npmTimeout)
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		t.Verdict, t.Output = Broken, res.Output
		a.logf("  ✗ install failed")
		return t, nil
	}
	if suspicious, err := a.inspect(ctx, ws, pkg, t); err != nil || suspicious {
		return t, err
	}

	// edited holds every source file Claude has changed in this trial, so a
	// file it edits and later reverts is synced back to the bench too.
	var edited []string
	for attempt := 0; ; attempt++ {
		res, err := a.Bench.Run(ctx, "cd project && npm test", npmTimeout)
		if err != nil {
			return nil, err
		}
		if suspicious, err := a.inspect(ctx, ws, pkg, t); err != nil || suspicious {
			return t, err
		}
		if res.OK() {
			t.Verdict = Passed
			if attempt > 0 {
				t.Verdict = Fixed
			}
			a.logf("  ✓ tests pass")
			return t, a.collect(ctx, ws, t)
		}
		t.Output = res.Output
		if attempt == a.MaxFixes {
			t.Verdict = Broken
			a.logf("  ✗ tests still fail")
			return t, nil
		}
		a.logf("  ✗ tests fail; asking Claude to adapt the code (attempt %d of %d)", attempt+1, a.MaxFixes)
		if edited, err = a.repair(ctx, ws, t, edited); err != nil {
			return nil, err
		}
	}
}

// inspect pulls the manifests from the bench and quarantines the trial if the
// package wrote outside the project or changed package.json beyond its own
// entry.
func (a *Agent) inspect(ctx context.Context, ws *workspace.Workspace, pkg []byte, t *Trial) (bool, error) {
	touched, err := a.Bench.Touched(ctx, t.Start)
	if err != nil {
		return false, err
	}
	if len(touched) > 0 {
		t.Verdict, t.Touched = Quarantined, touched
		a.logf("  ⚠ wrote outside the project: %s", strings.Join(touched, ", "))
		return true, nil
	}
	if err := a.pull(ctx, ws, manifests); err != nil {
		return false, err
	}
	after, err := os.ReadFile(filepath.Join(ws.Dir, "package.json"))
	if err != nil {
		return false, err
	}
	if err := npm.CheckManifest(pkg, after, t.Upgrade.Name); err != nil {
		t.Verdict, t.Tampered = Quarantined, err.Error()
		a.logf("  ⚠ %v", err)
		return true, nil
	}
	return false, nil
}

// repair has Claude edit the brain's copy, then makes the bench's copy of
// every file Claude has touched in this trial match it.
func (a *Agent) repair(ctx context.Context, ws *workspace.Workspace, t *Trial, edited []string) ([]string, error) {
	summary, err := a.Fixer(ctx, fix.Request{Dir: ws.Dir, Upgrade: t.Upgrade.String(), Failure: t.Output})
	if err != nil {
		return nil, err
	}
	t.Fix = summary
	a.logf("  Claude: %s", summary)
	// The fixer may not touch the manifests; put the bench's back.
	if err := a.pull(ctx, ws, manifests); err != nil {
		return nil, err
	}
	changed, err := ws.Changed(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range changed {
		if !slices.Contains(manifests, p) && !slices.Contains(edited, p) {
			edited = append(edited, p)
		}
	}
	files, err := ws.Files(edited)
	if err != nil {
		return nil, err
	}
	var present, gone []string
	for _, p := range edited {
		if files[p].Content == nil {
			gone = append(gone, p)
		} else {
			present = append(present, p)
		}
	}
	if len(gone) > 0 {
		if err := a.Bench.Remove(ctx, gone); err != nil {
			return nil, err
		}
	}
	if len(present) > 0 {
		tarball, err := ws.Tar(ctx, present)
		if err != nil {
			return nil, err
		}
		if err := a.Bench.Overlay(ctx, bytes.NewReader(tarball)); err != nil {
			return nil, err
		}
	}
	return edited, nil
}

// collect records the files a shipped upgrade changes.
func (a *Agent) collect(ctx context.Context, ws *workspace.Workspace, t *Trial) error {
	changed, err := ws.Changed(ctx)
	if err != nil {
		return err
	}
	if t.Files, err = ws.Files(changed); err != nil {
		return err
	}
	t.Diff, err = ws.Diff(ctx)
	return err
}

// rollBack returns the workspace and the bench to the baseline.
func (a *Agent) rollBack(ctx context.Context, ws *workspace.Workspace) error {
	if err := ws.Reset(ctx); err != nil {
		return err
	}
	a.logf("  rolled the bench back to the checkpoint")
	return a.Bench.Restore(ctx, baseline)
}

// pull copies files from the bench's project into the workspace.
func (a *Agent) pull(ctx context.Context, ws *workspace.Workspace, paths []string) error {
	tarball, err := a.Bench.Fetch(ctx, paths)
	if err != nil {
		return err
	}
	return ws.Apply(ctx, bytes.NewReader(tarball), paths)
}

func (a *Agent) npm(ctx context.Context, args, what string) error {
	res, err := a.Bench.Run(ctx, "cd project && npm "+args, npmTimeout)
	if err != nil {
		return err
	}
	if !res.OK() {
		return fmt.Errorf("npm %s failed, so Elves cannot %s:\n%s", args, what, tail(res.Output, 4000))
	}
	return nil
}

func (a *Agent) download(ctx context.Context, repo, sha string) ([]byte, error) {
	body, err := a.GitHub.Tarball(ctx, repo, sha)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(body)
}

func (a *Agent) logf(format string, args ...any) {
	fmt.Fprintf(a.Log, format+"\n", args...)
}

func joinUpgrades(ups []npm.Upgrade) string {
	names := make([]string, len(ups))
	for i, u := range ups {
		names[i] = u.String()
	}
	return strings.Join(names, ", ")
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
