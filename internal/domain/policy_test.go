// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"strings"
	"testing"
)

func TestPolicy(t *testing.T) {
	p, err := ParsePolicy(`{
		// who
		"groups": {"nodes": ["node-*", "build"], /* , ] */ },
		"allot": [
			{"principals": ["group:nodes"], "capabilities": ["usage:push"]},
			{"principals": ["read//er"], "capabilities": ["usage:read",],},
			{"principals": ["boss"], "capabilities": ["*"]},
		],
	}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		what Capability
		want bool
	}{
		{"node-1", CapPush, true}, {"build", CapPush, true}, {"node-1", CapPushReadings, false}, {"node-1", CapRead, false},
		{"builder", CapPush, false}, {"read//er", CapRead, true}, {"boss", CapPushReadings, true}, {"", CapRead, false},
	} {
		if got := p.Allows(c.name, c.what); got != c.want {
			t.Errorf("%s %s: %v", c.name, c.what, got)
		}
	}
}

func TestBadPolicies(t *testing.T) {
	for _, text := range []string{
		``, `null`, `[]`, `{}`, `{"allot": null}`, `{"allot": [,]}`, `{"allot": []} x`, `{"allot": [] /* }`,
		`{"allot": [{"principals": ["a"]}]}`, `{"allot": [{"principals": ["a"], "capabilities": ["root"]}]}`,
		`{"allot": [{"principals": [" "], "capabilities": ["*"]}]}`, `{"allot": [{"principals": "a", "capabilities": ["*"]}]}`,
		`{"allot": [{"principals": ["group:x"], "capabilities": ["*"]}]}`,
		`{"allot": [{"principals": ["a"], "capabilities": ["*"], "unless": ["b"]}]}`,
		`{"allot": []}` + strings.Repeat(" ", maxPolicyBytes),
	} {
		if p, err := ParsePolicy(text); err == nil {
			t.Errorf("%.60s: %v", text, p)
		}
	}
}

func TestTokenCaps(t *testing.T) {
	const good = `{"openai-chatgpt": [{"account": "kim", "windows": {"5h": 100}}]} // caps`
	if caps := ParseTokenCaps(good); len(caps) != 1 || caps["kim"] != (TokenCap{InShort: 100}) {
		t.Errorf("caps: %v", caps)
	}
	for _, text := range []string{"", "{", `{"claude": []}`, `{"openai-chatgpt": [{"account": "kim", "windows": {}}]}`,
		strings.Replace(good, "100", "0", 1), strings.Replace(good, "100", "1.5", 1), strings.Replace(good, "5h", "6h", 1)} {
		if caps := ParseTokenCaps(text); len(caps) != 0 {
			t.Errorf("%s: %v", text, caps)
		}
	}
}
