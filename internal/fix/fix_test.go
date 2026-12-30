package fix

import (
	"strings"
	"testing"
)

func TestPromptCutsLongFailures(t *testing.T) {
	failure := strings.Repeat("x", maxFailure) + "the assertion that failed"
	p := Prompt(Request{Upgrade: "chalk 4.1.2 → 5.4.1", Failure: failure})
	if !strings.Contains(p, "chalk 4.1.2 → 5.4.1") {
		t.Fatal("prompt does not name the upgrade")
	}
	if !strings.Contains(p, "[earlier output cut]") || !strings.HasSuffix(p, "the assertion that failed\n</test-output>") {
		t.Fatal("prompt does not keep the end of the failure")
	}
}

func TestFirstLine(t *testing.T) {
	if got := firstLine("\n  Replaced _.pluck with _.map.\n\nMore detail.\n"); got != "Replaced _.pluck with _.map." {
		t.Fatalf("firstLine = %q", got)
	}
}

func TestFixerGetsNoSecrets(t *testing.T) {
	env := withoutSecrets([]string{"HOME=/home/sprite", "SPRITES_TOKEN=fm2_x", "PATH=/bin"})
	if strings.Contains(strings.Join(env, " "), "SPRITES_TOKEN") || len(env) != 2 {
		t.Fatalf("env = %v", env)
	}
	if rules := denyRules(); !strings.Contains(rules, "Read(~/.elves.env)") || !strings.Contains(rules, "Read(//proc/**)") {
		t.Fatalf("deny rules = %s", rules)
	}
}
