// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"
	"time"
)

const hourMS = int64(time.Hour / time.Millisecond)

// pool finds a pool by its ID; nil when there is none.
func (h *depot) pool(t *testing.T, id string) obj {
	t.Helper()
	for _, p := range h.ask(t, 200, "GET", "/v1/pools", nil)["pools"].([]any) {
		if p := p.(obj); p["id"] == id {
			return p
		}
	}
	return nil
}

// wantLimited wants an account of claude held until a time, or not held when
// that is 0, by every route, priority and strategy.
func (h *depot) wantLimited(t *testing.T, account string, until int64) {
	t.Helper()
	p := h.pool(t, "claude-"+account)
	if until == 0 {
		if p != nil && p["limited"] != false {
			t.Errorf("still limited: %v", p)
		}
	} else if p == nil || p["limited"] != true || p["headroom"] != 0.0 || p["fresh"] != true {
		t.Errorf("not limited: %v", p)
	} else if p["retryAt"] != float64(until) {
		t.Errorf("limited until %v, not %d", p["retryAt"], until)
	}
	held := func(what string, a obj) {
		t.Helper()
		if until == 0 {
			if a["allow"] != true {
				t.Errorf("%s: held: %v", what, a)
			}
		} else if a["allow"] != false || a["verdict"] != "over" || a["resetsAt"] != float64(until) || a["fresh"] != true {
			t.Errorf("%s: not held until %d: %v", what, until, a)
		}
	}
	plan := obj{"provider": "claude", "account": account}
	for _, priority := range []string{"low", "normal", "high", "critical"} {
		if until != 0 || p != nil { // else there may be nothing to report
			held(priority, h.ask(t, 200, "GET", "/v1/budget?provider=claude&account="+account+"&project=p&priority="+priority, nil))
		}
		for _, strategy := range []string{"sequential", "balance", "drain_soonest_reset"} {
			ask := obj{"strategy": strategy, "priority": priority, "project": "p", "candidates": []obj{with(plan, obj{"id": "x", "group": "opus"})}}
			a := h.ask(t, 200, "POST", "/v1/select", ask)
			held(strategy+" "+priority, a)
			if first := a["ranked"].([]any)[0].(obj); until != 0 && (first["headroom"] != 0.0 || a["selected"] != nil) {
				t.Errorf("%s %s: %v", strategy, priority, a)
			}
		}
	}
}

func TestMeteredLimit(t *testing.T) {
	plan := obj{"provider": "claude", "account": "work"}
	// setup has read 40% of an account that answered a minute ago.
	setup := func(t *testing.T, settings map[string]string, plan obj) (*depot, int64) {
		t.Helper()
		h := newDepot(t, settings)
		now := h.now.UnixMilli()
		h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "m",
			"messages": []obj{with(plan, obj{"id": "1", "ts": now - 60000, "project": "p", "session": "s", "input": 10})},
			"readings": []obj{with(plan, obj{"ts": now - 60000, "source": "line", "window": "weekly", "percent": 40, "resetsAt": now + 90*hourMS})}})
		return h, now
	}
	push := func(t *testing.T, h *depot, kind string, items ...obj) {
		t.Helper()
		if a := h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "m", kind: items}); a[kind] != float64(len(items)) {
			t.Fatalf("push of %s: %v", kind, a)
		}
	}
	forward := func(h *depot, ms int64) { h.now = h.now.Add(time.Duration(ms) * time.Millisecond) }

	for _, c := range []struct {
		name  string
		limit obj
		end   int64 // after the limit
	}{
		{"resets", obj{"resetsAt": 30 * hourMS, "retryAt": hourMS}, 30 * hourMS},
		{"retry only", obj{"retryAt": int64(60000)}, 60000},
		{"neither", obj{}, 5 * hourMS},
		{"both past", obj{"resetsAt": -hourMS, "retryAt": -hourMS}, 5 * hourMS},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, now := setup(t, nil, plan)
			h.wantLimited(t, "work", 0)
			limit := with(plan, obj{"ts": now, "code": "x"})
			for key, after := range c.limit {
				limit[key] = now + after.(int64)
			}
			push(t, h, "limits", limit)
			h.wantLimited(t, "work", now+c.end)
			p := h.pool(t, "claude-work")
			if w := p["windows"].([]any); len(w) != 1 || w[0].(obj)["percent"] != 40.0 || p["updatedAt"] != float64(now) {
				t.Errorf("the reading isn't kept: %v", p)
			}
			if got := h.ask(t, 200, "GET", "/v1/pools", nil)["recommended"]; got != nil {
				t.Errorf("recommended: %v", got)
			}
			h.restart(t)
			forward(h, c.end-1000)
			h.wantLimited(t, "work", now+c.end)
			forward(h, 1000)
			h.wantLimited(t, "work", 0)
		})
	}

	t.Run("lifted", func(t *testing.T) {
		h, now := setup(t, nil, plan)
		push(t, h, "limits", with(plan, obj{"ts": now, "resetsAt": now + 30*hourMS}))
		forward(h, 60000)
		push(t, h, "readings", with(plan, obj{"ts": now + 30000, "source": "poll", "window": "session", "percent": 1, "resetsAt": now + 4*hourMS}))
		h.wantLimited(t, "work", now+30*hourMS)
		push(t, h, "messages", with(plan, obj{"id": "same", "ts": now, "project": "p", "session": "s"}))
		h.wantLimited(t, "work", now+30*hourMS)
		push(t, h, "messages", with(plan, obj{"id": "later", "ts": now + 1, "project": "p", "session": "s"}))
		h.wantLimited(t, "work", 0)
		h.restart(t)
		h.wantLimited(t, "work", 0)
	})

	t.Run("of one moment", func(t *testing.T) {
		h, now := setup(t, nil, plan)
		push(t, h, "limits", with(plan, obj{"ts": now, "code": "a"}), with(plan, obj{"ts": now, "code": "b", "retryAt": now + 7*hourMS}),
			with(plan, obj{"ts": now, "code": "c", "retryAt": now + hourMS}))
		h.wantLimited(t, "work", now+7*hourMS)
		push(t, h, "limits", with(plan, obj{"ts": now, "code": "d", "resetsAt": now + 2*hourMS}))
		h.wantLimited(t, "work", now+2*hourMS)
	})

	// Two machines may call one account by different names.
	t.Run("aliases", func(t *testing.T) {
		raw := with(plan, obj{"account": "raw"})
		h, now := setup(t, map[string]string{"hub.aliases": `{"raw":"work"}`}, raw)
		push(t, h, "limits", with(raw, obj{"ts": now, "retryAt": now + hourMS}))
		h.wantLimited(t, "work", now+hourMS)
		if p := h.pool(t, "claude-raw"); p != nil {
			t.Errorf("a pool of the raw name: %v", p)
		}
		push(t, h, "messages", with(plan, obj{"id": "2", "ts": now + 1, "project": "p", "session": "z"}))
		h.wantLimited(t, "work", 0)
		push(t, h, "limits", with(plan, obj{"ts": now + 2, "retryAt": now + 2*hourMS}))
		h.wantLimited(t, "work", now+2*hourMS)
	})

	// With or without a session, which decides whether there is a report.
	for name, session := range map[string]any{"no reading": "s", "no reading or session": nil} {
		t.Run(name, func(t *testing.T) {
			h, now := setup(t, nil, with(plan, obj{"account": "other"}))
			push(t, h, "messages", with(plan, obj{"id": "2", "ts": now - 1, "project": "p", "session": session}))
			if p := h.pool(t, "claude-work"); p != nil {
				t.Errorf("a pool of nothing: %v", p)
			}
			push(t, h, "limits", with(plan, obj{"ts": now, "retryAt": now + hourMS}))
			h.wantLimited(t, "work", now+hourMS)
			if p := h.pool(t, "claude-work"); p["updatedAt"] != float64(now) || len(p["windows"].([]any)) != 0 {
				t.Errorf("pool: %v", p)
			}
			forward(h, hourMS)
			h.wantLimited(t, "work", 0)
			if p := h.pool(t, "claude-work"); p != nil {
				t.Errorf("a pool of an ended limit: %v", p)
			}
		})
	}
}

// TestLimitedTurn has a counted turn that ends at the limit, just after it. Only
// one that ends well shows that the account answers again.
func TestLimitedTurn(t *testing.T) {
	event := change(readAdjutantFixture(t, "native").Webhook, obj{"provider": "anthropic", "account": "api"})
	h := newTurnDepot(t)
	at := h.now.Add(-time.Minute)
	turn := func(id, status string, after time.Duration) {
		t.Helper()
		h.turn(t, "worker", change(event, with(withID(id), obj{"status": status, "finished_at": at.Add(after).Format(time.RFC3339)})))
	}
	turn("before", "ok", -time.Second)
	h.push(t, "worker", obj{"limits": []obj{{"provider": "claude", "account": "api", "ts": at.UnixMilli()}}})
	for i, status := range []string{"", "error", "cancelled"} {
		if status != "" {
			turn(status, status, time.Duration(i)*time.Second)
		}
		h.wantLimited(t, "api", at.UnixMilli()+5*hourMS)
	}
	h.restart(t)
	h.wantLimited(t, "api", at.UnixMilli()+5*hourMS)
	turn("after", "ok", 5*time.Second)
	h.wantLimited(t, "api", 0)
	h.restart(t)
	h.wantLimited(t, "api", 0)
}
