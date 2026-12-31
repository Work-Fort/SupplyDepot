// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"sync"
	"unique"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// history keeps what each session of a provider ever used, so that a report
// over all time doesn't read all of it again. It is loaded once; after that it
// reads only the sessions that pushes changed, and of these only what is new
// where that comes last.
//
// It has a lock of its own, since loading it is slow and routing questions wait
// for the ledger's.
type history struct {
	store    domain.UsageStore
	provider string

	mu       sync.Mutex
	loaded   bool
	rev      int64
	sessions map[domain.SessionKey]*sessionUse
}

// sessionUse is what one session used, up to and including lastAt. Responses
// that don't name their account are of the one that the session last answered
// as, or else of the first one it did, if that existed by then.
type sessionUse struct {
	lastAt int64 // -1 when there is nothing
	owner  string
	totals map[ownedProject]*domain.ProjectTotal
	// before are the responses before the first account answered, which is
	// first; "" until one does. Whether they count depends on their times.
	before []domain.SessionResponse
	first  string
}

// ownedProject is a project's part of what an account used, by the name that
// machines have for it.
type ownedProject struct{ account, project string }

func newHistory(store domain.UsageStore, provider string) *history {
	return &history{store: store, provider: provider}
}

// add takes in responses that are all later than the ones before, oldest first.
func (s *sessionUse) add(responses []domain.SessionResponse) {
	for len(responses) > 0 {
		// Of two accounts in one millisecond, the last one stands for all of it.
		n := 0
		for ; n < len(responses) && responses[n].At == responses[0].At; n++ {
			if responses[n].Account != "" {
				s.owner = responses[n].Account
			}
		}
		moment := responses[:n]
		responses = responses[n:]
		s.lastAt = moment[0].At
		if s.owner == "" {
			for _, r := range moment {
				r.Project = unique.Make(r.Project).Value() // there are few, and many responses
				s.before = append(s.before, r)
			}
			continue
		}
		if s.first == "" {
			s.first = s.owner
		}
		for i := range moment {
			key := ownedProject{s.owner, moment[i].Project}
			t := s.totals[key]
			if t == nil {
				if s.totals == nil {
					s.totals = map[ownedProject]*domain.ProjectTotal{}
				}
				t = &domain.ProjectTotal{Project: key.project}
				s.totals[key] = t
			}
			t.Tokens.Add(moment[i].Tokens)
			t.LastActive = max(t.LastActive, moment[i].At)
		}
	}
}

// refresh brings the history up to the last push. The caller holds h.mu.
func (h *history) refresh(ctx context.Context) error {
	if !h.loaded {
		return h.load(ctx)
	}
	rev, changes, err := h.store.SessionsAfter(ctx, h.provider, h.rev)
	if err != nil {
		return err
	}
	// After an error, the next refresh finds the same sessions again. Those that
	// were brought up to date by then are read whole, so nothing counts twice.
	for _, c := range changes {
		s := h.sessions[c.Key]
		since := c.Since
		if s == nil || since <= s.lastAt {
			s, since = &sessionUse{lastAt: -1}, 0
		}
		var responses []domain.SessionResponse
		if err := h.store.SessionResponses(ctx, h.provider, c.Key, since, func(r domain.SessionResponse) {
			responses = append(responses, r)
		}); err != nil {
			return err
		}
		s.add(responses)
		h.sessions[c.Key] = s
	}
	h.rev = rev
	return nil
}

func (h *history) load(ctx context.Context) error {
	sessions := map[domain.SessionKey]*sessionUse{}
	var key domain.SessionKey
	var responses []domain.SessionResponse // those of key
	flush := func() {
		if len(responses) > 0 {
			s := &sessionUse{lastAt: -1}
			s.add(responses)
			sessions[key] = s
			responses = responses[:0]
		}
	}
	rev, err := h.store.EachResponse(ctx, h.provider, func(next domain.SessionKey, r domain.SessionResponse) {
		if next != key {
			flush()
			key = next
		}
		responses = append(responses, r)
	})
	if err != nil {
		return err
	}
	flush()
	h.sessions, h.rev, h.loaded = sessions, rev, true
	return nil
}

// warm loads the history ahead of the first question.
func (h *history) warm(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.refresh(ctx)
}

// totals adds up what each project ever used of an account, which first
// answered at from.
func (h *history) totals(ctx context.Context, account string, from int64, aliases domain.Aliases) ([]domain.ProjectTotal, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	// As in the ledger, a caller that hangs up doesn't stop it half-way.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	defer cancel()
	if err := h.refresh(ctx); err != nil {
		return nil, err
	}
	totals := map[string]*domain.ProjectTotal{}
	add := func(project string, tokens domain.Tokens, at int64) {
		t := totals[project]
		if t == nil {
			t = &domain.ProjectTotal{Project: project}
			totals[project] = t
		}
		t.Tokens.Add(tokens)
		t.LastActive = max(t.LastActive, at)
	}
	mine := map[string]bool{"": false}
	is := func(name string) bool {
		is, ok := mine[name]
		if !ok {
			is = aliases.Of(name) == account
			mine[name] = is
		}
		return is
	}
	for _, s := range h.sessions {
		for key, t := range s.totals {
			if is(key.account) {
				add(key.project, t.Tokens, t.LastActive)
			}
		}
		if is(s.first) {
			for i := range s.before {
				if r := &s.before[i]; r.At >= from {
					add(r.Project, r.Tokens, r.At)
				}
			}
		}
	}
	list := make([]domain.ProjectTotal, 0, len(totals))
	for _, t := range totals {
		list = append(list, *t)
	}
	return list, nil
}

// tokenHistory keeps what each account of a provider ever used, by project and
// model. Accounts are as the machines name them, "" when they don't.
type tokenHistory struct {
	store    domain.UsageStore
	provider string

	mu     sync.Mutex
	mark   domain.TotalsMark
	totals map[domain.TotalKey]domain.ProjectTotal
}

// refresh brings the totals up to the last push. The caller holds h.mu.
func (h *tokenHistory) refresh(ctx context.Context) error {
	more := map[domain.TotalKey]domain.ProjectTotal{}
	mark, err := h.store.TotalsAfter(ctx, h.provider, h.mark, func(key domain.TotalKey, t domain.ProjectTotal) { more[key] = t })
	if err != nil {
		return err
	}
	if h.totals == nil || mark.Corrections != h.mark.Corrections {
		h.totals = more // of everything
	} else {
		for key, t := range more {
			sum := h.totals[key]
			t.Tokens.Add(sum.Tokens)
			t.LastActive = max(t.LastActive, sum.LastActive)
			h.totals[key] = t
		}
	}
	h.mark = mark
	return nil
}

func (h *tokenHistory) warm(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.refresh(ctx)
}

// each calls f with every total. A caller that hangs up doesn't stop it.
func (h *tokenHistory) each(ctx context.Context, f func(domain.TotalKey, domain.ProjectTotal)) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	defer cancel()
	if err := h.refresh(ctx); err != nil {
		return err
	}
	for key, t := range h.totals {
		f(key, t)
	}
	return nil
}
