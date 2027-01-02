// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/config"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
	"github.com/Work-Fort/SupplyDepot/internal/infra/hive"
)

// fort is a daemon with both ways to sign in, and a Hive.
type fort struct {
	t      *testing.T
	bearer string
	mtls   string
	ca     authority
	sign   func(string) string
	certs  map[string]*http.Client
}

func newFort(t *testing.T, teams string) *fort {
	t.Helper()
	ca, dir := newAuthority(t), t.TempDir()
	issuer, sign := newIssuer(t)
	hive := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(teams)) }))
	t.Cleanup(hive.Close)
	files := config.MTLS{Addr: freeAddr(t), SANSuffix: "agents.example",
		CertFile: filepath.Join(dir, "s.crt"), KeyFile: filepath.Join(dir, "s.key"), ClientCAFile: filepath.Join(dir, "ca.crt")}
	cert, key := ca.issue(t, 100, x509.ExtKeyUsageServerAuth, "localhost")
	write(t, files.CertFile, cert)
	write(t, files.KeyFile, key)
	write(t, files.ClientCAFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}))
	cfg := &config.Config{Addr: freeAddr(t), DB: filepath.Join(dir, "x.db"), LogLevel: "error", MTLS: files,
		OIDC: config.OIDC{Issuer: issuer, Audiences: []string{"depot"}}, Hive: config.Hive{URL: hive.URL},
		BootstrapAdmins: []domain.Principal{{Type: domain.PrincipalUser, Name: "root"}}}
	start(t, cfg)
	execIn(t, cfg.DB, "INSERT INTO hub_keys (name, hash, created) VALUES ('test', ?, 0)", testKeyHash)
	f := &fort{t, "http://" + cfg.Addr, "https://" + files.Addr, ca, sign, map[string]*http.Client{}}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		_, metrics := get(t, http.DefaultClient, f.bearer+"/metrics", "")
		if !strings.Contains(metrics, "directory_checked_timestamp_seconds 0\n") && !strings.Contains(metrics, "refreshed_timestamp_seconds 0\n") {
			return f
		}
		if time.Now().After(deadline) {
			t.Fatal("no keys or directory")
		}
	}
}

// ask sends a request as who: "user:<sub>", "key" or a certificate's name.
func (f *fort) ask(who, method, path string, body any) (int, obj) {
	f.t.Helper()
	text, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	base, client := f.bearer, http.DefaultClient
	sub, isUser := strings.CutPrefix(who, "user:")
	if !isUser && who != "key" {
		if f.certs[who] == nil {
			cert, key := f.ca.issue(f.t, 7, x509.ExtKeyUsageClientAuth, who+".agents.example")
			f.certs[who] = f.ca.client(f.t, cert, key)
		}
		base, client = f.mtls, f.certs[who]
	}
	req, err := http.NewRequest(method, base+path, bytes.NewReader(text))
	if err != nil {
		f.t.Fatal(err)
	}
	if isUser {
		req.Header.Set("Authorization", "Bearer "+f.sign(sub))
	} else if who == "key" {
		req.Header.Set("Authorization", "Bearer "+testKey)
	}
	res, err := client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close() //nolint:errcheck // test cleanup
	var answer obj
	if err := json.NewDecoder(res.Body).Decode(&answer); err != nil {
		f.t.Fatalf("%s %s: %d: %v", method, path, res.StatusCode, err)
	}
	return res.StatusCode, answer
}

func (f *fort) want(code int, who, method, path string, body any) obj {
	f.t.Helper()
	got, answer := f.ask(who, method, path, body)
	if got != code {
		f.t.Errorf("%s: %s %s: %d, not %d: %v", who, method, path, got, code, answer)
	}
	return answer
}

const shared = "/v1/policy/shared"

func (f *fort) save(rules string) {
	f.t.Helper()
	f.want(200, "user:root", "PUT", shared, obj{"draft": obj{"hujson": rules}})
}

// TestEveryRouteNeedsItsCapability asks every route by certificate and by
// token: with no policy, and then with each capability alone.
func TestEveryRouteNeedsItsCapability(t *testing.T) {
	f := newFort(t, `{"etag":"1"}`)
	plan := obj{"provider": "claude", "account": "kim"}
	push := func(who string, more obj) obj {
		return with(obj{"machine": strings.TrimPrefix(who, "user:"),
			"messages": []obj{with(plan, obj{"id": "1", "ts": 1, "project": "p"})}}, more)
	}
	readings := obj{"readings": []obj{with(plan, obj{"ts": 1, "source": "line", "window": "weekly", "percent": 1})}}
	limits := obj{"limits": []obj{with(plan, obj{"ts": 1})}}
	draft := obj{"draft": obj{"hujson": domain.EmptyPolicy}}
	routes := []struct {
		name, method, path string
		body               func(who string) any
		by                 []domain.Capability // any of them, or an admin tier
	}{
		{"push", "POST", "/v1/ingest", func(who string) any { return push(who, nil) }, []domain.Capability{domain.CapPush}},
		{"push readings", "POST", "/v1/ingest", func(who string) any { return push(who, readings) }, nil}, // needs two
		{"push limits", "POST", "/v1/ingest", func(string) any { return limits }, []domain.Capability{domain.CapPush, domain.CapPushLimits}},
		{"push nothing", "POST", "/v1/ingest", func(string) any { return obj{} }, []domain.Capability{domain.CapPush, domain.CapPushLimits}},
		{"push usage and limits", "POST", "/v1/ingest", func(who string) any { return push(who, limits) }, []domain.Capability{domain.CapPush}},
		{"push as another", "POST", "/v1/ingest", func(string) any { return with(limits, obj{"machine": "another"}) }, nil}, // nobody's
		{"pools", "GET", "/v1/pools", nil, []domain.Capability{domain.CapPools, domain.CapRead}},
		{"quotas command", "GET", "/v1/commands/quotas", nil, []domain.Capability{domain.CapPools, domain.CapRead}},
		{"status", "GET", "/v1/status?provider=claude&account=kim", nil, []domain.Capability{domain.CapRead}},
		{"budget", "GET", "/v1/budget?provider=claude&account=kim", nil, []domain.Capability{domain.CapRead}},
		{"select", "POST", "/v1/select", func(string) any { return obj{"candidates": []obj{with(plan, obj{"id": "a"})}} }, []domain.Capability{domain.CapRead}},
		{"report", "GET", "/v1/reports/usage?start=2026-01-01T00:00:00Z&end=2026-01-02T00:00:00Z&group_by=USAGE_GROUP_BY_DAY", nil,
			[]domain.Capability{domain.CapRead, domain.CapReports}},
		{"preferences", "GET", "/v1/preferences", nil, []domain.Capability{domain.CapRead, domain.CapReports}},
		{"save preferences", "PUT", "/v1/preferences", func(string) any { return obj{"monthly_target_usd_micros": "1"} },
			[]domain.Capability{domain.CapRead, domain.CapReports}},
		{"policy", "GET", shared, nil, []domain.Capability{domain.CapPolicyRead}},
		{"capabilities", "GET", shared + "/capabilities", nil, []domain.Capability{domain.CapPolicyRead}},
		{"revisions", "GET", shared + "/revisions", nil, []domain.Capability{domain.CapPolicyRead}},
		{"revision", "GET", shared + "/revisions/1", nil, []domain.Capability{domain.CapPolicyRead}},
		{"validate", "POST", shared + "/validate", func(string) any { return draft }, []domain.Capability{domain.CapPolicyRead}},
		{"eval", "POST", shared + "/eval", func(string) any { return obj{"permission": "usage:push"} }, []domain.Capability{domain.CapPolicyRead}},
		{"rollback", "POST", shared + "/rollback", func(string) any { return obj{"revision": "1", "base_revision": "1"} }, nil},
		{"replace", "PUT", shared, func(string) any { return with(draft, obj{"base_revision": "1"}) }, nil},
	}
	check := func(who, when string, has domain.Capability) {
		t.Helper()
		f.want(200, who, "GET", "/v1/commands", nil) // any caller's
		for _, r := range routes {
			var body any
			if r.body != nil {
				body = r.body(who)
			}
			code, answer := f.ask(who, r.method, r.path, body)
			admin := has == domain.CapPolicyOperate || has == domain.CapPolicyAdmin
			allowed := slices.Contains(r.by, has) || (admin && r.name != "push as another")
			// Past the check, a stale base is a conflict.
			if (code == 403) == allowed || (allowed && code != 200 && code != 409) {
				t.Errorf("%s with %s: %s: %d %v", who, when, r.name, code, answer)
			}
		}
	}
	f.want(200, "key", "POST", "/v1/ingest", push("m", readings)) // so that there is an account
	f.save(domain.EmptyPolicy)
	f.save(domain.EmptyPolicy)
	for _, who := range []string{"node-7", "user:kim"} {
		check(who, "nothing", "")
		for _, c := range domain.Capabilities() {
			f.save(fmt.Sprintf(`{"allot": [{"principals": [%q], "capabilities": [%q]}]}`, who, c.Name))
			check(who, string(c.Name), c.Name)
		}
		f.save(fmt.Sprintf(`{"allot": [{"principals": [%q], "capabilities": ["usage:push", "readings:push"]}]}`, who))
		f.want(200, who, "POST", "/v1/ingest", push(who, readings))
	}
	// An access key does what it did in allot-hub, and never touches the policy.
	f.want(200, "key", "GET", "/v1/pools", nil)
	for _, path := range []string{"", "/capabilities", "/revisions"} {
		f.want(403, "key", "GET", shared+path, nil)
	}
	f.want(403, "key", "PUT", shared, draft)
	for _, path := range []string{shared, "/v1/commands", "/v1/commands/quotas"} {
		if res, body := get(t, http.DefaultClient, f.bearer+path, ""); res.StatusCode != 401 {
			t.Errorf("nobody: %s: %d %s", path, res.StatusCode, body)
		}
	}
}

func TestPolicyContract(t *testing.T) {
	f := newFort(t, `{"etag":"1","team_count":1,"teams":[{"id":"tm_1","slug":"moose","members":[
		{"kind":"agent","principal":"elk"},{"kind":"user","principal":"kim"}]}]}`)
	const root = "user:root"
	_, manifest := get(t, http.DefaultClient, f.bearer+"/ui/health", "")
	if !strings.Contains(manifest, `"capabilities":["workfort.policy.v1"]`) ||
		!strings.Contains(manifest, `"capability_base_paths":{"workfort.policy.v1":"/v1/policy/shared"}`) {
		t.Errorf("manifest: %s", manifest)
	}
	// Only the label is the name that people see; the identifiers stay.
	for _, field := range []string{`"name":"supply-depot"`, `"label":"AI Usage"`, `"route":"/quotas"`} {
		if !strings.Contains(manifest, field) {
			t.Errorf("manifest without %s: %s", field, manifest)
		}
	}
	if a := f.want(200, root, "GET", shared+"/capabilities", nil); !strings.Contains(fmt.Sprint(a), "allot:limits:push") || a["bundles_supported"] != false || a["service"] != "allot" || len(a["capabilities"].([]any)) != 9 {
		t.Errorf("capabilities: %v", a)
	}
	if a := f.want(200, root, "GET", shared, nil); a["can_replace"] != true || a["snapshot"].(obj)["hujson"] != domain.EmptyPolicy {
		t.Errorf("no policy yet: %v", a)
	}

	// The first revision.
	const text = `{
		"nexus": {"limits": 1}, // another service's
		"groups": {"nodes": ["node-1"], "ops": ["op"]},
		"allot": [
			{"id": "ops", "principals": ["group:ops"], "capabilities": ["allot:policy:operate"]},
			// pushes
			{"id": "push", "principals": ["group:nodes", "team:moose"], "capabilities": ["usage:push"]},
		],
		"tests": [{"name": "nodes push", "principal": "node-1", "allow": ["usage:push"], "deny": ["policy:read"]}],
	}`
	saved := f.want(200, root, "PUT", shared, obj{"draft": obj{"hujson": text}, "base_revision": "0", "note": "first"})
	if r := saved["revision"].(obj); saved["saved"] != true || r["revision"] != "1" || r["created_by"] != root || r["note"] != "first" {
		t.Errorf("saved: %v", saved)
	}
	f.want(409, root, "PUT", shared, obj{"draft": obj{"hujson": text}, "base_revision": "0"})
	f.want(400, root, "PUT", shared, obj{})
	f.want(413, root, "PUT", shared, obj{"draft": obj{"hujson": strings.Repeat(" ", 5<<20)}})

	// A delegated admin adds a node, structured, and nothing else is lost.
	a := f.want(200, "op", "GET", shared, nil)
	policy := a["snapshot"].(obj)["policy"].(obj)
	if a["can_replace"] != true {
		t.Errorf("the delegated admin can't replace: %v", a)
	}
	policy["groups"].([]any)[0].(obj)["members"] = []string{"node-1", "node-2"}
	f.want(200, "op", "PUT", shared, obj{"draft": obj{"policy": policy}, "base_revision": "1"})
	a = f.want(200, root, "GET", shared, nil)["snapshot"].(obj)
	if now := a["hujson"].(string); !strings.Contains(now, "node-2") || !strings.Contains(now, `"nexus"`) || !strings.Contains(now, "// pushes") {
		t.Errorf("after a structured save: %s", now)
	}
	// Without the right to change the policy, there is no rolling back either.
	f.want(403, "node-1", "POST", shared+"/rollback", obj{"revision": "1"})

	// What isn't valid is reported and not saved.
	for name, c := range map[string]struct {
		draft obj
		code  string
	}{
		"failing test": {obj{"hujson": `{"allot": [], "tests": [{"principal": "a", "allow": ["usage:push"]}]}`}, `"want_allowed":true`},
		"scope":        {obj{"policy": obj{"rules": []obj{{"principals": []string{"a"}, "grants": []obj{{"permission": "usage:push", "scope": obj{"repo": "x"}}}}}}}, "unknown_scope_key"},
		"bundle":       {obj{"policy": obj{"bundle_assignments": []obj{{"bundle": "reader", "principals": []string{"a"}}}}}, "unknown_bundle"},
		"group twice":  {obj{"policy": obj{"groups": []obj{{"name": "x"}, {"name": "x", "members": []string{"a"}}}}}, "syntax"},
	} {
		answer := f.want(422, root, "PUT", shared, obj{"draft": c.draft})
		if text, _ := json.Marshal(answer); answer["saved"] == true || !strings.Contains(string(text), c.code) {
			t.Errorf("%s: %s", name, text)
		}
	}

	// Who may do what, teams included.
	f.want(200, "elk", "POST", "/v1/ingest", obj{"messages": []obj{}})
	f.want(200, "user:kim", "POST", "/v1/ingest", obj{"machine": "kim", "messages": []obj{}})
	eval := func(q obj) obj { t.Helper(); return f.want(200, root, "POST", shared+"/eval", q) }
	d := eval(obj{"principal": "elk", "permission": "usage:push"})["decisions"].([]any)[0].(obj)
	if source := d["sources"].([]any)[0].(obj); d["allowed"] != true || source["matched_principal"] != "team:moose" || source["rule"] != "push" {
		t.Errorf("eval: %v", d)
	}
	if all := eval(obj{"principal": "user:nobody"})["decisions"].([]any); len(all) != 9 || all[0].(obj)["denied_reason"] != "no_grant" {
		t.Errorf("everything somebody may do: %v", all)
	}
	var names []string
	who := obj{"permission": "usage:push", "limit": 2}
	first := eval(who)
	for page := first; ; page = eval(with(who, obj{"page_token": page["next_page_token"]})) {
		for _, d := range page["decisions"].([]any) {
			names = append(names, d.(obj)["principal"].(string))
		}
		if page["next_page_token"] == nil {
			break
		}
	}
	if got := strings.Join(names, " "); got != "elk node-1 node-2 op user:kim user:root" || first["total"] != 6.0 {
		t.Errorf("who may push: %s of %v", got, first["total"])
	}
	next := with(who, obj{"page_token": first["next_page_token"]})
	f.want(400, root, "POST", shared+"/eval", with(next, obj{"limit": 3}))
	f.want(400, root, "POST", shared+"/eval", obj{})
	f.want(400, root, "POST", shared+"/eval", obj{"principal": "elk", "anywhere": true, "resource": obj{"a": "b"}})
	if d := eval(obj{"principal": "elk", "permission": "usage:push", "draft": obj{"hujson": `{"allot": []}`}}); d["revision"] != nil || d["decisions"].([]any)[0].(obj)["allowed"] == true {
		t.Errorf("eval of a draft: %v", d)
	}

	// Back to the first.
	back := f.want(200, root, "POST", shared+"/rollback", obj{"revision": "1", "base_revision": "2"})
	if r := back["revision"].(obj); r["revision"] != "3" || r["rolled_back_from"] != "1" {
		t.Errorf("rollback: %v", back)
	}
	f.want(409, root, "POST", shared+"/eval", next)
	f.want(403, "node-2", "POST", "/v1/ingest", obj{"messages": []obj{}})
	f.want(404, root, "POST", shared+"/rollback", obj{"revision": "9"})
	f.want(404, root, "GET", shared+"/revisions/9", nil)
	if a := f.want(200, root, "GET", shared+"/revisions/1", nil)["snapshot"].(obj); a["hujson"] != text {
		t.Errorf("revision 1: %v", a)
	}
	if a := f.want(200, root, "GET", shared+"/revisions?limit=2", nil); len(a["revisions"].([]any)) != 2 || a["next_before"] != "2" {
		t.Errorf("revisions: %v", a)
	}
}

// TestDelegatedAdmin: policy:operate is enough for everything but changing who
// is a policy admin, and that holds for a rollback too.
func TestDelegatedAdmin(t *testing.T) {
	f := newFort(t, `{"etag":"1"}`)
	const (
		root  = "user:root"
		rules = `{"principals": ["group:ops"], "capabilities": ["policy:operate"]}`
		tests = `{"principal": "node-1", "deny": ["policy:admin"]}`
		admin = `, {"principals": ["group:chiefs"], "capabilities": ["policy:admin"]}`
	)
	document := func(groups, rules, tests string) obj {
		return obj{"draft": obj{"hujson": fmt.Sprintf(`{"groups": {%s}, "allot": [%s], "tests": [%s]}`, groups, rules, tests)}}
	}
	may := func(draft obj) {
		t.Helper()
		if report := f.want(200, "op", "POST", shared+"/validate", draft)["report"].(obj); report["valid"] != true {
			t.Errorf("validate: %v", report)
		}
		f.want(200, "op", "PUT", shared, draft)
	}
	mayNot := func(draft obj) {
		t.Helper()
		report := f.want(200, "op", "POST", shared+"/validate", draft)["report"].(obj)
		if issues, _ := json.Marshal(report["issues"]); report["valid"] == true || !strings.Contains(string(issues), "policy_admin_required") {
			t.Errorf("validate: %v", report)
		}
		f.want(403, "op", "PUT", shared, draft)
	}
	const ops, chiefs = `"ops": ["op"]`, `, "chiefs": ["chief"]`
	const more = `, {"principals": ["op", "node-1"], "capabilities": ["limits:push", "policy:operate"]}`

	f.want(200, root, "PUT", shared, document(ops, rules, tests)) // 1
	may(document(ops, rules+more, tests))                         // 2
	f.want(200, "node-1", "GET", shared, nil)
	may(document(`"ops": ["op", "op-2"]`, rules+more, "")) // 3
	f.want(422, "op", "PUT", shared, document(ops, rules, `{"principal": "op", "deny": ["policy:operate"]}`))
	back := f.want(200, "op", "POST", shared+"/rollback", obj{"revision": "1", "base_revision": "3"}) // 4
	if r := back["revision"].(obj); r["revision"] != "4" || r["rolled_back_from"] != "1" || r["created_by"] != "mtls:op" {
		t.Errorf("rollback: %v", back)
	}
	f.want(403, "node-1", "GET", shared, nil)

	// Nobody becomes a policy admin by it.
	mayNot(document(ops, rules+`, {"principals": ["op"], "capabilities": ["policy:admin"]}`, tests))
	mayNot(document(ops, rules+`, {"principals": ["op"], "capabilities": ["*"]}`, tests))
	mayNot(document(ops+chiefs, rules+admin, tests))

	f.want(200, root, "PUT", shared, document(ops+chiefs, rules+admin, tests)) // 5
	may(document(ops+chiefs, rules+admin+more, tests))                         // 6
	mayNot(document(ops+`, "chiefs": ["chief", "op"]`, rules+admin+more, tests))
	mayNot(document(ops+`, "chiefs": []`, rules+admin+more, tests))
	mayNot(document(ops+chiefs, rules+more, tests))
	mayNot(document(ops+chiefs, rules+strings.Replace(admin, "policy:admin", "*", 1), tests))

	// A rollback that takes the policy admins away, or brings them back.
	f.want(403, "op", "POST", shared+"/rollback", obj{"revision": "4"})
	f.want(200, "op", "POST", shared+"/rollback", obj{"revision": "5"})    // 7
	f.want(200, "chief", "POST", shared+"/rollback", obj{"revision": "4"}) // 8
	f.want(403, "op", "POST", shared+"/rollback", obj{"revision": "5"})
}

// TestHiveSignIn: Hive sees the client certificate, also after it was renewed.
func TestHiveSignIn(t *testing.T) {
	ca, dir := newAuthority(t), t.TempDir()
	cfg := hive.Config{CACertFile: filepath.Join(dir, "ca.crt"), CertFile: filepath.Join(dir, "c.crt"), KeyFile: filepath.Join(dir, "c.key")}
	write(t, cfg.CACertFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}))
	pool := x509.NewCertPool()
	pool.AddCert(ca.cert)
	cert, key := ca.issue(t, 1, x509.ExtKeyUsageServerAuth, "localhost")
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	var serial int64
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serial = r.TLS.PeerCertificates[0].SerialNumber.Int64()
		w.Header().Set("Connection", "close")
		_, _ = w.Write([]byte(`{"etag":"1"}`))
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}
	server.StartTLS()
	defer server.Close()
	cfg.URL = server.URL
	if _, err := hive.New(cfg); err == nil {
		t.Error("started without its certificate")
	}
	var client *hive.Client
	for _, want := range []int64{2, 3} {
		cert, key := ca.issue(t, want, x509.ExtKeyUsageClientAuth, "depot.agents.example")
		write(t, cfg.CertFile, cert)
		write(t, cfg.KeyFile, key)
		if client == nil {
			if client, err = hive.New(cfg); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := client.Fetch(t.Context(), ""); err != nil || serial != want {
			t.Errorf("certificate %d, not %d: %v", serial, want, err)
		}
	}
}
