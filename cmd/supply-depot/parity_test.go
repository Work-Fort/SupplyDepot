// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/infra/httpapi"
	"github.com/Work-Fort/SupplyDepot/internal/infra/policycodec"
	"github.com/Work-Fort/SupplyDepot/internal/infra/sqlite"
)

const (
	testKey = "alk_test"
	// The SHA-256 of testKey.
	testKeyHash = "c3f5a31f80c348f2299591e850be92443cce676d899d4ab6dc0f406f5e3b8370"
)

// step is one request to allot-hub and what it answered at a moment.
type step struct {
	At             int64
	Method, Target string
	Body           json.RawMessage
	Status         int
	Answer         any
}

// differences lists where two JSON values are unlike, a few at most. Numbers
// may differ in their last bits, which depend on the order of the sums.
func differences(at string, want, got any) []string {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			break
		}
		var found []string
		for key := range w {
			if _, there := g[key]; !there {
				found = append(found, at+"."+key+" is missing")
			}
			found = append(found, differences(at+"."+key, w[key], g[key])...)
		}
		for key := range g {
			if _, there := w[key]; !there {
				found = append(found, at+"."+key+" is new")
			}
		}
		slices.Sort(found)
		return found
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			break
		}
		var found []string
		for i := range w {
			found = append(found, differences(fmt.Sprintf("%s[%d]", at, i), w[i], g[i])...)
		}
		return found
	case float64:
		if g, ok := got.(float64); ok && math.Abs(w-g) <= 1e-9*math.Max(1, math.Abs(w)) {
			return nil
		}
	}
	if reflect.DeepEqual(want, got) {
		return nil
	}
	return []string{fmt.Sprintf("%s: want %v, got %v", at, want, got)}
}

// TestParity asks what was asked of allot-hub 0.38, of the same usage and at
// the same times, and wants the same answers (see test/parity/record.py).
func TestParity(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "parity", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	if dir := os.Getenv("SUPPLY_DEPOT_PARITY"); dir != "" { // more of them, just recorded
		if files, err = filepath.Glob(filepath.Join(dir, "*.json")); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range files {
		// Restarted now and then, the service has to know the same from its
		// database as it did from following each push.
		for name, restartEvery := range map[string]int{"running": math.MaxInt, "restarted": 7} {
			t.Run(filepath.Base(file)+" "+name, func(t *testing.T) {
				t.Parallel()
				replay(t, file, restartEvery)
			})
		}
	}
}

func replay(t *testing.T, file string, restartEvery int) {
	text, err := os.ReadFile(file) //nolint:gosec // a fixture
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Settings map[string]string
		Steps    []step
	}
	if err := json.Unmarshal(text, &fixture); err != nil {
		t.Fatal(err)
	}
	h := newDepot(t, fixture.Settings)
	failures := 0
	for i, s := range fixture.Steps {
		h.now = time.UnixMilli(s.At)
		if (i+1)%restartEvery == 0 {
			h.restart(t)
		}
		code, answer := h.call(t, s.Method, s.Target, s.Body)
		wrong := differences("", s.Answer, answer)
		if code != s.Status {
			wrong = append(wrong, fmt.Sprintf("status %d, not %d", code, s.Status))
		}
		if len(wrong) > 0 {
			t.Errorf("step %d: %s %s %.300s\n\t%s", i, s.Method, s.Target, s.Body, strings.Join(wrong[:min(len(wrong), 8)], "\n\t"))
			if failures++; failures == 6 {
				t.Fatal("and maybe more")
			}
		}
	}
}

// depot is the service without its listeners, at a time that the test sets.
type depot struct {
	handler http.Handler
	now     time.Time
	path    string
	hub     *app.Hub
	store   *sqlite.Store
	access  *app.Access
	api     *httpapi.API
}

func newDepot(t *testing.T, settings map[string]string) *depot {
	t.Helper()
	h := &depot{path: filepath.Join(t.TempDir(), "x.db"), now: time.Now()}
	h.open(t)
	t.Cleanup(func() { _ = h.store.Close() })
	h.exec(t, "INSERT INTO hub_keys (name, hash, created) VALUES ('test', ?, 0)", testKeyHash)
	for key, value := range settings {
		h.exec(t, "INSERT INTO settings (key, value) VALUES (?, ?)", key, value)
	}
	return h
}

func (h *depot) open(t *testing.T) {
	t.Helper()
	store, err := openStore(context.Background(), h.path)
	if err != nil {
		t.Fatal(err)
	}
	h.store, h.hub = store, app.NewHub(store, func() time.Time { return h.now })
	health := app.NewHealth(store)
	access := app.NewAccess(store, store, store, policycodec.Codec{}, nil)
	api := &httpapi.API{Health: health, Metrics: httpapi.NewMetrics("test", health, nil, nil), Access: access,
		Policies: app.NewPolicies(access), Hub: h.hub, Version: "test",
		Reports:     app.NewReports(store, access, func() time.Time { return h.now }),
		Preferences: app.NewPreferences(store, access, func() time.Time { return h.now })}
	h.access, h.api = access, api
	h.handler = api.Server("", httpapi.Bearer(nil, access)).Handler
}

func (h *depot) restart(t *testing.T) {
	t.Helper()
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	h.hub.Run(stopped) // stores what reports remember
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	h.open(t)
}

// exec changes the database behind the service's back.
func (h *depot) exec(t *testing.T, statement string, args ...any) {
	t.Helper()
	execIn(t, h.path, statement, args...)
}

func execIn(t *testing.T, path, statement string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck // test cleanup
	if _, err := db.Exec(statement, args...); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

func (h *depot) call(t *testing.T, method, target string, body []byte) (int, any) {
	t.Helper()
	w := h.do(method, target, body, testKey)
	var answer any
	if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil {
		t.Fatalf("%s %s: %d %s", method, target, w.Code, w.Body)
	}
	return w.Code, answer
}

func (h *depot) do(method, target string, body []byte, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, bytes.NewReader(body))
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	return w
}
