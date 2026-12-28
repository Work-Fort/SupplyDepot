// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"slices"
	"strings"
	"testing"
)

func read(t *testing.T, text string) *PolicyDocument {
	t.Helper()
	d, issues, err := ReadPolicy(text)
	if err != nil {
		t.Fatalf("%s: %v", text, issues)
	}
	return d
}

func cert(name string) Principal { return Principal{Type: PrincipalMTLS, Name: name} }
func user(name string) Principal { return Principal{Type: PrincipalUser, Name: name} }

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
			{"principals": ["operator"], "capabilities": ["policy:operate"]},
			{"principals": ["*"], "capabilities": ["allot:pools:read"]},
		],
	}`)
	teams := &Directory{Teams: []HiveTeam{{ID: "tm_1", Slug: "moose", Members: []Principal{user("kim"), cert("elk")}}}}
	b := NewRulebook(d.Policy, []Principal{user("root")}, teams)
	for _, c := range []struct {
		who  Principal
		what Capability
		want bool
	}{
		{cert("node-1"), CapPush, true}, {cert("build"), CapPush, true}, {cert("node-1"), CapPushReadings, false},
		{cert("node-1"), CapRead, false}, {cert("builder"), CapPush, false}, {cert("read//er"), CapRead, true},
		{cert("boss"), CapPushReadings, true}, {cert("boss"), CapPolicyAdmin, true},
		// The same name signed in another way is somebody else.
		{user("node-1"), CapPush, false}, {user("boss"), CapPush, false}, {cert("root"), CapPolicyAdmin, false},
		{user("root"), CapPolicyAdmin, true}, {cert("pat"), CapRead, false}, {user("pat"), CapRead, true},
		{Principal{Type: PrincipalKey, Name: "boss"}, CapPush, false}, {Principal{}, CapPools, false},
		// Reading usage includes the pools; a wildcard gives nothing privileged.
		{cert("read//er"), CapPools, true}, {cert("anyone"), CapPools, true}, {cert("anyone"), CapRead, false},
		{cert("all-reads"), CapRead, true}, {cert("all-reads"), CapPolicyRead, false}, {cert("all-reads"), CapPush, false},
		{cert("operator"), CapPolicyRead, true}, {cert("operator"), CapPolicyAdmin, false},
		{user("kim"), CapPushReadings, true}, {cert("elk"), CapPushReadings, true}, {cert("kim"), CapPushReadings, false},
	} {
		if got := b.Decide(c.who, c.what); got.Allowed != c.want {
			t.Errorf("%s %s: %+v", c.who, c.what, got)
		}
	}

	unknown := NewRulebook(d.Policy, nil, (*Directory)(nil))
	if got := unknown.Decide(cert("elk"), CapPushReadings); got.Allowed || got.Reason != DeniedTeamUnknown {
		t.Errorf("a team that isn't known: %+v", got)
	}
	names := func(list []PolicyDecision) string {
		var out []string
		for _, d := range list {
			if !d.Allowed {
				t.Errorf("listed but not allowed: %+v", d)
			}
			out = append(out, d.Principal)
		}
		return strings.Join(out, " ")
	}
	if got := names(b.WhoMay(CapPushReadings)); got != "boss elk user:kim user:root" {
		t.Errorf("who may push readings: %s", got)
	}
	if got := names(unknown.WhoMay(CapPushReadings)); got != "boss team:moose" {
		t.Errorf("who may, without teams: %s", got)
	}
	if got := b.Decide(cert("node-1"), CapPush).Sources; len(got) != 1 || got[0] != (GrantSource{Rule: "rules[0]", Matched: "group:nodes", Grant: "usage:push"}) {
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
		`{"allot": []}` + strings.Repeat(" ", maxPolicyBytes),
	} {
		if d, _, err := ReadPolicy(text); err == nil {
			t.Errorf("%.80s: %+v", text, d.Policy)
		}
	}
	_, issues, _ := ReadPolicy("{\"allot\": [\n  {\"principals\": [\"a\"], \"capabilities\": [\"root\"]}]}")
	if len(issues) != 1 || issues[0].Line != 2 || issues[0].Column != 42 || issues[0].Path != "rules[0].grants[0].permission" {
		t.Errorf("where: %+v", issues)
	}
}

// TestAdoptHubPolicy: "*" in a hub's policy never was the right to change it.
func TestAdoptHubPolicy(t *testing.T) {
	const plain = `{"allot": [{"principals": ["a"], "capabilities": ["usage:push"]}]} // as it was`
	if got, err := AdoptHubPolicy(plain); err != nil || got != plain {
		t.Errorf("%s, %v", got, err)
	}
	text, err := AdoptHubPolicy(`{"flow": [1], "allot": [
		// the boss
		{"principals": ["boss"], "capabilities": ["*"]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	d := read(t, text)
	b := NewRulebook(d.Policy, nil, nil)
	for _, c := range Capabilities() {
		if got := b.Decide(cert("boss"), c.Name).Allowed; got == c.Privileged {
			t.Errorf("%s: %v", c.Name, got)
		}
	}
	if d.other["flow"] == nil {
		t.Errorf("another service's key is gone: %s", text)
	}
	if _, err := AdoptHubPolicy(`{`); err == nil {
		t.Error("adopted what can't be read")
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
	if got, err := d.With(d.Policy); err != nil || got != text {
		t.Errorf("unchanged: %s %v", got, err)
	}
	p := Policy{
		Groups: []PolicyGroup{{Name: "nodes", Members: []string{"a", "c"}}, {Name: "none"}},
		Rules: []PolicyRule{d.Policy.Rules[1],
			{ID: "push", Principals: []string{"group:nodes"}, Capabilities: []string{"usage:push", "readings:push"}}},
		Tests: []PolicyTest{{Principal: "a", Allow: []string{"usage:push"}}},
	}
	got, err := d.With(p)
	if err != nil {
		t.Fatal(err)
	}
	next := read(t, got)
	if !slices.EqualFunc(next.Policy.Rules, p.Rules, PolicyRule.equal) || !slices.EqualFunc(next.Policy.Tests, p.Tests, PolicyTest.equal) ||
		len(next.Policy.Groups) != 2 || !slices.Equal(next.Policy.Groups[0].Members, p.Groups[0].Members) {
		t.Errorf("not what was asked for: %+v", next.Policy)
	}
	for _, kept := range []string{"// other service", `"project"`, "// nodes", "// by ID", "// same"} {
		if !strings.Contains(got, kept) {
			t.Errorf("%s is gone:\n%s", kept, got)
		}
	}
	if before, after := Comments(text), Comments(got); before != 7 || after >= before || strings.Contains(got, "inside") {
		t.Errorf("%d comments, then %d:\n%s", before, after, got)
	}
}

func TestDelegatedChanges(t *testing.T) {
	const base = `{
		"flow": [],
		"groups": {"nodes": ["node-1"], "ops": ["op-1", "op-2"], "readers": ["op-2", "r"], "mixed": ["team:moose"]},
		"allot": [
			{"id": "ops", "principals": ["group:ops"], "capabilities": ["policy:operate"]},
			{"id": "push", "principals": ["group:nodes"], "capabilities": ["usage:push"]},
			{"id": "read", "principals": ["group:readers"], "capabilities": ["usage:read"]},
			{"id": "all", "principals": ["chief"], "capabilities": ["*"]},
		],
		"tests": [{"principal": "node-1", "deny": ["policy:admin"]}],
	}`
	teams := &Directory{Teams: []HiveTeam{{ID: "tm_1", Slug: "moose", Members: []Principal{cert("elk")}},
		{ID: "tm_2", Slug: "admins", Members: []Principal{cert("op-1")}}}}
	now := read(t, base)
	rule := func(rest string) string { return strings.Replace(base, `"allot": [`, `"allot": [`+rest+`,`, 1) }
	for name, c := range map[string]struct {
		text string
		ok   bool
	}{
		"nothing":                   {base, true},
		"a comment":                 {base + "// hello", true},
		"a node":                    {strings.Replace(base, `["node-1"]`, `["node-1", "node-2"]`, 1), true},
		"a rule":                    {rule(`{"principals": ["node-9", "user:pat"], "capabilities": ["readings:push"]}`), true},
		"a rule for a team":         {rule(`{"principals": ["team:moose"], "capabilities": ["usage:read"]}`), true},
		"a rule less":               {strings.Replace(base, `{"id": "push", "principals": ["group:nodes"], "capabilities": ["usage:push"]},`, "", 1), true},
		"another test":              {strings.Replace(base, `"tests": [`, `"tests": [{"principal": "r", "allow": ["usage:read"]},`, 1), true},
		"a privileged grant":        {rule(`{"principals": ["node-9"], "capabilities": ["allot:policy:read"]}`), false},
		"everything":                {rule(`{"principals": ["node-9"], "capabilities": ["*"]}`), false},
		"admin of every service":    {rule(`{"principals": ["node-9"], "capabilities": ["*:policy:admin"]}`), false},
		"a privileged grant less":   {strings.Replace(base, `{"id": "all", "principals": ["chief"], "capabilities": ["*"]},`, "", 1), false},
		"themselves":                {rule(`{"principals": ["op-1"], "capabilities": ["usage:push"]}`), false},
		"another admin":             {rule(`{"principals": ["op-2"], "capabilities": ["usage:push"]}`), false},
		"an admin by prefix":        {rule(`{"principals": ["op-*"], "capabilities": ["usage:push"]}`), false},
		"everyone":                  {rule(`{"principals": ["*"], "capabilities": ["usage:push"]}`), false},
		"a super admin":             {rule(`{"principals": ["user:ro*"], "capabilities": ["usage:push"]}`), false},
		"an admin by team":          {rule(`{"principals": ["team:admins"], "capabilities": ["usage:push"]}`), false},
		"the admins' group":         {strings.Replace(base, `["op-1", "op-2"]`, `["op-1", "op-2", "node-1"]`, 1), false},
		"an admin less":             {strings.Replace(base, `["op-1", "op-2"]`, `["op-1"]`, 1), false},
		"themselves into a group":   {strings.Replace(base, `["node-1"]`, `["node-1", "op-1"]`, 1), false},
		"an admin out of a group":   {strings.Replace(base, `["op-2", "r"]`, `["r"]`, 1), false},
		"a group that has an admin": {strings.Replace(base, `["op-2", "r"]`, `["op-2", "r", "s"]`, 1), false},
		"a test less":               {strings.Replace(base, `{"principal": "node-1", "deny": ["policy:admin"]}`, "", 1), false},
		"another service":           {strings.Replace(base, `"flow": []`, `"flow": [1]`, 1), false},
	} {
		if why := now.NeedsPolicyAdmin(read(t, c.text), cert("op-1"), []Principal{user("root")}, teams); (why == "") != c.ok {
			t.Errorf("%s: %q", name, why)
		}
	}
	next := read(t, rule(`{"principals": ["team:moose"], "capabilities": ["usage:read"]}`))
	if why := now.NeedsPolicyAdmin(next, cert("op-1"), nil, (*Directory)(nil)); why == "" {
		t.Error("a team that may hold an admin")
	}
}
