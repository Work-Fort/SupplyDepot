// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// adjutantFixture is what Adjutant's webhook and allot's push said of the same
// turn. All of it is made up.
type adjutantFixture struct{ Webhook, Ingest obj }

func readAdjutantFixture(t *testing.T, name string) (f adjutantFixture) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("testdata", "adjutant", name+".json")) //nolint:gosec // a fixture
	if err != nil {
		t.Fatal(err)
	}
	in := json.NewDecoder(bytes.NewReader(text))
	in.UseNumber()
	if err := in.Decode(&f); err != nil {
		t.Fatal(err)
	}
	return f
}

// newTurnDepot is a depot at the time of the fixtures, where every certificate
// may push usage.
func newTurnDepot(t *testing.T) *depot {
	t.Helper()
	h := newDepot(t, nil)
	h.now = time.Date(2026, 12, 27, 23, 20, 0, 0, time.UTC)
	h.exec(t, `INSERT INTO policy_revisions (sha256, document, created_by, note, created_at)
		VALUES ('', '{"allot": [{"principals": ["*"], "capabilities": ["usage:push"]}]}', 'test', '', 0)`)
	return h
}

// post sends body as the holder of the certificate of name.
func (h *depot) post(t *testing.T, want int, name, target string, body any, header http.Header) obj {
	t.Helper()
	return h.postAs(t, want, domain.Principal{Type: domain.PrincipalMTLS, Name: name}, target, body, header)
}

func (h *depot) postAs(t *testing.T, want int, p domain.Principal, target string, body any, header http.Header) obj {
	t.Helper()
	text, isText := body.(string)
	if !isText {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		text = string(raw)
	}
	r := httptest.NewRequest("POST", target, strings.NewReader(text))
	for key, values := range header {
		r.Header[key] = values
	}
	w := httptest.NewRecorder()
	h.api.Server("", func(*http.Request) (domain.Principal, error) {
		return p, nil
	}).Handler.ServeHTTP(w, r)
	var answer obj
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || w.Code != want {
		t.Fatalf("%s as %s: %d, not %d: %s", target, p, w.Code, want, w.Body)
	}
	return answer
}

const webhooks = "/v1/webhooks/adjutant"

func eventHeader(id string) http.Header {
	h := http.Header{}
	h.Set("webhook-id", id)
	h.Set("webhook-timestamp", "1798412406")
	return h
}

// turn sends an event as Adjutant does, and reports whether it was new.
func (h *depot) turn(t *testing.T, source string, event obj) bool {
	t.Helper()
	id := event["data"].(obj)["meta"].(obj)["metadata"].(obj)["event_id"].(string)
	return h.post(t, 200, source, webhooks, event, eventHeader(id))["duplicate"] == false
}

func (h *depot) push(t *testing.T, machine string, batch obj) obj {
	t.Helper()
	return h.post(t, 200, machine, "/v1/ingest", with(batch, obj{"machine": machine}), nil)
}

// rows reads the database behind the service's back, each row as text.
func (h *depot) rows(t *testing.T, query string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", h.path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck // test cleanup
	rows, err := db.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close() //nolint:errcheck // test cleanup
	columns, _ := rows.Columns()
	var list []string
	for rows.Next() {
		values, into := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			into[i] = &values[i]
		}
		if err := rows.Scan(into...); err != nil {
			t.Fatal(err)
		}
		list = append(list, strings.TrimSuffix(fmt.Sprintln(values...), "\n"))
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	return list
}

func (h *depot) expect(t *testing.T, what, query string, want ...string) {
	t.Helper()
	if got := h.rows(t, query); !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

// used is what /v1/status says an account ever used: input, cache writes, cache
// reads, output and their total. All of it must be recent, so that the plan's
// weekly window, which is counted another way, has to say the same.
func (h *depot) used(t *testing.T, provider, account string) (sum [5]float64) {
	t.Helper()
	a := h.ask(t, 200, "GET", "/v1/status?provider="+provider+"&account="+account, nil)
	weekly := 0.0
	for _, p := range a["projects"].([]any) {
		if u, ok := p.(obj)["windowUsage"].(obj)["weekly"].(obj); ok {
			weekly += u["tokens"].(obj)["total"].(float64)
		}
		all := p.(obj)["allTime"].(obj)
		for i, key := range []string{"input", "cacheWrite5m", "cacheRead", "output", "total"} {
			sum[i] += all[key].(float64)
		}
	}
	if provider == "claude" && weekly != sum[4] {
		t.Errorf("%s: %v in the week, but %v ever", account, weekly, sum[4])
	}
	return sum
}

// inEveryOrder runs a test with its steps in every order, each step twice, as
// if every sender tried again.
func inEveryOrder(t *testing.T, names []string, run func(t *testing.T, order []string)) {
	var permute func(done, left []string)
	permute = func(done, left []string) {
		if len(left) == 0 {
			t.Run(strings.Join(done, ","), func(t *testing.T) { run(t, append(slices.Clone(done), done...)) })
		}
		for i := range left {
			permute(append(slices.Clone(done), left[i]), slices.Delete(slices.Clone(left), i, i+1))
		}
	}
	permute(nil, names)
}

const (
	countKinds = "SELECT kind, count(*) FROM messages GROUP BY kind ORDER BY kind"
	runOf      = "agent_id, runtime, flow_team_id, flow_project_id, flow_instance_id, flow_work_item_id, flow_worker_run_id"
)

// TestNativeTurn has a turn of two responses, which a scanner reads. The turn
// has the same tokens again, and they don't count.
func TestNativeTurn(t *testing.T) {
	f := readAdjutantFixture(t, "native")
	inEveryOrder(t, []string{"push", "turn"}, func(t *testing.T, order []string) {
		h := newTurnDepot(t)
		for i, step := range order {
			again := i >= 2
			if step == "turn" {
				if h.turn(t, "worker", f.Webhook) == again {
					t.Errorf("the turn, sent again %v", again)
				}
			} else if a := h.push(t, "worker", f.Ingest); a["messages"] == 2.0 == again {
				t.Errorf("the push, sent again %v: %v", again, a)
			}
			if i == 1 { // once followed, and once read from the database
				h.used(t, "openai-chatgpt", "chatgpt-sub-a")
				h.restart(t)
			}
		}
		if got := h.used(t, "openai-chatgpt", "chatgpt-sub-a"); got != [5]float64{900, 0, 1800, 350, 3050} {
			t.Errorf("used %v", got)
		}
		h.expect(t, "messages", countKinds, "response 2")
		run := "agt_worker_01 adjutant-native tm_sample prj_sample ins_sample wi_sample01 run_01 msg_turn_nat_01"
		h.expect(t, "attribution", "SELECT DISTINCT "+runOf+", turn_id FROM messages", run)
		h.expect(t, "turn", "SELECT "+runOf+", turn_id, source, event_id, status, session, duration_ms, finished_at - started_at, "+
			"input, cached_input, output, reasoning, total FROM turns",
			run+" worker msg_ev_nat_01 ok sess_nat_01 6000 6000 2700 1800 350 100 3050")
	})
}

// change returns an event with other data. A nil value removes one.
func change(event, more obj) obj {
	data := with(event["data"].(obj), more)
	for key, value := range more {
		if value == nil {
			delete(data, key)
		}
	}
	return with(event, obj{"data": data})
}

func withID(id string) obj { return obj{"meta": obj{"metadata": obj{"event_id": id}}} }

// TestTurnsWithoutScanner has a feed that only its webhooks report. Responses
// that a scanner sends all the same don't count, whichever comes first.
func TestTurnsWithoutScanner(t *testing.T) {
	native := readAdjutantFixture(t, "native")
	event := change(native.Webhook, obj{"provider": "anthropic", "account": "api", "model": "claude-opus-4-6"})
	var copies []obj
	for _, m := range native.Ingest["messages"].([]any) {
		copies = append(copies, with(m.(obj), obj{"provider": "claude", "account": "api", "family": "opus"}))
	}
	inEveryOrder(t, []string{"push", "turn", "unmeasured"}, func(t *testing.T, order []string) {
		h := newTurnDepot(t)
		for _, step := range order {
			switch step {
			case "push":
				h.push(t, "worker", obj{"messages": copies})
			case "turn":
				h.turn(t, "worker", event)
				if got := h.used(t, "claude", "api"); got != [5]float64{900, 0, 1800, 350, 3050} {
					t.Errorf("used %v", got)
				}
			case "unmeasured": // as in a cancelled turn: not known, which isn't 0
				h.turn(t, "worker", change(event, with(withID("cancelled"), obj{"tokens": nil, "status": "cancelled"})))
			}
		}
		check := func(when string) {
			t.Helper()
			if got := h.used(t, "claude", "api"); got != [5]float64{900, 0, 1800, 350, 3050} {
				t.Errorf("%s: used %v", when, got)
			}
		}
		check("followed")
		h.restart(t)
		check("restarted")
		h.expect(t, "messages", countKinds, "copy 2", "turn 1")
		h.expect(t, "turns", "SELECT event_id, input IS NULL, total IS NULL FROM turns ORDER BY 1", "cancelled 1 1", "msg_ev_nat_01 0 0")

		// Two turns may share a turn_id, and two sources an event's ID.
		h.turn(t, "worker", change(event, withID("next")))
		h.turn(t, "other", event)
		if got := h.used(t, "claude", "api"); got[4] != 3*3050 {
			t.Errorf("three turns: used %v", got)
		}
	})
}

// TestLateAttribution sends responses again with more, or other, attribution.
func TestLateAttribution(t *testing.T) {
	h, now := newTurnDepot(t), int64(1798412400000)
	plan := obj{"provider": "anthropic", "account": "kim"}
	message := with(plan, obj{"id": "1", "ts": now, "project": "p", "session": "s", "input": 7})
	h.push(t, "worker", obj{"messages": []obj{message, with(message, obj{"id": "2"})}})
	send := func(machine string, attribution obj) {
		h.push(t, machine, obj{"messages": []obj{with(message, obj{"attribution": attribution})}})
	}
	of1 := func(want string) {
		t.Helper()
		h.expect(t, "attribution", "SELECT provider, agent_id, flow_worker_run_id, flow_work_item_id FROM messages WHERE id = '1'", want)
	}
	send("other", obj{"agent_id": "stranger"})
	of1("claude   ")
	send("worker", obj{"agent_id": "a", "flowWorkerRunId": "run-1"})
	of1("claude a run-1 ")
	send("worker", obj{"agent_id": "a", "flow_worker_run_id": "run-2", "flow_work_item_id": "wi-2"})
	of1("claude a run-1 ")
	send("worker", obj{"flow_work_item_id": "wi-1"})
	of1("claude a run-1 wi-1")
	if got := h.used(t, "claude", "kim"); got[4] != 14 {
		t.Errorf("used %v", got)
	}
	// It turns out that no scanner counts this feed.
	send("worker", obj{"runtime": "adjutant-native"})
	if got := h.used(t, "claude", "kim"); got[4] != 7 {
		t.Errorf("used without the copy: %v", got)
	}

	a := h.push(t, "worker", obj{"messages": []obj{with(message, obj{"id": "turn.finished:worker:x"})}})
	if a["refused"] != 1.0 {
		t.Errorf("a response with a turn's ID: %v", a)
	}
}

// TestACPTurn has the runtime whose turns have no tokens: a scanner's responses
// do. Those that may be of any run stay without one.
func TestACPTurn(t *testing.T) {
	for name, want := range map[string]struct {
		used [5]float64
		runs []string
	}{
		"acp-single-run": {[5]float64{15, 300, 2300, 150, 2765}, []string{
			"agt_worker_03 adjutant-acp tm_sample prj_sample ins_sample wi_sample03 run_03 2"}},
		"acp-shared": {[5]float64{60, 0, 0, 6, 66}, []string{"       3"}},
	} {
		f := readAdjutantFixture(t, name)
		inEveryOrder(t, []string{"push", "turn"}, func(t *testing.T, order []string) {
			h := newTurnDepot(t)
			for _, step := range order {
				if step == "turn" {
					h.turn(t, "worker", f.Webhook)
				} else {
					h.push(t, "worker", f.Ingest)
				}
			}
			if got := h.used(t, "claude", "claude-sub-a"); got != want.used {
				t.Errorf("%s: used %v", name, got)
			}
			h.expect(t, name, "SELECT "+runOf+", count(*) FROM messages GROUP BY "+runOf, want.runs...)
			h.expect(t, name, "SELECT provider, flow_worker_run_id, input IS NULL, output IS NULL, total IS NULL FROM turns", "claude run_03 1 1 1")
		})
	}
}

// limited reports whether an account is at its limit, and until when.
func (h *depot) limited(t *testing.T, account string) (bool, int64) {
	t.Helper()
	for _, p := range h.ask(t, 200, "GET", "/v1/pools", nil)["pools"].([]any) {
		if p := p.(obj); p["account"] == account && p["limited"] == true {
			return true, int64(p["retryAt"].(float64))
		}
	}
	return false, 0
}

// TestLimitFirst has a machine whose first call hits the limit, so that no
// response shows that it uses the account. Its turn does, without any tokens.
func TestLimitFirst(t *testing.T) {
	f := readAdjutantFixture(t, "limit-first")
	const account = "chatgpt-sub-a"
	resets := time.Date(2026, 12, 28, 0, 5, 1, 0, time.UTC).UnixMilli()
	limit := f.Ingest["limits"].([]any)[0].(obj)
	inEveryOrder(t, []string{"push", "turn"}, func(t *testing.T, order []string) {
		h := newTurnDepot(t)
		for i, step := range order {
			if step == "turn" {
				h.turn(t, "worker", f.Webhook)
			} else if a := h.push(t, "worker", f.Ingest); a["limits"] == 1.0 == (i >= 2) || a["refused"] != 0.0 {
				t.Errorf("push %d: %v", i, a)
			}
			if got, until := h.limited(t, account); got != (i > 0) || (got && until != resets) {
				t.Errorf("after %v: limited %v until %d", order[:i+1], got, until)
			}
		}
		// Neither the same limit with a later end nor a later push extends it.
		h.now = h.now.Add(20 * time.Minute)
		h.push(t, "worker", obj{"limits": []obj{with(limit, obj{"resetsAt": resets + 3600000})}})
		if got, until := h.limited(t, account); !got || until != resets {
			t.Errorf("sent again: limited %v until %d", got, until)
		}
		h.expect(t, "limits", "SELECT machine, flow_worker_run_id, turn_id, (SELECT count(*) FROM staged_limits) FROM limits",
			"worker run_02 msg_turn_nat_02 0")
		h.expect(t, "messages", "SELECT count(*) FROM messages", "0")
		h.expect(t, "turns", "SELECT status, input IS NULL, total IS NULL FROM turns", "error 1 1")
	})
}

// TestLimitProof has what doesn't prove that a machine uses an account.
func TestLimitProof(t *testing.T) {
	f := readAdjutantFixture(t, "limit-first")
	const account = "chatgpt-sub-a"
	limit := f.Ingest["limits"].([]any)[0].(obj)
	response := with(readAdjutantFixture(t, "native").Ingest["messages"].([]any)[0].(obj), obj{"ts": 1798412400000})
	day := 24 * time.Hour
	for name, tc := range map[string]struct {
		run     func(t *testing.T, h *depot)
		limited bool
	}{
		"nothing":         {func(*testing.T, *depot) {}, false},
		"another machine": {func(t *testing.T, h *depot) { h.turn(t, "other", f.Webhook) }, false},
		"another account": {func(t *testing.T, h *depot) { h.turn(t, "worker", change(f.Webhook, obj{"account": "b"})) }, false},
		"another provider": {func(t *testing.T, h *depot) {
			h.turn(t, "worker", change(f.Webhook, obj{"provider": "anthropic"}))
		}, false},
		"an old turn": {func(t *testing.T, h *depot) {
			h.turn(t, "worker", change(f.Webhook, obj{"finished_at": h.now.Add(-day).Format(time.RFC3339)}))
		}, false},
		"a response": {func(t *testing.T, h *depot) { h.push(t, "worker", obj{"messages": []obj{response}}) }, true},
		"another machine's response": {func(t *testing.T, h *depot) {
			h.push(t, "other", obj{"messages": []obj{response}})
		}, false},
		// Anyone with an access key can name any machine.
		"a response sent with a key": {func(t *testing.T, h *depot) {
			h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "worker", "messages": []obj{response}})
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTurnDepot(t)
			h.push(t, "worker", f.Ingest)
			tc.run(t, h)
			if got, _ := h.limited(t, account); got != tc.limited {
				t.Errorf("limited %v", got)
			}
		})
	}

	t.Run("a key", func(t *testing.T) {
		h := newTurnDepot(t)
		h.turn(t, "worker", f.Webhook)
		if a := h.ask(t, 200, "POST", "/v1/ingest", f.Ingest); a["refused"] != 1.0 {
			t.Errorf("limit with a key: %v", a)
		}
		// Nor does a turn that counts as usage make a key's word enough.
		h.turn(t, "worker", change(readAdjutantFixture(t, "native").Webhook, obj{"provider": "anthropic", "account": "api"}))
		if a := h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "worker", "limits": []obj{
			with(limit, obj{"provider": "claude", "account": "api"})}}); a["refused"] != 1.0 {
			t.Errorf("limit with a key, after a counted turn: %v", a)
		}
	})
	t.Run("too late", func(t *testing.T) {
		h := newTurnDepot(t)
		h.push(t, "worker", f.Ingest)
		h.now = h.now.Add(time.Hour) // the plan has reset
		if a := h.push(t, "worker", f.Ingest); a["refused"] != 1.0 {
			t.Errorf("sent again after its end: %v", a)
		}
		h.turn(t, "worker", f.Webhook)
		h.expect(t, "limits", "SELECT (SELECT count(*) FROM limits) + (SELECT count(*) FROM staged_limits)", "0")
	})
	t.Run("old proof", func(t *testing.T) {
		h := newTurnDepot(t)
		h.turn(t, "worker", f.Webhook)
		h.now = h.now.Add(day)
		late := with(limit, obj{"ts": h.now.UnixMilli(), "resetsAt": h.now.Add(7 * day).UnixMilli()})
		if a := h.push(t, "worker", obj{"limits": []obj{late}}); a["limits"] != 1.0 {
			t.Errorf("staged: %v", a)
		}
		if a := h.push(t, "worker", obj{"limits": []obj{late}}); a["duplicates"] != 1.0 {
			t.Errorf("staged again: %v", a)
		}
		if got, _ := h.limited(t, account); got {
			t.Error("limited by an old turn")
		}
		h.now = h.now.Add(day) // it waits a day, however late the plan resets
		h.turn(t, "worker", change(f.Webhook, with(withID("new"), obj{"finished_at": h.now.Format(time.RFC3339)})))
		if got, _ := h.limited(t, account); got {
			t.Error("limited by an expired limit")
		}
		future := with(limit, obj{"ts": h.now.Add(day).UnixMilli(), "resetsAt": 0})
		if a := h.push(t, "worker", obj{"limits": []obj{future}}); a["refused"] != 1.0 {
			t.Errorf("from the future: %v", a)
		}
	})
}

func sign(key []byte, h http.Header, body string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(h.Get("webhook-id") + "." + h.Get("webhook-timestamp") + "." + body))
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func TestWebhookRefusals(t *testing.T) {
	h := newTurnDepot(t)
	raw, err := json.Marshal(readAdjutantFixture(t, "native").Webhook)
	if err != nil {
		t.Fatal(err)
	}
	event, header := string(raw), eventHeader("msg_ev_nat_01")
	post := func(want int, body string, header http.Header) obj {
		t.Helper()
		return h.post(t, want, "worker", webhooks, body, header)
	}
	h.ask(t, 403, "POST", webhooks, json.RawMessage(event)) // a key names nobody
	post(400, event, nil)
	post(400, event, eventHeader("another"))
	post(400, "{", header)
	post(400, `{"type":"turn.finished","timestamp":"2026-12-27T23:00:06Z","data":[]}`, header)
	post(400, `{"type":"turn.finished","timestamp":"2026-12-27T23:00:06Z","data":{"finished_at":"1960-01-01T00:00:00Z"}}`, header)
	post(413, strings.Repeat(" ", 1<<20+1), header)
	if a := post(200, `{"type":"agent.state_changed","timestamp":"2026-12-27T23:00:06Z","data":{"state":"running"}}`, header); a["ignored"] != true {
		t.Errorf("another event: %v", a)
	}

	old, current := []byte("old key"), []byte("new key")
	h.api.WebhookKeys = [][]byte{old, current}
	signed := func(signature string) http.Header {
		all := header.Clone()
		all.Set("webhook-signature", signature)
		return all
	}
	post(401, event, header)
	post(401, event, signed(sign([]byte("wrong"), header, event)))
	post(401, event, signed(sign(current, header, event+" ")))
	post(401, event, signed(sign(current, eventHeader("another"), event)))
	post(401, event, signed(strings.TrimPrefix(sign(current, header, event), "v1,")))
	h.expect(t, "turns", "SELECT count(*) FROM turns", "0")
	post(200, event, signed("v1a,x "+sign(current, header, event)))
	if a := post(200, event, signed(sign(old, header, event))); a["duplicate"] != true {
		t.Errorf("again, with the other key: %v", a)
	}
	h.exec(t, "ALTER TABLE turns RENAME TO missing_turns")
	post(503, event, signed(sign(current, header, event)))
	h.ask(t, 503, "GET", "/v1/health", nil)
}
