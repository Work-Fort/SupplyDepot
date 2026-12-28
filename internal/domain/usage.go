// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"math"
	"strings"
)

// Times are milliseconds since the epoch, as allot's clients write them. 0
// means not known.
const (
	Hour = int64(3600 * 1000)
	Day  = 24 * Hour
	// MaxTime is the end of the year 9999. Subtracting windows from it can't overflow.
	MaxTime = int64(253402300799999)
)

// Tokens are the token counts of one response, or a sum of them.
type Tokens struct {
	Input, Output, CacheWrite5m, CacheWrite1h, CacheRead int64
}

// Add adds o to t.
func (t *Tokens) Add(o Tokens) {
	t.Input += o.Input
	t.Output += o.Output
	t.CacheWrite5m += o.CacheWrite5m
	t.CacheWrite1h += o.CacheWrite1h
	t.CacheRead += o.CacheRead
}

// Total is every kind of token together.
func (t Tokens) Total() int64 {
	return t.Input + t.Output + t.CacheWrite5m + t.CacheWrite1h + t.CacheRead
}

// Units is the cost in input-token equivalents, by the ratios that API prices
// share across models.
func (t Tokens) Units() float64 {
	return float64(t.Input) + 5*float64(t.Output) + 1.25*float64(t.CacheWrite5m) +
		2*float64(t.CacheWrite1h) + 0.1*float64(t.CacheRead)
}

// SessionKey names a session. Two machines that name one alike have one each.
type SessionKey struct{ Machine, Session string }

// Message is the usage of one model response.
type Message struct {
	Provider, ID string
	At           int64
	Project      string
	// Session is nil when the machine didn't say, which isn't the same as "".
	Session       *string
	Model, Family *string
	Tokens        Tokens
	Known         KnownTokens
	Account       string // as the machine names it; "" when not known
	Machine       string // set by the store
	Attribution   UsageAttribution
	// Copy is set by the store on a response whose feed is counted ByTurn. It
	// adds nothing to any sum.
	Copy bool
}

// SourceLimit is the source of a reading that a provider's refusal implies.
const SourceLimit = "limit"

// Reading is a plan's percentage in one window at one moment.
type Reading struct {
	Provider, Account, Window, Source string
	At                                int64
	Percent                           float64
	ResetsAt                          int64
	Session                           string
	Machine                           string // set by the store
}

// Plausible reports whether the numbers can be real.
func (r Reading) Plausible() bool {
	return !math.IsNaN(r.Percent) && !math.IsInf(r.Percent, 0) &&
		r.At >= 0 && r.At <= MaxTime && r.ResetsAt >= 0 && r.ResetsAt <= MaxTime
}

// Limit is a refusal for quota. It holds its account until it ends, or until the
// account answers again.
type Limit struct {
	Provider, Account    string
	At                   int64
	RetryAt, ResetsAt    int64
	Session, Model, Code string
	Attribution          UsageAttribution
}

// Batch is what one machine sends in one push.
type Batch struct {
	Machine string
	// Proven says that a certificate named the machine, not only the push.
	Proven bool
	// TrustedLimits says that the sender may report limits of accounts that it
	// wasn't seen using.
	TrustedLimits bool

	Messages []Message
	Readings []Reading
	Limits   []Limit
	// Unproven are limits of accounts that the machine wasn't seen using. The
	// store keeps them aside until it is.
	Unproven []Limit
}

// Written counts the rows of a batch that were new. Limits includes those that
// wait for proof, and Expired are the ones for which it is too late.
type Written struct{ Messages, Readings, Limits, Expired int }

// IngestCount counts each item of a push once: new, duplicate or refused.
type IngestCount struct {
	Written
	Duplicates, Refused int
}

func (m Message) wellFormed() bool {
	return m.Provider != "" && m.ID != "" && !strings.HasPrefix(m.ID, TurnMessagePrefix) && m.Project != "" && m.At >= 0 && m.At <= MaxTime
}

func (r Reading) wellFormed() bool {
	return r.Provider != "" && r.Window != "" && r.Source != "" && r.Plausible() && r.Percent >= 0
}

func (l Limit) wellFormed() bool {
	return l.Provider != "" && l.Account != "" && l.At > 0 && l.At <= MaxTime &&
		l.RetryAt >= 0 && l.RetryAt <= MaxTime && l.ResetsAt >= 0 && l.ResetsAt <= MaxTime
}

// WellFormed returns the items of b that can be stored, under their canonical
// providers, and how many can't.
func (b Batch) WellFormed() (Batch, int) {
	kept := Batch{Machine: b.Machine, Proven: b.Proven, TrustedLimits: b.TrustedLimits}
	for _, m := range b.Messages {
		if m.wellFormed() {
			m.Provider = CanonicalProvider(m.Provider)
			kept.Messages = append(kept.Messages, m)
		}
	}
	for _, r := range b.Readings {
		if r.wellFormed() {
			r.Provider = CanonicalProvider(r.Provider)
			kept.Readings = append(kept.Readings, r)
		}
	}
	for _, l := range b.Limits {
		if l.wellFormed() {
			l.Provider = CanonicalProvider(l.Provider)
			kept.Limits = append(kept.Limits, l)
		}
	}
	return kept, b.Len() - kept.Len()
}

// Len counts the items of b.
func (b Batch) Len() int {
	return len(b.Messages) + len(b.Readings) + len(b.Limits) + len(b.Unproven)
}
