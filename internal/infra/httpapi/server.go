// SPDX-License-Identifier: Apache-2.0

// Package httpapi serves Supply Depot's HTTP API.
package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	allotv1 "github.com/Work-Fort/Proto/gen/go/workfort/allot/v1"
	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// statusHeadless tells Pylon that the service is up and ships no UI.
const statusHeadless = 267

// Authenticator names the caller of a request. Its errors wrap
// domain.ErrUnauthenticated or domain.ErrKeysPending.
type Authenticator func(*http.Request) (domain.Principal, error)

// Bearer authenticates by "Authorization: Bearer <JWT>". A nil verifier
// refuses every token. Access keys, which start with alk_, are access's to
// check; a nil access knows none.
func Bearer(verifier domain.TokenVerifier, access *app.Access) Authenticator {
	return func(r *http.Request) (domain.Principal, error) {
		scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		token = strings.TrimSpace(token)
		if access != nil && strings.EqualFold(scheme, "Bearer") && app.IsKey(token) {
			return access.Key(r.Context(), token)
		}
		if verifier == nil || !strings.EqualFold(scheme, "Bearer") || token == "" {
			return domain.Principal{}, domain.ErrUnauthenticated
		}
		return verifier.Verify(token)
	}
}

// API is what the listeners have in common.
type API struct {
	Health      *app.Health
	Metrics     *Metrics
	Hub         *app.Hub
	Access      *app.Access
	Policies    *app.Policies
	Reports     *app.Reports
	Preferences *app.Preferences
	Version     string
	// UI is the built web UI, rooted at its remoteEntry.js. Without that file
	// the service says that it has none.
	UI fs.FS
	// WebhookKeys are the keys that sign webhooks, any of which will do.
	// Without one, signatures aren't looked at.
	WebhookKeys [][]byte
}

// Server returns the server of one listener, whose callers auth names. Health,
// discovery and metrics need no authentication of their own; everything else
// under /v1/ does.
func (a *API) Server(addr string, auth Authenticator) *http.Server {
	v1 := http.NewServeMux() // the authenticated operations go here
	a.hubRoutes(v1)
	a.policyRoutes(v1)
	a.reportRoutes(v1)
	a.preferenceRoutes(v1)
	a.commandRoutes(v1)
	v1.HandleFunc("/", notFound)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", a.health)
	a.uiRoutes(mux)
	mux.Handle("GET /metrics", a.metrics(auth))
	mux.Handle("/v1/", authenticated(auth, v1))
	mux.HandleFunc("/", notFound)

	return &http.Server{
		Addr:              addr,
		Handler:           a.Metrics.count(mux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug),
	}
}

func authenticated(auth Authenticator, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := auth(r)
		switch {
		case err == nil:
			next.ServeHTTP(w, r.WithContext(domain.ContextWithPrincipal(r.Context(), p)))
		case errors.Is(err, domain.ErrKeysPending):
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusServiceUnavailable, err.Error())
		case errors.Is(err, domain.ErrUnauthenticated):
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, err.Error())
		case errors.Is(err, app.ErrStore):
			fail(w, r, err)
		default:
			slog.Error("authentication failed", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
		}
	})
}

func (a *API) health(w http.ResponseWriter, r *http.Request) {
	if !a.Health.OK(r.Context()) {
		writeError(w, http.StatusServiceUnavailable, "the database does not answer")
		return
	}
	write(w, http.StatusOK, &allotv1.HubHealthResponse{Ok: true})
}

// manifest answers Pylon. hash names the build of the UI, or is "" without one.
func (a *API) manifest(w http.ResponseWriter, r *http.Request, hash string) {
	code, status := statusHeadless, "ok"
	var uiHash *string
	if hash != "" {
		code, uiHash = http.StatusOK, &hash
	}
	if !a.Health.OK(r.Context()) {
		code, status = http.StatusServiceUnavailable, "unhealthy"
	}
	write(w, code, &commonv1.ServiceManifest{
		Name:                "supply-depot",
		Label:               "AI Usage",
		Route:               "/quotas",
		Display:             "nav",
		Version:             &a.Version,
		Status:              &status,
		UiHash:              uiHash,
		CommandsPath:        proto.String(commandsPath),
		Icon:                "gauge",
		Capabilities:        []string{policyContract},
		CapabilityBasePaths: map[string]string{policyContract: policyBase},
	})
}

func notFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "not found")
}

func writeError(w http.ResponseWriter, code int, msg string) {
	write(w, code, &allotv1.QuotaError{Error: msg})
}

// write sends m with its false and empty fields, which callers of allot-hub
// ("ok": false) and of the manifest ("setup_mode": false) expect to see.
func write(w http.ResponseWriter, code int, m proto.Message) {
	body, err := protojson.MarshalOptions{UseProtoNames: true, EmitDefaultValues: true}.Marshal(m)
	if err != nil {
		slog.Error("encode response", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	var compact bytes.Buffer // protojson varies its whitespace on purpose
	if err := json.Compact(&compact, body); err != nil {
		slog.Error("encode response", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	send(w, code, "no-store", compact.Bytes())
}

// send answers with JSON that caches keep as keep says.
func send(w http.ResponseWriter, code int, keep string, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", keep)
	w.WriteHeader(code)
	_, _ = w.Write(body) // the caller may be gone
}
