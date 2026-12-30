package github

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeGitHub answers the calls OpenPullRequest makes and records them.
func fakeGitHub(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("%s %s carries an Authorization header; the gateway adds it", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body)))
		switch r.Method + " " + r.URL.Path {
		case "POST /repos/o/r/git/trees":
			io.WriteString(w, `{"sha":"tree"}`)
		case "POST /repos/o/r/git/commits":
			io.WriteString(w, `{"sha":"commit"}`)
		case "POST /repos/o/r/git/refs":
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{}`)
		case "POST /repos/o/r/pulls":
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"html_url":"https://github.com/o/r/pull/7"}`)
		default:
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestOpenPullRequest(t *testing.T) {
	srv, calls := fakeGitHub(t)
	pkg := "{}"
	url, err := New(srv.URL).OpenPullRequest(context.Background(), "o/r", Change{
		Base: "main", BaseSHA: "base", Branch: "elves/semver-7.8.6",
		Title: "Upgrade semver", Body: "body", CommitMessage: "Upgrade semver",
		Files: map[string]File{
			"package.json": {Content: &pkg},
			"bin/cli.js":   {Content: &pkg, Executable: true},
			"src/old.js":   {},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if url != "https://github.com/o/r/pull/7" {
		t.Fatalf("url = %q", url)
	}
	if len(*calls) != 4 {
		t.Fatalf("got %d calls: %v", len(*calls), *calls)
	}
	tree := (*calls)[0]
	for _, want := range []string{`"base_tree":"base"`, `"mode":"100755","path":"bin/cli.js"`, `"path":"src/old.js","sha":null`} {
		if !strings.Contains(tree, want) {
			t.Errorf("tree request lacks %s: %s", want, tree)
		}
	}
	var commit struct {
		Tree    string   `json:"tree"`
		Parents []string `json:"parents"`
	}
	json.Unmarshal([]byte(strings.SplitN((*calls)[1], " ", 3)[2]), &commit)
	if commit.Tree != "tree" || len(commit.Parents) != 1 || commit.Parents[0] != "base" {
		t.Fatalf("commit request = %s", (*calls)[1])
	}
	if !strings.Contains((*calls)[2], `"ref":"refs/heads/elves/semver-7.8.6"`) || !strings.Contains((*calls)[2], `"sha":"commit"`) {
		t.Fatalf("ref request = %s", (*calls)[2])
	}
}

func TestErrorsCarryGitHubsMessage(t *testing.T) {
	srv, _ := fakeGitHub(t)
	_, err := New(srv.URL).Repo(context.Background(), "o/missing")
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "Not Found") {
		t.Fatalf("err = %v", err)
	}
}
