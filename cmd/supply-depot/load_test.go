// SPDX-License-Identifier: Apache-2.0

//go:build !race

package main

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/config"
)

// TestRoutingUnderLoad asks for health, budgets and selections while pushes
// keep coming, on a database with a long history. Each must be quick. It is not
// built with the race detector, which slows SQLite down more than tenfold.
func TestRoutingUnderLoad(t *testing.T) {
	const history, accounts = 220_000, 4
	path, now := filepath.Join(t.TempDir(), "x.db"), time.Now().UnixMilli()
	store, err := openStore(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	execIn(t, path, "INSERT INTO hub_keys (name, hash, created) VALUES ('test', ?, 0)", testKeyHash)
	execIn(t, path, `INSERT INTO settings VALUES ('budgets', '{"default":{"weekly":20},"reserve":{"weekly":10}}')`)
	execIn(t, path, "INSERT INTO counters VALUES ('rev', 1)")
	// 90 days of it: a third is recent enough for the reports.
	execIn(t, path, fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < %d - 1)
		INSERT INTO messages (provider, id, at, project, session, model, family, input, output, cw5m, cw1h, cr, account, machine, rev)
		SELECT 'claude', 'old-' || i, ?1 - 90 * 86400000 + i * (90 * 86400000 / %d), 'project-' || (i / 7 %% 40), 's-' || (i / 100),
			'claude-opus', 'opus', 50, 900, 3000, 0, 40000, 'account-' || (i / 100 %% %d), 'node-' || (i / 100 %% 5), 1 FROM n`,
		history, history, accounts), now)
	execIn(t, path, fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 7999)
		INSERT INTO readings (provider, machine, account, at, source, window, percent, resets_at, session, rev)
		SELECT 'claude', 'node-1', 'account-' || (i %% %d), ?1 - (7999 - i) * 300000, 'line', 'weekly',
			(i * 300000 %% (7 * 86400000)) / 7000000.0, ?1 + 86400000 - ((7999 - i) * 300000 / (7 * 86400000)) * 7 * 86400000, '', 1 FROM n`,
		accounts), now)

	ca, dir := newAuthority(t), t.TempDir()
	files := config.MTLS{Addr: freeAddr(t), SANSuffix: "agents.example",
		CertFile: filepath.Join(dir, "s.crt"), KeyFile: filepath.Join(dir, "s.key"), ClientCAFile: filepath.Join(dir, "ca.crt")}
	cert, key := ca.issue(t, 1, x509.ExtKeyUsageServerAuth, "localhost")
	write(t, files.CertFile, cert)
	write(t, files.KeyFile, key)
	write(t, files.ClientCAFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}))
	cert, key = ca.issue(t, 2, x509.ExtKeyUsageClientAuth, "worker.agents.example")
	agent := ca.client(t, cert, key)
	execIn(t, path, "INSERT INTO grants VALUES ('mtls', 'worker', 'super_admin', 0)")

	cfg := &config.Config{Addr: freeAddr(t), DB: path, LogLevel: "error", MTLS: files}
	started := time.Now()
	start(t, cfg)
	t.Logf("started in %v", time.Since(started))
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 16}}
	send := func(method, target, body string) (time.Duration, error) {
		req, err := http.NewRequest(method, "http://"+cfg.Addr+target, strings.NewReader(body))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer "+testKey)
		begun := time.Now()
		res, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		defer res.Body.Close() //nolint:errcheck // test cleanup
		text, err := io.ReadAll(res.Body)
		if err == nil && res.StatusCode != 200 && res.StatusCode != 267 {
			err = fmt.Errorf("%s %s: %d %.200s", method, target, res.StatusCode, text)
		}
		return time.Since(begun), err
	}

	var candidates []string
	for i := range accounts {
		candidates = append(candidates, fmt.Sprintf(`{"id":"c%d","provider":"claude","account":"account-%d"}`, i, i))
	}
	asked := []struct{ method, target, body string }{
		{"GET", "/v1/health", ""},
		{"GET", "/ui/health", ""},
		{"GET", "/v1/pools", ""},
		{"GET", "/v1/budget?provider=claude&account=account-1&project=project-3", ""},
		{"POST", "/v1/select", `{"project":"project-3","candidates":[` + strings.Join(candidates, ",") + `]}`},
	}
	end := time.Now().Add(6 * time.Second)
	var running sync.WaitGroup
	pushes := make([]int, 3)
	for worker := range pushes {
		running.Go(func() {
			for n := 0; time.Now().Before(end); n++ {
				at := time.Now().UnixMilli()
				var messages []string
				for i := range 100 {
					messages = append(messages, fmt.Sprintf(`{"provider":"claude","account":"account-%d","id":"new-%d-%d-%d","ts":%d,
						"project":"project-%d","session":"live-%d","family":"opus","output":10}`, worker, worker, n, i, at, i%40, worker))
				}
				if _, err := send("POST", "/v1/ingest", fmt.Sprintf(`{"machine":"live-%d","messages":[%s],"readings":[{"provider":"claude",
					"account":"account-%d","ts":%d,"source":"line","window":"weekly","percent":90,"resetsAt":%d}]}`,
					worker, strings.Join(messages, ","), worker, at, now+86400000)); err != nil {
					t.Error(err)
					return
				}
				pushes[worker]++
			}
		})
	}
	turns := 0
	running.Go(func() { // turns of a feed that they are counted from
		for ; time.Now().Before(end); turns++ {
			body := fmt.Sprintf(`{"type":"turn.finished","timestamp":%q,"data":{"runtime":"adjutant-native","provider":"anthropic",
				"account":"account-1","session_id":"native","tokens":{"input_tokens":50,"output_tokens":10}}}`, time.Now().UTC().Format(time.RFC3339))
			req, err := http.NewRequest("POST", "https://"+files.Addr+webhooks, strings.NewReader(body))
			if err != nil {
				t.Error(err)
				return
			}
			req.Header = eventHeader(fmt.Sprintf("turn-%d", turns))
			res, err := agent.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			_ = res.Body.Close()
			if res.StatusCode != 200 {
				t.Errorf("turn: %d", res.StatusCode)
				return
			}
		}
	})
	const status = "/v1/status?provider=claude&account=account-1"
	var statusTimes []time.Duration
	running.Go(func() { // reports over the whole history must not get in the way either
		for time.Now().Before(end) {
			took, err := send("GET", status, "")
			if err != nil {
				t.Error(err)
				return
			}
			statusTimes = append(statusTimes, took)
		}
	})
	times := make([][]time.Duration, len(asked))
	for i, q := range asked {
		running.Go(func() {
			for time.Now().Before(end) {
				took, err := send(q.method, q.target, q.body)
				if err != nil {
					t.Error(err)
					return
				}
				times[i] = append(times[i], took)
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
	running.Wait()
	for i, q := range asked {
		slices.Sort(times[i])
		if len(times[i]) == 0 {
			t.Fatalf("%s was not answered", q.target)
		}
		p99 := times[i][len(times[i])*99/100]
		t.Logf("%s: %d answers, median %v, p99 %v, worst %v", q.target, len(times[i]), times[i][len(times[i])/2], p99, times[i][len(times[i])-1])
		if p99 >= time.Second {
			t.Errorf("%s: p99 %v", q.target, p99)
		}
	}
	t.Logf("pushes of 100: %v; turns: %d", pushes, turns)
	slices.Sort(statusTimes)
	if len(statusTimes) > 0 {
		t.Logf("%s: %d answers, median %v, worst %v", status, len(statusTimes), statusTimes[len(statusTimes)/2], statusTimes[len(statusTimes)-1])
	}
	quickest := time.Hour // of a few, since the machine may be busy with something else
	for range 10 {
		took, err := send("GET", status, "")
		if err != nil {
			t.Fatal(err)
		}
		quickest = min(quickest, took)
	}
	t.Logf("%s: quickest after the load %v", status, quickest)
	if quickest > 100*time.Millisecond {
		t.Errorf("%s took %v", status, quickest)
	}
	if min(slices.Min(pushes), turns) < 5 {
		t.Errorf("few pushes or turns got through: %v, %d", pushes, turns)
	}
}
