// Package npm reads what npm reports about a project's dependencies.
package npm

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Upgrade is one dependency change to try: a newer release of an installed
// dependency, or a package someone wants to add.
type Upgrade struct {
	Name    string
	Current string // empty for a new dependency
	Latest  string
	// Source, when set, is the install argument instead of Name@Latest,
	// such as a tarball path in the repository.
	Source string
}

// Spec is the argument that installs the upgrade, such as left-pad@1.3.0.
func (u Upgrade) Spec() string {
	if u.Source != "" {
		return u.Source
	}
	return u.Name + "@" + u.Latest
}

func (u Upgrade) String() string {
	if u.Current == "" {
		return "add " + u.Spec()
	}
	return u.Name + " " + u.Current + " → " + u.Latest
}

// tarballName splits name-1.2.3 at the first hyphen before a digit.
var tarballName = regexp.MustCompile(`^(.+?)-(\d.*)$`)

// ParseTry reads a package someone wants to add: a registry spec such as
// left-pad@1.3.0, or a path to a tarball such as ./vendor/left-pad-1.3.0.tgz.
func ParseTry(spec string) (Upgrade, error) {
	if strings.HasPrefix(spec, "./") && strings.HasSuffix(spec, ".tgz") {
		m := tarballName.FindStringSubmatch(strings.TrimSuffix(path.Base(spec), ".tgz"))
		if m == nil {
			return Upgrade{}, fmt.Errorf("tarball %s is not named name-version.tgz", spec)
		}
		return Upgrade{Name: m[1], Latest: m[2], Source: spec}, nil
	}
	i := strings.LastIndex(spec, "@")
	if i <= 0 || i == len(spec)-1 {
		return Upgrade{}, fmt.Errorf("%q is neither name@version nor ./path/name-version.tgz", spec)
	}
	return Upgrade{Name: spec[:i], Latest: spec[i+1:]}, nil
}

// ParseOutdated reads the output of `npm outdated --json` and returns the
// dependencies whose latest release differs from the installed one, by name.
func ParseOutdated(out []byte) ([]Upgrade, error) {
	if len(out) == 0 {
		return nil, nil
	}
	var deps map[string]struct {
		Current string `json:"current"`
		Latest  string `json:"latest"`
	}
	if err := json.Unmarshal(out, &deps); err != nil {
		return nil, fmt.Errorf("parse npm outdated: %w", err)
	}
	var ups []Upgrade
	for name, d := range deps {
		if d.Current == "" || d.Latest == "" || d.Current == d.Latest {
			continue
		}
		ups = append(ups, Upgrade{Name: name, Current: d.Current, Latest: d.Latest})
	}
	sort.Slice(ups, func(i, j int) bool { return ups[i].Name < ups[j].Name })
	return ups, nil
}
