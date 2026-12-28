// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/config"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// ask sends body, any JSON, and wants a status. It returns the answer.
func (h *depot) ask(t *testing.T, want int, method, target string, body any) map[string]any {
	t.Helper()
	var text []byte
	if body != nil {
		var err error
		if text, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	code, answer := h.call(t, method, target, text)
	o, _ := answer.(map[string]any)
	if code != want {
		t.Fatalf("%s %s: %d, not %d: %v", method, target, code, want, answer)
	}
	if want != http.StatusOK && (o["ok"] != false || o["error"] == "") {
		t.Errorf("%s %s: not an error: %v", method, target, o)
	}
	return o
}

type obj = map[string]any

func with(o obj, more obj) obj {
	all := obj{}
	for _, m := range []obj{o, more} {
		for k, v := range m {
			all[k] = v
		}
	}
	return all
}

// TestContract follows allot's own contract test (tests/cli/hub_contract.py).
func TestContract(t *testing.T) {
	h := newDepot(t, map[string]string{"budgets": `{"reserve":{"weekly":30}}`})
	now := h.now.UnixMilli()
	if a := h.ask(t, 200, "GET", "/v1/pools", nil); a["recommended"] != nil || len(a["pools"].([]any)) != 0 {
		t.Errorf("empty: %v", a)
	}
	plan := obj{"provider": "claude", "account": "fixture"}
	reading := with(plan, obj{"ts": now, "source": "line", "window": "weekly", "percent": 75, "resetsAt": now + 86400000})
	batch := obj{"machine": "fixture",
		"messages": []obj{with(plan, obj{"id": "1", "ts": now, "project": "sample", "session": "s", "input": 10})},
		"readings": []obj{reading, with(reading, obj{"account": "reset", "ts": now - 86400000, "resetsAt": now - 1000})}}
	h.ask(t, 200, "POST", "/v1/ingest", batch)
	if a := h.ask(t, 200, "POST", "/v1/ingest", batch); a["duplicates"] != 3.0 || a["ok"] != true {
		t.Errorf("again: %v", a)
	}
	h.ask(t, 400, "POST", "/v1/ingest", obj{})
	h.ask(t, 400, "POST", "/v1/ingest", obj{"machine": "m", "messages": nil})
	h.ask(t, 400, "POST", "/v1/ingest", obj{"machine": "m", "limits": obj{}})
	h.ask(t, 413, "POST", "/v1/ingest", obj{"machine": strings.Repeat("x", 16<<20)})
	h.ask(t, 404, "POST", "/v1/readings", obj{})

	const query = "?provider=claude&account=fixture"
	for _, route := range []string{"/v1/status", "/v1/budget"} {
		h.ask(t, 400, "GET", route, nil)
		h.ask(t, 404, "GET", route+"?provider=unknown&account=fixture", nil)
		h.ask(t, 404, "GET", route+"?provider=claude&account=missing", nil)
	}
	h.ask(t, 400, "GET", "/v1/budget"+query+"&priority=invalid", nil)
	status := h.ask(t, 200, "GET", "/v1/status"+query, nil)
	for _, key := range []string{"weekly", "session", "fable"} {
		reports := status["windowReports"].(obj)
		if differences(key, reports[key], status[key]) != nil || status[key] == nil {
			t.Errorf("%s: %v and %v", key, status[key], reports[key])
		}
	}

	// Limits, on a plan that reports nothing else.
	idle := obj{"provider": "openai-chatgpt", "account": "idle"}
	capped := with(idle, obj{"account": "capped"})
	limit := with(capped, obj{"ts": now, "retryAt": now + 3600000, "session": "s", "model": "m", "code": "usage_limit_reached"})
	a := h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "fixture", "limits": []obj{limit, limit}, "messages": []obj{
		with(idle, obj{"id": "g", "ts": now, "project": "sample"}), with(capped, obj{"id": "h", "ts": now, "project": "sample"})}})
	if a["limits"] != 1.0 || a["duplicates"] != 1.0 || a["refused"] != 0.0 {
		t.Errorf("limits: %v", a)
	}
	if a := h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "stranger", "limits": []obj{limit}}); a["refused"] != 1.0 {
		t.Errorf("another machine's limit: %v", a)
	}
	if a := h.ask(t, 200, "GET", "/v1/budget?provider=openai-chatgpt&account=capped&priority=critical", nil); a["allow"] != false {
		t.Errorf("capped: %v", a)
	}

	// As a ProtoJSON writer sends it: 64-bit numbers as strings, Proto's names.
	a = h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "fixture",
		"messages": []obj{with(plan, obj{"id": "proto", "ts": fmt.Sprint(now), "project": "proto", "session": "s",
			"input": "5", "output": "7", "cw5m": "1", "cw1h": "2", "cr": "3"})},
		"readings": []obj{with(plan, obj{"account": "proto", "ts": fmt.Sprint(now), "source": "line", "window": "weekly",
			"percent": 1, "resets_at": fmt.Sprint(now + 86400000)})}})
	if a["messages"] != 1.0 || a["readings"] != 1.0 {
		t.Errorf("ProtoJSON: %v", a)
	}

	held := h.ask(t, 200, "POST", "/v1/select", obj{"candidates": []obj{{"id": "a", "allot": plan}}})
	if held["selected"] != nil || held["allow"] != false || held["verdict"] != "reserve" {
		t.Errorf("held: %v", held)
	}
	chosen := h.ask(t, 200, "POST", "/v1/select", obj{"candidates": []obj{{"id": "a", "allot": plan}, with(plan, obj{"id": "b", "tier": "api"})}})
	if chosen["selected"].(obj)["id"] != "b" {
		t.Errorf("overflow: %v", chosen)
	}
	h.ask(t, 400, "POST", "/v1/select", obj{"candidates": []obj{}})
	h.ask(t, 400, "POST", "/v1/select", obj{"candidates": []obj{{"id": "bad"}}})
	h.ask(t, 400, "POST", "/v1/select", obj{"strategy": "luck", "candidates": []obj{with(plan, obj{"id": "a"})}})
	h.ask(t, 413, "POST", "/v1/select", obj{"project": strings.Repeat("x", 1<<20)})

	for key, want := range map[string]bool{"": false, "alk_wrong": false, testKey: true} {
		w := h.do("GET", "/metrics", nil, key)
		if got := strings.Contains(w.Body.String(), `allot_hub_pool_fresh{pool="`); got != want || !strings.Contains(w.Body.String(), "allot_hub_pools 5\n") {
			t.Errorf("metrics with key %q: %d, pools' series %v", key, w.Code, got)
		}
		if w := h.do("GET", "/v1/budget"+query, nil, key); (w.Code == 200) != want {
			t.Errorf("budget with key %q: %d", key, w.Code)
		}
	}

	h.exec(t, "UPDATE settings SET value = '{' WHERE key = 'budgets'")
	h.ask(t, 503, "GET", "/v1/budget"+query, nil)
	h.exec(t, "ALTER TABLE settings RENAME TO missing_settings")
	h.exec(t, "ALTER TABLE machines RENAME TO missing_machines")
	h.ask(t, 503, "GET", "/v1/health", nil)
	h.ask(t, 503, "GET", "/v1/status"+query, nil)
	h.ask(t, 503, "GET", "/v1/budget"+query, nil)
	h.ask(t, 503, "POST", "/v1/select", obj{"candidates": []obj{with(plan, obj{"id": "a"})}})
	h.ask(t, 503, "POST", "/v1/ingest", batch)
}

// TestCertificatePolicy checks what a machine may do with its certificate.
func TestCertificatePolicy(t *testing.T) {
	ca, dir := newAuthority(t), t.TempDir()
	files := config.MTLS{Addr: freeAddr(t), SANSuffix: "agents.example",
		CertFile: filepath.Join(dir, "s.crt"), KeyFile: filepath.Join(dir, "s.key"), ClientCAFile: filepath.Join(dir, "ca.crt")}
	cert, key := ca.issue(t, 100, x509.ExtKeyUsageServerAuth, "localhost")
	write(t, files.CertFile, cert)
	write(t, files.KeyFile, key)
	write(t, files.ClientCAFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}))
	secret := []byte("webhook key")
	cfg := &config.Config{Addr: freeAddr(t), DB: filepath.Join(dir, "x.db"), LogLevel: "error", MTLS: files, WebhookKeys: [][]byte{secret}}
	start(t, cfg)
	cert, key = ca.issue(t, 2, x509.ExtKeyUsageClientAuth, "node-7.agents.example")
	agent := ca.client(t, cert, key)

	usage := `{"messages":[{"provider":"claude","account":"kim","id":"1","ts":1,"project":"p"}]}`
	named := `{"machine":"node-8","messages":[]}`
	readings := `{"messages":[{"provider":"claude","account":"kim","id":"2","ts":1,"project":"p"}],
		"readings":[{"provider":"claude","account":"kim","ts":1,"source":"line","window":"weekly","percent":1}]}`
	turn := `{"type":"turn.finished","timestamp":"2026-12-27T23:00:06Z","data":{"runtime":"adjutant-acp","provider":"anthropic","account":"kim"}}`
	expect := func(when string, want int, method, path, body string) {
		t.Helper()
		req, err := http.NewRequest(method, "https://"+files.Addr+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if path == webhooks {
			req.Header = eventHeader("event-1")
			req.Header.Set("webhook-signature", sign(secret, req.Header, body))
		}
		res, err := agent.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close() //nolint:errcheck // test cleanup
		text, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Errorf("%s: %s %s: %d, not %d: %s", when, method, path, res.StatusCode, want, text)
		}
	}
	policy := func(text string) {
		t.Helper()
		execIn(t, cfg.DB, `INSERT INTO policy_revisions (sha256, document, created_by, note, created_at)
			VALUES ('', ?, 'test', '', 0)`, text)
	}

	expect("no policy", 403, "POST", "/v1/ingest", usage)
	expect("no policy", 403, "GET", "/v1/pools", "")
	expect("no policy", 403, "POST", webhooks, turn)
	policy(`{"allot": [{"principals": ["group:nodes"], "capabilities": ["usage:push"],}], "groups": {"nodes": ["node-*"]}} // all`)
	expect("push only", 200, "POST", "/v1/ingest", usage)
	expect("push only", 200, "POST", webhooks, turn)
	expect("push only", 403, "POST", "/v1/ingest", named)
	expect("push only", 403, "POST", "/v1/ingest", readings)
	expect("push only", 403, "GET", "/v1/budget?provider=claude&account=kim", "")
	policy(`{"allot": [{"principals": ["node-7"], "capabilities": ["*"]}]}`)
	expect("everything", 200, "POST", "/v1/ingest", readings)
	expect("everything", 200, "GET", "/v1/pools", "")
	policy(`{"allot": [{"principals": ["node-7"], "capabilities": ["everything"]}]}`)
	expect("unreadable policy", 403, "POST", "/v1/ingest", usage)
}

// TestImportHub moves a hub's database over.
func TestImportHub(t *testing.T) {
	schema, err := os.ReadFile(filepath.Join("testdata", "hub-schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	h, now := newDepot(t, nil), time.Now().UnixMilli()
	h.exec(t, "DELETE FROM hub_keys")
	hub := filepath.Join(t.TempDir(), "hub's.db")
	execIn(t, hub, string(schema))
	execIn(t, hub, `INSERT INTO messages (provider, id, ts, project, session, input, account, machine)
		VALUES ('claude', '1', ?1 - 5000, '/home/kim/atlas', 's', 100, 'kim', 'node-a'), ('claude', '2', ?1 - 4000, 'atlas', 's', 10, NULL, 'node-a');
		INSERT INTO project_keys VALUES ('/home/kim/atlas', 'atlas')`, now)
	execIn(t, hub, `INSERT INTO readings (provider, machine, ts, source, window, percent, resets_at, account)
		VALUES ('claude', 'node-a', ?1 - 3000, 'line', 'weekly', 40, ?1 + 86400000, 'kim'), ('claude', 'node-a', ?1 - 3000, 'line', 'fable', 4, NULL, 'kim')`, now)
	execIn(t, hub, `INSERT INTO hub_keys VALUES ('kept', ?, 0, NULL), ('gone', 'x', 0, 1)`, testKeyHash)
	execIn(t, hub, `INSERT INTO settings VALUES ('hub.policy', '{"allot": [{"principals": ["node-a"], "capabilities": ["*"]}]}');
		INSERT INTO settings VALUES ('budgets', '{"projects":{"atlas":{"weekly":10}}}');
		INSERT INTO machines VALUES ('node-a', 1000);
		INSERT INTO meta VALUES ('fit.claude.kim.weekly', '{"window":"weekly","perUnit":{"other":0.01},"intervals":4,"outliers":1,"rmse":0.25,"calibrated":true}');
		INSERT INTO shares VALUES ('claude', 'kim', 'weekly', 'atlas', 17.5);
		INSERT INTO share_units VALUES ('claude', 'kim', 'weekly', 'atlas', '', 110)`)
	execIn(t, hub, `INSERT INTO meta VALUES ('fit.claude.kim.weekly.at', ?)`, fmt.Sprint(now-1000))
	execIn(t, hub, `INSERT INTO share_windows VALUES ('claude', 'kim', 'weekly', ?)`, now+86400000-7*86400000)

	run := func() (string, error) {
		var out strings.Builder
		root := rootCommand()
		root.SetArgs([]string{"import-hub", "--db", h.path, hub})
		root.SetOut(&out)
		err := root.ExecuteContext(context.Background())
		return out.String(), err
	}
	if out, err := run(); err != nil || out != "Imported 2 responses.\n" {
		t.Fatalf("import: %q %v", out, err)
	}
	if _, err := run(); err == nil {
		t.Error("imported twice")
	}
	h.restart(t)
	for c, want := range map[domain.Capability]int{domain.CapPushReadings: 0, domain.CapRead: 0, domain.CapPolicyRead: 1, domain.CapPolicyAdmin: 1} {
		if refused, err := h.access.Refused(t.Context(), domain.Principal{Type: domain.PrincipalMTLS, Name: "node-a"}, c); err != nil || len(refused) != want {
			t.Errorf("by the hub's policy: %v refused, %v", refused, err)
		}
	}
	status := h.ask(t, 200, "GET", "/v1/status?provider=claude&account=kim", nil)
	project := status["projects"].([]any)[0].(obj)
	if project["path"] != "atlas" || project["allTime"].(obj)["total"] != 110.0 || project["weekly"].(obj)["percent"] != 17.5 {
		t.Errorf("project: %v", project)
	}
	if c := status["weekly"].(obj)["calibration"].(obj); c["calibrated"] != true || c["steps"] != 4.0 {
		t.Errorf("calibration: %v", c)
	}
	if a := h.ask(t, 200, "GET", "/v1/budget?provider=claude&account=kim&project=atlas", nil); a["verdict"] != "over" {
		t.Errorf("budget: %v", a)
	}
}

// TestQuestionsDuringPushes is for the race detector: questions, pushes,
// corrections and the background flush all share what is kept in memory.
func TestQuestionsDuringPushes(t *testing.T) {
	h := newDepot(t, map[string]string{"budgets": `{"default":{"weekly":20}}`})
	now := h.now.UnixMilli()
	push := func(worker, n int) []byte {
		plan := obj{"provider": "claude", "account": fmt.Sprintf("a%d", worker)}
		body, err := json.Marshal(obj{"machine": fmt.Sprintf("m%d", worker),
			"messages": []obj{
				with(plan, obj{"id": fmt.Sprintf("%d-%d", worker, n), "ts": now - int64(1000-n), "project": "p", "session": "s", "output": 10}),
				with(plan, obj{"id": fmt.Sprintf("%d-%d", worker, n/2), "ts": now, "project": "q", "session": "s"}),
				{"provider": "claude", "id": fmt.Sprintf("%d-%d-x", worker, n), "ts": now - int64(1000-n), "project": "p", "session": "s", "output": 1}},
			"readings": []obj{with(plan, obj{"ts": now - int64(1000-n), "source": "line", "window": "weekly", "percent": n / 10, "resetsAt": now + 86400000}),
				{"provider": "claude", "ts": now - int64(1000-n), "source": "poll", "session": "s", "window": "weekly", "percent": n / 10, "resetsAt": now + 86400000}}})
		if err != nil {
			t.Error(err)
		}
		return body
	}
	for worker := range 2 {
		h.do("POST", "/v1/ingest", push(worker, 0), testKey)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var running, background sync.WaitGroup
	background.Go(func() {
		for ctx.Err() == nil {
			stopped, stop := context.WithCancel(ctx)
			stop()
			h.hub.Run(stopped) // one flush
		}
	})
	ask := func(method, target string, body []byte) {
		if w := h.do(method, target, body, testKey); w.Code != 200 {
			t.Errorf("%s: %d %s", target, w.Code, w.Body)
		}
	}
	for worker := range 2 {
		running.Go(func() {
			for n := 1; n < 60; n++ {
				ask("POST", "/v1/ingest", push(worker, n))
			}
		})
		running.Go(func() {
			for range 60 {
				ask("GET", fmt.Sprintf("/v1/budget?provider=claude&account=a%d&project=p", worker), nil)
				ask("POST", "/v1/select", []byte(`{"candidates":[{"id":"0","provider":"claude","account":"a0"},{"id":"1","provider":"claude","account":"a1"}]}`))
				ask("GET", fmt.Sprintf("/v1/status?provider=claude&account=a%d", worker), nil)
				ask("GET", "/metrics", nil)
			}
		})
	}
	running.Wait()
	cancel()
	background.Wait()
	// Followed or read anew, the usage is the same.
	total := func() any {
		status := h.ask(t, 200, "GET", "/v1/status?provider=claude&account=a1", nil)
		delete(status, "generatedAt")
		return status
	}
	before := total()
	h.restart(t)
	if wrong := differences("", before, total()); len(wrong) > 0 {
		t.Errorf("after a restart: %v", wrong)
	}
}
