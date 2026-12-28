// SPDX-License-Identifier: Apache-2.0

package domain

import "strings"

// CanonicalProvider is the one name that a provider's records are kept under.
// Adjutant's webhooks call Claude "anthropic", and allot's scanner "claude".
func CanonicalProvider(name string) string {
	if name == "anthropic" {
		return "claude"
	}
	return name
}

// UsageAttribution says which agent and run a record belongs to, as its sender
// recorded it at the time. "" is not known: it is never guessed, nor filled in
// from who owns something now. It never decides what a caller may do.
type UsageAttribution struct {
	AgentID    string // Hive's
	Runtime    string
	Flow       FlowOwnership
	WorkItemID string
	// WorkerRunID is one attempt of a work item. It has many records, so it
	// never tells duplicates apart.
	WorkerRunID string
	// TurnID links responses to a turn. Two turns can have the same one.
	TurnID string
}

// Authority is the kind of record that a feed's tokens are counted from.
type Authority int

// The authorities. What the other kind says of the feed's tokens is kept, but
// never added.
const (
	// ByResponse is for feeds that a scanner reads, response by response.
	ByResponse Authority = iota
	// ByTurn is for feeds without a scanner: only their webhooks have tokens.
	ByTurn
)

// FeedAuthority is the rule for each feed, a runtime's use of a provider. It
// goes by these two only, so neither the order in which records arrive nor
// whether a turn has tokens changes what is counted. adjutant-openai is the
// former name of adjutant-native. The provider is a canonical one.
func FeedAuthority(runtime, provider string) Authority {
	switch {
	case provider == TokenProvider, provider == "agy": // allot scans these on every runtime
		return ByResponse
	case runtime == "adjutant-native" || runtime == "adjutant-openai":
		return ByTurn
	}
	return ByResponse
}

// TurnTokens are the counts that a turn reported. nil is not known, which isn't
// 0. Input includes CachedInput, and Output includes Reasoning.
type TurnTokens struct{ Input, CachedInput, Output, Reasoning, Total *int64 }

// Turn is a finished turn of an agent.
type Turn struct {
	// Source is the sender by its certificate. With EventID, the event's
	// webhook-id, it tells turns apart.
	Source, EventID    string
	Attribution        UsageAttribution
	AgentName, Harness string
	Provider, Account  string // the provider is a canonical one
	Model, Session     string
	Project            string // the sender's workspace
	Status             string
	StartedAt          int64 // 0 when not known
	FinishedAt         int64
	DurationMS         *int64
	Tokens             TurnTokens
}

// TurnMessagePrefix starts the ID of a turn that is counted as a Message. No
// response may have such an ID.
const TurnMessagePrefix = "turn.finished:"

// unattributedProject is the project of usage whose sender named none.
const unattributedProject = "unattributed"

// Usage is what the turn adds to its account's usage. It is nil when the feed's
// responses are counted instead, or when the turn's tokens aren't known.
func (t *Turn) Usage() *Message {
	if FeedAuthority(t.Attribution.Runtime, t.Provider) != ByTurn {
		return nil
	}
	input, output, total := t.Tokens.Input, t.Tokens.Output, t.Tokens.Total
	switch {
	case input != nil && output != nil:
	case total != nil && output != nil:
		rest := max(0, *total-*output)
		input = &rest
	case total != nil && input != nil:
		rest := max(0, *total-*input)
		output = &rest
	default:
		return nil
	}
	m := &Message{Provider: t.Provider, Account: t.Account, ID: TurnMessagePrefix + t.Source + ":" + t.EventID,
		At: t.FinishedAt, Project: t.Project, Machine: t.Source, Attribution: t.Attribution,
		Tokens: Tokens{Input: *input, Output: *output}}
	if cached := t.Tokens.CachedInput; cached != nil {
		m.Tokens.CacheRead = min(*cached, *input)
		m.Tokens.Input -= m.Tokens.CacheRead
	}
	if m.Project == "" {
		m.Project = unattributedProject
	}
	if t.Session != "" {
		m.Session = &t.Session
	}
	if t.Model != "" {
		m.Model = &t.Model
	}
	if t.Provider == "claude" {
		family := claudeFamily(t.Model)
		m.Family = &family
	}
	return m
}

// claudeFamily names a model's family as allot's scanner does.
func claudeFamily(model string) string {
	for _, family := range []string{"fable", "opus", "sonnet", "haiku"} {
		if strings.Contains(model, family) {
			return family
		}
	}
	return "other"
}

// ProofAge is how long a turn proves that its sender uses an account, and how
// long a limit waits for such proof.
const ProofAge = Day

// clockSkew is how far a sender's clock may run ahead.
const clockSkew = 10 * 60 * 1000

// ProvableUntil is when a limit from a machine that wasn't seen using the
// account stops being worth anything: when it ends, or after ProofAge. It
// depends only on the limit, so sending one again doesn't extend it. It is 0
// for a limit from the future.
func (l Limit) ProvableUntil(now int64) int64 {
	if l.At > now+clockSkew {
		return 0
	}
	return min(l.End(), l.At+ProofAge)
}
