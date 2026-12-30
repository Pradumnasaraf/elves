// Package fix asks Claude Code to repair a project after a dependency upgrade
// broke its tests.
//
// Claude works on the brain's copy of the source with file tools only: it can
// read and edit files but has no shell, so it cannot install or run anything.
// The bench runs the tests on whatever it changes.
package fix

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// maxFailure is how much of the end of the test output Claude is shown.
const maxFailure = 12000

// tools are the only Claude Code tools the fixer may use.
var tools = []string{"Read", "Edit", "Write", "Glob", "Grep"}

// Request describes one failing upgrade.
type Request struct {
	// Dir is the project's source on the brain.
	Dir string
	// Upgrade names the change, such as "chalk 4.1.2 → 5.4.1".
	Upgrade string
	// Failure is the output of the failing test run.
	Failure string
}

// Prompt is the instruction Claude receives for r.
func Prompt(r Request) string {
	failure := r.Failure
	if len(failure) > maxFailure {
		failure = "[earlier output cut]\n" + failure[len(failure)-maxFailure:]
	}
	return fmt.Sprintf(`The dependency upgrade %s has been applied to this Node.js project, and its tests now fail.

Change the project's own source so the tests pass with the new version. Rules:
- Do not edit package.json, package-lock.json or anything under node_modules.
- Do not change what the tests check; adapt the code to the new API.
- Keep the change as small as possible.
- Read node_modules/<package> to learn the new API if you need to.

Elves runs the tests after you finish; you cannot run them yourself.
Your final message must be one sentence that says what you changed, and nothing else.

Test output:
%s`, r.Upgrade, failure)
}

// Run runs Claude Code on r and returns its closing summary.
func Run(ctx context.Context, r Request) (string, error) {
	cmd := exec.CommandContext(ctx, "claude", "-p",
		"--tools", strings.Join(tools, ","),
		"--permission-mode", "acceptEdits",
		"--output-format", "text")
	cmd.Dir = r.Dir
	cmd.Stdin = strings.NewReader(Prompt(r))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("claude: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return firstLine(stdout.String()), nil
}

// firstLine keeps the summary to its first non-empty line.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}
