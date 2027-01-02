// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// prefer sends a request about p's preferences, and wants this answer.
func (h *depot) prefer(t *testing.T, p domain.Principal, method, body string, code int, want string) {
	t.Helper()
	w := httptest.NewRecorder()
	as := func(*http.Request) (domain.Principal, error) { return p, nil }
	h.api.Server("", as).Handler.ServeHTTP(w, httptest.NewRequest(method, "/v1/preferences", strings.NewReader(body)))
	if w.Code != code || !strings.Contains(w.Body.String(), want) {
		t.Errorf("%s: %s %.80s: %d %s, not %d %s", p, method, body, w.Code, w.Body, code, want)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("%s: %s: Cache-Control %q", p, method, got)
	}
}

func TestPreferences(t *testing.T) {
	h := newDepot(t, nil)
	kim := domain.Principal{Type: domain.PrincipalUser, Name: "kim"}
	others := []domain.Principal{
		{Type: domain.PrincipalUser, Name: "lee"},
		{Type: domain.PrincipalMTLS, Name: "kim"}, // the same name, but not the same caller
		{Type: domain.PrincipalKey, Name: "kim"},
	}
	h.follow(t, nil, `{"allot": [{"principals": ["user:kim", "user:lee", "kim"], "capabilities": ["reports:read"]}]}`)

	const none = `{"preferences":{}}`
	is := func(micros string) string { return `{"preferences":{"monthly_target_usd_micros":"` + micros + `"}}` }
	set := func(micros string) string { return `{"monthly_target_usd_micros":` + micros + `}` }

	h.prefer(t, kim, "GET", "", 200, none)
	h.prefer(t, kim, "PUT", set(`"2000000000"`), 200, is("2000000000"))
	h.prefer(t, kim, "GET", "", 200, is("2000000000"))
	for _, p := range others {
		h.prefer(t, p, "GET", "", 200, none)
	}
	h.prefer(t, others[1], "PUT", set("5"), 200, is("5"))
	h.prefer(t, kim, "PUT", set("9007199254740991"), 200, is("9007199254740991"))

	h.restart(t)
	h.prefer(t, kim, "GET", "", 200, is("9007199254740991"))
	h.prefer(t, others[1], "GET", "", 200, is("5"))

	// What can't be kept changes nothing.
	for _, bad := range []string{"0", "-1", `"-2000000"`, "9007199254740992", `"9223372036854775808"`, "1.5", "1e400", `"NaN"`, `"much"`} {
		h.prefer(t, kim, "PUT", set(bad), 400, `"error":`)
	}
	for _, bad := range []string{"", "[]", "{"} {
		h.prefer(t, kim, "PUT", bad, 400, `"error":`)
	}
	h.prefer(t, kim, "PUT", strings.Repeat(" ", 1<<20)+"{}", 413, "at most 16384 bytes")
	h.prefer(t, kim, "GET", "", 200, is("9007199254740991"))

	// Who may read no reports has no preferences either, not even to read its old ones.
	nobody := domain.Principal{Type: domain.PrincipalUser, Name: "max"}
	h.prefer(t, nobody, "GET", "", 403, "no permission")
	h.prefer(t, nobody, "PUT", set("7"), 403, "no permission")

	h.prefer(t, kim, "PUT", "{}", 200, none)
	h.prefer(t, kim, "GET", "", 200, none)
	h.prefer(t, others[1], "GET", "", 200, is("5"))

	// An access key has its own as well.
	if code, body := h.call(t, "PUT", "/v1/preferences", []byte(set("8"))); code != 200 {
		t.Errorf("an access key: %d %v", code, body)
	}
	if w := h.do("GET", "/v1/preferences", nil, testKey); !strings.Contains(w.Body.String(), is("8")) {
		t.Errorf("an access key: %d %s", w.Code, w.Body)
	}
}
