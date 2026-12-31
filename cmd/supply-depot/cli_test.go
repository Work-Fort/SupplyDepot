// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	allotv1 "github.com/Work-Fort/Proto/gen/go/workfort/allot/v1"
	"github.com/Work-Fort/Proto/wire"
)

// terminal runs the commands against a depot's API, and keeps the last request.
type terminal struct {
	t     *testing.T
	url   string
	query url.Values
	body  obj
}

func newTerminal(t *testing.T, h *depot) *terminal {
	t.Helper()
	noConnectionEnv(t)
	c := &terminal{t: t}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.query, c.body = r.URL.Query(), nil
		if r.Method == http.MethodPost {
			var text bytes.Buffer
			_, _ = text.ReadFrom(r.Body)
			_ = json.Unmarshal(text.Bytes(), &c.body)
			r.Body = io.NopCloser(&text)
		}
		h.handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	c.url = server.URL
	return c
}

// noConnectionEnv keeps the settings of whoever runs the tests out of them.
func noConnectionEnv(t *testing.T) {
	t.Helper()
	for _, name := range connectionEnv {
		t.Setenv(name, "")
	}
}

// runCLI runs the program as main does.
func runCLI(args ...string) (string, error) {
	var out bytes.Buffer
	root := rootCommand()
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&out)
	err := root.ExecuteContext(context.Background())
	return out.String(), err
}

func (c *terminal) try(args ...string) (string, error) {
	return runCLI(append(args, "--url", c.url, "--token", testKey)...)
}

func (c *terminal) run(args ...string) string {
	c.t.Helper()
	out, err := c.try(args...)
	if err != nil {
		c.t.Fatalf("%v: %v", args, err)
	}
	return out
}

// refuses wants a command to fail with an error that has want in it, and to
// print nothing.
func (c *terminal) refuses(want string, args ...string) {
	c.t.Helper()
	if out, err := c.try(args...); err == nil || !strings.Contains(err.Error(), want) || out != "" {
		c.t.Errorf("%v: %v, not %q; printed %q", args, err, want, out)
	}
}

// line returns the cells of the line of out that starts with first.
func line(t *testing.T, out, first string) []string {
	t.Helper()
	for l := range strings.Lines(out) {
		if strings.HasPrefix(l, first) {
			var cells []string
			for cell := range strings.SplitSeq(strings.TrimSpace(l), "  ") {
				if cell = strings.TrimSpace(cell); cell != "" {
					cells = append(cells, cell)
				}
			}
			return cells
		}
	}
	t.Fatalf("no line %q in:\n%s", first, out)
	return nil
}

func wantLine(t *testing.T, out string, want ...string) {
	t.Helper()
	if got := line(t, out, want[0]); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// fleet pushes what the accounts of a made-up fleet used.
func fleet(t *testing.T, h *depot) {
	t.Helper()
	now := h.now.UnixMilli()
	reading := func(account string, at int64, used float64) obj {
		return obj{"provider": "claude", "account": account, "ts": at, "source": "line", "window": "weekly", "percent": used, "resetsAt": now + 48*hourMS}
	}
	h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "m",
		"messages": []obj{
			{"provider": "openai-chatgpt", "account": "capped", "id": "1", "ts": now, "project": "p", "session": "s", "input": 10},
			{"provider": "claude", "account": "kim work", "id": "2", "ts": now, "project": "p", "session": "s", "input": 1234, "output": 1},
		},
		"readings": []obj{reading("kim work", now, 25), reading("lee", now-30*hourMS, 60)},
		"limits":   []obj{{"provider": "openai-chatgpt", "account": "capped", "ts": now, "resetsAt": now + 3*hourMS + 60_000, "session": "s"}}})
}

func TestCLIPoolsParity(t *testing.T) {
	h := newDepot(t, nil)
	c := newTerminal(t, h)
	if out := c.run("pools"); out != "No account has reported its quota yet.\n" {
		t.Errorf("empty: %q", out)
	}
	fleet(t, h)

	out := c.run("pools")
	wantLine(t, out, "ACCOUNT", "PROVIDER", "HEADROOM", "TIGHTEST WINDOW", "FRESHNESS", "FLAGS")
	wantLine(t, out, "kim work", "claude", "75%", "weekly", "fresh, read less than a minute ago", "recommended")
	wantLine(t, out, "lee", "claude", "40%", "weekly", "stale, read 30 h ago")
	if capped := line(t, out, "capped"); capped[2] != "0%" || capped[len(capped)-1] != "limit reached (3 h left)" {
		t.Errorf("capped: %q", capped)
	}
	wantLine(t, out, "3 of 3 pools")

	for _, test := range []struct {
		args  []string
		found []string
	}{
		{[]string{"--search", "KIM  claude"}, []string{"kim work"}},
		{[]string{"--search", "clau"}, []string{"kim work", "lee"}},
		{[]string{"--search", "kim openai"}, nil},
		{[]string{"--provider", "openai-chatgpt"}, []string{"capped"}},
		{[]string{"--provider", "anthropic"}, []string{"kim work", "lee"}},
		{[]string{"--provider", "claude", "--search", "ee"}, []string{"lee"}},
	} {
		out := c.run(append([]string{"pools"}, test.args...)...)
		wantLine(t, out, fmt.Sprintf("%d of 3 pools", len(test.found)))
		var answer allotv1.ListPoolsResponse
		if err := wire.Unmarshal([]byte(c.run(append([]string{"pools", "--json"}, test.args...)...)), &answer); err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, p := range answer.Pools {
			names = append(names, p.Account)
			line(t, out, p.Account)
		}
		slices.Sort(names)
		if !slices.Equal(names, test.found) || answer.GetRecommended() != "claude-kim work" {
			t.Errorf("%v: %q, recommended %q", test.args, names, answer.GetRecommended())
		}
	}
	if got, want := c.run("pools", "--json"), h.do("GET", "/v1/pools", nil, testKey).Body.String(); got != want {
		t.Errorf("--json isn't the answer:\n got %s\nwant %s", got, want)
	}

	// A cap is a guess of what is left. No other plan reads as one.
	guess := &allotv1.ListPoolsResponse{Pools: []*allotv1.QuotaPool{{Id: "x", Account: "bad\x1b[31m", Provider: "p",
		Windows: []*allotv1.QuotaWindow{{Window: "w", Estimated: true}}}}}
	if out := poolsText(guess, func(*allotv1.QuotaPool) bool { return true }); !strings.Contains(out, "  estimated\n") || strings.Contains(out, "\x1b") {
		t.Errorf("estimated: %q", out)
	}
}

func TestCLIUsageParity(t *testing.T) {
	h := newDepot(t, nil)
	h.now = time.Now().UTC().Truncate(time.Millisecond)
	c := newTerminal(t, h)
	today := h.now.Truncate(24 * time.Hour)
	yesterday := today.Add(-24 * time.Hour)
	full := obj{"agent_id": "agt_1", "runtime": "adjutant-acp", "flow_team_id": "tm_1", "flow_project_id": "prj_1",
		"flow_instance_id": "ins_1", "flow_work_item_id": "wi_1", "flow_worker_run_id": "run_1"}
	message := func(id string, at time.Time, more obj) obj {
		return with(obj{"provider": "claude", "account": "kim work", "project": "p", "model": "opus", "id": id, "ts": at.UnixMilli(),
			"input": 1000, "output": 200, "cr": 0, "cw5m": 0, "cw1h": 0}, more)
	}
	noon := yesterday.Add(12 * time.Hour)
	h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "m", "messages": []obj{
		message("1", noon, obj{"attribution": full}),
		message("2", noon.Add(time.Hour), obj{"provider": "agy", "account": "lee+1", "model": "gemini", "cr": nil, "cw5m": nil, "cw1h": nil,
			"attribution": with(full, obj{"flow_team_id": "tm_2"})}),
		message("3", noon.Add(time.Hour), obj{}),
		message("4", yesterday.Add(-20*24*time.Hour), obj{"attribution": full}),
	}})
	day := yesterday.Format(time.DateOnly)

	t.Run("text", func(t *testing.T) {
		out := c.run("usage", "--day", day)
		wantLine(t, out, "TEAM", "SHARE", "TOTAL", "INPUT", "OUTPUT", "TURNS", "COST")
		wantLine(t, out, "tm_1", "33.3%", "1,200", "1,000", "200", unknown, unknown)
		wantLine(t, out, "Unattributed", "33.3%", "1,200", "1,000", "200", unknown, unknown)
		wantLine(t, out, "Tokens: 3,600", "Responses: 3", "Turns: "+unknown, "Cost: "+unknown)
		wantLine(t, out, "fresh, last usage came in less than a minute ago")
		if strings.Contains(out, "Next page token") {
			t.Errorf("a next page: %s", out)
		}
		// What is measured as 0 isn't what nobody knows.
		out = c.run("usage", "--day", day, "--all-columns")
		wantLine(t, out, "TEAM", "SHARE", "TOTAL", "INPUT", "CACHED INPUT", "CACHE WRITE 5M", "CACHE WRITE 1H", "OUTPUT", "REASONING", "RESPONSES", "TURNS", "COST")
		wantLine(t, out, "tm_1", "33.3%", "1,200", "1,000", "0", "0", "0", "200", unknown, "1", unknown, unknown)
		wantLine(t, out, "tm_2", "33.3%", "1,200", "1,000", unknown, unknown, unknown, "200", unknown, "1", unknown, unknown)
		if out := c.run("usage", "--day", "2020-01-01"); !strings.Contains(out, "No usage that you may see matches this.") {
			t.Errorf("nothing: %s", out)
		}
		micros, turnCount, failed := int64(1_500_000), int64(3), int64(1)
		m := &allotv1.UsageMetrics{TurnCount: &turnCount, ErrorTurnCount: &failed,
			Costs: []*allotv1.UsageCost{{Micros: &micros, Currency: "EUR"}, {Micros: new(int64), Currency: "USD"}}}
		if turns(m) != "3 (1 failed)" || costs(m.Costs) != "1.50 EUR + 0.00 USD" {
			t.Errorf("%s, %s", turns(m), costs(m.Costs))
		}
	})

	t.Run("times", func(t *testing.T) {
		for args, long := range map[string]time.Duration{"": 7 * 24 * time.Hour, "--range=24h": 24 * time.Hour, "--range=30d": 30 * 24 * time.Hour} {
			out := c.run(strings.Fields("usage " + args)...)
			start, err1 := time.Parse(time.RFC3339, c.query.Get("start"))
			end, err2 := time.Parse(time.RFC3339, c.query.Get("end"))
			if err1 != nil || err2 != nil || end.Sub(start) != long || time.Since(end).Abs() > time.Minute {
				t.Errorf("%q: %v", args, c.query)
			}
			wantLine(t, out, "From "+c.query.Get("start")+" to "+c.query.Get("end"))
		}
		wantLine(t, c.run("usage", "--range", "30d"), "tm_1", "50.0%", "2,400", "2,000", "400", unknown, unknown)
		c.run("usage", "--day", "2026-12-27")
		if c.query.Get("start") != "2026-12-27T00:00:00Z" || c.query.Get("end") != "2026-12-28T00:00:00Z" {
			t.Errorf("a day: %v", c.query)
		}
		c.run("usage", "--start", "2026-12-27T02:00:00+02:00", "--end", "2026-12-27T01:30:00Z")
		if c.query.Get("start") != "2026-12-27T00:00:00Z" || c.query.Get("end") != "2026-12-27T01:30:00Z" {
			t.Errorf("start and end: %v", c.query)
		}
		const start, end = "--start=2026-12-27T00:00:00Z", "--end=2026-12-28T00:00:00Z"
		c.refuses("none of the others can be", "usage", "--day", day, start, end)
		c.refuses("none of the others can be", "usage", "--range", "7d", "--day", day)
		c.refuses("none of the others can be", "usage", "--range", "7d", start, end)
		c.refuses("must all be set", "usage", start)
		c.refuses("must all be set", "usage", end)
		c.refuses("--range is one of", "usage", "--range", "1y")
		c.refuses("--day is a day", "usage", "--day", "2026-13-01")
		c.refuses("--start is a time", "usage", "--start", "today", end)
		c.refuses("--end must be after", "usage", start, "--end=2026-12-27T00:00:00Z")
	})

	t.Run("dimensions", func(t *testing.T) {
		for name, want := range map[string][3]string{ // Proto's key, heading and row
			"team": {"flow_team_id", "TEAM", "tm_1"}, "project": {"flow_project_id", "PROJECT", "prj_1"},
			"board": {"flow_instance_id", "BOARD", "ins_1"}, "work-item": {"flow_work_item_id", "WORK ITEM", "wi_1"},
			"agent": {"agent_id", "AGENT", "agt_1"}, "run": {"flow_worker_run_id", "RUN", "run_1"},
			"runtime": {"runtime", "RUNTIME", "adjutant-acp"}, "provider": {"provider", "PROVIDER", "claude"},
			"account": {"account", "ACCOUNT", "claude / kim work"}, "model": {"model", "MODEL", "opus"},
			"day": {"day", "DAY (UTC)", day}, "hour": {"hour", "HOUR (UTC)", day + " 12:00"},
		} {
			for _, by := range []string{name, want[0]} {
				out := c.run("usage", "--day", day, "--by", by)
				if got := c.query.Get("group_by"); got != "USAGE_GROUP_BY_"+strings.ToUpper(want[0]) {
					t.Errorf("--by %s: %s", by, got)
				}
				line(t, out, want[1]+"  ")
				line(t, out, want[2]+"  ")
			}
		}
		c.refuses("--by is one of team, project", "usage", "--by", "color")
	})

	t.Run("filters", func(t *testing.T) {
		for flag, want := range map[string][2]string{ // Proto's name and a value
			"team": {"flow_team_id", "tm_1"}, "project": {"flow_project_id", "prj_1"}, "board": {"flow_instance_id", "ins_1"},
			"work-item": {"flow_work_item_id", "wi_1"}, "run": {"flow_worker_run_id", "run_1"}, "agent": {"agent_id", "agt_1"},
			"runtime": {"runtime", "adjutant-acp"}, "provider": {"provider", "claude"}, "model": {"model", "opus"},
		} {
			some := c.run("usage", "--day", day, "--"+flag, want[1])
			if got := c.query.Get(want[0]); got != want[1] {
				t.Errorf("--%s: %v", flag, c.query)
			}
			none := c.run("usage", "--day", day, "--"+flag, "nobody")
			if strings.Contains(some, "No usage") || !strings.Contains(none, "No usage") {
				t.Errorf("--%s doesn't filter:\n%s\n%s", flag, some, none)
			}
		}
		// Names with a space or a plus arrive as they are.
		wantLine(t, c.run("usage", "--day", day, "--provider", "claude", "--account", "kim work"), "Tokens: 2,400", "Responses: 2", "Turns: "+unknown, "Cost: "+unknown)
		wantLine(t, c.run("usage", "--day", day, "--provider", "agy", "--account", "lee+1", "--team", "tm_2"), "tm_2", "100.0%", "1,200", "1,000", "200", unknown, unknown)
		c.refuses("--account needs --provider", "usage", "--account", "kim work")
	})

	t.Run("pages", func(t *testing.T) {
		out := c.run("usage", "--page-size", "1")
		if c.query.Get("page_size") != "1" {
			t.Errorf("page size: %v", c.query)
		}
		// The window that a page prints is the one to ask for the next with.
		var seen []string
		start, end := c.query.Get("start"), c.query.Get("end")
		for {
			rows := strings.Split(out[strings.Index(out, "\nTEAM"):], "\n")
			seen = append(seen, strings.Fields(rows[2])[0])
			_, token, more := strings.Cut(out, "\nNext page token: ")
			if !more {
				break
			}
			if len(seen) > 3 {
				t.Fatal("the pages don't end")
			}
			out = c.run("usage", "--page-size", "1", "--start", start, "--end", end, "--page-token", strings.TrimSpace(token))
		}
		slices.Sort(seen)
		if !slices.Equal(seen, []string{"Unattributed", "tm_1", "tm_2"}) {
			t.Errorf("pages: %q", seen)
		}
		c.refuses("--page-token needs", "usage", "--page-token", "x")
		c.refuses("page_token isn't of this report", "usage", "--day", day, "--page-token", "x")
		c.refuses("page_size must not be negative", "usage", "--page-size", "-1")
	})

	t.Run("json", func(t *testing.T) {
		var answer allotv1.UsageReportResponse
		out := c.run("usage", "--day", day, "--json")
		if err := wire.Unmarshal([]byte(out), &answer); err != nil || answer.Totals.GetTotal() != 3600 || len(answer.Rows) != 3 {
			t.Errorf("%v: %s", err, out)
		}
		if !strings.Contains(out, `"flow_team_id":"tm_1"`) || strings.Count(out, "\n") != 1 {
			t.Errorf("not the answer as sent: %s", out)
		}
	})
}

func TestCLIStatusBudgetSelectHealth(t *testing.T) {
	h := newDepot(t, map[string]string{"budgets": `{"reserve":{"weekly":30}}`})
	c := newTerminal(t, h)
	c.refuses("no account to choose from", "select")
	fleet(t, h)

	if out := c.run("health"); out != "ok\n" {
		t.Errorf("health: %q", out)
	}
	if out := c.run("health", "--json"); out != `{"ok":true}`+"\n" {
		t.Errorf("health --json: %q", out)
	}

	resets := time.UnixMilli(h.now.UnixMilli() + 48*hourMS).UTC().Format(time.RFC3339)
	kim := []string{"--provider", "claude", "--account", "kim work"}
	out := c.run(append([]string{"status"}, kim...)...)
	wantLine(t, out, "claude / kim work")
	wantLine(t, out, "weekly", "25%", resets, "30%", "ok")
	if got, want := line(t, out, "p  "), []string{"p", "none", h.now.UTC().Format(time.RFC3339), "1,235"}; !slices.Equal(got, want) {
		t.Errorf("project: %q, not %q", got, want)
	}
	line(t, out, "m  ")
	out = c.run("status", "--provider", "openai-chatgpt", "--account", "capped")
	line(t, out, "limit reached (3 h left)")
	var report allotv1.AccountReport
	if err := wire.Unmarshal([]byte(c.run(append([]string{"status", "--json"}, kim...)...)), &report); err != nil || report.WindowReports["weekly"].GetPercent() != 25 {
		t.Errorf("status --json: %v %v", err, &report)
	}

	out = c.run(append([]string{"budget", "--project", "p", "--priority", "high"}, kim...)...)
	wantLine(t, out, "May start:", "yes")
	wantLine(t, out, "Priority:", "high")
	wantLine(t, out, "Project:", "p")
	out = c.run("budget", "--provider", "openai-chatgpt", "--account", "capped")
	wantLine(t, out, "May start:", "no")
	if !strings.Contains(out, "the account hit its limit") {
		t.Errorf("budget: %s", out)
	}
	var budget allotv1.CheckBudgetResponse
	if err := wire.Unmarshal([]byte(c.run(append([]string{"budget", "--json"}, kim...)...)), &budget); err != nil || !budget.Allow || budget.Account != "kim work" {
		t.Errorf("budget --json: %v %v", err, &budget)
	}
	for _, command := range []string{"status", "budget"} {
		c.refuses(`required flag(s) "account", "provider" not set`, command)
		c.refuses("(404)", command, "--provider", "claude", "--account", "nobody")
	}
	c.refuses("priority is one of", append([]string{"budget", "--priority", "soon"}, kim...)...)

	candidates := func() (names []string) {
		for _, v := range c.body["candidates"].([]any) {
			names = append(names, v.(obj)["allot"].(obj)["account"].(string))
		}
		slices.Sort(names)
		return names
	}
	for _, test := range []struct {
		args       []string
		candidates []string
		selected   string
	}{
		{nil, []string{"capped", "kim work", "lee"}, "claude / kim work"},
		{[]string{"--provider", "claude"}, []string{"kim work", "lee"}, "claude / kim work"},
		{[]string{"--exclude", "kim work", "--exclude", "openai-chatgpt/capped"}, []string{"lee"}, "claude / lee"},
		{[]string{"--provider", "openai-chatgpt", "--exclude", "claude/capped"}, []string{"capped"}, "none"},
	} {
		out := c.run(append([]string{"select"}, test.args...)...)
		wantLine(t, out, "Selected: "+test.selected)
		if got := candidates(); !slices.Equal(got, test.candidates) {
			t.Errorf("select %v: candidates %q", test.args, got)
		}
		var answer allotv1.SelectAccountResponse
		if err := wire.Unmarshal([]byte(c.run(append([]string{"select", "--json"}, test.args...)...)), &answer); err != nil {
			t.Fatal(err)
		}
		if answer.Allow != (test.selected != "none") || len(answer.Ranked) != len(test.candidates) {
			t.Errorf("select %v --json: %v", test.args, &answer)
		}
	}
	c.run("select", "--project", "p", "--priority", "low", "--strategy", "balance")
	if c.body["project"] != "p" || c.body["priority"] != "low" || c.body["strategy"] != "balance" {
		t.Errorf("select: sent %v", c.body)
	}
	c.refuses("no account to choose from", "select", "--provider", "nobody")

	h.exec(t, "ALTER TABLE settings RENAME TO missing_settings")
	h.exec(t, "ALTER TABLE machines RENAME TO missing_machines")
	c.refuses("(503)", "health")
}

func TestCLIRBACAndAuthErrors(t *testing.T) {
	noConnectionEnv(t)
	f := newFort(t, `{"etag":"1"}`)
	f.save(`{"allot": [{"principals": ["user:kim", "node-7"], "capabilities": ["pools:read"]}]}`)
	dir := t.TempDir()
	file := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		write(t, path, data)
		return path
	}
	kim, tokenFile := f.sign("kim"), file("token", []byte("\n "+f.sign("kim")+" \n"))
	cert, key := f.ca.issue(t, 7, x509.ExtKeyUsageClientAuth, "node-7.agents.example")
	certFile, keyFile := file("c.crt", cert), file("c.key", key)
	caFile := file("ca.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.ca.cert.Raw}))
	mtls := []string{"--url", f.mtls, "--client-cert", certFile, "--client-key", keyFile, "--ca-cert", caFile}

	// want runs a command, and checks its error: "" for none.
	want := func(what, failure string, args ...string) {
		t.Helper()
		out, err := runCLI(args...)
		switch {
		case failure == "" && err != nil:
			t.Errorf("%s: %v", what, err)
		case failure != "" && (err == nil || !strings.Contains(err.Error(), failure) || out != ""):
			t.Errorf("%s: %v, not %q; printed %q", what, err, failure, out)
		}
		for _, secret := range []string{kim, "alk_wrong", strings.Split(string(key), "\n")[1]} {
			if strings.Contains(out+fmt.Sprint(err), secret) {
				t.Errorf("%s: printed a secret", what)
			}
		}
	}
	const noPermission = "no permission (403): The hub's policy doesn't let "
	want("token", "", "pools", "--url", f.bearer, "--token", kim)
	want("token file", "", "pools", "--url", f.bearer+"/", "--token-file", tokenFile)
	want("access key", "", "usage", "--url", f.bearer, "--token", testKey)
	want("health without a token", "", "health", "--url", f.bearer)
	want("no token", "not signed in (401): unauthenticated", "pools", "--url", f.bearer)
	want("wrong token", "not signed in (401): ", "pools", "--url", f.bearer, "--token", "alk_wrong")
	want("forbidden budget", noPermission+"kim", "budget", "--url", f.bearer, "--token", kim, "--provider", "claude", "--account", "a")
	want("forbidden status", noPermission+"kim", "status", "--url", f.bearer, "--token", kim, "--provider", "claude", "--account", "a")
	want("forbidden usage", "no permission (403): ", "usage", "--url", f.bearer, "--token", kim, "--json")
	want("forbidden pools", noPermission+"lee", "pools", "--url", f.bearer, "--token", f.sign("lee"))
	want("forbidden select", noPermission+"lee", "select", "--url", f.bearer, "--token", f.sign("lee"))

	want("certificate", "", append([]string{"pools"}, mtls...)...)
	want("certificate's policy", "no permission (403): ", append([]string{"usage"}, mtls...)...)
	want("no certificate", "can't reach Supply Depot at "+f.mtls, "pools", "--url", f.mtls, "--ca-cert", caFile)
	want("unknown authority", "can't reach Supply Depot at "+f.mtls, append([]string{"pools"}, mtls[:6]...)...)
	want("certificate without key", "go together", "pools", "--client-cert", certFile)
	want("key for certificate", "load the client certificate", "pools", "--client-cert", keyFile, "--client-key", keyFile)
	want("no authority", "no certificates in", "pools", "--ca-cert", tokenFile)

	want("both tokens", "none of the others can be", "pools", "--token", kim, "--token-file", tokenFile)
	want("no token file", "read the token", "pools", "--token-file", filepath.Join(dir, "missing"))
	want("empty token file", "has no token", "pools", "--token-file", file("empty", []byte("\n")))
	want("two tokens in a file", "isn't a single token", "pools", "--token-file", file("two", []byte(kim+"\n"+kim+"\n")))
	want("not a URL", "--url must be", "pools", "--url", "127.0.0.1:1")
	nobody := "http://" + freeAddr(t)
	want("nobody there", "can't reach Supply Depot at "+nobody, "pools", "--url", nobody)

	// The environment says the same, and flags win over it.
	t.Setenv("SUPPLY_DEPOT_URL", f.bearer)
	t.Setenv("SUPPLY_DEPOT_TOKEN", "alk_wrong")
	want("environment's wrong token", "(401)", "pools")
	want("file over environment", "", "pools", "--token-file", tokenFile)
	t.Setenv("SUPPLY_DEPOT_TOKEN", "")
	t.Setenv("SUPPLY_DEPOT_TOKEN_FILE", tokenFile)
	want("environment's token file", "", "pools")
	want("token over environment", "(401)", "pools", "--token", "alk_wrong")
	t.Setenv("SUPPLY_DEPOT_URL", f.mtls)
	t.Setenv("SUPPLY_DEPOT_CLIENT_CERT", certFile)
	t.Setenv("SUPPLY_DEPOT_CLIENT_KEY", keyFile)
	t.Setenv("SUPPLY_DEPOT_CA_CERT", caFile)
	want("environment's certificate", "", "pools")

	// Something else than Supply Depot answers.
	followed := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow/v1/pools":
			<-r.Context().Done()
		case "/login":
			followed = true
		case "/html/v1/pools":
			_, _ = w.Write([]byte("<html>"))
		default:
			http.Redirect(w, r, "/login", http.StatusFound)
		}
	}))
	t.Cleanup(other.Close)
	want("redirect", "(302)", "pools", "--url", other.URL, "--token", kim)
	want("not JSON", "didn't answer as Supply Depot does", "pools", "--url", other.URL+"/html", "--token", kim)
	want("slow", "no answer in 50ms", "pools", "--url", other.URL+"/slow", "--token", kim, "--timeout", "50ms")
	if followed {
		t.Error("followed a redirect")
	}
}

// Nobody sends costs so far, so the reports are made up here.
func TestCLIUsageShareAndMonthlyTarget(t *testing.T) {
	noConnectionEnv(t)
	type costList = []*allotv1.UsageCost
	cost := func(currency string, amount float64) *allotv1.UsageCost {
		micros := int64(amount * 1e6)
		return &allotv1.UsageCost{Micros: &micros, Currency: currency}
	}
	metrics := func(total int64, list ...*allotv1.UsageCost) *allotv1.UsageMetrics {
		return &allotv1.UsageMetrics{Total: &total, Costs: list}
	}
	row := func(id string, m *allotv1.UsageMetrics) *allotv1.UsageReportRow {
		return &allotv1.UsageReportRow{Key: &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_FlowTeamId{FlowTeamId: id}}, Metrics: m}
	}
	var report, month *allotv1.UsageReportResponse
	var asked []*http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r)
		answer := report
		if r.URL.Query().Get("page_size") == "1" {
			answer = month
		}
		text, err := wire.Marshal(answer)
		if err != nil {
			t.Error(err)
		}
		_, _ = w.Write(text)
	}))
	t.Cleanup(server.Close)
	c := &terminal{t: t, url: server.URL}
	shares := func(want ...string) {
		t.Helper()
		for _, args := range [][]string{{"usage"}, {"usage", "--all-columns"}} {
			out := c.run(args...)
			if head := line(t, out, "TEAM"); head[1] != "SHARE" || head[2] != "TOTAL" {
				t.Errorf("%v: %q", args, head)
			}
			for i, id := range []string{"tm_a", "tm_b", "tm_c"} {
				if got := line(t, out, id)[1]; got != want[i] {
					t.Errorf("%v: %s has %s, not %s", args, id, got, want[i])
				}
			}
		}
	}

	t.Run("share of tokens", func(t *testing.T) {
		// Without costs, with costs in two currencies, and where nothing cost anything.
		for _, list := range []costList{nil, {cost("USD", 40), cost("EUR", 5)}, {cost("USD", 0)}} {
			report = &allotv1.UsageReportResponse{Totals: metrics(2000, list...), Rows: []*allotv1.UsageReportRow{
				row("tm_a", metrics(812, list...)), row("tm_b", metrics(5)), row("tm_c", &allotv1.UsageMetrics{})}}
			shares("40.6%", "0.3%", unknown) // 0.25 is rounded up, as in the web UI
		}
		report = &allotv1.UsageReportResponse{Totals: metrics(0), Rows: []*allotv1.UsageReportRow{
			row("tm_a", metrics(0)), row("tm_b", metrics(0)), row("tm_c", nil)}}
		shares(unknown, unknown, unknown)
	})

	t.Run("share of cost", func(t *testing.T) {
		for _, currency := range []string{"USD", "EUR"} {
			report = &allotv1.UsageReportResponse{Totals: metrics(1000, cost(currency, 40)), Rows: []*allotv1.UsageReportRow{
				row("tm_a", metrics(100, cost(currency, 30))), row("tm_b", metrics(800, cost(currency, 10))), row("tm_c", metrics(100))}}
			shares("75.0%", "25.0%", unknown)
		}
	})

	t.Run("monthly target", func(t *testing.T) {
		for _, test := range []struct {
			spent  costList
			target string
			want   string
		}{
			{costList{cost("USD", 500)}, "2000", "Monthly target: $500.00 of $2,000.00 (25.0%)"},
			{costList{cost("USD", 3000)}, "2000", "Monthly target: $3,000.00 of $2,000.00 (150.0%)"},
			{costList{cost("USD", 0)}, "99.5", "Monthly target: $0.00 of $99.50 (0.0%)"},
			{nil, "2000", "Monthly target: — of $2,000.00"},
			{costList{cost("EUR", 5)}, "2000", "Monthly target: — of $2,000.00"},
			{costList{cost("USD", 5), cost("EUR", 2)}, "2000", "Monthly target: — of $2,000.00"},
		} {
			asked, month = nil, &allotv1.UsageReportResponse{Totals: metrics(9, test.spent...)}
			before := time.Now().UTC()
			out := c.run("usage", "--team", "tm_a", "--range", "24h", "--monthly-target", test.target)
			wantLine(t, out, test.want)
			if strings.Index(out, test.want) > strings.Index(out, "\nTEAM") {
				t.Errorf("not above the table:\n%s", out)
			}
			if len(asked) != 2 {
				t.Fatalf("%d requests", len(asked))
			}
			// The month's totals, whatever the report's range and filters.
			q := asked[1].URL.Query()
			start, err1 := time.Parse(time.RFC3339, q.Get("start"))
			end, err2 := time.Parse(time.RFC3339, q.Get("end"))
			first := func(at time.Time) time.Time { return time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC) }
			if err1 != nil || err2 != nil || len(q) != 4 || q.Get("group_by") != "USAGE_GROUP_BY_PROVIDER" ||
				!start.Equal(first(before)) && !start.Equal(first(time.Now().UTC())) || !end.After(start) || time.Since(end).Abs() > time.Minute {
				t.Errorf("the month: %v", q)
			}
			// The service never learns of the target.
			for _, r := range asked {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/reports/usage" || strings.Contains(r.URL.RawQuery, "target") || slices.Contains(slices.Concat(slices.Collect(maps.Values(r.URL.Query()))...), test.target) {
					t.Errorf("sent: %s %s", r.Method, r.URL)
				}
			}
		}

		asked = nil
		if out := c.run("usage"); strings.Contains(out, "Monthly target") || len(asked) != 1 {
			t.Errorf("without a target: %d requests\n%s", len(asked), out)
		}
		// The service's answer stays as it is.
		plain := c.run("usage", "--json")
		if asked = nil; c.run("usage", "--json", "--monthly-target", "2000") != plain || len(asked) != 1 {
			t.Errorf("--json: %d requests", len(asked))
		}
		asked = nil
		for _, bad := range []string{"0", "-5", "NaN", "Inf", "1e-320"} {
			c.refuses("--monthly-target is an amount in USD above 0", "usage", "--monthly-target="+bad)
		}
		c.refuses("invalid argument", "usage", "--monthly-target=lots")
		if len(asked) != 0 {
			t.Errorf("%d requests with a bad target", len(asked))
		}
	})
}
