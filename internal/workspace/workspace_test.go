package workspace

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// tarball packs files under a top-level folder, as GitHub does.
func tarball(t *testing.T, files map[string]string, top string) []byte {
	t.Helper()
	src := t.TempDir()
	for name, body := range files {
		p := filepath.Join(src, top, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command("tar", "-cz", "-C", src, top).Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestChangesAndReset(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "ws")
	repo := tarball(t, map[string]string{"package.json": "{}", "src/a.js": "a", "src/b.js": "b"}, "owner-repo-abc123")
	w, err := Create(ctx, dir, bytes.NewReader(repo))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := w.Changed(ctx); len(got) != 0 {
		t.Fatalf("fresh workspace has changes: %v", got)
	}

	// An upgrade rewrites package.json; a fix edits one file and adds another.
	if err := w.Apply(ctx, bytes.NewReader(tarball(t, map[string]string{"package.json": `{"v":2}`}, "."))); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "src/a.js"), []byte("a2"), 0o644)
	os.WriteFile(filepath.Join(dir, "src/c.js"), []byte("c"), 0o644)
	os.Remove(filepath.Join(dir, "src/b.js"))

	got, err := w.Changed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	if want := []string{"package.json", "src/a.js", "src/b.js", "src/c.js"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Changed() = %v, want %v", got, want)
	}
	files, err := w.Files(got)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files["src/b.js"]; ok || files["src/a.js"] != "a2" || len(files) != 3 {
		t.Fatalf("Files() = %v", files)
	}

	if err := w.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.Changed(ctx); len(got) != 0 {
		t.Fatalf("changes after Reset: %v", got)
	}
}
