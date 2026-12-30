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
	if err := untar(ctx, dir, tarball, "--strip-components=1"); err != nil {
		return nil, err
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "-A", "-f"},
		{"-c", "user.name=elves", "-c", "user.email=elves@localhost", "commit", "-q", "-m", "baseline"},
	} {
		if _, err := w.git(ctx, args...); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// Apply unpacks the named regular files from a tarball over the workspace and
// ignores anything else in it, so a tarball from the bench can only change
// the files that were asked for.
func (w *Workspace) Apply(ctx context.Context, tarball io.Reader, paths []string) error {
	tmp, err := os.MkdirTemp("", "elves-apply-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := untar(ctx, tmp, tarball); err != nil {
		return err
	}
	for _, p := range paths {
		info, err := os.Lstat(filepath.Join(tmp, p))
		if err != nil {
			return fmt.Errorf("apply %s: %w", p, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("apply %s: not a regular file", p)
		}
		b, err := os.ReadFile(filepath.Join(tmp, p))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(w.Dir, p), b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Changed lists the files that differ from the baseline, deleted ones
// included.
func (w *Workspace) Changed(ctx context.Context) ([]string, error) {
	out, err := w.git(ctx, "status", "--porcelain", "-z", "--untracked-files=all", "--ignored=traditional")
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
	if _, err := w.git(ctx, "add", "-A", "-f"); err != nil {
		return "", err
	}
	return w.git(ctx, "diff", "--cached")
}

// File is one file's new state. A nil Content means the file was deleted.
type File struct {
	Content    *string
	Executable bool
}

// Files returns the state of the given paths.
func (w *Workspace) Files(paths []string) (map[string]File, error) {
	files := make(map[string]File, len(paths))
	for _, p := range paths {
		full := filepath.Join(w.Dir, p)
		info, err := os.Lstat(full)
		if os.IsNotExist(err) {
			files[p] = File{}
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", p)
		}
		b, err := os.ReadFile(full)
		if err != nil {
			return nil, err
		}
		content := string(b)
		files[p] = File{Content: &content, Executable: info.Mode()&0o111 != 0}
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
	_, err := w.git(ctx, "clean", "-q", "-fdx")
	return err
}

func untar(ctx context.Context, dir string, r io.Reader, flags ...string) error {
	cmd := exec.CommandContext(ctx, "tar", append([]string{"-xz", "-C", dir}, flags...)...)
	cmd.Stdin = r
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("untar into %s: %w: %s", dir, err, out)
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
