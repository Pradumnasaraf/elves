// Package npm reads what npm reports about a project's dependencies.
package npm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"reflect"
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

var (
	// tarballName splits name-1.2.3 at the first hyphen before a digit.
	tarballName = regexp.MustCompile(`^(.+?)-(\d.*)$`)
	// exactVersion is a full semver version, the only kind a branch can name.
	exactVersion = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)
)

// ParseTry reads a package someone wants to add: a registry spec such as
// left-pad@1.3.0, or a path to a tarball such as ./vendor/left-pad-1.3.0.tgz.
// The version must be exact.
func ParseTry(spec string) (Upgrade, error) {
	up, err := parseTry(spec)
	if err == nil && !exactVersion.MatchString(up.Latest) {
		err = fmt.Errorf("%q: version %q is not an exact version such as 1.2.3", spec, up.Latest)
	}
	return up, err
}

func parseTry(spec string) (Upgrade, error) {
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
	if len(bytes.TrimSpace(out)) == 0 {
		return nil, nil
	}
	var deps map[string]json.RawMessage
	if err := json.Unmarshal(out, &deps); err != nil {
		return nil, fmt.Errorf("parse npm outdated: %w", err)
	}
	if e, ok := deps["error"]; ok {
		return nil, fmt.Errorf("npm outdated: %s", e)
	}
	var ups []Upgrade
	for name, raw := range deps {
		var d struct {
			Current string `json:"current"`
			Latest  string `json:"latest"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, fmt.Errorf("parse npm outdated entry %s: %w", name, err)
		}
		if d.Latest == "" {
			return nil, fmt.Errorf("npm outdated: %s has no latest version", name)
		}
		if d.Current == "" || d.Current == d.Latest {
			continue
		}
		ups = append(ups, Upgrade{Name: name, Current: d.Current, Latest: d.Latest})
	}
	sort.Slice(ups, func(i, j int) bool { return ups[i].Name < ups[j].Name })
	return ups, nil
}

// CheckManifest reports an error unless the only difference between two
// versions of package.json is the entry for the named dependency, in
// dependencies or devDependencies. Install scripts and tests run untrusted
// code that could add a script or a dependency; this catches it.
func CheckManifest(before, after []byte, name string) error {
	var b, a map[string]any
	if err := json.Unmarshal(before, &b); err != nil {
		return fmt.Errorf("package.json before: %w", err)
	}
	if err := json.Unmarshal(after, &a); err != nil {
		return fmt.Errorf("package.json after: %w", err)
	}
	for _, m := range []map[string]any{b, a} {
		for _, section := range []string{"dependencies", "devDependencies"} {
			deps, _ := m[section].(map[string]any)
			delete(deps, name)
			if len(deps) == 0 {
				delete(m, section)
			}
		}
	}
	if !reflect.DeepEqual(b, a) {
		return fmt.Errorf("package.json changed beyond the %s entry", name)
	}
	return nil
}
