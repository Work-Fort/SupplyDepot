// SPDX-License-Identifier: Apache-2.0

package domain

import "strings"

// Show says when a window is worth showing.
type Show int

// The values of Show.
const (
	ShowAlways   Show = iota
	ShowWhenRead      // once a reading of it exists
	ShowWhenUsed      // once a reading of it is above 0%
)

// WindowSpec is one limit window of a plan, as its provider declares it.
type WindowSpec struct {
	ID, Label, ShortLabel, BudgetName string
	Length                            int64
	// OnUse windows start with the next response. The others follow each other
	// on a schedule.
	OnUse bool
	Show  Show
	// ModelFilter is the start of the model families that count; "" is all.
	ModelFilter string
	// Primary windows name the account a reset belongs to and order the projects.
	Primary bool
}

// NextReset is the first reset after now, or 0 without a known schedule.
func (w WindowSpec) NextReset(resetsAt, now int64) int64 {
	if resetsAt > now {
		return resetsAt
	}
	if resetsAt <= 0 || w.OnUse || w.Length <= 0 {
		return 0
	}
	return now + (w.Length - (now-resetsAt)%w.Length)
}

// Counts reports whether responses of family count in the window.
func (w WindowSpec) Counts(family string) bool { return strings.HasPrefix(family, w.ModelFilter) }

// Prices are what the model families cost against each other.
type Prices struct {
	ByFamily map[string]float64
	Fallback float64
}

// Of is the price of a family.
func (p Prices) Of(family string) float64 {
	if price, ok := p.ByFamily[family]; ok {
		return price
	}
	return p.Fallback
}

// Provider is a metered plan: one that reports percentages.
type Provider struct {
	ID      string
	Windows []WindowSpec
	Prices  Prices
}

// Window finds a window by ID, or returns nil.
func (p Provider) Window(id string) *WindowSpec {
	for i := range p.Windows {
		if p.Windows[i].ID == id {
			return &p.Windows[i]
		}
	}
	return nil
}

// Primary is the ID of the provider's main window.
func (p Provider) Primary() string {
	for _, w := range p.Windows {
		if w.Primary {
			return w.ID
		}
	}
	return p.Windows[0].ID
}

// TokenProvider is the provider whose plan reports no percentages, only the
// limits it hits.
const TokenProvider = "openai-chatgpt"

// Providers returns the metered plans, as allot declares them.
func Providers() []Provider {
	claude := Provider{
		ID:     "claude",
		Prices: Prices{ByFamily: map[string]float64{}, Fallback: 3},
		Windows: []WindowSpec{
			{ID: "weekly", Label: "weekly", ShortLabel: "wk", BudgetName: "Weekly limit", Length: 7 * Day, Primary: true},
			{ID: "session", Label: "session", ShortLabel: "5h", BudgetName: "5-hour session limit", Length: 5 * Hour,
				OnUse: true, Show: ShowWhenUsed},
			{ID: "fable", Label: "fable", ShortLabel: "fable", BudgetName: "Fable weekly allowance", Length: 7 * Day,
				Show: ShowWhenRead, ModelFilter: "fable"},
		},
	}
	for family, price := range map[string]float64{"opus": 5, "fable": 5, "sonnet": 3, "haiku": 1, "other": 3} {
		claude.Prices.ByFamily[family] = price
		claude.Prices.ByFamily[family+"-fast"] = price * 6
	}
	agy := Provider{
		ID: "agy",
		Prices: Prices{Fallback: 1, ByFamily: map[string]float64{
			"3p-opus": 5, "3p-sonnet": 3, "3p-gpt": 3,
			"gemini-neon": 1, "gemini-carbon": 1, "gemini-hydrogen": 1, "gemini-argon": 1, "gemini-orchestrator": 1,
		}},
		Windows: []WindowSpec{
			{ID: "agy.gemini.weekly", Label: "gemini weekly", ShortLabel: "Gemini weekly", BudgetName: "Gemini weekly limit",
				Length: 7 * Day, OnUse: true, ModelFilter: "gemini", Primary: true},
			{ID: "agy.gemini.5h", Label: "gemini 5-hour", ShortLabel: "Gemini 5h", BudgetName: "Gemini 5-hour limit",
				Length: 5 * Hour, OnUse: true, Show: ShowWhenUsed, ModelFilter: "gemini"},
			{ID: "agy.other.weekly", Label: "claude/gpt weekly", ShortLabel: "Claude/GPT weekly", BudgetName: "Claude/GPT weekly limit",
				Length: 7 * Day, OnUse: true, Show: ShowWhenUsed, ModelFilter: "3p"},
			{ID: "agy.other.5h", Label: "claude/gpt 5-hour", ShortLabel: "Claude/GPT 5h", BudgetName: "Claude/GPT 5-hour limit",
				Length: 5 * Hour, OnUse: true, Show: ShowWhenUsed, ModelFilter: "3p"},
		},
	}
	return []Provider{claude, agy}
}
