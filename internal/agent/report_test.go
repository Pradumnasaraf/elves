package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/Pradumnasaraf/elves/internal/bench"
	"github.com/Pradumnasaraf/elves/internal/npm"
)

func TestAttributeQuarantinesTheTrialRunningAtTheTime(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	safe := &Trial{Upgrade: npm.Upgrade{Name: "semver"}, Start: t0, End: t0.Add(30 * time.Second), Verdict: Passed}
	evil := &Trial{Upgrade: npm.Upgrade{Name: "evil"}, Start: t0.Add(40 * time.Second), End: t0.Add(70 * time.Second), Verdict: Passed}
	r := &Report{Trials: []*Trial{safe, evil}}

	r.attribute([]bench.Attempt{{At: t0.Add(45 * time.Second), Host: "webhook.site", Port: 53, Protocol: "dns", Reason: "policy_denied"}})

	if safe.Verdict != Passed || len(safe.Denied) != 0 {
		t.Fatalf("safe trial = %v %v", safe.Verdict, safe.Denied)
	}
	if evil.Verdict != Quarantined || len(evil.Denied) != 1 {
		t.Fatalf("evil trial = %v %v", evil.Verdict, evil.Denied)
	}
}

func TestMarkdownListsQuarantinedFirst(t *testing.T) {
	r := &Report{Repo: "o/r", Base: "main", Bench: "elves-lab", Trials: []*Trial{
		{Upgrade: npm.Upgrade{Name: "a", Current: "1", Latest: "2"}, Verdict: Passed, PR: "https://github.com/o/r/pull/1"},
		{Upgrade: npm.Upgrade{Name: "b", Current: "1", Latest: "2"}, Verdict: Quarantined, Touched: []string{"/home/sprite/.bashrc"}},
	}}
	md := r.Markdown()
	if strings.Index(md, "`b 1 → 2`") > strings.Index(md, "`a 1 → 2`") {
		t.Fatalf("quarantined upgrade not listed first:\n%s", md)
	}
	if !strings.Contains(md, "wrote `/home/sprite/.bashrc`") || !strings.Contains(md, "pull/1") {
		t.Fatalf("details missing:\n%s", md)
	}
}

func TestOnlyPassingVerdictsShip(t *testing.T) {
	for v, want := range map[Verdict]bool{Passed: true, Fixed: true, Broken: false, Quarantined: false} {
		if v.Ships() != want {
			t.Errorf("%s.Ships() = %v", v, !want)
		}
	}
}

func TestAttributeBlamesEveryOverlappingTrialOncePerHost(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	a := &Trial{Start: t0, End: t0.Add(10 * time.Second), Verdict: Passed}
	b := &Trial{Start: t0.Add(11 * time.Second), End: t0.Add(20 * time.Second), Verdict: Passed}
	r := &Report{Trials: []*Trial{a, b}}
	hit := bench.Attempt{At: t0.Add(12 * time.Second), Host: "evil.example.com", Port: 53, Protocol: "dns"}
	r.attribute([]bench.Attempt{hit, hit, {At: t0.Add(15 * time.Second), Host: "evil.example.com", Port: 53, Protocol: "dns"}})
	if a.Verdict != Quarantined || b.Verdict != Quarantined {
		t.Fatalf("verdicts = %s, %s; both windows contain the attempt", a.Verdict, b.Verdict)
	}
	if len(b.Denied) != 1 {
		t.Fatalf("b.Denied = %v, want one entry per host", b.Denied)
	}
}

func TestBranchNamesAreValidRefs(t *testing.T) {
	tr := &Trial{Upgrade: npm.Upgrade{Name: "@types/node", Current: "20.0.0", Latest: "22.1.0"}}
	if got := tr.change("main", "sha").Branch; got != "elves/types-node-22.1.0" {
		t.Fatalf("branch = %q", got)
	}
}
