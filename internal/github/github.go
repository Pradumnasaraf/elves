// Package github talks to the GitHub REST API through a Sprites connector.
//
// The connector's gateway adds the credential to each request on its way out,
// so this client never holds a token, and neither does the Sprite it runs on.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

// Client calls GitHub through one connector gateway.
type Client struct {
	gateway string
	http    *http.Client
}

// New returns a Client for the gateway URL of a GitHub connector, such as
// http://sprite.internal/v1/gateway/github/ID.
func New(gateway string) *Client {
	return &Client{gateway: strings.TrimSuffix(gateway, "/"), http: http.DefaultClient}
}

// gatewayBase is where a Sprite reaches its connectors.
const gatewayBase = "http://sprite.internal/v1/gateway"

// Discover returns a Client for the GitHub connector this Sprite may use.
func Discover(ctx context.Context) (*Client, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, gatewayBase+"/list?provider=github", nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list connectors: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, statusError("list connectors", resp)
	}
	var list struct {
		Connections []struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
		} `json:"connections"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, fmt.Errorf("list connectors: %w", err)
	}
	for _, c := range list.Connections {
		if c.Provider == "github" {
			return New(gatewayBase + "/github/" + c.ID), nil
		}
	}
	return nil, fmt.Errorf("no GitHub connector grants this Sprite access; connect one in the Fly.io dashboard")
}

// Repo is the part of a repository the agent needs.
type Repo struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
}

// Repo returns the repository owner/name.
func (c *Client) Repo(ctx context.Context, repo string) (Repo, error) {
	var r Repo
	err := c.do(ctx, http.MethodGet, "/repos/"+repo, nil, &r)
	return r, err
}

// Head returns the commit SHA a branch points to.
func (c *Client) Head(ctx context.Context, repo, branch string) (string, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	err := c.do(ctx, http.MethodGet, "/repos/"+repo+"/git/ref/heads/"+branch, nil, &ref)
	return ref.Object.SHA, err
}

// Tarball returns a gzipped tarball of the repository at ref. Its entries
// sit under one top-level folder, which the caller strips.
func (c *Client) Tarball(ctx context.Context, repo, ref string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.gateway+"/repos/"+repo+"/tarball/"+ref, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s@%s: %w", repo, ref, err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, statusError("download "+repo+"@"+ref, resp)
	}
	return resp.Body, nil
}

// File is one file's new state in a Change. A nil Content deletes it.
type File struct {
	Content    *string
	Executable bool
}

// Change is one pull request to open: a new branch from the commit BaseSHA
// with Files written over it in a single commit. Basing it on the commit
// the change was tested against, not the branch's current head, means the
// pull request shows conflicts instead of undoing newer work.
type Change struct {
	Base, BaseSHA, Branch string
	Title, Body           string
	CommitMessage         string
	Files                 map[string]File
}

// OpenPullRequest commits the change on a new branch and opens a pull
// request for it. It returns the pull request's URL.
func (c *Client) OpenPullRequest(ctx context.Context, repo string, ch Change) (string, error) {
	var tree struct {
		SHA string `json:"sha"`
	}
	if err := c.do(ctx, http.MethodPost, "/repos/"+repo+"/git/trees",
		map[string]any{"base_tree": ch.BaseSHA, "tree": treeEntries(ch.Files)}, &tree); err != nil {
		return "", err
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := c.do(ctx, http.MethodPost, "/repos/"+repo+"/git/commits",
		map[string]any{"message": ch.CommitMessage, "tree": tree.SHA, "parents": []string{ch.BaseSHA}}, &commit); err != nil {
		return "", err
	}
	if err := c.do(ctx, http.MethodPost, "/repos/"+repo+"/git/refs",
		map[string]any{"ref": "refs/heads/" + ch.Branch, "sha": commit.SHA}, nil); err != nil {
		return "", err
	}
	var pr struct {
		HTMLURL string `json:"html_url"`
	}
	if err := c.do(ctx, http.MethodPost, "/repos/"+repo+"/pulls",
		map[string]any{"title": ch.Title, "head": ch.Branch, "base": ch.Base, "body": ch.Body}, &pr); err != nil {
		return "", err
	}
	return pr.HTMLURL, nil
}

// treeEntries is the tree API's list of changes; a deletion is a null sha.
func treeEntries(files map[string]File) []map[string]any {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	entries := make([]map[string]any, len(paths))
	for i, p := range paths {
		f := files[p]
		mode := "100644"
		if f.Executable {
			mode = "100755"
		}
		e := map[string]any{"path": p, "mode": mode, "type": "blob"}
		if f.Content == nil {
			e["sha"] = nil
		} else {
			e["content"] = *f.Content
		}
		entries[i] = e
	}
	return entries
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.gateway+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return statusError(method+" "+path, resp)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func statusError(what string, resp *http.Response) error {
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	return fmt.Errorf("%s: %s: %s", what, resp.Status, bytes.TrimSpace(msg))
}
