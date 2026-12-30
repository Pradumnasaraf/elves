package bench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	sprites "github.com/superfly/sprites-go/v2"
)

// auditDelay is how long the Sprites API takes to store an egress record.
const auditDelay = 70 * time.Second

// Attempt is one outbound connection the network policy refused.
type Attempt struct {
	At       time.Time
	Host     string
	Port     int
	Protocol string
	Reason   string
}

// Denied returns every connection the bench was refused between since and
// until. Records reach the audit about a minute after the attempt, so it
// first waits until until is that far in the past.
func (b *Bench) Denied(ctx context.Context, since, until time.Time) ([]Attempt, error) {
	if wait := time.Until(until.Add(auditDelay)); wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	u := "https://api.sprites.dev/v1/sprites/" + url.PathEscape(b.name) +
		"/policy/network/audit?since_ms=" + strconv.FormatInt(since.UnixMilli(), 10) +
		"&until_ms=" + strconv.FormatInt(until.UnixMilli(), 10)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Sprites-Api-Version", sprites.APIVersion)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("egress audit for %s: %w", b.name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("egress audit for %s: %s: %s", b.name, resp.Status, msg)
	}
	return parseAudit(resp.Body)
}

type auditRecord struct {
	Type      string `json:"type"`
	Status    string `json:"status"`
	AtMs      int64  `json:"at_ms"`
	Authority string `json:"authority"`
	Decision  string `json:"decision"`
	Port      int    `json:"port"`
	Protocol  string `json:"protocol"`
	Reason    string `json:"reason"`
}

// parseAudit reads an audit export. It fails unless the export ends with a
// status record saying it is complete, so a cut-off export never passes for
// a clean one.
func parseAudit(r io.Reader) ([]Attempt, error) {
	var out []Attempt
	complete := false
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec auditRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, fmt.Errorf("egress audit record: %w", err)
		}
		switch {
		case rec.Type == "egress_audit_status":
			complete = rec.Status == "complete"
		case rec.Type == "egress" && rec.Decision == "deny":
			out = append(out, Attempt{
				At:       time.UnixMilli(rec.AtMs),
				Host:     rec.Authority,
				Port:     rec.Port,
				Protocol: rec.Protocol,
				Reason:   rec.Reason,
			})
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if !complete {
		return nil, fmt.Errorf("egress audit export is incomplete")
	}
	return out, nil
}
