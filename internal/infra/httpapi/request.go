// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// The largest bodies, as allot-hub has them.
const (
	maxIngestBody = 16 << 20
	maxSelectBody = 1 << 20
)

// badRequest is an error in what the caller sent, with the status to answer.
type badRequest struct {
	code int
	msg  string
}

func (e *badRequest) Error() string { return e.msg }

func badf(format string, args ...any) error {
	return &badRequest{http.StatusBadRequest, fmt.Sprintf(format, args...)}
}

// object is a JSON object. Its readers forgive what allot-hub forgives: a
// field of the wrong type counts as one that is left out.
type object map[string]any

func readObject(w http.ResponseWriter, r *http.Request, limit int64, what string) (object, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return nil, &badRequest{http.StatusRequestEntityTooLarge, fmt.Sprintf("%s is at most %d bytes", what, limit)}
		}
		return nil, badf("The body can't be read")
	}
	in := json.NewDecoder(bytes.NewReader(body))
	in.UseNumber()
	var o object
	if err := in.Decode(&o); err != nil || o == nil {
		return nil, badf("The body isn't a JSON object")
	}
	if _, err := in.Token(); !errors.Is(err, io.EOF) {
		return nil, badf("The body isn't a JSON object")
	}
	return o, nil
}

func (o object) text(key string) string {
	s, _ := o[key].(string)
	return s
}

func (o object) optionalText(key string) *string {
	if s, ok := o[key].(string); ok {
		return &s
	}
	return nil
}

// integer reads a whole number, written as a number or, as ProtoJSON writes
// 64-bit ones, as a string; -1 when it is neither.
func integer(v any) int64 {
	switch v := v.(type) {
	case string:
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return n
		}
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		if f, err := v.Float64(); err == nil && f == math.Trunc(f) && math.Abs(f) < 1<<63 {
			return int64(f)
		}
	}
	return -1
}

func (o object) count(key string) int64 { return max(0, integer(o[key])) }

// time reads a time that may be left out, by its JSON name or its Proto one.
func (o object) time(key, proto string) int64 {
	v := o[key]
	if v == nil {
		v = o[proto]
	}
	return max(0, integer(v))
}

func (o object) list(key string) ([]object, error) {
	v, there := o[key]
	if !there {
		return nil, nil
	}
	items, ok := v.([]any)
	if !ok {
		return nil, badf("%q must be an array", key)
	}
	list := make([]object, len(items))
	for i, item := range items {
		m, _ := item.(map[string]any)
		list[i] = m
	}
	return list, nil
}

// attribution reads a record's UsageAttribution, which may be left out.
func (o object) attribution() domain.UsageAttribution {
	in, _ := o["attribution"].(map[string]any)
	text := func(proto, key string) string {
		if s, _ := in[proto].(string); s != "" {
			return s
		}
		return object(in).text(key)
	}
	return domain.UsageAttribution{
		AgentID: text("agent_id", "agentId"), Runtime: text("runtime", "runtime"),
		Flow: domain.FlowOwnership{TeamID: text("flow_team_id", "flowTeamId"), ProjectID: text("flow_project_id", "flowProjectId"),
			InstanceID: text("flow_instance_id", "flowInstanceId")},
		WorkItemID: text("flow_work_item_id", "flowWorkItemId"), WorkerRunID: text("flow_worker_run_id", "flowWorkerRunId"),
		TurnID: text("turn_id", "turnId"),
	}
}

// known says which counts a message has.
func (o object) known() (known domain.KnownTokens) {
	for key, bit := range map[string]domain.KnownTokens{"input": domain.KnowsInput, "output": domain.KnowsOutput,
		"cw5m": domain.KnowsCacheWrite5m, "cw1h": domain.KnowsCacheWrite1h, "cr": domain.KnowsCacheRead} {
		if integer(o[key]) >= 0 {
			known |= bit
		}
	}
	return known
}

func readBatch(o object) (domain.Batch, error) {
	b := domain.Batch{Machine: o.text("machine")}
	messages, err := o.list("messages")
	if err != nil {
		return b, err
	}
	readings, err := o.list("readings")
	if err != nil {
		return b, err
	}
	limits, err := o.list("limits")
	if err != nil {
		return b, err
	}
	for _, m := range messages {
		b.Messages = append(b.Messages, domain.Message{
			Provider: m.text("provider"), Account: m.text("account"), ID: m.text("id"), At: integer(m["ts"]),
			Project: m.text("project"), Session: m.optionalText("session"), Model: m.optionalText("model"),
			Family: m.optionalText("family"),
			Tokens: domain.Tokens{Input: m.count("input"), Output: m.count("output"),
				CacheWrite5m: m.count("cw5m"), CacheWrite1h: m.count("cw1h"), CacheRead: m.count("cr")},
			Known:       m.known(),
			Attribution: m.attribution(),
		})
	}
	for _, r := range readings {
		percent := -1.0
		if n, ok := r["percent"].(json.Number); ok {
			if f, err := n.Float64(); err == nil {
				percent = f
			}
		}
		b.Readings = append(b.Readings, domain.Reading{
			Provider: r.text("provider"), Account: r.text("account"), Window: r.text("window"), Source: r.text("source"),
			At: integer(r["ts"]), Percent: percent, ResetsAt: r.time("resetsAt", "resets_at"), Session: r.text("session"),
		})
	}
	for _, l := range limits {
		b.Limits = append(b.Limits, domain.Limit{
			Provider: l.text("provider"), Account: l.text("account"), At: integer(l["ts"]),
			RetryAt: l.time("retryAt", "retry_at"), ResetsAt: l.time("resetsAt", "resets_at"),
			Session: l.text("session"), Model: l.text("model"), Code: l.text("code"), Attribution: l.attribution(),
		})
	}
	return b, nil
}

// optional reads a string that may be left out or null, and reports whether
// it is one of these.
func (o object) optional(key, otherwise string) (string, bool) {
	if o[key] == nil {
		return otherwise, true
	}
	s, ok := o[key].(string)
	return s, ok
}

func readSelect(o object) (app.SelectQuestion, error) {
	var q app.SelectQuestion
	var ok bool
	if q.Project, ok = o.optional("project", ""); !ok {
		return q, badf("project is a string")
	}
	priority, isText := o.optional("priority", "normal")
	q.Priority, ok = domain.ParsePriority(priority)
	ok = ok && isText
	if q.Strategy, isText = o.optional("strategy", domain.StrategyDrain); !isText ||
		(q.Strategy != domain.StrategyDrain && q.Strategy != domain.StrategySequential && q.Strategy != domain.StrategyBalance) {
		ok = false
	}
	q.AvoidColdStart = q.Strategy == domain.StrategyDrain
	if avoid := o["avoid_cold_start"]; avoid != nil {
		if q.AvoidColdStart, isText = avoid.(bool); !isText {
			ok = false
		}
	}
	if !ok {
		return q, badf("priority is one of low, normal, high, critical; strategy one of " +
			"drain_soonest_reset, sequential, balance; avoid_cold_start true or false")
	}
	candidates, _ := o["candidates"].([]any)
	if len(candidates) == 0 {
		return q, badf(`"candidates" is an array of at least one`)
	}
	for _, v := range candidates {
		fields, _ := v.(map[string]any)
		c, err := readCandidate(fields)
		if err != nil {
			return q, err
		}
		q.Candidates = append(q.Candidates, c)
	}
	return q, nil
}

func readCandidate(o object) (domain.Candidate, error) {
	c := domain.Candidate{ID: o.text("id")}
	if c.ID == "" {
		return c, badf(`Each candidate is an object with an "id"`)
	}
	// Hive's resolved candidates have the account under "allot".
	where := o
	if allot, ok := o["allot"].(map[string]any); ok {
		where = allot
	}
	var ok [3]bool
	c.Provider, ok[0] = where.optional("provider", "")
	c.Account, ok[1] = where.optional("account", "")
	c.Group, ok[2] = where.optional("group", "")
	if ok != [3]bool{true, true, true} || c.Provider == "" || c.Account == "" {
		return c, badf("The candidate %s names its provider and account (strings)", c.ID)
	}
	tier, isText := o.optional("tier", domain.TierSubscription)
	switch {
	case isText && tier == domain.TierSubscription:
		c.Tier = tier
	case isText && (tier == domain.TierOverflow || tier == "api"):
		c.Tier = domain.TierOverflow
	default:
		return c, badf("The candidate %s's tier is one of subscription, overflow, api", c.ID)
	}
	return c, nil
}
