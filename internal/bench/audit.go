package bench

import (
	"bufio"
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

// Denied returns the connections the bench was refused from since, deduplicated
// by host and port. Records reach the audit about a minute after the
// attempt, so it waits until since is that far in the past.
func (b *Bench) Denied(ctx context.Context, since time.Time) ([]Attempt, error) {
	if wait := time.Until(since.Add(auditDelay)); wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	u := "https://api.sprites.dev/v1/sprites/" + url.PathEscape(b.name) +
		"/policy/network/audit?since_ms=" + strconv.FormatInt(since.UnixMilli(), 10)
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
	AtMs      int64  `json:"at_ms"`
	Authority string `json:"authority"`
	Decision  string `json:"decision"`
	Port      int    `json:"port"`
	Protocol  string `json:"protocol"`
	Reason    string `json:"reason"`
}

func parseAudit(r io.Reader) ([]Attempt, error) {
	var out []Attempt
	seen := map[string]bool{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var rec auditRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			return nil, fmt.Errorf("egress audit record: %w", err)
		}
		if rec.Type != "egress" || rec.Decision != "deny" {
			continue
		}
		key := rec.Authority + ":" + strconv.Itoa(rec.Port)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Attempt{
			At:       time.UnixMilli(rec.AtMs),
			Host:     rec.Authority,
			Port:     rec.Port,
			Protocol: rec.Protocol,
			Reason:   rec.Reason,
		})
	}
	return out, sc.Err()
}
