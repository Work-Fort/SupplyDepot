// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Work-Fort/SupplyDepot/internal/app"
)

type brokenDB struct{}

func (brokenDB) Ping(context.Context) error { return errors.New("disk I/O error at /secret/path") }

func TestDatabaseDown(t *testing.T) {
	health := app.NewHealth(brokenDB{})
	api := &API{Health: health, Metrics: NewMetrics("v1", health, nil, nil), Version: "v1"}
	h := api.Server("", Bearer(nil, nil)).Handler
	for path, want := range map[string]struct {
		code int
		body string
	}{
		"/v1/health": {503, `{"ok":false,"error":"the database does not answer"}`},
		"/ui/health": {503, `"status":"unhealthy"`},
		"/metrics":   {200, "supply_depot_database_up 0"},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != want.code || !strings.Contains(w.Body.String(), want.body) || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}

func TestUI(t *testing.T) {
	health := app.NewHealth(workingDB{})
	files := fstest.MapFS{"remoteEntry.js": {Data: []byte("1")}, "assets/a.js": {Data: []byte("2")}}
	ask := func(ui fs.FS, path string) *httptest.ResponseRecorder {
		api := &API{Health: health, Metrics: NewMetrics("v1", health, nil, nil), Version: "v1", UI: ui}
		w := httptest.NewRecorder()
		api.Server("", Bearer(nil, nil)).Handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	for _, c := range []struct {
		ui         fs.FS
		path       string
		code       int
		body, keep string
	}{
		{nil, "/ui/health", 267, `"route":"/quotas"`, "no-store"},
		{nil, "/ui/health", 267, `"commands_path":"/v1/commands"`, "no-store"},
		{nil, "/ui/health", 267, `"icon":"gauge"`, "no-store"},
		{files, "/ui/health", 200, `"commands_path":"/v1/commands"`, "no-store"},
		{files, "/ui/health", 200, `"entity_prefixes":[]`, "no-store"},
		{files, "/ui/health", 200, `"icon":"gauge"`, "no-store"},
		{nil, "/v1/commands", 401, "unauthenticated", "no-store"},
		{files, "/v1/commands", 401, "unauthenticated", "no-store"},
		{fstest.MapFS{}, "/ui/health", 267, `"status":"ok"`, "no-store"},
		{nil, "/ui/remoteEntry.js", 404, "not found", "no-store"},
		{files, "/ui/health", 200, `"ui_hash":"` + uiHash(files) + `"`, "no-store"},
		{files, "/ui/remoteEntry.js", 200, "1", "no-cache"},
		{files, "/ui/assets/a.js", 200, "2", "public, max-age=31536000, immutable"},
		{files, "/ui/assets/b.js", 404, "not found", "no-store"},
		{files, "/ui/assets/", 404, "not found", "no-store"},
	} {
		w := ask(c.ui, c.path)
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.body) || w.Header().Get("Cache-Control") != c.keep {
			t.Errorf("%s: %d %q %s", c.path, w.Code, w.Header().Get("Cache-Control"), w.Body)
		}
	}
	if other := uiHash(fstest.MapFS{"remoteEntry.js": {Data: []byte("1")}}); len(other) != 16 || other == uiHash(files) {
		t.Errorf("hash %q", other)
	}
}

type workingDB struct{}

func (workingDB) Ping(context.Context) error { return nil }
