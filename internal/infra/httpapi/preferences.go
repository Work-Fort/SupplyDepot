// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"errors"
	"net/http"

	allotv1 "github.com/Work-Fort/Proto/gen/go/workfort/allot/v1"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

const maxPreferencesBody = 16 << 10

// preferenceRoutes serve the caller's own preferences; nobody reaches another's.
func (a *API) preferenceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/preferences", a.preferences)
	mux.HandleFunc("PUT /v1/preferences", a.savePreferences)
}

func (a *API) preferences(w http.ResponseWriter, r *http.Request) {
	p, _ := domain.PrincipalFromContext(r.Context())
	prefs, err := a.Preferences.Of(r.Context(), p)
	if err != nil {
		failPreferences(w, r, err)
		return
	}
	write(w, http.StatusOK, &allotv1.GetUserPreferencesResponse{Preferences: preferencesAnswer(prefs)})
}

func (a *API) savePreferences(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxPreferencesBody)
	var q allotv1.UpdateUserPreferencesRequest
	if err := readProto(r, &q); err != nil {
		fail(w, r, err)
		return
	}
	p, _ := domain.PrincipalFromContext(r.Context())
	prefs := domain.UserPreferences{MonthlyTargetUSDMicros: q.MonthlyTargetUsdMicros}
	if err := a.Preferences.Save(r.Context(), p, prefs); err != nil {
		failPreferences(w, r, err)
		return
	}
	write(w, http.StatusOK, &allotv1.UpdateUserPreferencesResponse{Preferences: preferencesAnswer(prefs)})
}

func preferencesAnswer(prefs domain.UserPreferences) *allotv1.UserPreferences {
	return &allotv1.UserPreferences{MonthlyTargetUsdMicros: prefs.MonthlyTargetUSDMicros}
}

func failPreferences(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, app.ErrNoPreferences):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, app.ErrMonthlyTarget):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		fail(w, r, err)
	}
}
