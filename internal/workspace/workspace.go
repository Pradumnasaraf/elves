// Package workspace keeps the brain's copy of the project's source, under
// git, so the agent can tell exactly which files an upgrade or a fix changed.
package workspace

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Workspace is a git checkout of the project at its default branch.
type Workspace struct {
	Dir string
}

// Create unpacks a GitHub repository tarball into dir, which must not exist,
// and commits it as the baseline. Missing parent folders are created.
func Create(ctx context.Context, dir string, tarball io.Reader) (*Workspace, error) {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, err
	}
	w := &Workspace{Dir: dir}
	if err := w.untar(ctx, tarball, "--strip-components=1"); err != nil {
		return nil, err
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "-A"},
		{"-c", "user.name=elves", "-c", "user.email=elves@localhost", "commit", "-q", "-m", "baseline"},
	} {
		if _, err := w.git(ctx, args...); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// Apply unpacks a tarball of project files over the workspace.
func (w *Workspace) Apply(ctx context.Context, tarball io.Reader) error {
	return w.untar(ctx, tarball)
}

// Changed lists the files that differ from the baseline, deleted ones
// included.
func (w *Workspace) Changed(ctx context.Context) ([]string, error) {
	out, err := w.git(ctx, "status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, rec := range strings.Split(out, "\x00") {
		if len(rec) > 3 {
			paths = append(paths, rec[3:])
		}
	}
	return paths, nil
}

// Diff is the change from the baseline as a unified diff.
func (w *Workspace) Diff(ctx context.Context) (string, error) {
	if _, err := w.git(ctx, "add", "-A"); err != nil {
		return "", err
	}
	return w.git(ctx, "diff", "--cached")
}

// Files returns the contents of the given paths. A deleted path is absent.
func (w *Workspace) Files(paths []string) (map[string]string, error) {
	files := make(map[string]string, len(paths))
	for _, p := range paths {
		b, err := os.ReadFile(filepath.Join(w.Dir, p))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files[p] = string(b)
	}
	return files, nil
}

// Tar returns the given paths as a gzipped tarball.
func (w *Workspace) Tar(ctx context.Context, paths []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "tar", append([]string{"-cz", "-C", w.Dir, "--"}, paths...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("tar %s: %w: %s", strings.Join(paths, ", "), err, stderr.String())
	}
	return out, nil
}

// Reset puts the workspace back to the baseline.
func (w *Workspace) Reset(ctx context.Context) error {
	if _, err := w.git(ctx, "reset", "-q", "--hard"); err != nil {
		return err
	}
	_, err := w.git(ctx, "clean", "-q", "-fd")
	return err
}

func (w *Workspace) untar(ctx context.Context, r io.Reader, flags ...string) error {
	cmd := exec.CommandContext(ctx, "tar", append([]string{"-xz", "-C", w.Dir}, flags...)...)
	cmd.Stdin = r
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("untar into %s: %w: %s", w.Dir, err, out)
	}
	return nil
}

func (w *Workspace) git(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = w.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
