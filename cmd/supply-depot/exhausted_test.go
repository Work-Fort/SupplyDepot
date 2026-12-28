// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
	"time"
)

// TestExhausted wants no work of any priority on an account with nothing left.
func TestExhausted(t *testing.T) {
	const hour = int64(time.Hour / time.Millisecond)
	priorities := []string{"low", "normal", "high", "critical"}
	strategies := []string{"sequential", "balance", "drain_soonest_reset"}
	used, spare := obj{"provider": "claude", "account": "used"}, obj{"provider": "claude", "account": "spare"}
	// setup has read percent of a window of the first account, and little of the second.
	setup := func(t *testing.T, budgets, window string, percent float64, age, resetsIn int64) (*depot, int64) {
		t.Helper()
		h := newDepot(t, map[string]string{"budgets": budgets})
		now := h.now.UnixMilli()
		reading := func(plan obj, window string, percent float64, age, resetsIn int64) obj {
			r := with(plan, obj{"ts": now - age, "source": "line", "window": window, "percent": percent})
			if resetsIn != 0 {
				r["resetsAt"] = now + resetsIn
			}
			return r
		}
		h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "m",
			"messages": []obj{
				with(used, obj{"id": "1", "ts": now - 1000, "project": "p", "session": "s", "input": 10}),
				with(spare, obj{"id": "2", "ts": now - 1000, "project": "p", "session": "z", "input": 10})},
			"readings": []obj{reading(used, window, percent, age, resetsIn),
				// It keeps the account fresh, whatever the age of the other.
				reading(used, "session", map[bool]float64{true: percent, false: 1}[window == "session"], 0, 2*hour),
				reading(spare, "weekly", 6, 0, 100*hour)}})
		return h, now
	}
	at := func(t *testing.T, answer any, want int64) {
		t.Helper()
		if answer != float64(want) {
			t.Errorf("resets at %v, not %d", answer, want)
		}
	}
	sel := func(t *testing.T, h *depot, strategy, priority, group string, plans ...obj) obj {
		t.Helper()
		var candidates []obj
		for _, plan := range plans {
			candidates = append(candidates, with(plan, obj{"id": plan["account"], "group": group}))
		}
		return h.ask(t, 200, "POST", "/v1/select", obj{"strategy": strategy, "priority": priority, "project": "p", "candidates": candidates})
	}
	chosen := func(a obj) any {
		o, _ := a["selected"].(obj)
		return o["id"]
	}

	for name, budgets := range map[string]string{"no reserve": `{}`, "reserve": `{"reserve":{"weekly":10}}`} {
		t.Run(name, func(t *testing.T) {
			h, now := setup(t, budgets, "weekly", 100, 0, 40*hour)
			for _, strategy := range strategies {
				for _, priority := range priorities {
					t.Run(strategy+" "+priority, func(t *testing.T) {
						a := sel(t, h, strategy, priority, "opus", used, spare)
						if chosen(a) != "spare" || a["allow"] != true || a["verdict"] != "ok" {
							t.Errorf("selected: %v", a)
						}
						last := a["ranked"].([]any)[1].(obj)
						if last["id"] != "used" || last["allow"] != false || last["fresh"] != true || last["verdict"] == "ok" || last["headroom"] != 0.0 {
							t.Errorf("held: %v", last)
						}
						at(t, last["resetsAt"], now+40*hour)
						if a = sel(t, h, strategy, priority, "opus", used); a["allow"] != false || a["selected"] != nil {
							t.Errorf("alone: %v", a)
						}
						at(t, a["resetsAt"], now+40*hour)
					})
				}
			}
			for _, priority := range priorities {
				b := h.ask(t, 200, "GET", "/v1/budget?provider=claude&account=used&project=p&priority="+priority, nil)
				if b["allow"] != false || !strings.HasPrefix(b["reason"].(string), "nothing is left in weekly; ") {
					t.Errorf("budget: %v", b)
				}
				at(t, b["resetsAt"], now+40*hour)
			}
		})
	}

	for _, c := range []struct {
		name, window  string
		percent       float64
		age, resetsIn int64
		group         string
		held          bool
	}{
		{"some left", "weekly", 99, 0, 40 * hour, "opus", false},
		{"short window", "session", 100, 0, 2 * hour, "opus", true},
		{"another family's window", "fable", 100, 0, 40 * hour, "opus", false},
		{"the family's window", "fable", 100, 0, 40 * hour, "fable", true},
		{"reset since", "weekly", 100, 3 * hour, -hour, "opus", false},
		{"no reset known", "weekly", 100, hour, 0, "opus", true},
		{"no reset known, long ago", "weekly", 100, 8 * 24 * hour, 0, "opus", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, _ := setup(t, `{}`, c.window, c.percent, c.age, c.resetsIn)
			want := "used"
			if c.held {
				want = "spare"
			}
			if a := sel(t, h, "sequential", "critical", c.group, used, spare); chosen(a) != want {
				t.Errorf("not %s: %v", want, a)
			}
		})
	}

	t.Run("stale", func(t *testing.T) {
		h, _ := setup(t, `{}`, "weekly", 100, 0, 200*hour)
		h.now = h.now.Add(90 * time.Hour)
		if a := sel(t, h, "sequential", "normal", "opus", used); a["allow"] != true || a["stale"] != true {
			t.Errorf("not fail-open: %v", a)
		}
	})
	// Work that a reserve holds too waits for the later reset, and work that
	// only the used-up window holds waits for that one.
	t.Run("two holds", func(t *testing.T) {
		h, now := setup(t, `{"reserve":{"weekly":10}}`, "weekly", 95, 0, 40*hour)
		h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "m", "readings": []obj{with(used, obj{
			"ts": now, "source": "poll", "window": "session", "percent": 100, "resetsAt": now + 2*hour})}})
		for priority, resets := range map[string]int64{"normal": 40 * hour, "critical": 2 * hour} {
			a := sel(t, h, "sequential", priority, "opus", used)
			if a["allow"] != false || a["verdict"] != "reserve" {
				t.Errorf("%s: %v", priority, a)
			}
			at(t, a["resetsAt"], now+resets)
		}
	})
}
