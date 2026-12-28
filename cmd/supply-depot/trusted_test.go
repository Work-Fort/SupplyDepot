// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

var flow = domain.Principal{Type: domain.PrincipalMTLS, Name: "service-flow"}

// newTrustedDepot is a depot where service-flow, by certificate or token, may
// push only trusted limits, "worker" only usage and "both" either.
func newTrustedDepot(t *testing.T) *depot {
	t.Helper()
	h := newDepot(t, nil)
	h.exec(t, `INSERT INTO policy_revisions (sha256, document, created_by, note, created_at) VALUES ('', '{"allot": [
		{"principals": ["service-flow", "user:service-flow", "both"], "capabilities": ["allot:limits:push"]},
		{"principals": ["worker", "both"], "capabilities": ["usage:push"]}]}', 'test', '', 0)`)
	return h
}

func (h *depot) wantRows(t *testing.T, messages, readings, limits, staged int) {
	t.Helper()
	for table, want := range map[string]int{"messages": messages, "readings": readings, "limits": limits, "staged_limits": staged} {
		if got := len(h.rows(t, "SELECT 1 FROM "+table)); got != want {
			t.Errorf("%d rows in %s, not %d", got, table, want)
		}
	}
}

// wantCount pushes limits as p and wants them all counted as one kind.
func (h *depot) wantCount(t *testing.T, p domain.Principal, kind string, limits ...obj) {
	t.Helper()
	a := h.postAs(t, 200, p, "/v1/ingest", obj{"limits": limits}, nil)
	for _, k := range []string{"limits", "duplicates", "refused"} {
		want := 0.0
		if k == kind {
			want = float64(len(limits))
		}
		if a[k] != want {
			t.Errorf("%s: %v, not %v: %v", k, a[k], want, a)
		}
	}
}

func TestTrustedLimitDenials(t *testing.T) {
	h := newTrustedDepot(t)
	now := h.now.UnixMilli()
	plan := obj{"provider": "claude", "account": "work"}
	messages := obj{"messages": []obj{with(plan, obj{"id": "1", "ts": now, "project": "p"})}}
	readings := obj{"readings": []obj{with(plan, obj{"ts": now, "source": "line", "window": "weekly", "percent": 1})}}
	limits := obj{"limits": []obj{with(plan, obj{"ts": now, "retryAt": now + hourMS})}}
	user := domain.Principal{Type: domain.PrincipalUser, Name: flow.Name}
	stranger := domain.Principal{Type: domain.PrincipalMTLS, Name: "stranger"}
	both := domain.Principal{Type: domain.PrincipalMTLS, Name: "both"}
	for name, c := range map[string]struct {
		who  domain.Principal
		body obj
	}{
		"messages":                     {flow, messages},
		"readings":                     {flow, readings},
		"messages and limits":          {flow, with(messages, limits)},
		"readings and limits":          {flow, with(readings, limits)},
		"a user's messages and limits": {user, with(messages, limits)},
		"readings with usage:push":     {both, with(readings, limits)},
		"nothing, by a stranger":       {stranger, obj{}},
		"limits, by a stranger":        {stranger, limits},
		"another machine":              {flow, with(limits, obj{"machine": "worker"})},
		"a user's other machine":       {user, with(limits, obj{"machine": "worker"})},
	} {
		t.Run(name, func(t *testing.T) {
			h.postAs(t, 403, c.who, "/v1/ingest", c.body, nil)
			h.wantRows(t, 0, 0, 0, 0)
			h.expect(t, "machines", "SELECT machine FROM machines")
		})
	}
	h.postAs(t, 200, flow, "/v1/ingest", obj{}, nil)
	h.postAs(t, 200, both, "/v1/ingest", with(messages, limits), nil)
	h.wantRows(t, 1, 0, 1, 0)
}

func TestTrustedLimitMachine(t *testing.T) {
	for _, kind := range []domain.PrincipalType{domain.PrincipalMTLS, domain.PrincipalUser} {
		t.Run(string(kind), func(t *testing.T) {
			h, p := newTrustedDepot(t), domain.Principal{Type: kind, Name: flow.Name}
			now := h.now.UnixMilli()
			limit := obj{"provider": "claude", "account": "work", "ts": now, "retryAt": now + hourMS}
			h.wantCount(t, p, "limits", limit)
			h.postAs(t, 200, p, "/v1/ingest", obj{"machine": flow.Name, "limits": []obj{with(limit, obj{"code": "x"})}}, nil)
			h.expect(t, "machine", "SELECT DISTINCT machine FROM limits", flow.Name)
			h.wantLimited(t, "work", now+hourMS)
		})
	}
}

// TestTrustedLimitProof has the same limit from callers that nobody saw using
// the account.
func TestTrustedLimitProof(t *testing.T) {
	for _, provider := range []string{"claude", domain.TokenProvider} {
		t.Run(provider, func(t *testing.T) {
			h := newTrustedDepot(t)
			now := h.now.UnixMilli()
			limit := obj{"provider": provider, "account": "work", "ts": now, "retryAt": now + hourMS}
			h.wantCount(t, domain.Principal{Type: domain.PrincipalMTLS, Name: "worker"}, "limits", limit)
			h.wantRows(t, 0, 0, 0, 1) // it waits
			if a := h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "m", "limits": []obj{limit}}); a["refused"] != 1.0 {
				t.Errorf("with a key: %v", a)
			}
			if got, _ := h.limited(t, "work"); got {
				t.Error("limited without proof")
			}
			h.wantCount(t, flow, "limits", limit)
			h.wantRows(t, 0, 0, 1, 1)
			if got, until := h.limited(t, "work"); !got || until != now+hourMS {
				t.Errorf("limited %v until %d", got, until)
			}
		})
	}
}

func TestTrustedLimitDeadline(t *testing.T) {
	const quarter = hourMS / 4
	// The limit was hit a minute ago; the times are from then on, 0 if left out.
	const ago = int64(60000)
	for _, provider := range []string{"claude", domain.TokenProvider} {
		for name, c := range map[string]struct{ resets, retry, end int64 }{
			"retry":                             {0, quarter, quarter},
			"reset":                             {30 * hourMS, 0, 30 * hourMS},
			"reset before retry":                {2 * hourMS, 7 * hourMS, 2 * hourMS},
			"reset before the limit":            {-hourMS, quarter, quarter},
			"neither":                           {0, 0, 0},
			"retry before the limit":            {0, -1, 0},
			"retry at the limit":                {0, 0, 0},
			"retry passed":                      {0, ago - 1, 0},
			"retry now":                         {0, ago, 0},
			"reset passed":                      {ago - 1, 0, 0},
			"reset passed, retry still to come": {ago - 1, quarter, 0},
		} {
			t.Run(provider+" "+name, func(t *testing.T) {
				h := newTrustedDepot(t)
				at := h.now.UnixMilli() - ago
				limit := obj{"provider": provider, "account": "work", "ts": at}
				if c.resets != 0 {
					limit["resetsAt"] = at + c.resets
				}
				if c.retry != 0 || name == "retry at the limit" {
					limit["retryAt"] = at + c.retry
				}
				if c.end == 0 {
					h.wantCount(t, flow, "refused", limit)
					h.wantRows(t, 0, 0, 0, 0)
					if got, until := h.limited(t, "work"); got {
						t.Errorf("limited until %d", until)
					}
					return
				}
				h.wantCount(t, flow, "limits", limit)
				h.now = time.UnixMilli(at + c.end - 1)
				if got, until := h.limited(t, "work"); !got || until != at+c.end {
					t.Errorf("limited %v until %d, not %d", got, until, at+c.end)
				}
				h.now = time.UnixMilli(at + c.end)
				if got, until := h.limited(t, "work"); got {
					t.Errorf("still limited until %d", until)
				}
			})
		}
	}
}

func TestTrustedLimitReplay(t *testing.T) {
	const quarter = hourMS / 4
	for _, provider := range []string{"claude", domain.TokenProvider} {
		t.Run(provider, func(t *testing.T) {
			h := newTrustedDepot(t)
			at := h.now.UnixMilli()
			limit := obj{"provider": provider, "account": "work", "ts": at, "session": "s", "model": "m", "code": "quota",
				"retryAt": at + quarter}
			replay := func() {
				t.Helper()
				h.wantCount(t, flow, "duplicates", with(limit, obj{"retryAt": at + 2*hourMS}))
				h.wantCount(t, flow, "duplicates", with(limit, obj{"resetsAt": at + 9*hourMS}))
				h.wantRows(t, 0, 0, 1, 0)
			}
			h.wantCount(t, flow, "limits", limit)
			h.wantCount(t, flow, "duplicates", limit)
			h.now = h.now.Add(10 * time.Minute)
			replay()
			if got, until := h.limited(t, "work"); !got || until != at+quarter {
				t.Errorf("limited %v until %d", got, until)
			}
			h.now = time.UnixMilli(at + quarter)
			replay()
			if got, until := h.limited(t, "work"); got {
				t.Errorf("held again until %d", until)
			}
		})
	}
}
