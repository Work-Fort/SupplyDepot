// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"fmt"
	"math"
	"net/http/httptest"
	"strings"
	"testing"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

const testNow = int64(1_798_502_400_000) // 2026-12-29T00:00:00Z

// quotas encodes pools and reads the answer back, within its bounds.
func quotas(t *testing.T, pools ...domain.Pool) *commonv1.SlashCommandAnswer {
	t.Helper()
	body, err := quotasJSON(&app.PoolsAnswer{At: testNow, Pools: pools})
	if err != nil {
		t.Fatal(err)
	}
	if len(body) > maxCommandAnswer {
		t.Fatalf("%d bytes", len(body))
	}
	var a commonv1.SlashCommandAnswer
	if err := protojson.Unmarshal(body, &a); err != nil {
		t.Fatal(err)
	}
	if a.Title != "AI Usage" || a.GetBody() == "" || a.Shareable == nil || !*a.Shareable {
		t.Errorf("answer: %v", &a)
	}
	for _, g := range a.GetSummary().GetGroups() {
		for _, m := range g.Meters {
			for _, v := range []*float64{m.Percent, m.TargetPercent} {
				if v != nil && (math.IsNaN(*v) || *v < 0 || *v > 100) {
					t.Errorf("%s: %v", m.Label, *v)
				}
			}
		}
	}
	return &a
}

func paced(percent, pace float64, status domain.Pace) domain.PoolWindow {
	delta := percent - pace
	return domain.PoolWindow{Window: "weekly", Label: "weekly", Active: true, Percent: percent, Remaining: 100 - percent,
		ResetsAt: testNow + domain.Day, PacePercent: &pace, PaceDelta: &delta, Pace: status}
}

func metered(account string, windows ...domain.PoolWindow) domain.Pool {
	return domain.Pool{ID: "claude-" + account, Provider: "claude", Account: account, Metered: true, Fresh: true,
		Headroom: 25, UpdatedAt: testNow - domain.Hour, Windows: windows}
}

func TestQuotasEmpty(t *testing.T) {
	if a := quotas(t); a.Summary != nil || !strings.Contains(a.GetBody(), "No account") {
		t.Errorf("%v", a)
	}
}

func TestQuotasPaced(t *testing.T) {
	a := quotas(t, metered("kim", paced(75, 55, domain.PaceCritical)))
	g := a.Summary.Groups[0]
	m := g.Meters[0]
	if a.Summary.Route != "/" || a.Summary.ObservedAt.AsTime().UnixMilli() != testNow || g.Title != "kim" || g.Subtitle != "claude" || g.Stale {
		t.Errorf("summary: %v", a.Summary)
	}
	if m.Label != "weekly" || m.GetPercent() != 75 || m.GetTargetPercent() != 55 || m.Tone != "danger" ||
		m.Detail != "75% used" || m.State != "Over pace" || m.TargetHint != "20 points over pace" || m.ResetsAt.AsTime().UnixMilli() != testNow+domain.Day {
		t.Errorf("meter: %v", m)
	}
	if row := "| kim (claude) | 25% | weekly | 75% used | 20 points over pace | 2026-12-30T00:00:00Z |"; !strings.Contains(a.GetBody(), row) {
		t.Errorf("body: %s", a.GetBody())
	}
}

func TestQuotasCommandStructuredFields(t *testing.T) {
	w := httptest.NewRecorder()
	if _, err := new(API).commands(w, nil); err != nil {
		t.Fatal(err)
	}
	var manifest commonv1.SlashCommandManifest
	if err := protojson.Unmarshal(w.Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Commands) != 1 || manifest.Commands[0].Description != "See how much of each account is used" {
		t.Errorf("manifest: %v", &manifest)
	}

	limited := func(w domain.PoolWindow) domain.Pool {
		p := metered("kim", w)
		p.Limited = true
		return p
	}
	idle := domain.PoolWindow{Window: "weekly", Label: "weekly", Percent: 62, ResetsAt: testNow + domain.Day, Pace: domain.PaceIdle}
	estimated := paced(62, 48, domain.PaceOver)
	estimated.Estimated = true
	for _, c := range []struct {
		name                      string
		pool                      domain.Pool
		detail, state, hint, tone string
		target                    float64 // 0 for none
		row                       string
	}{
		{"over", metered("kim", paced(62, 48, domain.PaceOver)), "62% used", "Over pace", "14 points over pace", "warning", 48,
			"| 62% used | 14 points over pace |"},
		{"critical", metered("kim", paced(62, 40, domain.PaceCritical)), "62% used", "Over pace", "22 points over pace", "danger", 40,
			"| 62% used | 22 points over pace |"},
		{"under", metered("kim", paced(62, 74, domain.PaceUnder)), "62% used", "Under pace", "12 points under pace", "success", 74,
			"| 62% used | 12 points under pace |"},
		{"on", metered("kim", paced(62, 60, domain.PaceOn)), "62% used", "On pace", "On pace", "success", 60,
			"| 62% used | on pace |"},
		{"limited", limited(paced(62, 74, domain.PaceUnder)), "62% used", "Limit reached", "12 points under pace", "danger", 74,
			"| 62% used | 12 points under pace |"},
		{"limited, pace unknown", limited(idle), "62% used", "Limit reached", "", "danger", 0, "| 62% used | — |"},
		{"pace unknown", metered("kim", idle), "62% used", "", "", "success", 0, "| 62% used | — |"},
		{"estimated", metered("kim", estimated), "62% used (estimated)", "Over pace", "14 points over pace", "warning", 48,
			"| 62% used (estimated) | 14 points over pace |"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := quotas(t, c.pool)
			m := a.Summary.Groups[0].Meters[0]
			if m.Detail != c.detail || m.State != c.state || m.TargetHint != c.hint || m.Tone != c.tone {
				t.Errorf("meter: %v", m)
			}
			if m.GetPercent() != 62 || m.GetTargetPercent() != c.target || (m.TargetPercent != nil) != (c.target != 0) ||
				m.ResetsAt.AsTime().UnixMilli() != testNow+domain.Day {
				t.Errorf("bar: %v", m)
			}
			if !strings.Contains(a.GetBody(), c.row+" 2026-12-30T00:00:00Z |") {
				t.Errorf("no %q in body: %s", c.row, a.GetBody())
			}
		})
	}
}

// A used up window is critical however close its pace marker is, so its state
// and its hint must not say different things.
func TestQuotasCommandExhaustedStateMatchesHint(t *testing.T) {
	unpaced := domain.PoolWindow{Window: "weekly", Label: "weekly", Percent: 100, ResetsAt: testNow + domain.Day, Pace: domain.PaceIdle}
	for _, c := range []struct {
		name        string
		w           domain.PoolWindow
		state, hint string
		pace        string // in the table
	}{
		{"used up, marker at 97%", paced(100, 97, domain.PaceCritical), "Limit reached", "3 points over pace", "3 points over pace"},
		{"used up, marker at 99%", paced(100, 99, domain.PaceCritical), "Limit reached", "1 point over pace", "1 point over pace"},
		{"used up, marker at 99.8%", paced(100, 99.8, domain.PaceCritical), "Limit reached", "", "—"},
		{"used up, marker at 40%", paced(100, 40, domain.PaceCritical), "Limit reached", "60 points over pace", "60 points over pace"},
		{"used up, pace unknown", unpaced, "Limit reached", "", "—"},
		{"critical, far over", paced(99, 80, domain.PaceCritical), "Over pace", "19 points over pace", "19 points over pace"},
		{"critical, close", paced(99, 96, domain.PaceCritical), "Over pace", "3 points over pace", "3 points over pace"},
		{"nearly used up, on pace", paced(99, 97, domain.PaceOn), "On pace", "On pace", "on pace"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := quotas(t, metered("kim", c.w))
			m := a.Summary.Groups[0].Meters[0]
			if m.State != c.state || m.TargetHint != c.hint {
				t.Errorf("state %q, hint %q, not %q, %q", m.State, m.TargetHint, c.state, c.hint)
			}
			if m.State != "On pace" && m.TargetHint == "On pace" {
				t.Errorf("state %q contradicts hint %q", m.State, m.TargetHint)
			}
			if !strings.Contains(a.GetBody(), " used | "+c.pace+" |") {
				t.Errorf("no %q in body: %s", c.pace, a.GetBody())
			}
		})
	}
}

func TestQuotasTones(t *testing.T) {
	level := func(percent float64) domain.PoolWindow {
		return domain.PoolWindow{Window: "w", Percent: percent, Pace: domain.PaceIdle}
	}
	for _, c := range []struct {
		w      domain.PoolWindow
		tone   string
		detail string
	}{
		{paced(20, 50, domain.PaceUnder), "success", "20% used"},
		{paced(52, 50, domain.PaceOn), "success", "52% used"},
		{paced(60, 50, domain.PaceOver), "warning", "60% used"},
		{paced(100, 99, domain.PaceCritical), "danger", "100% used"},
		{level(0), "success", "0% used"},
		{level(70), "warning", "70% used"},
		{level(90), "danger", "90% used"},
		{level(99.99), "danger", ">99.9% used"},
		{level(0.01), "success", "<0.1% used"},
	} {
		m := quotas(t, metered("kim", c.w)).Summary.Groups[0].Meters[0]
		if m.Tone != c.tone || m.Detail != c.detail || m.Percent == nil {
			t.Errorf("%v, not %s %q", m, c.tone, c.detail)
		}
	}
}

func TestQuotasStale(t *testing.T) {
	w := domain.PoolWindow{Window: "weekly", Label: "weekly", ResetsAt: testNow - 1, Pace: domain.PaceIdle}
	p := metered("kim", w)
	p.Fresh = false
	a := quotas(t, p)
	g := a.Summary.Groups[0]
	if m := g.Meters[0]; !g.Stale || g.Subtitle != "claude · stale, last read 2026-12-28T23:00:00Z" || m.ResetsAt != nil ||
		m.Percent == nil || *m.Percent != 0 || m.Detail != "0% used, has reset since" {
		t.Errorf("%v", g)
	}
	if !strings.Contains(a.GetBody(), "stale") {
		t.Errorf("body: %s", a.GetBody())
	}
}

func TestQuotasLimited(t *testing.T) {
	limited := metered("kim", paced(40, 50, domain.PaceUnder))
	limited.Limited, limited.Headroom, limited.RetryAt = true, 0, testNow+domain.Hour
	// Nothing but the limit is known of this one.
	only := domain.Pool{ID: "x-lee", Provider: "x", Account: "lee", Limited: true, Fresh: true, RetryAt: testNow + domain.Hour}
	a := quotas(t, limited, only)
	const note = "limit reached until 2026-12-29T01:00:00Z"
	if g := a.Summary.Groups[0]; g.Subtitle != "claude · "+note || g.Meters[0].Tone != "danger" || g.Meters[0].GetPercent() != 40 {
		t.Errorf("%v", g)
	}
	if g := a.Summary.Groups[1]; g.Subtitle != "x · "+note || len(g.Meters) != 0 {
		t.Errorf("%v", g)
	}
	if !strings.Contains(a.GetBody(), "| lee (x) | 0% ("+note+") | — | — | — | — |") {
		t.Errorf("body: %s", a.GetBody())
	}
}

func TestQuotasTokens(t *testing.T) {
	few, many := int64(9_999), int64(12_345_678)
	p := domain.Pool{Provider: domain.TokenProvider, Account: "kim", Fresh: true, Windows: []domain.PoolWindow{
		{Window: "a", Label: "Last 5 hours", Remaining: 100, Tokens: &few, Pace: domain.PaceIdle},
		{Window: "b", Label: "Last 7 days", Percent: 30, Tokens: &many, Estimated: true, Pace: domain.PaceIdle},
		{Window: "c", Remaining: 100, Tokens: &many, Pace: domain.PaceIdle},
	}}
	a := quotas(t, p)
	m := a.Summary.Groups[0].Meters
	if m[0].Percent != nil || m[0].Tone != "neutral" || m[0].Detail != "9999 tokens used" || m[0].ResetsAt != nil || m[0].TargetPercent != nil {
		t.Errorf("tokens: %v", m[0])
	}
	if m[1].GetPercent() != 30 || m[1].Detail != "30% used (estimated)" {
		t.Errorf("estimated: %v", m[1])
	}
	if m[2].Label != "c" || m[2].Detail != "12.3M tokens used" {
		t.Errorf("many tokens: %v", m[2])
	}
	if !strings.Contains(a.GetBody(), "| kim (openai-chatgpt) | unknown |") {
		t.Errorf("body: %s", a.GetBody())
	}
}

func TestQuotasBounds(t *testing.T) {
	var windows []domain.PoolWindow
	for _, v := range []float64{-1, 101, math.NaN(), math.Inf(1)} {
		windows = append(windows, paced(v, v, domain.PaceOn))
	}
	m := quotas(t, metered("kim", windows...)).Summary.Groups[0].Meters
	if m[0].Percent == nil || *m[0].Percent != 0 || m[1].GetTargetPercent() != 100 || m[2].Percent != nil || m[3].TargetPercent != nil {
		t.Errorf("%v", m)
	}
}

func TestQuotasNames(t *testing.T) {
	a := quotas(t, metered("a|b\n<i>_x_\xff", paced(1, 1, domain.PaceOn)))
	if !strings.Contains(a.GetBody(), `| a\|b \<i\>\_x\_`+"\uFFFD (claude) |") {
		t.Errorf("body: %s", a.GetBody())
	}
	if got := a.Summary.Groups[0].Title; got != "a|b <i>_x_\uFFFD" {
		t.Errorf("title: %q", got)
	}
}

func TestQuotasSize(t *testing.T) {
	var pools []domain.Pool
	for i := range 1000 {
		pools = append(pools, metered(fmt.Sprintf("account-%04d", i), paced(50, 50, domain.PaceOn), paced(50, 50, domain.PaceOn)))
	}
	a := quotas(t, pools...)
	shown := len(a.Summary.Groups)
	if shown < 20 || shown >= 1000 || !strings.Contains(a.GetBody(), fmt.Sprintf("%d more accounts not shown", 1000-shown)) ||
		strings.Count(a.GetBody(), "(claude)") != shown {
		t.Errorf("%d groups: %s", shown, a.GetBody()[len(a.GetBody())-200:])
	}
	if one, err := commandJSON(quotasAnswer(&app.PoolsAnswer{At: testNow, Pools: pools}, shown+1)); err != nil || len(one) <= maxCommandAnswer {
		t.Errorf("one more would fit: %d bytes, %v", len(one), err)
	}
	// A name can't crowd out the others.
	pools[0].Account = strings.Repeat("<", maxCommandAnswer)
	if a := quotas(t, pools...); len(a.Summary.Groups) < 20 {
		t.Errorf("long name: %d groups", len(a.Summary.Groups))
	}
	// One pool alone is too much.
	var many []domain.PoolWindow
	for range 1000 {
		many = append(many, paced(50, 50, domain.PaceOn))
	}
	if a := quotas(t, metered("kim", many...)); a.Summary != nil || a.GetBody() != "1 more account not shown here. Open AI Usage to see them all." {
		t.Errorf("too many windows: %v", a)
	}
}
