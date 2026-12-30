// Package agent runs Elves: it tries each outdated dependency of a project on
// the bench, repairs what breaks, rejects what misbehaves, and opens a pull
// request for every upgrade that comes out clean and passing.
package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path"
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
	a.logf("Fetching %s@%s through the GitHub connector", repo.FullName, repo.DefaultBranch)
	tarball, err := a.download(ctx, repo)
	if err != nil {
		return nil, err
	}
	ws, err := workspace.Create(ctx, a.Dir, bytes.NewReader(tarball))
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
	upgrades, err := npm.ParseOutdated([]byte(res.Output))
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
		t, err := a.trial(ctx, ws, up)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", up, err)
		}
		report.Trials = append(report.Trials, t)
		if err := ws.Reset(ctx); err != nil {
			return nil, err
		}
		a.logf("  rolled the bench back to the checkpoint")
		if err := a.Bench.Restore(ctx, baseline); err != nil {
			return nil, err
		}
	}

	a.logf("Reading the bench's egress audit")
	denied, err := a.Bench.Denied(ctx, report.Trials[0].Start.Add(-clockSlack))
	if err != nil {
		return nil, err
	}
	report.attribute(denied)

	if a.OpenPRs {
		for _, t := range report.Trials {
			if !t.Verdict.Ships() {
				continue
			}
			if t.PR, err = a.GitHub.OpenPullRequest(ctx, repo.FullName, t.change(repo.DefaultBranch)); err != nil {
				return nil, fmt.Errorf("%s: %w", t.Upgrade, err)
			}
			a.logf("Opened %s", t.PR)
		}
	}
	return report, nil
}

// trial tries one upgrade on the bench, which starts at the baseline.
func (a *Agent) trial(ctx context.Context, ws *workspace.Workspace, up npm.Upgrade) (*Trial, error) {
	t := &Trial{Upgrade: up}
	a.logf("%s", up)
	if err := a.Bench.Mark(ctx); err != nil {
		return nil, err
	}
	t.Start = time.Now()
	defer func() { t.End = time.Now() }()

	res, err := a.Bench.Run(ctx, "cd project && npm install "+up.Spec(), npmTimeout)
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		t.Verdict, t.Output = Broken, res.Output
		a.logf("  ✗ install failed")
		return t, nil
	}
	if t.Touched, err = a.Bench.Touched(ctx); err != nil {
		return nil, err
	}
	if len(t.Touched) > 0 {
		t.Verdict = Quarantined
		a.logf("  ⚠ wrote outside the project: %s", strings.Join(t.Touched, ", "))
		return t, nil
	}
	if err := a.pull(ctx, ws, manifests); err != nil {
		return nil, err
	}

	for attempt := 0; ; attempt++ {
		res, err := a.Bench.Run(ctx, "cd project && npm test", npmTimeout)
		if err != nil {
			return nil, err
		}
		if t.Touched, err = a.Bench.Touched(ctx); err != nil {
			return nil, err
		}
		if len(t.Touched) > 0 {
			t.Verdict = Quarantined
			a.logf("  ⚠ wrote outside the project: %s", strings.Join(t.Touched, ", "))
			return t, nil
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
		if err := a.repair(ctx, ws, t); err != nil {
			return nil, err
		}
	}
}

// repair has Claude edit the brain's copy, then copies its edits to the bench.
func (a *Agent) repair(ctx context.Context, ws *workspace.Workspace, t *Trial) error {
	summary, err := a.Fixer(ctx, fix.Request{Dir: ws.Dir, Upgrade: t.Upgrade.String(), Failure: t.Output})
	if err != nil {
		return err
	}
	t.Fix = summary
	a.logf("  Claude: %s", summary)
	// The fixer may not touch the manifests; put the bench's back.
	if err := a.pull(ctx, ws, manifests); err != nil {
		return err
	}
	changed, err := ws.Changed(ctx)
	if err != nil {
		return err
	}
	files, err := ws.Files(changed)
	if err != nil {
		return err
	}
	var edited []string
	for p := range files {
		if !isManifest(p) {
			edited = append(edited, p)
		}
	}
	if len(edited) == 0 {
		return nil
	}
	tarball, err := ws.Tar(ctx, edited)
	if err != nil {
		return err
	}
	return a.Bench.Overlay(ctx, bytes.NewReader(tarball))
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

// pull copies files from the bench's project into the workspace.
func (a *Agent) pull(ctx context.Context, ws *workspace.Workspace, paths []string) error {
	tarball, err := a.Bench.Fetch(ctx, paths)
	if err != nil {
		return err
	}
	return ws.Apply(ctx, bytes.NewReader(tarball))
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

func (a *Agent) download(ctx context.Context, repo github.Repo) ([]byte, error) {
	body, err := a.GitHub.Tarball(ctx, repo.FullName, repo.DefaultBranch)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(body)
}

func (a *Agent) logf(format string, args ...any) {
	fmt.Fprintf(a.Log, format+"\n", args...)
}

func isManifest(p string) bool {
	for _, m := range manifests {
		if path.Clean(p) == m {
			return true
		}
	}
	return false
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
