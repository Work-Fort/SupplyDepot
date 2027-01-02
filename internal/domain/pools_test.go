// SPDX-License-Identifier: Apache-2.0

package domain

import "testing"

func TestTightestWindow(t *testing.T) {
	const now = 100 * Day
	read := func(window string, percent float64, resetsAt int64) Reading {
		return Reading{Provider: "claude", Account: "kim", Window: window, At: now, Percent: percent, ResetsAt: resetsAt}
	}
	const active, inactive = now + Hour, 0
	for _, c := range []struct {
		name     string
		readings []Reading
		tightest string
		headroom float64
	}{
		{"primary wins a tie of active windows", []Reading{read("fable", 0, active), read("weekly", 0, active)}, "weekly", 100},
		{"active wins a tie", []Reading{read("fable", 0, inactive), read("weekly", 0, active)}, "weekly", 100},
		{"active wins over primary", []Reading{read("session", 0, active), read("weekly", 0, inactive)}, "session", 100},
		{"active wins over primary, whatever the order", []Reading{read("fable", 0, active), read("weekly", 0, inactive)}, "fable", 100},
		{"primary wins a tie above zero", []Reading{read("fable", 30, active), read("weekly", 30, active)}, "weekly", 70},
		{"more used wins over primary", []Reading{read("fable", 40, active), read("weekly", 20, active)}, "fable", 60},
		{"more used wins over active", []Reading{read("session", 20, active), read("weekly", 40, inactive)}, "weekly", 60},
		{"a full tie keeps the order of the windows", []Reading{read("session", 0, active), read("fable", 0, active)}, "fable", 100},
	} {
		t.Run(c.name, func(t *testing.T) {
			pools := MeteredPools(MeteredInput{Readings: c.readings}, nil, now, Hour, Providers())
			if len(pools) != 1 {
				t.Fatalf("pools: %+v", pools)
			}
			if p := pools[0]; p.Tightest != c.tightest || p.Headroom != c.headroom {
				t.Errorf("tightest %s with %v left, want %s with %v", p.Tightest, p.Headroom, c.tightest, c.headroom)
			}
		})
	}
}
