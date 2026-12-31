// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
	"github.com/Work-Fort/SupplyDepot/internal/infra/httpapi"
)

// countingStore counts what the reports over all time read.
type countingStore struct {
	domain.UsageStore
	scans, responses, totals atomic.Int64
	whole                    atomic.Int64 // sums of all of a provider's messages
	fail                     atomic.Pointer[error]
}

func (s *countingStore) Machines(ctx context.Context) (map[string]int64, error) {
	if err := s.fail.Load(); err != nil {
		return nil, *err
	}
	return s.UsageStore.Machines(ctx)
}

func (s *countingStore) EachResponse(ctx context.Context, provider string, f func(domain.SessionKey, domain.SessionResponse)) (int64, error) {
	s.scans.Add(1)
	return s.UsageStore.EachResponse(ctx, provider, f)
}

func (s *countingStore) SessionResponses(ctx context.Context, provider string, key domain.SessionKey, since int64, f func(domain.SessionResponse)) error {
	return s.UsageStore.SessionResponses(ctx, provider, key, since, func(r domain.SessionResponse) {
		s.responses.Add(1)
		f(r)
	})
}

func (s *countingStore) TotalsAfter(ctx context.Context, provider string, after domain.TotalsMark, f func(domain.TotalKey, domain.ProjectTotal)) (domain.TotalsMark, error) {
	mark, err := s.UsageStore.TotalsAfter(ctx, provider, after, func(key domain.TotalKey, t domain.ProjectTotal) {
		s.totals.Add(1)
		f(key, t)
	})
	if after.Seq == 0 || mark.Corrections != after.Corrections {
		s.whole.Add(1)
	}
	return mark, err
}

// count puts a countingStore between the hub and its database.
func (h *depot) count() *countingStore {
	s := &countingStore{UsageStore: h.store}
	h.hub = app.NewHub(s, func() time.Time { return h.now })
	h.api.Hub = h.hub
	h.handler = h.api.Server("", httpapi.Bearer(nil, h.access)).Handler
	return s
}

// allTime are the tokens that an account ever used, by project.
func (h *depot) allTime(t *testing.T, provider, account string) map[string]float64 {
	t.Helper()
	used := map[string]float64{}
	for _, p := range h.ask(t, 200, "GET", "/v1/status?provider="+provider+"&account="+account, nil)["projects"].([]any) {
		used[p.(obj)["path"].(string)] = p.(obj)["allTime"].(obj)["total"].(float64)
	}
	return used
}

func (h *depot) wantAllTime(t *testing.T, what, provider, account string, want map[string]float64) {
	t.Helper()
	if got := h.allTime(t, provider, account); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s: %s used %v, want %v", what, account, got, want)
	}
}

// TestStatusAvoidsFullRescan asks for reports over all time on a long history.
// Only the first one may read all of it.
func TestStatusAvoidsFullRescan(t *testing.T) {
	const history = 20_000 // TestRoutingUnderLoad has a longer one
	h := newDepot(t, map[string]string{domain.SettingAliases: `{"kim@old":"kim"}`})
	now := h.now.UnixMilli()
	at := func(ago int64) int64 { return now - 60*domain.Day - ago } // older than what the ledger has
	h.exec(t, "INSERT INTO counters VALUES ('rev', 1)")
	for _, provider := range []string{"claude", domain.TokenProvider} {
		h.exec(t, fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < %d - 1)
			INSERT INTO messages (provider, id, at, project, session, model, input, output, cw5m, cw1h, cr, account, machine, rev)
			SELECT ?1, 'old-' || i, ?2 + i, 'project-' || (i / 7 %% 40), 's-' || (i / 100), 'm', 1, 0, 0, 0, 0,
				'account-' || (i / 100 %% 4), 'node-' || (i / 100 %% 5), 1 FROM n`, history), provider, now-90*domain.Day)
	}
	store := h.count()
	message := func(provider, id, session, project, account string, at, tokens int64) obj {
		m := obj{"provider": provider, "id": id, "session": session, "project": project, "ts": at, "input": tokens}
		if account != "" {
			m["account"] = account
		}
		return m
	}
	push := func(messages ...obj) {
		t.Helper()
		h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "m", "messages": messages})
	}
	claude := func(id, session, project, account string, ago, tokens int64) obj {
		return message("claude", id, session, project, account, at(ago), tokens)
	}
	// kim first answered at 900. What session a used before is kim's from then on.
	push(claude("k", "k", "p", "kim@old", 900, 1), claude("a1", "a", "before", "", 950, 10), claude("a2", "a", "q", "", 800, 100))
	h.wantAllTime(t, "before session a has an account", "claude", "kim", map[string]float64{"p": 1})
	push(claude("a3", "a", "q", "kim", 700, 1000), claude("a4", "a", "q", "", 600, 10000))
	h.wantAllTime(t, "with one", "claude", "kim", map[string]float64{"p": 1, "q": 11100})
	push(claude("k0", "k", "p", "kim@old", 990, 2)) // now it first answered at 990
	h.wantAllTime(t, "seen earlier", "claude", "kim", map[string]float64{"p": 3, "q": 11100, "before": 10})
	push(claude("a5", "a", "q", "ann", 650, 5)) // a4 was hers, not kim's
	h.wantAllTime(t, "account changed in between", "claude", "kim", map[string]float64{"p": 3, "q": 1100, "before": 10})
	h.wantAllTime(t, "account changed in between", "claude", "ann", map[string]float64{"q": 10005})
	push(claude("a3", "a", "moved", "kim", 700, 1000))
	h.wantAllTime(t, "corrected project", "claude", "kim", map[string]float64{"p": 3, "q": 100, "moved": 1000, "before": 10})
	h.exec(t, "UPDATE settings SET value = '{}' WHERE key = ?", domain.SettingAliases)
	h.wantAllTime(t, "no alias", "claude", "kim", map[string]float64{"moved": 1000}) // first answered at 700
	h.exec(t, `UPDATE settings SET value = '{"kim@old":"kim"}' WHERE key = ?`, domain.SettingAliases)

	big := h.allTime(t, "claude", "account-1")
	sum := 0.0
	for _, n := range big {
		sum += n
	}
	if len(big) != 40 || sum != history/4 {
		t.Errorf("account-1: %d projects, %v tokens", len(big), sum)
	}
	push(message(domain.TokenProvider, "t1", "s", "p", "kim@old", now-5, 1), message(domain.TokenProvider, "t2", "s", "p", "", now-4, 7))
	h.wantAllTime(t, "tokens", domain.TokenProvider, "kim", map[string]float64{"p": 1})
	h.wantAllTime(t, "tokens", domain.TokenProvider, "unknown", map[string]float64{"p": 7})
	push(message(domain.TokenProvider, "t3", "s", "p", "kim", now-3, 20))
	h.wantAllTime(t, "more tokens", domain.TokenProvider, "kim", map[string]float64{"p": 21})
	if n := store.whole.Load(); n != 1 {
		t.Errorf("added up all tokens %d times", n)
	}
	push(message(domain.TokenProvider, "t2", "s", "r", "kim", now-4, 7)) // rare enough to add all up again
	h.wantAllTime(t, "corrected tokens", domain.TokenProvider, "kim", map[string]float64{"p": 21, "r": 7})
	h.ask(t, 404, "GET", "/v1/status?provider="+domain.TokenProvider+"&account=unknown", nil)
	if n := store.whole.Load(); n != 2 {
		t.Errorf("added up all tokens %d times", n)
	}

	// Asking again reads nothing, and a push costs what is in it.
	store.responses.Store(0)
	store.totals.Store(0)
	const rounds = 20
	quickest := map[string]time.Duration{}
	for i := range int64(rounds) {
		push(message("claude", fmt.Sprint("new-", i), "live", "live", "account-1", now-100+i, 1),
			message(domain.TokenProvider, fmt.Sprint("new-", i), "live", "live", "account-1", now-100+i, 1))
		for _, provider := range []string{"claude", domain.TokenProvider} {
			for range 2 {
				begun := time.Now()
				used := h.allTime(t, provider, "account-1")
				if took := time.Since(begun); quickest[provider] == 0 || took < quickest[provider] {
					quickest[provider] = took
				}
				if used["live"] != float64(i+1) || used["project-1"] != big["project-1"] {
					t.Fatalf("%s after push %d: %v", provider, i, used)
				}
			}
		}
	}
	if n := store.scans.Load(); n != 1 {
		t.Errorf("read the whole history %d times", n)
	}
	if n := store.responses.Load(); n != rounds {
		t.Errorf("read %d responses again for %d new ones", n, rounds)
	}
	if n := store.totals.Load(); n != rounds {
		t.Errorf("read %d sums for %d new messages", n, rounds)
	}
	t.Logf("quickest answers: %v", quickest)
	for provider, took := range quickest {
		if took > 100*time.Millisecond {
			t.Errorf("%s took %v", provider, took)
		}
	}
}

// TestStatusFollowsPushes compares a hub that follows random pushes with one
// that reads the history anew.
func TestStatusFollowsPushes(t *testing.T) {
	for seed := range uint64(4) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			random := rand.New(rand.NewPCG(seed, 0))
			h := newDepot(t, map[string]string{domain.SettingAliases: `{"c":"a"}`})
			h.count()
			now := h.now.UnixMilli()
			providers := []string{"claude", "agy", domain.TokenProvider}
			for range 40 {
				var messages []obj
				for range 1 + random.IntN(4) {
					m := obj{"provider": providers[random.IntN(3)], "id": fmt.Sprint(random.IntN(150)), "project": fmt.Sprint("p", random.IntN(3)),
						"ts": now - 10*domain.Day + int64(random.IntN(40)), "input": 1 + random.IntN(1000)}
					if random.IntN(8) > 0 {
						m["session"] = fmt.Sprint(random.IntN(4))
					}
					if n := random.IntN(6); n < 3 {
						m["account"] = string("abc"[n])
					}
					if random.IntN(6) == 0 {
						m["attribution"] = obj{"runtime": "adjutant-native"} // of some providers, only turns count
					}
					messages = append(messages, m)
				}
				h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": fmt.Sprint("m", random.IntN(2)), "messages": messages})
				followed := h.handler
				var answers [2][]string
				for i := range answers {
					if i == 1 {
						h.count()
					}
					for _, provider := range providers {
						for _, account := range []string{"a", "b"} {
							answers[i] = append(answers[i], h.do("GET", "/v1/status?provider="+provider+"&account="+account, nil, testKey).Body.String())
						}
					}
				}
				h.handler = followed
				for i, got := range answers[0] {
					if want := answers[1][i]; got != want {
						t.Fatalf("followed: %s\nread anew: %s", got, want)
					}
				}
			}
		})
	}
}

// TestHangUpIsNoStoreError checks that the log blames the database only for
// its own failures.
func TestHangUpIsNoStoreError(t *testing.T) {
	h := newDepot(t, nil)
	h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "m", "messages": []obj{
		{"provider": "claude", "account": "a", "id": "1", "session": "s", "project": "p", "ts": h.now.UnixMilli(), "input": 1}}})
	store := h.count()
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(before)
	broken := errors.New("disk I/O error")
	for _, c := range []struct {
		name  string
		left  bool
		fail  error
		code  int
		wrong string // what the log says
	}{
		{"hung up", true, context.Canceled, 499, ""},
		{"broken", false, broken, 503, "disk I/O error"},
		{"both", true, broken, 503, "disk I/O error"},
		{"canceled by the service", false, context.Canceled, 503, "context canceled"},
	} {
		log.Reset()
		store.fail.Store(&c.fail)
		ctx, cancel := context.WithCancel(domain.ContextWithPrincipal(t.Context(), domain.Principal{}))
		r := httptest.NewRequest("GET", "/v1/status?provider=claude&account=a", nil).WithContext(ctx)
		r.Header.Set("Authorization", "Bearer "+testKey)
		w := httptest.NewRecorder()
		if c.left {
			// It leaves once the store is asked.
			err := c.fail
			h.api.Hub = app.NewHub(&leavingStore{store, cancel, err}, func() time.Time { return h.now })
		} else {
			h.api.Hub = h.hub
		}
		h.api.Server("", httpapi.Bearer(nil, h.access)).Handler.ServeHTTP(w, r)
		cancel()
		if w.Code != c.code || !strings.Contains(log.String(), c.wrong) || (c.wrong == "" && log.Len() > 0) {
			t.Errorf("%s: %d %s, log %q", c.name, w.Code, w.Body, log.String())
		}
	}
}

// leavingStore has the caller hang up during a read.
type leavingStore struct {
	domain.UsageStore
	leave context.CancelFunc
	err   error
}

func (s *leavingStore) Machines(context.Context) (map[string]int64, error) {
	s.leave()
	return nil, s.err
}
