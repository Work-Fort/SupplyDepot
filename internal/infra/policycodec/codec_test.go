// SPDX-License-Identifier: Apache-2.0

package policycodec

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

var codec Codec

func read(t *testing.T, text string) *domain.PolicyDocument {
	t.Helper()
	d, issues, err := domain.ReadPolicy(codec, text)
	if err != nil {
		t.Fatalf("%s: %v", text, issues)
	}
	return d
}

func cert(name string) domain.Principal {
	return domain.Principal{Type: domain.PrincipalMTLS, Name: name}
}
func user(name string) domain.Principal {
	return domain.Principal{Type: domain.PrincipalUser, Name: name}
}

func TestPolicy(t *testing.T) {
	d := read(t, `{
		// who
		"groups": {"nodes": ["node-*", "Build"], /* , ] */ },
		"allot": [
			{"principals": ["group:nodes"], "capabilities": ["usage:push"]},
			{"principals": ["read//er", "user:*"], "capabilities": ["usage:read",],},
			{"principals": ["user:pat"], "capabilities": ["allot:pools:read"]},
			{"principals": ["boss"], "capabilities": ["*"]},
			{"principals": ["all-reads"], "capabilities": ["*:*:read"]},
			{"principals": ["team:moose"], "capabilities": ["readings:push"]},
			{"principals": ["all-pushes"], "capabilities": ["allot:*:push"]},
			{"principals": ["flow"], "capabilities": ["allot:limits:push"]},
			{"principals": ["operator"], "capabilities": ["policy:operate"]},
			{"principals": ["*"], "capabilities": ["allot:pools:read"]},
		],
	}`)
	teams := &domain.Directory{Teams: []domain.HiveTeam{{ID: "tm_1", Slug: "moose", Members: []domain.Principal{user("kim"), cert("elk")}}}}
	b := domain.NewRulebook(d.Policy, []domain.Principal{user("root")}, teams)
	for _, c := range []struct {
		who  domain.Principal
		what domain.Capability
		want bool
	}{
		{cert("node-1"), domain.CapPush, true}, {cert("build"), domain.CapPush, true}, {cert("node-1"), domain.CapPushReadings, false},
		{cert("node-1"), domain.CapRead, false}, {cert("builder"), domain.CapPush, false}, {cert("read//er"), domain.CapRead, true},
		{cert("boss"), domain.CapPushReadings, true}, {cert("boss"), domain.CapPolicyAdmin, true},
		// The same name signed in another way is somebody else.
		{user("node-1"), domain.CapPush, false}, {user("boss"), domain.CapPush, false}, {cert("root"), domain.CapPolicyAdmin, false},
		{user("root"), domain.CapPolicyAdmin, true}, {cert("pat"), domain.CapRead, false}, {user("pat"), domain.CapRead, true},
		{domain.Principal{Type: domain.PrincipalKey, Name: "boss"}, domain.CapPush, false}, {domain.Principal{}, domain.CapPools, false},
		// Reading usage includes the pools; a wildcard gives nothing privileged.
		{cert("read//er"), domain.CapPools, true}, {cert("anyone"), domain.CapPools, true}, {cert("anyone"), domain.CapRead, false},
		{cert("all-reads"), domain.CapRead, true}, {cert("all-reads"), domain.CapPolicyRead, false}, {cert("all-reads"), domain.CapPush, false},
		{cert("all-pushes"), domain.CapPushReadings, true}, {cert("all-pushes"), domain.CapPushLimits, false}, {cert("boss"), domain.CapPushLimits, true},
		{cert("flow"), domain.CapPushLimits, true}, {cert("flow"), domain.CapPush, false}, {cert("flow"), domain.CapPushReadings, false},
		{cert("node-1"), domain.CapPushLimits, false},
		// A delegated admin may do everything but administer the policy.
		{cert("operator"), domain.CapPush, true}, {cert("operator"), domain.CapPushReadings, true}, {cert("operator"), domain.CapPushLimits, true},
		{cert("operator"), domain.CapPools, true}, {cert("operator"), domain.CapRead, true}, {cert("operator"), domain.CapReports, true},
		{cert("operator"), domain.CapPolicyRead, true}, {cert("operator"), domain.CapPolicyOperate, true}, {cert("operator"), domain.CapPolicyAdmin, false},
		{user("kim"), domain.CapPushReadings, true}, {cert("elk"), domain.CapPushReadings, true}, {cert("kim"), domain.CapPushReadings, false},
	} {
		if got := b.Decide(c.who, c.what); got.Allowed != c.want {
			t.Errorf("%s %s: %+v", c.who, c.what, got)
		}
	}

	unknown := domain.NewRulebook(d.Policy, nil, (*domain.Directory)(nil))
	if got := unknown.Decide(cert("elk"), domain.CapPushReadings); got.Allowed || got.Reason != domain.DeniedTeamUnknown {
		t.Errorf("a team that isn't known: %+v", got)
	}
	names := func(list []domain.PolicyDecision) string {
		var out []string
		for _, d := range list {
			if !d.Allowed {
				t.Errorf("listed but not allowed: %+v", d)
			}
			out = append(out, d.Principal)
		}
		return strings.Join(out, " ")
	}
	if got := names(b.WhoMay(domain.CapPushReadings)); got != "all-pushes boss elk operator user:kim user:root" {
		t.Errorf("who may push readings: %s", got)
	}
	if got := names(unknown.WhoMay(domain.CapPushReadings)); got != "all-pushes boss operator team:moose" {
		t.Errorf("who may, without teams: %s", got)
	}
	if got := names(b.WhoMay(domain.CapPolicyAdmin)); got != "boss user:root" {
		t.Errorf("who may administer the policy: %s", got)
	}
	if got := b.Decide(cert("node-1"), domain.CapPush).Sources; len(got) != 1 || got[0] != (domain.GrantSource{Rule: "rules[0]", Matched: "group:nodes", Grant: "usage:push"}) {
		t.Errorf("sources: %+v", got)
	}
}

func TestBadPolicies(t *testing.T) {
	for _, text := range []string{
		``, `null`, `[]`, `{}`, `{"allot": null}`, `{"allot": [,]}`, `{"allot": []} x`, `{"allot": [] /* }`,
		`{"allot": [], "allot": []}`, `{"allot": [null]}`, `{"Allot": []}`, `{"allot": [], "groups": {"a": null}}`,
		`{"allot": [], "groups": {"a": [], "a": ["*"]}}`, `{"allot": [], "groups": {"a": [], "b": ["group:a"]}}`,
		`{"allot": [{"principals": ["a"]}]}`, `{"allot": [{"principals": ["a"], "capabilities": ["root"]}]}`,
		`{"allot": [{"principals": [" "], "capabilities": ["*"]}]}`, `{"allot": [{"principals": "a", "capabilities": ["*"]}]}`,
		`{"allot": [{"principals": ["group:x"], "capabilities": ["*"]}]}`, `{"allot": [{"principals": ["role:x"], "capabilities": ["*"]}]}`,
		`{"allot": [{"principals": ["a*b"], "capabilities": ["*"]}]}`, `{"allot": [{"principals": ["key:a"], "capabilities": ["*"]}]}`,
		`{"allot": [{"principals": ["a"], "capabilities": ["allot:usage:*"]}]}`, `{"allot": [{"principals": ["a"], "capabilities": ["flow:usage:push"]}]}`,
		`{"allot": [{"principals": ["a"], "capabilities": ["allot:*:admin"]}]}`,
		`{"allot": [{"principals": ["a"], "capabilities": ["*"], "unless": ["b"]}]}`, `{"allot": [{"principals": ["a"], "Capabilities": ["*"]}]}`,
		`{"allot": [], "tests": [{"allow": ["usage:push"]}]}`, `{"allot": [], "tests": [{"principal": "a*"}]}`,
		`{"allot": [], "tests": [{"principal": "a", "deny": ["*"]}]}`, `{"allot": [], "tests": [{"principal": "a", "resource": {"repo": "x"}}]}`,
		`{"allot": []}` + strings.Repeat(" ", 1<<20),
	} {
		if d, _, err := domain.ReadPolicy(codec, text); err == nil {
			t.Errorf("%.80s: %+v", text, d.Policy)
		}
	}
	_, issues, _ := domain.ReadPolicy(codec, "{\"allot\": [\n  {\"principals\": [\"a\"], \"capabilities\": [\"root\"]}]}")
	if len(issues) != 1 || issues[0].Line != 2 || issues[0].Column != 42 || issues[0].Path != "rules[0].grants[0].permission" {
		t.Errorf("where: %+v", issues)
	}
}

// TestAdoptHubPolicy: "*" in a hub's policy never was the right to change it.
func TestAdoptHubPolicy(t *testing.T) {
	const plain = `{"allot": [{"principals": ["a"], "capabilities": ["usage:push"]}]} // as it was`
	if got, err := domain.AdoptHubPolicy(codec, plain); err != nil || got != plain {
		t.Errorf("%s, %v", got, err)
	}
	text, err := domain.AdoptHubPolicy(codec, `{"flow": [1], "allot": [
		// the boss
		{"principals": ["boss"], "capabilities": ["*"]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	d := read(t, text)
	b := domain.NewRulebook(d.Policy, nil, nil)
	for _, c := range domain.Capabilities() {
		if got := b.Decide(cert("boss"), c.Name).Allowed; got == c.Privileged {
			t.Errorf("%s: %v", c.Name, got)
		}
	}
	if !strings.Contains(text, `"flow"`) {
		t.Errorf("another service's key is gone: %s", text)
	}
	if _, err := domain.AdoptHubPolicy(codec, `{`); !errors.Is(err, domain.ErrPolicyDocument) {
		t.Errorf("adopted what can't be read: %v", err)
	}
}

func TestStructuredReplaceKeepsTheRest(t *testing.T) {
	const text = `{
		// other service
		"flow": [{"project": "x"}],
		"groups": {
			// nodes
			"nodes": ["a"], // on the line
			// gone
			"old": ["b"],
		},
		"allot": [
			// by ID
			{"id": "push", "principals": ["group:nodes"], "capabilities": [/* inside */ "usage:push"]},
			// same
			{"principals": ["r"], "capabilities": ["usage:read"]},
		],
	}`
	d := read(t, text)
	if got, err := codec.Update(d, d.Policy); err != nil || got != text {
		t.Errorf("unchanged: %s %v", got, err)
	}
	p := domain.Policy{
		Groups: []domain.PolicyGroup{{Name: "nodes", Members: []string{"a", "c"}}, {Name: "none"}},
		Rules: []domain.PolicyRule{d.Policy.Rules[1],
			{ID: "push", Principals: []string{"group:nodes"}, Capabilities: []string{"usage:push", "readings:push"}}},
		Tests: []domain.PolicyTest{{Principal: "a", Allow: []string{"usage:push"}}},
	}
	got, err := codec.Update(d, p)
	if err != nil {
		t.Fatal(err)
	}
	next := read(t, got)
	if !slices.EqualFunc(next.Policy.Rules, p.Rules, domain.PolicyRule.Equal) || !slices.EqualFunc(next.Policy.Tests, p.Tests, domain.PolicyTest.Equal) ||
		len(next.Policy.Groups) != 2 || !slices.Equal(next.Policy.Groups[0].Members, p.Groups[0].Members) {
		t.Errorf("not what was asked for: %+v", next.Policy)
	}
	for _, kept := range []string{"// other service", `"project"`, "// nodes", "// by ID", "// same"} {
		if !strings.Contains(got, kept) {
			t.Errorf("%s is gone:\n%s", kept, got)
		}
	}
	if before, after := codec.Comments(text), codec.Comments(got); before != 7 || after >= before || strings.Contains(got, "inside") {
		t.Errorf("%d comments, then %d:\n%s", before, after, got)
	}
}

// TestDelegatedChanges: a delegated admin may change everything but who is a
// policy admin.
func TestDelegatedChanges(t *testing.T) {
	const (
		push  = `{"id": "push", "principals": ["group:nodes"], "capabilities": ["usage:push"]}`
		all   = `{"id": "all", "principals": ["chief", "group:chiefs"], "capabilities": ["*"]}`
		admin = `{"id": "admin", "principals": ["group:admins"], "capabilities": ["usage:read", "policy:admin"]}`
		test  = `{"principal": "node-1", "deny": ["policy:admin"]}`
		base  = `{
		"flow": [],
		"groups": {"nodes": ["node-1"], "ops": ["op-1", "op-2"], "chiefs": ["c"], "admins": ["a", "team:admins"], "spare": ["s"]},
		"allot": [
			{"id": "ops", "principals": ["group:ops"], "capabilities": ["policy:operate"]},
			` + push + `,
			{"id": "limits", "principals": ["flow"], "capabilities": ["limits:push"]},
			` + all + `,
			` + admin + `,
		],
		"tests": [` + test + `],
	}`
	)
	now := read(t, base)
	swap := func(from, to string) string {
		t.Helper()
		if strings.Count(base, from) != 1 {
			t.Fatalf("%s is there %d times", from, strings.Count(base, from))
		}
		return strings.Replace(base, from, to, 1)
	}
	rule := func(principal, capability string) string {
		return swap(`"allot": [`, `"allot": [{"principals": ["`+principal+`"], "capabilities": ["`+capability+`"]},`)
	}
	for name, c := range map[string]struct {
		text string
		ok   bool
	}{
		"nothing":                    {base, true},
		"a comment":                  {base + "// hello", true},
		"a node":                     {swap(`["node-1"]`, `["node-1", "node-2"]`), true},
		"a rule less":                {swap(push+`,`, ""), true},
		"another order":              {strings.Replace(swap(push+`,`, ""), admin+`,`, admin+`,`+push+`,`, 1), true},
		"trusted limits":             {rule("node-9", "limits:push"), true},
		"trusted limits less":        {swap(`{"id": "limits", "principals": ["flow"], "capabilities": ["limits:push"]},`, ""), true},
		"reading the policy":         {rule("node-9", "allot:policy:read"), true},
		"another delegated admin":    {rule("node-9", "allot:policy:operate"), true},
		"operate of every service":   {rule("node-9", "*:policy:operate"), true},
		"every push":                 {rule("node-9", "allot:*:push"), true},
		"themselves":                 {rule("op-1", "limits:push"), true},
		"an admin":                   {rule("chief", "usage:push"), true},
		"an admin by prefix":         {rule("op-*", "usage:push"), true},
		"everyone":                   {rule("*", "usage:push"), true},
		"a super admin":              {rule("user:root", "usage:push"), true},
		"a team":                     {rule("team:admins", "usage:push"), true},
		"the admins' group":          {rule("group:admins", "usage:push"), true},
		"the delegated admins":       {swap(`["op-1", "op-2"]`, `["op-1", "node-1", "team:moose"]`), true},
		"an admin into a group":      {swap(`["node-1"]`, `["node-1", "op-1", "chief", "*"]`), true},
		"a group less":               {swap(`, "spare": ["s"]`, ""), true},
		"another test":               {swap(`"tests": [`, `"tests": [{"principal": "r", "deny": ["usage:read"]},`), true},
		"a test less":                {swap(`"tests": [`+test+`]`, `"tests": []`), true},
		"another service":            {swap(`"flow": []`, `"flow": [1]`), true},
		"another service less":       {swap(`"flow": [],`, ""), true},
		"everything":                 {rule("node-9", "*"), false},
		"policy admin":               {rule("node-9", "policy:admin"), false},
		"policy admin in full":       {rule("node-9", "allot:policy:admin"), false},
		"admin of every service":     {rule("node-9", "*:policy:admin"), false},
		"admin for a new group":      {strings.Replace(rule("group:new", "*"), `"groups": {`, `"groups": {"new": ["op-1"], `, 1), false},
		"admin for an old group":     {rule("group:nodes", "policy:admin"), false},
		"admin twice":                {swap(all, all+`,`+strings.Replace(all, `"id": "all", `, "", 1)), false},
		"operate to admin":           {swap(`"policy:operate"`, `"policy:admin"`), false},
		"admin to operate":           {swap(`["usage:read", "policy:admin"]`, `["usage:read", "policy:operate"]`), false},
		"everything less":            {swap(all+`,`, ""), false},
		"policy admin less":          {swap(admin+`,`, ""), false},
		"another holder of *":        {swap(`"chief", `, `"chief", "op-1", `), false},
		"a holder of * less":         {swap(`"chief", `, ""), false},
		"an admin rule's other part": {swap(`["usage:read", "policy:admin"]`, `["policy:admin"]`), false},
		"into the admins' group":     {swap(`["a", "team:admins"]`, `["a", "team:admins", "op-1"]`), false},
		"out of the admins' group":   {swap(`["a", "team:admins"]`, `["a"]`), false},
		"into the group with *":      {swap(`["c"]`, `["c", "op-1"]`), false},
		"admins' group and rule":     {strings.Replace(swap(`"admins": [`, `"others": [`), `["group:admins"]`, `["group:others"]`, 1), false},
	} {
		if why := now.NeedsPolicyAdmin(read(t, c.text)); (why == "") != c.ok {
			t.Errorf("%s: %q", name, why)
		}
	}
}
