// SPDX-License-Identifier: Apache-2.0

package hive

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

func TestFetch(t *testing.T) {
	answer := func(w http.ResponseWriter, _ *http.Request) {}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { answer(w, r) }))
	defer server.Close()
	c, err := New(Config{URL: server.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	body := func(code int, text string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(text))
		}
	}

	answer = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/directory/teams" || r.Header.Get("If-None-Match") != "" {
			t.Errorf("asked %s with %v", r.URL, r.Header)
		}
		body(200, `{"etag":"v1","team_count":2,"new_field":1,"teams":[
			{"id":"tm_1","slug":"moose","display_name":"Moose","sharkfin_handle":null,
			 "members":[{"kind":"agent","principal":"Elk"},{"kind":"user","principal":"Sub-1"},{"kind":"robot","principal":"r"}],
			 "projects":[{"id":"prj_1","name":"Demo","lead_agent_ids":["elk"]}]},
			{"id":"tm_2","slug":"empty","display_name":"Empty"}]}`)(w, r)
	}
	d, err := c.Fetch(t.Context(), "")
	want := &domain.Directory{ETag: `"v1"`, Teams: []domain.HiveTeam{
		{ID: "tm_1", Slug: "moose", Name: "Moose",
			Members:  []domain.Principal{{Type: domain.PrincipalMTLS, Name: "elk"}, {Type: domain.PrincipalUser, Name: "Sub-1"}},
			Projects: []domain.HiveProject{{ID: "prj_1", Name: "Demo", LeadAgentIDs: []string{"elk"}}}},
		{ID: "tm_2", Slug: "empty", Name: "Empty"},
	}}
	if err != nil || !reflect.DeepEqual(d, want) {
		t.Errorf("directory: %+v, %v", d, err)
	}

	answer = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") != `"v1"` {
			t.Errorf("If-None-Match: %s", r.Header.Get("If-None-Match"))
		}
		w.WriteHeader(http.StatusNotModified)
	}
	if d, err := c.Fetch(t.Context(), want.ETag); d != nil || err != nil {
		t.Errorf("not modified: %+v, %v", d, err)
	}

	for name, broken := range map[string]func(http.ResponseWriter, *http.Request){
		"not modified, unasked": body(304, ""),
		"refused":               body(403, `{"etag":"v1"}`),
		"not JSON":              body(200, `<html>`),
		"cut short":             body(200, `{"etag":"v1","team_count":2,"teams":[{"id":"tm_1","slug":"a"}]}`),
		"elsewhere":             func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/other", http.StatusFound) },
	} {
		answer = broken
		if d, err := c.Fetch(t.Context(), ""); err == nil {
			t.Errorf("%s: %+v", name, d)
		}
	}
}
