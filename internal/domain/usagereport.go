// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"cmp"
	"strings"
)

// KnownTokens says which of a response's counts its sender gave. One that it
// left out is stored as 0 but isn't known, which isn't the same.
type KnownTokens int64

// The counts that a response can have.
const (
	KnowsInput KnownTokens = 1 << iota
	KnowsOutput
	KnowsCacheWrite5m
	KnowsCacheWrite1h
	KnowsCacheRead
)

// UsageDimension is what the rows of a usage report are told apart by.
type UsageDimension int

// The dimensions.
const (
	ByFlowTeam UsageDimension = iota + 1
	ByFlowProject
	ByFlowInstance
	ByFlowWorkItem
	ByFlowWorkerRun
	ByAgent
	ByRuntime
	ByProvider
	ByAccount
	ByModel
	ByHour
	ByDay
)

// UsageScope is the usage that a caller may read: all of it, or the records
// that name one of the teams or that came from Sender.
type UsageScope struct {
	All   bool
	Teams []HiveTeamID
	// Sender is the name in the certificate that records were sent with, or "".
	// The agent that a record names is only its sender's word.
	Sender string
}

// UsageQuery selects the records of a usage report. "" selects by nothing.
type UsageQuery struct {
	Scope      UsageScope
	Start, End int64 // from Start until just before End
	By         UsageDimension
	// Attribution has no TurnID here.
	Attribution     UsageAttribution
	Provider, Model string // the provider is a canonical one
	Accounts        []string
}

// UsageKey is one value of a dimension. The zero key is of the records that
// have no value for it.
type UsageKey struct {
	Value   string
	Account string // only for ByAccount, whose Value is the provider
	Time    int64  // only for ByHour and ByDay
}

// Compare orders keys, the zero key last.
func (k UsageKey) Compare(o UsageKey) int {
	if (k == UsageKey{}) != (o == UsageKey{}) {
		if k == (UsageKey{}) {
			return 1
		}
		return -1
	}
	return cmp.Or(cmp.Compare(k.Time, o.Time), strings.Compare(k.Value, o.Value), strings.Compare(k.Account, o.Account))
}

// UsageMetric is a sum over records, some of which may lack a value.
type UsageMetric struct{ Sum, Missing int64 }

func (m *UsageMetric) add(o UsageMetric) { m.Sum, m.Missing = m.Sum+o.Sum, m.Missing+o.Missing }

// UsageSum adds up records of usage. Records are the ones that tokens are
// counted from: responses, or turns where those have the authority. Failed
// turns without tokens aren't among them.
type UsageSum struct {
	Records                                  int64
	Input, CachedInput                       UsageMetric // Input is without the cached one
	CacheWrite5m, CacheWrite1h               UsageMetric
	Output, Reasoning, Total                 UsageMetric // Output includes Reasoning
	ResponseCount, TurnCount, ErrorTurnCount int64
}

// Add adds o to s.
func (s *UsageSum) Add(o UsageSum) {
	s.Records += o.Records
	s.Input.add(o.Input)
	s.CachedInput.add(o.CachedInput)
	s.CacheWrite5m.add(o.CacheWrite5m)
	s.CacheWrite1h.add(o.CacheWrite1h)
	s.Output.add(o.Output)
	s.Reasoning.add(o.Reasoning)
	s.Total.add(o.Total)
	s.ResponseCount += o.ResponseCount
	s.TurnCount += o.TurnCount
	s.ErrorTurnCount += o.ErrorTurnCount
}

// Known is m's sum over the records of s, or nil when any of them lacks it.
func (s *UsageSum) Known(m UsageMetric) *int64 {
	if s.Records == 0 || m.Missing > 0 {
		return nil
	}
	return &m.Sum
}
