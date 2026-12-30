package bench

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const marker = "/tmp/elves-mark"

// watchScript lists regular files changed since the marker in the places a
// package has no business writing to: the home folder outside the project
// and npm's own cache and logs, and /etc.
const watchScript = `find "$HOME" /etc -xdev -newer ` + marker + ` -type f \
  -not -path "$HOME/project/*" -not -path "$HOME/.npm/*" -not -path "$HOME/.cache/*" \
  2>/dev/null | sort`

// Mark starts a watch: Touched reports what changes after it.
func (b *Bench) Mark(ctx context.Context) error {
	res, err := b.Run(ctx, "touch "+marker, 30*time.Second)
	if err == nil && !res.OK() {
		err = fmt.Errorf("mark on %s: %s", b.name, res.Output)
	}
	return err
}

// Touched lists the files outside the project that changed since Mark.
func (b *Bench) Touched(ctx context.Context) ([]string, error) {
	res, err := b.Run(ctx, watchScript, time.Minute)
	if err != nil {
		return nil, err
	}
	return strings.Fields(res.Output), nil
}
