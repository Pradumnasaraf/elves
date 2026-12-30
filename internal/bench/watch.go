package bench

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// watchScript lists, as root, files and links on the bench's disk whose
// inode changed after a Unix time: everything except the project, npm's
// cache, temporary folders, logs, kernel filesystems, and the files the
// Sprites platform itself rewrites after a restore (/.fly, host name, hosts,
// machine id, resolver). Comparing ctime,
// which a process cannot set back, means a package cannot hide a write by
// resetting the modification time, and the start time lives on the brain,
// out of the package's reach.
const watchScript = `sudo find / -xdev \( -path /proc -o -path /sys -o -path /dev -o -path /run \
  -o -path /tmp -o -path /var/tmp -o -path /var/log -o -path /var/cache \
  -o -path "$HOME/project" -o -path "$HOME/.npm" -o -path "$HOME/.cache" \
  -o -path /.fly -o -path /etc/hostname -o -path /etc/hosts -o -path /etc/machine-id -o -path /etc/resolv.conf \) -prune \
  -o \( -type f -o -type l \) -newerct @%d -print`

// Touched lists the files outside the project that changed after since.
func (b *Bench) Touched(ctx context.Context, since time.Time) ([]string, error) {
	res, err := b.Run(ctx, fmt.Sprintf(watchScript, since.Unix()), 2*time.Minute)
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, fmt.Errorf("watch on %s: %s", b.name, res.Output)
	}
	var paths []string
	for _, line := range strings.Split(res.Stdout, "\n") {
		if line != "" {
			paths = append(paths, line)
		}
	}
	return paths, nil
}
