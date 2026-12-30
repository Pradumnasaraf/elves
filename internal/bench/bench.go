// Package bench drives the bench: the Sprite where untrusted package code runs.
//
// The bench holds no secrets and no connectors. Its network policy allows the
// package registries and nothing else, and every trial starts from the same
// checkpoint, so whatever a package does is thrown away afterwards.
package bench

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	sprites "github.com/superfly/sprites-go/v2"
)

// Workdir is where the project lives on the bench.
const Workdir = "/home/sprite/project"

// Bench is one Sprite, controlled through the Sprites API.
type Bench struct {
	client *sprites.Client
	token  string
	name   string
}

// New returns a Bench for the Sprite called name, reached with a Sprites
// API token that may act on it.
func New(token, name string) *Bench {
	return &Bench{client: sprites.NewClient(sprites.WithToken(token)), token: token, name: name}
}

// Name is the bench Sprite's name.
func (b *Bench) Name() string { return b.name }

// Result is the outcome of one command on the bench.
type Result struct {
	Stdout string // standard output alone, for parsing
	Output string // standard output and error interleaved, for people
	Code   int
}

// OK reports whether the command exited 0.
func (r Result) OK() bool { return r.Code == 0 }

// Run runs a bash script on the bench and returns its output and exit code.
// A non-zero exit is a Result, not an error.
func (b *Bench) Run(ctx context.Context, script string, timeout time.Duration) (Result, error) {
	return b.run(ctx, script, nil, timeout)
}

func (b *Bench) run(ctx context.Context, script string, stdin io.Reader, timeout time.Duration) (Result, error) {
	cmd := b.client.Sprites.Exec.Command(b.name, "bash", "-lc", script)
	cmd.Dir = "/home/sprite"
	var stdout, combined bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.MultiWriter(&stdout, &combined), &combined
	var err error
	if stdin == nil {
		err = cmd.Run(ctx, timeout)
	} else {
		// Only the streaming call forwards stdin; it takes its deadline from ctx.
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd.Stdin = stdin
		err = cmd.RunStreaming(ctx)
	}
	res := Result{Stdout: stdout.String(), Output: combined.String()}
	var exit *sprites.ExitError
	switch {
	case errors.As(err, &exit):
		res.Code = exit.ExitCode()
	case err != nil:
		return Result{}, fmt.Errorf("run on %s: %w", b.name, err)
	}
	return res, nil
}

// Lockdown limits the bench's outbound traffic to the package registries.
// Everything else fails to resolve, and the attempt is logged.
func (b *Bench) Lockdown(ctx context.Context) error {
	_, err := b.client.Sprites.NetworkPolicy.Set(ctx, b.name, sprites.NetworkPolicySetParams{
		Rules: []sprites.NetworkRuleParams{{Include: sprites.NetworkRuleIncludePackageRegistries}},
	})
	if err != nil {
		return fmt.Errorf("lock down %s: %w", b.name, err)
	}
	return nil
}

// Load replaces Workdir with a GitHub repository tarball, whose entries sit
// under one top-level folder.
func (b *Bench) Load(ctx context.Context, tarball io.Reader) error {
	return b.untar(ctx, fmt.Sprintf("rm -rf %[1]s && mkdir -p %[1]s && tar -xz -C %[1]s --strip-components=1", Workdir), tarball)
}

// Overlay unpacks a gzipped tarball of project files over Workdir.
func (b *Bench) Overlay(ctx context.Context, tarball io.Reader) error {
	return b.untar(ctx, "tar -xz -C "+Workdir, tarball)
}

func (b *Bench) untar(ctx context.Context, script string, tarball io.Reader) error {
	res, err := b.run(ctx, script, tarball, 2*time.Minute)
	if err != nil {
		return err
	}
	if !res.OK() {
		return fmt.Errorf("unpack on %s: %s", b.name, res.Output)
	}
	return nil
}

// Fetch returns the named files from Workdir as a gzipped tarball.
func (b *Bench) Fetch(ctx context.Context, paths []string) ([]byte, error) {
	// Exec output arrives as text with invalid UTF-8 replaced, so the
	// tarball travels as base64.
	script := "tar -cz -C " + Workdir + " -- " + Quote(paths) + " | base64 -w0"
	res, err := b.Run(ctx, script, time.Minute)
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, fmt.Errorf("fetch %s from %s: %s", strings.Join(paths, ", "), b.name, res.Output)
	}
	return base64.StdEncoding.DecodeString(strings.TrimSpace(res.Stdout))
}

// Remove deletes the named files from Workdir.
func (b *Bench) Remove(ctx context.Context, paths []string) error {
	res, err := b.Run(ctx, "cd "+Workdir+" && rm -f -- "+Quote(paths), time.Minute)
	if err == nil && !res.OK() {
		err = fmt.Errorf("remove on %s: %s", b.name, res.Output)
	}
	return err
}

// Quote quotes each argument for bash and joins them with spaces.
func Quote(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

// Checkpoint saves the bench's whole disk under id, replacing an older
// checkpoint with the same id.
func (b *Bench) Checkpoint(ctx context.Context, id string) error {
	_ = b.client.Sprites.Checkpoints.Delete(ctx, b.name, id)
	stream, err := b.client.Sprites.Checkpoints.Create(ctx, b.name, sprites.CheckpointCreateParams{ID: sprites.Some(id)})
	if err != nil {
		return fmt.Errorf("checkpoint %s on %s: %w", id, b.name, err)
	}
	return drain(stream)
}

// Restore rolls the bench's disk back to the checkpoint id.
func (b *Bench) Restore(ctx context.Context, id string) error {
	stream, err := b.client.Sprites.Checkpoints.Restore(ctx, b.name, id)
	if err != nil {
		return fmt.Errorf("restore %s on %s: %w", id, b.name, err)
	}
	return drain(stream)
}

func drain[T any](stream *sprites.Stream[T]) error {
	defer stream.Close()
	for stream.Next() {
	}
	return stream.Err()
}
