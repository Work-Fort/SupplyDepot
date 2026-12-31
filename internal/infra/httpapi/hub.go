// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// hubRoutes adds the routes that allot-hub's callers use.
func (a *API) hubRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/ingest", a.answer(a.ingest)) // what it takes depends on the push
	mux.HandleFunc("POST "+webhookPath, a.may(a.webhook, domain.CapPush))
	mux.HandleFunc("GET /v1/pools", a.may(a.pools, domain.CapPools))
	mux.HandleFunc("GET /v1/status", a.may(a.status, domain.CapRead))
	mux.HandleFunc("GET /v1/budget", a.may(a.budget, domain.CapRead))
	mux.HandleFunc("POST /v1/select", a.may(a.selectAccount, domain.CapRead))
}

// operation answers a request, or returns why it can't.
type operation func(http.ResponseWriter, *http.Request) (fields, error)

func (a *API) may(do operation, c domain.Capability) http.HandlerFunc {
	answer := a.answer(do)
	return func(w http.ResponseWriter, r *http.Request) {
		if a.allowed(w, r, c) {
			answer(w, r)
		}
	}
}

// answer does an operation that itself checks what the caller may do.
func (a *API) answer(do operation) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		answer, err := do(w, r)
		if err != nil {
			fail(w, r, err)
			return
		}
		if answer != nil {
			writeJSON(w, http.StatusOK, answer)
		}
	}
}

// allowed reports whether the caller may use every capability, and answers the
// request if not.
func (a *API) allowed(w http.ResponseWriter, r *http.Request, wanted ...domain.Capability) bool {
	p, _ := domain.PrincipalFromContext(r.Context())
	refused, err := a.Access.Refused(r.Context(), p, wanted...)
	if err == nil && len(refused) > 0 {
		err = forbidden(p, "do this")
	}
	if err != nil {
		fail(w, r, err)
	}
	return err == nil
}

func forbidden(p domain.Principal, what string) error {
	return &badRequest{http.StatusForbidden, "The hub's policy doesn't let " + p.Name + " " + what}
}

// authorizePush returns why the caller may not push all of b, if so. All of it
// is decided on one policy, before anything is stored. It also decides whether
// the limits are believed without proof.
func (a *API) authorizePush(ctx context.Context, p domain.Principal, b *domain.Batch) error {
	refused, err := a.Access.Refused(ctx, p, domain.CapPush, domain.CapPushReadings, domain.CapPushLimits)
	if err != nil {
		return err
	}
	b.TrustedLimits = !slices.Contains(refused, domain.CapPushLimits)
	limitsOnly := len(b.Messages) == 0 && len(b.Readings) == 0
	switch {
	case slices.Contains(refused, domain.CapPush) && (!limitsOnly || !b.TrustedLimits):
		return forbidden(p, "do this")
	case len(b.Readings) > 0 && slices.Contains(refused, domain.CapPushReadings):
		return forbidden(p, "push plan readings")
	}
	return nil
}

// statusHungUp is what the metrics count a request as whose caller didn't wait
// for the answer. nginx has it so too.
const statusHungUp = 499

// hungUp reports whether err is only that the caller left. The service's own
// timeouts and failures aren't, even if the caller left as well.
func hungUp(r *http.Request, err error) bool {
	return r.Context().Err() != nil && errors.Is(err, context.Canceled)
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var bad *badRequest
	var unknown *app.UnknownError
	switch {
	case errors.As(err, &bad):
		writeError(w, bad.code, bad.msg)
	case errors.As(err, &unknown):
		writeError(w, http.StatusNotFound, unknown.Error())
	case errors.Is(err, app.ErrBudgets):
		slog.Error("read the budgets", "err", err)
		writeError(w, http.StatusServiceUnavailable, "The hub can't read its budgets")
	case hungUp(r, err):
		slog.Debug("the caller hung up", "path", r.URL.Path)
		writeError(w, statusHungUp, "The caller hung up")
	default:
		slog.Error("request failed", "err", err)
		writeError(w, http.StatusServiceUnavailable, app.ErrStore.Error())
	}
}

func (a *API) ingest(w http.ResponseWriter, r *http.Request) (fields, error) {
	o, err := readObject(w, r, maxIngestBody, "A push")
	if err != nil {
		return nil, err
	}
	b, err := readBatch(o)
	if err != nil {
		return nil, err
	}
	// A certificate or a user's token names its machine, so a push made with one
	// may leave it out. An access key doesn't.
	p, _ := domain.PrincipalFromContext(r.Context())
	named := p.Type == domain.PrincipalMTLS || p.Type == domain.PrincipalUser
	switch {
	case named && b.Machine == "":
		b.Machine = p.Name
	case b.Machine == "":
		return nil, badf("A push names its machine")
	case named && b.Machine != p.Name:
		return nil, &badRequest{http.StatusForbidden, p.Name + " pushes as the machine " + p.Name + ", not " + b.Machine}
	}
	b.Proven = p.Type == domain.PrincipalMTLS
	if err := a.authorizePush(r.Context(), p, &b); err != nil {
		return nil, err
	}
	count, err := a.Hub.Ingest(r.Context(), b)
	if err != nil {
		if hungUp(r, err) {
			return nil, err
		}
		slog.Error("store a push", "err", err)
		return nil, &badRequest{http.StatusServiceUnavailable, "The hub couldn't store the push; send it again"}
	}
	a.Metrics.ingested(count)
	return fields{"ok": true, "messages": count.Messages, "readings": count.Readings, "limits": count.Limits,
		"duplicates": count.Duplicates, "refused": count.Refused}, nil
}

func (a *API) pools(_ http.ResponseWriter, r *http.Request) (fields, error) {
	answer, err := a.Hub.Pools(r.Context())
	if err != nil {
		return nil, err
	}
	return poolsAnswer(answer), nil
}

// query reads the URL's query as allot-hub does: a "+" is itself, not a
// space, so that an account like "me+work" needs no escaping.
func query(r *http.Request) url.Values {
	q, _ := url.ParseQuery(strings.ReplaceAll(r.URL.RawQuery, "+", "%2B")) // what is malformed counts as left out
	return q
}

func (a *API) status(_ http.ResponseWriter, r *http.Request) (fields, error) {
	q := query(r)
	if q.Get("provider") == "" || q.Get("account") == "" {
		return nil, badf("Name the plan: /v1/status?provider=P&account=A (see /v1/pools)")
	}
	answer, err := a.Hub.Status(r.Context(), q.Get("provider"), q.Get("account"))
	if err != nil {
		return nil, err
	}
	return statusAnswer(answer), nil
}

func (a *API) budget(_ http.ResponseWriter, r *http.Request) (fields, error) {
	query := query(r)
	q := app.BudgetQuestion{Provider: query.Get("provider"), Account: query.Get("account"),
		Project: query.Get("project"), Group: query.Get("group"), Priority: domain.PriorityNormal}
	if q.Provider == "" || q.Account == "" {
		return nil, badf("Name the plan: /v1/budget?provider=P&account=A[&project=X][&priority=normal]")
	}
	if query.Has("priority") {
		var ok bool
		if q.Priority, ok = domain.ParsePriority(query.Get("priority")); !ok {
			return nil, badf("priority is one of low, normal, high, critical")
		}
	}
	d, err := a.Hub.Budget(r.Context(), q)
	if err != nil {
		return nil, err
	}
	return budgetAnswer(q, d), nil
}

func (a *API) selectAccount(w http.ResponseWriter, r *http.Request) (fields, error) {
	o, err := readObject(w, r, maxSelectBody, "A selection")
	if err != nil {
		return nil, err
	}
	q, err := readSelect(o)
	if err != nil {
		return nil, err
	}
	answer, err := a.Hub.Select(r.Context(), q)
	if err != nil {
		return nil, err
	}
	return selectAnswer(q, answer), nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	var body bytes.Buffer
	out := json.NewEncoder(&body)
	out.SetEscapeHTML(false)
	if err := out.Encode(v); err != nil {
		slog.Error("encode response", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	send(w, code, "no-store", body.Bytes())
}
