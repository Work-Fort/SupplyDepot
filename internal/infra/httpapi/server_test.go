// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
