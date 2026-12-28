// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	allotv1 "github.com/Work-Fort/Proto/gen/go/workfort/allot/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
	"github.com/Work-Fort/SupplyDepot/internal/infra/policycodec"
)

// vector is one of Proto's contract vectors for usage reports.
type vector struct {
	ID      string
	Records struct {
		Callers map[string]struct {
			All           bool
			Teams, Agents []string
		}
		Responses, Turns []vectorRecord
	}
	Steps []struct {
		Caller  string
		Request map[string]any
		Expect  struct {
			HTTPStatus int `json:"http_status"`
			Response   json.RawMessage
		}
	}
}

type vectorRecord struct {
	ID, Provider, Account, Model, Source, Status string
	At                                           time.Time
	EventID                                      string    `json:"event_id"`
	TurnID                                       string    `json:"turn_id"`
	FinishedAt                                   time.Time `json:"finished_at"`
	Attribution                                  map[string]string
	Tokens                                       map[string]int64
}

func (r *vectorRecord) attribution() domain.UsageAttribution {
	a := r.Attribution
	return domain.UsageAttribution{AgentID: a["agent_id"], Runtime: a["runtime"], WorkItemID: a["flow_work_item_id"],
		WorkerRunID: a["flow_worker_run_id"], TurnID: r.TurnID,
		Flow: domain.FlowOwnership{TeamID: a["flow_team_id"], ProjectID: a["flow_project_id"], InstanceID: a["flow_instance_id"]}}
}

// response is r as a push. ok is false when a push can't say it: no message
// has a total of its own, or reasoning.
func (r *vectorRecord) response() (m domain.Message, ok bool) {
	m = domain.Message{Provider: r.Provider, ID: r.ID, At: r.At.UnixMilli(), Project: "p", Model: &r.Model,
		Account: r.Account, Attribution: r.attribution()}
	sum := int64(0)
	for name, into := range map[string]struct {
		count *int64
		bit   domain.KnownTokens
	}{"input": {&m.Tokens.Input, domain.KnowsInput}, "output": {&m.Tokens.Output, domain.KnowsOutput},
		"cached_input":   {&m.Tokens.CacheRead, domain.KnowsCacheRead},
		"cache_write_5m": {&m.Tokens.CacheWrite5m, domain.KnowsCacheWrite5m},
		"cache_write_1h": {&m.Tokens.CacheWrite1h, domain.KnowsCacheWrite1h}} {
		if n, there := r.Tokens[name]; there {
			*into.count, m.Known, sum = n, m.Known|into.bit, sum+n
		}
	}
	_, reasons := r.Tokens["reasoning"]
	return m, !reasons && sum == r.Tokens["total"] && m.Known&3 == 3
}

// turn is r as Adjutant's event, whose input includes the cached one. ok is
// false when the vector knows the one and not the other, which an event can't.
func (r *vectorRecord) turn() (t domain.Turn, ok bool) {
	t = domain.Turn{Source: r.Source, EventID: r.EventID, Attribution: r.attribution(), Provider: r.Provider,
		Account: r.Account, Model: r.Model, Status: r.Status, FinishedAt: r.FinishedAt.UnixMilli()}
	count := func(name string) *int64 {
		if n, there := r.Tokens[name]; there {
			return &n
		}
		return nil
	}
	t.Tokens = domain.TurnTokens{Input: count("input"), CachedInput: count("cached_input"), Output: count("output"),
		Reasoning: count("reasoning"), Total: count("total")}
	if t.Tokens.Input == nil || t.Tokens.CachedInput == nil {
		return t, t.Tokens.Input == nil
	}
	*t.Tokens.Input += *t.Tokens.CachedInput
	return t, true
}

// fakeHive has the teams of a test.
type fakeHive struct{ teams []domain.HiveTeam }

func (*fakeHive) URL() string { return "https://hive.example" }
func (f *fakeHive) Fetch(context.Context, string) (*domain.Directory, error) {
	return &domain.Directory{ETag: "1", Teams: f.teams}, nil
}

// follow makes h know teams, and sets a policy.
func (h *depot) follow(t *testing.T, teams []domain.HiveTeam, policy string) {
	t.Helper()
	clock := func() time.Time { return h.now }
	directory := app.NewDirectory(context.Background(), &fakeHive{teams}, h.store, clock)
	if err := directory.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.access = app.NewAccess(h.store, h.store, h.store, policycodec.Codec{}, directory)
	h.api.Access, h.api.Reports = h.access, app.NewReports(h.store, h.access, clock)
	h.exec(t, `INSERT INTO policy_revisions (sha256, document, created_by, note, created_at) VALUES ('', ?, 'test', '', 0)`, policy)
}

// grant lets the callers of a vector read what it says. One who reads an
// agent's usage is that agent.
func (h *depot) grant(t *testing.T, v vector) map[string]domain.Principal {
	t.Helper()
	who := map[string]domain.Principal{}
	members := map[string][]domain.Principal{}
	var rules []obj
	for name, may := range v.Records.Callers {
		p := domain.Principal{Type: domain.PrincipalUser, Name: strings.Fields(name)[0]}
		if len(may.Agents) == 1 {
			p = domain.Principal{Type: domain.PrincipalMTLS, Name: may.Agents[0]}
		}
		who[name] = p
		for _, team := range may.Teams {
			members[team] = append(members[team], p)
		}
		switch {
		case may.All:
			rules = append(rules, obj{"principals": []string{p.PolicyName()}, "capabilities": []string{"usage:read"}})
		case len(may.Teams)+len(may.Agents) > 0:
			rules = append(rules, obj{"principals": []string{p.PolicyName()}, "capabilities": []string{"reports:read"}})
		}
	}
	var teams []domain.HiveTeam
	for id, list := range members {
		teams = append(teams, domain.HiveTeam{ID: domain.HiveTeamID(id), Slug: "slug-of-" + id, Members: list})
	}
	policy, _ := json.Marshal(obj{"allot": rules})
	h.follow(t, teams, string(policy))
	return who
}

func readVectors(t *testing.T) []vector {
	t.Helper()
	dir, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/Work-Fort/Proto").Output()
	if err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(dir)), "contract-tests", "usage_reports.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Vectors []vector }
	if err := json.Unmarshal(text, &file); err != nil || len(file.Vectors) == 0 {
		t.Fatalf("%d vectors: %v", len(file.Vectors), err)
	}
	return file.Vectors
}

// report asks for a usage report as p, over the bearer listener.
func (h *depot) report(t *testing.T, p domain.Principal, q url.Values) (int, []byte) {
	t.Helper()
	w := httptest.NewRecorder()
	as := func(*http.Request) (domain.Principal, error) { return p, nil }
	h.api.Server("", as).Handler.ServeHTTP(w, httptest.NewRequest("GET", "/v1/reports/usage?"+q.Encode(), nil))
	return w.Code, w.Body.Bytes()
}

// TestUsageReportContract runs Proto's vectors.
func TestUsageReportContract(t *testing.T) {
	ran := 0
	for _, v := range readVectors(t) {
		t.Run(v.ID, func(t *testing.T) {
			h := newDepot(t, map[string]string{"hub.fresh_for_ms": "3600000"})
			h.now = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
			stored := h.now.Add(-30 * time.Second)
			if v.ID == "freshness" {
				stored = time.Date(2026, 12, 27, 1, 0, 10, 0, time.UTC)
			}
			// What pushes and events can't carry isn't compared: costs, and the
			// parts of tokens that only one of the two can leave out.
			exact := true
			for i := range v.Records.Responses {
				m, ok := v.Records.Responses[i].response()
				exact = exact && ok
				// An agent reads what its own certificate sent.
				b, _ := domain.Batch{Machine: cmp.Or(m.Attribution.AgentID, "m"), Proven: true, Messages: []domain.Message{m}}.WellFormed()
				if _, err := h.store.Ingest(context.Background(), b, stored.UnixMilli()); err != nil {
					t.Fatal(err)
				}
			}
			for i := range v.Records.Turns {
				turn, ok := v.Records.Turns[i].turn()
				exact = exact && ok
				turn.Provider = domain.CanonicalProvider(turn.Provider)
				if _, err := h.store.RecordTurn(context.Background(), turn, stored.UnixMilli()); err != nil {
					t.Fatal(err)
				}
			}
			who := h.grant(t, v)
			token := ""
			for i, step := range v.Steps {
				q := url.Values{}
				for name, value := range step.Request {
					text, _ := json.Marshal(value)
					q.Set(name, strings.Trim(string(text), `"`))
				}
				if q.Has("page_token") {
					q.Set("page_token", token)
				}
				code, body := h.report(t, who[step.Caller], q)
				if code != step.Expect.HTTPStatus {
					t.Errorf("step %d: %d, not %d: %s", i, code, step.Expect.HTTPStatus, body)
					continue
				}
				if code != 200 {
					var got, want allotv1.QuotaError
					if protojson.Unmarshal(body, &got) != nil || protojson.Unmarshal(step.Expect.Response, &want) != nil || !proto.Equal(&got, &want) {
						t.Errorf("step %d: %s, not %s", i, body, step.Expect.Response)
					}
					continue
				}
				var got, want allotv1.UsageReportResponse
				if err := protojson.Unmarshal(body, &got); err != nil {
					t.Fatal(err)
				}
				if err := protojson.Unmarshal(step.Expect.Response, &want); err != nil {
					t.Fatal(err)
				}
				token = got.NextPageToken
				if (got.NextPageToken == "") != (want.NextPageToken == "") {
					t.Errorf("step %d: next page %q, not %q", i, got.NextPageToken, want.NextPageToken)
				}
				got.NextPageToken = want.NextPageToken
				for _, r := range []*allotv1.UsageReportResponse{&got, &want} {
					all := []*allotv1.UsageMetrics{r.Totals}
					for _, row := range r.Rows {
						all = append(all, row.Metrics)
					}
					for _, m := range all {
						m.Costs = nil
						if !exact {
							m.Input, m.CachedInput, m.Output, m.Reasoning, m.Total = nil, nil, nil, nil, nil
						}
					}
				}
				if !proto.Equal(&got, &want) {
					t.Errorf("step %d %v:\n got %v\nwant %v", i, step.Request, &got, &want)
				}
				ran++
			}
			t.Log("tokens compared:", exact)
		})
	}
	if ran == 0 {
		t.Error("no report was compared")
	}
}

var reader = domain.Principal{Type: domain.PrincipalKey, Name: "test"}

// metrics asks for a report as the holder of an access key, and returns its
// metrics by the key of the row, with "" for the totals.
func (h *depot) metrics(t *testing.T, by string, more ...string) map[string]string {
	t.Helper()
	q := url.Values{"start": {"2026-12-27T00:00:00Z"}, "end": {"2026-12-28T00:00:00Z"}, "group_by": {"USAGE_GROUP_BY_" + by}}
	for i := 0; i < len(more); i += 2 {
		q.Set(more[i], more[i+1])
	}
	code, body := h.report(t, reader, q)
	var answer struct {
		Rows []struct {
			Key     obj
			Metrics obj
		}
		Totals obj
	}
	if err := json.Unmarshal(body, &answer); err != nil || code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	text := func(o obj) string {
		var parts []string
		for _, name := range []string{"input", "cached_input", "cache_write_5m", "cache_write_1h", "output", "reasoning", "total",
			"response_count", "turn_count", "error_turn_count"} {
			if v, there := o[name]; there {
				parts = append(parts, name+"="+v.(string))
			}
		}
		return strings.Join(parts, " ")
	}
	all := map[string]string{"": text(answer.Totals)}
	for _, row := range answer.Rows {
		for _, v := range row.Key {
			if account, ok := v.(obj); ok {
				v = account["provider"].(string) + "/" + account["account"].(string)
			}
			all[fmt.Sprint(v)] = text(row.Metrics)
		}
	}
	return all
}

func (h *depot) wantMetrics(t *testing.T, want map[string]string, by string, more ...string) {
	t.Helper()
	if got := h.metrics(t, by, more...); !maps.Equal(got, want) {
		t.Errorf("by %s %v:\n got %q\nwant %q", by, more, got, want)
	}
}

// TestReportOfPushes reports what pushes and events said, in either order.
func TestReportOfPushes(t *testing.T) {
	native := readAdjutantFixture(t, "native")
	inEveryOrder(t, []string{"webhook", "ingest"}, func(t *testing.T, order []string) {
		h := newTurnDepot(t)
		for _, what := range append(order, order...) { // everything is sent twice
			if what == "webhook" {
				h.turn(t, "worker", native.Webhook)
			} else {
				h.push(t, "worker", native.Ingest)
			}
		}
		const all = "input=900 cached_input=1800 output=350 total=3050 response_count=2 turn_count=1 error_turn_count=0"
		h.wantMetrics(t, map[string]string{"": all, "run_01": all}, "FLOW_WORKER_RUN_ID", "flow_team_id", "tm_sample", "agent_id", "agt_worker_01")
	})

	t.Run("copies of what turns count", func(t *testing.T) {
		h := newTurnDepot(t)
		h.turn(t, "worker", change(native.Webhook, obj{"provider": "anthropic", "account": "sub"}))
		var copies []obj
		for _, m := range native.Ingest["messages"].([]any) {
			copies = append(copies, with(m.(obj), obj{"provider": "claude", "account": "sub"}))
		}
		h.push(t, "worker", obj{"messages": copies})
		const all = "input=900 cached_input=1800 output=350 reasoning=100 total=3050 turn_count=1 error_turn_count=0"
		h.wantMetrics(t, map[string]string{"": all, "claude/sub": all}, "ACCOUNT")
	})

	t.Run("parts that some records lack", func(t *testing.T) {
		h := newTurnDepot(t)
		h.exec(t, `INSERT INTO settings (key, value) VALUES ('hub.aliases', '{"old": "sub"}')`)
		at := h.now.Add(-time.Hour).UnixMilli()
		message := obj{"provider": "agy", "account": "sub", "project": "p", "ts": at, "input": 1, "output": 2}
		h.push(t, "worker", obj{"messages": []obj{
			with(message, obj{"id": "1", "cr": 0, "cw5m": 0, "model": "a"}),
			with(message, obj{"id": "2", "cr": 10, "account": "old", "model": "b"}),
			with(message, obj{"id": "3", "provider": "claude", "model": nil}),
		}})
		a, b, c := "input=1 cached_input=0 cache_write_5m=0 output=2 total=3 response_count=1",
			"input=1 cached_input=10 output=2 total=13 response_count=1", "input=1 output=2 total=3 response_count=1"
		h.wantMetrics(t, map[string]string{"": "input=3 output=6 total=19 response_count=3", "a": a, "b": b, "true": c}, "MODEL")
		both := "input=2 cached_input=10 output=4 total=16 response_count=2"
		h.wantMetrics(t, map[string]string{"": both, "agy/sub": both}, "ACCOUNT", "provider", "agy", "account", "sub")
		h.wantMetrics(t, map[string]string{"": both, "agy/sub": both}, "ACCOUNT", "provider", "agy", "account", "old")
		h.wantMetrics(t, map[string]string{"": ""}, "ACCOUNT", "provider", "agy", "account", "nobody")
	})
}

// TestReportPages follows the pages, and refuses a token of another report.
func TestReportPages(t *testing.T) {
	h := newTurnDepot(t)
	var messages []obj
	for i := range 1200 {
		messages = append(messages, obj{"provider": "claude", "account": "a", "project": "p", "id": fmt.Sprint(i),
			"ts": h.now.Add(-time.Hour).UnixMilli(), "input": 1, "output": 1, "attribution": obj{"agent_id": fmt.Sprintf("agt_%04d", i)}})
	}
	h.push(t, "worker", obj{"messages": messages})
	q := url.Values{"start": {"2026-12-27T00:00:00Z"}, "end": {"2026-12-28T00:00:00Z"}, "group_by": {"USAGE_GROUP_BY_AGENT_ID"}, "page_size": {"9999"}}
	seen, pages := map[string]bool{}, 0
	for next := ""; pages == 0 || next != ""; pages++ {
		q.Set("page_token", next)
		code, body := h.report(t, reader, q)
		var page allotv1.UsageReportResponse
		if err := protojson.Unmarshal(body, &page); err != nil || code != 200 || page.Totals.GetTotal() != 2400 {
			t.Fatalf("%d %v %s", code, err, body)
		}
		for _, row := range page.Rows {
			seen[row.Key.GetAgentId()] = true
		}
		if next = page.NextPageToken; next != "" {
			other := maps.Clone(q)
			other["page_token"], other["provider"] = []string{next}, []string{"claude"}
			if code, body := h.report(t, reader, other); code != 400 {
				t.Errorf("a token of another report: %d %s", code, body)
			}
		}
	}
	if len(seen) != 1200 || pages != 3 {
		t.Errorf("%d rows on %d pages", len(seen), pages)
	}
	q.Set("page_token", "x")
	if code, _ := h.report(t, reader, q); code != 400 {
		t.Errorf("a made-up token: %d", code)
	}
}

// TestReportOfOwnUsage checks that an agent sees what its own certificate sent,
// and nothing that others only say is of it.
func TestReportOfOwnUsage(t *testing.T) {
	native := readAdjutantFixture(t, "native")
	h := newTurnDepot(t)
	h.follow(t, nil, `{"allot": [{"principals": ["*", "user:*"], "capabilities": ["reports:read", "usage:push"]}]}`)
	at := h.now.Add(-time.Hour).UnixMilli()
	message := func(id, agent string) obj {
		return obj{"provider": "claude", "account": "a", "project": "p", "id": id, "ts": at, "input": 1, "output": 1,
			"attribution": obj{"agent_id": agent, "flow_team_id": "tm_other"}}
	}
	ask := func(name string) (int64, int64, bool) {
		t.Helper()
		q := url.Values{"start": {"2026-12-27T00:00:00Z"}, "end": {"2026-12-28T00:00:00Z"}, "group_by": {"USAGE_GROUP_BY_AGENT_ID"}}
		code, body := h.report(t, domain.Principal{Type: domain.PrincipalMTLS, Name: name}, q)
		var answer allotv1.UsageReportResponse
		if err := protojson.Unmarshal(body, &answer); err != nil || code != 200 {
			t.Fatalf("%d %v %s", code, err, body)
		}
		return answer.Totals.GetResponseCount(), answer.Totals.GetTurnCount(), answer.LastSuccessfulIngestAt != nil
	}

	// Another certificate, and a user who names the agent's machine, say that
	// their usage is the agent's.
	h.push(t, "other", obj{"messages": []obj{message("1", "agt_me")}})
	event := change(native.Webhook, obj{"agent_id": "agt_me"})
	h.turn(t, "other", event)
	body, _ := json.Marshal(obj{"machine": "agt_me", "messages": []obj{message("2", "agt_me")}})
	w := httptest.NewRecorder()
	as := func(*http.Request) (domain.Principal, error) {
		return domain.Principal{Type: domain.PrincipalUser, Name: "kim"}, nil
	}
	h.api.Server("", as).Handler.ServeHTTP(w, httptest.NewRequest("POST", "/v1/ingest", strings.NewReader(string(body))))
	if w.Code != 200 {
		t.Fatalf("a user's push: %d %s", w.Code, w.Body)
	}
	if got := h.rows(t, "SELECT count(*) FROM messages WHERE agent_id = 'agt_me'"); got[0] != "2" {
		t.Fatalf("stored %v", got)
	}
	if got := h.rows(t, "SELECT count(*) FROM turns WHERE agent_id = 'agt_me'"); got[0] != "1" {
		t.Fatalf("stored turns %v", got)
	}
	if responses, turns, ingested := ask("agt_me"); responses != 0 || turns != 0 || ingested {
		t.Errorf("saw %d responses and %d turns of others, ingested: %v", responses, turns, ingested)
	}

	// Its own usage it sees, whatever agent that names.
	h.push(t, "agt_me", obj{"messages": []obj{message("3", "agt_me"), message("4", "")}})
	h.turn(t, "agt_me", event)
	if responses, turns, ingested := ask("agt_me"); responses != 2 || turns != 1 || !ingested {
		t.Errorf("saw %d responses and %d turns of its own, ingested: %v", responses, turns, ingested)
	}
	if responses, turns, _ := ask("other"); responses != 1 || turns != 1 {
		t.Errorf("the other saw %d responses and %d turns", responses, turns)
	}
}

// TestReportWithoutTeams checks that nobody takes unknown teams for no usage.
func TestReportWithoutTeams(t *testing.T) {
	h := newTurnDepot(t)
	h.follow(t, nil, `{"allot": [{"principals": ["user:*"], "capabilities": ["reports:read"]}]}`)
	kim := domain.Principal{Type: domain.PrincipalUser, Name: "kim"}
	q := url.Values{"start": {"2026-12-27T00:00:00Z"}, "end": {"2026-12-28T00:00:00Z"}, "group_by": {"USAGE_GROUP_BY_DAY"}}
	if code, body := h.report(t, kim, q); code != 200 {
		t.Errorf("in no team: %d %s", code, body)
	}
	h.now = h.now.Add(time.Hour) // Hive hasn't answered since
	if code, body := h.report(t, kim, q); code != 503 {
		t.Errorf("teams not known: %d %s", code, body)
	}
}
