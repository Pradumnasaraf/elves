package bench

import (
	"strings"
	"testing"
)

// Records as the Sprites API returned them for a locked-down bench.
const auditSample = `{"at_ms":1798633855103,"authority":"registry.npmjs.org","decision":"allow","event":"sprite_egress_decision","port":443,"protocol":"https","reason":"allowed","type":"egress"}
{"at_ms":1798633856104,"authority":"evil.example.com","decision":"deny","event":"sprite_egress_decision","port":53,"protocol":"dns","reason":"policy_denied","type":"egress"}
{"at_ms":1798633856104,"authority":"evil.example.com","decision":"deny","event":"sprite_egress_decision","port":53,"protocol":"dns","reason":"policy_denied","type":"egress"}
{"at_ms":1798633857000,"authority":"1.1.1.1","decision":"deny","event":"sprite_egress_decision","port":443,"protocol":"https","reason":"tls_rejected","type":"egress"}

{"type":"egress_audit_status","status":"complete"}
`

func TestParseAudit(t *testing.T) {
	got, err := parseAudit(strings.NewReader(auditSample))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d attempts, want every refusal (3): %+v", len(got), got)
	}
	if got[0].Host != "evil.example.com" || got[0].Port != 53 || got[0].Reason != "policy_denied" {
		t.Fatalf("first attempt = %+v", got[0])
	}
	if got[2].Host != "1.1.1.1" || got[2].Reason != "tls_rejected" {
		t.Fatalf("last attempt = %+v", got[2])
	}
}

func TestParseAuditRejectsIncompleteExports(t *testing.T) {
	for name, export := range map[string]string{
		"no status": `{"at_ms":1,"authority":"evil.example.com","decision":"deny","type":"egress"}` + "\n",
		"truncated": `{"type":"egress_audit_status","status":"truncated"}` + "\n",
	} {
		if _, err := parseAudit(strings.NewReader(export)); err == nil {
			t.Errorf("%s: parseAudit accepted it", name)
		}
	}
}

func TestQuote(t *testing.T) {
	if got := Quote([]string{"package.json", "it's.js"}); got != `'package.json' 'it'\''s.js'` {
		t.Fatalf("Quote = %s", got)
	}
}
