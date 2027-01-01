// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQuotasCommand(t *testing.T) {
	h := newDepot(t, nil)
	ask := func(path, keep string) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Authorization", "Bearer "+testKey)
		w := httptest.NewRecorder()
		h.handler.ServeHTTP(w, r)
		if w.Code != 200 || w.Header().Get("Cache-Control") != keep || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s: %d %v %s", path, w.Code, w.Header(), w.Body)
		}
		return w.Body.String()
	}
	const manifest = `{"version":1,"commands":[{"name":"quotas","description":"See how much of each account is used",` +
		`"usage":"/quotas","shareable":true,"action":{"kind":"markdown","endpoint":"/v1/commands/quotas","title":"AI Usage"}}]}`
	if got := ask("/v1/commands", "no-cache"); got != manifest {
		t.Errorf("manifest: %s", got)
	}
	if got := ask("/v1/commands/quotas", "no-store"); got != `{"title":"AI Usage","body":"No account has reported its quota yet.","shareable":true}` {
		t.Errorf("empty: %s", got)
	}

	now := h.now.UnixMilli()
	h.ask(t, 200, "POST", "/v1/ingest", obj{"machine": "m",
		"messages": []obj{{"provider": "openai-chatgpt", "account": "lee", "id": "1", "ts": now, "project": "p", "session": "s", "input": 10}},
		"readings": []obj{{"provider": "claude", "account": "kim", "ts": now, "source": "line", "window": "weekly", "percent": 0, "resetsAt": now + 24*hourMS}}})
	got := ask("/v1/commands/quotas", "no-store")
	for _, want := range []string{
		`"title":"kim","subtitle":"claude","meters":[{"label":"weekly","percent":0,"target_percent":85.71,"detail":"0% used","tone":"success","resets_at":"`,
		`"state":"Under pace","target_hint":"86 points under pace"}`,
		`{"label":"Last 5 hours","detail":"10 tokens used","tone":"neutral"}`,
		`"observed_at":"`, `"route":"/"`, `| kim (claude) | 100% | weekly | 0% used |`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
}
