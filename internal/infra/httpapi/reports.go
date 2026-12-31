// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	allotv1 "github.com/Work-Fort/Proto/gen/go/workfort/allot/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

func (a *API) reportRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/reports/usage", a.usageReport)
}

// dimensions are the values of group_by, and how each names its key.
var dimensions = map[string]struct {
	by  domain.UsageDimension
	key func(domain.UsageKey) *allotv1.UsageReportKey
}{
	"USAGE_GROUP_BY_FLOW_TEAM_ID": {domain.ByFlowTeam, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_FlowTeamId{FlowTeamId: k.Value}}
	}},
	"USAGE_GROUP_BY_FLOW_PROJECT_ID": {domain.ByFlowProject, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_FlowProjectId{FlowProjectId: k.Value}}
	}},
	"USAGE_GROUP_BY_FLOW_INSTANCE_ID": {domain.ByFlowInstance, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_FlowInstanceId{FlowInstanceId: k.Value}}
	}},
	"USAGE_GROUP_BY_FLOW_WORK_ITEM_ID": {domain.ByFlowWorkItem, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_FlowWorkItemId{FlowWorkItemId: k.Value}}
	}},
	"USAGE_GROUP_BY_FLOW_WORKER_RUN_ID": {domain.ByFlowWorkerRun, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_FlowWorkerRunId{FlowWorkerRunId: k.Value}}
	}},
	"USAGE_GROUP_BY_AGENT_ID": {domain.ByAgent, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_AgentId{AgentId: k.Value}}
	}},
	"USAGE_GROUP_BY_RUNTIME": {domain.ByRuntime, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_Runtime{Runtime: k.Value}}
	}},
	"USAGE_GROUP_BY_PROVIDER": {domain.ByProvider, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_Provider{Provider: k.Value}}
	}},
	"USAGE_GROUP_BY_ACCOUNT": {domain.ByAccount, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_Account{
			Account: &allotv1.UsageAccountKey{Provider: k.Value, Account: k.Account}}}
	}},
	"USAGE_GROUP_BY_MODEL": {domain.ByModel, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_Model{Model: k.Value}}
	}},
	"USAGE_GROUP_BY_HOUR": {domain.ByHour, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_HourStart{HourStart: timestamppb.New(time.UnixMilli(k.Time))}}
	}},
	"USAGE_GROUP_BY_DAY": {domain.ByDay, func(k domain.UsageKey) *allotv1.UsageReportKey {
		return &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_DayStart{DayStart: timestamppb.New(time.UnixMilli(k.Time))}}
	}},
}

// usageReport answers workfort.allot.v1's UsageReportRequest.
func (a *API) usageReport(w http.ResponseWriter, r *http.Request) {
	values := query(r)
	q, err := readUsageQuestion(values)
	if err != nil {
		fail(w, r, err)
		return
	}
	p, _ := domain.PrincipalFromContext(r.Context())
	answer, err := a.Reports.Usage(r.Context(), p, q)
	switch {
	case errors.Is(err, app.ErrNoReports):
		writeError(w, http.StatusForbidden, err.Error())
		return
	case errors.Is(err, app.ErrTeamsUnknown):
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	case err != nil:
		fail(w, r, err)
		return
	}
	write(w, http.StatusOK, reportAnswer(values, answer))
}

func readUsageQuestion(v url.Values) (q app.UsageQuestion, err error) {
	if q.Start, err = instant(v, "start"); err != nil {
		return q, err
	}
	if q.End, err = instant(v, "end"); err != nil {
		return q, err
	}
	if q.End <= q.Start {
		return q, badf("end must be after start")
	}
	group := v.Get("group_by")
	d, ok := dimensions[group]
	switch {
	case ok:
		q.By = d.by
	case group == "" || group == "USAGE_GROUP_BY_UNSPECIFIED":
		return q, badf("group_by is required")
	default:
		return q, badf("group_by isn't a UsageGroupBy")
	}
	q.Attribution = domain.UsageAttribution{
		AgentID: v.Get("agent_id"), Runtime: v.Get("runtime"),
		Flow: domain.FlowOwnership{TeamID: v.Get("flow_team_id"), ProjectID: v.Get("flow_project_id"),
			InstanceID: v.Get("flow_instance_id")},
		WorkItemID: v.Get("flow_work_item_id"), WorkerRunID: v.Get("flow_worker_run_id"),
	}
	q.Provider, q.Account, q.Model = domain.CanonicalProvider(v.Get("provider")), v.Get("account"), v.Get("model")
	if q.Account != "" && q.Provider == "" {
		return q, badf("account needs provider")
	}
	if size := v.Get("page_size"); size != "" {
		n, err := strconv.ParseInt(size, 10, 32)
		if err != nil {
			return q, badf("page_size must be a whole number")
		}
		if n < 0 {
			return q, badf("page_size must not be negative")
		}
		q.PageSize = int(n)
	}
	if token := v.Get("page_token"); token != "" {
		if q.After = readPageToken(token, v); q.After == nil {
			return q, badf("page_token isn't of this report")
		}
	}
	return q, nil
}

// instant reads a time, to the millisecond that records have. One between two
// milliseconds counts as the later, so that a window has what is in it.
func instant(v url.Values, name string) (int64, error) {
	text := v.Get(name)
	if text == "" {
		return 0, badf("%s is required", name)
	}
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return 0, badf("%s must be an RFC 3339 time in UTC", name)
	}
	return t.Add(time.Millisecond - 1).UnixMilli(), nil
}

// pageToken is where a page ended, and which report it was of.
type pageToken struct {
	Report []byte          `json:"r"`
	Last   domain.UsageKey `json:"l"`
}

// reportID tells reports apart by everything in the request but the page.
func reportID(v url.Values) []byte {
	same := url.Values{}
	for name, values := range v {
		if name != "page_token" && name != "page_size" {
			same[name] = values
		}
	}
	sum := sha256.Sum256([]byte(same.Encode()))
	return sum[:8]
}

func writePageToken(last domain.UsageKey, v url.Values) string {
	text, _ := json.Marshal(pageToken{reportID(v), last}) // it has only what can be encoded
	return base64.RawURLEncoding.EncodeToString(text)
}

func readPageToken(token string, v url.Values) *domain.UsageKey {
	text, err := base64.RawURLEncoding.DecodeString(token)
	var t pageToken
	if err != nil || json.Unmarshal(text, &t) != nil || string(t.Report) != string(reportID(v)) {
		return nil
	}
	return &t.Last
}

func reportAnswer(v url.Values, a *app.UsageAnswer) *allotv1.UsageReportResponse {
	o := &allotv1.UsageReportResponse{Totals: metricsAnswer(&a.Totals), GeneratedAt: timestamppb.New(time.UnixMilli(a.At)),
		Freshness: allotv1.UsageFreshness_USAGE_FRESHNESS_UNKNOWN}
	if a.LastStored > 0 {
		o.LastSuccessfulIngestAt = timestamppb.New(time.UnixMilli(a.LastStored))
		o.Freshness = allotv1.UsageFreshness_USAGE_FRESHNESS_STALE
		if a.Fresh {
			o.Freshness = allotv1.UsageFreshness_USAGE_FRESHNESS_FRESH
		}
	}
	key := dimensions[v.Get("group_by")].key
	for i := range a.Rows {
		row := &allotv1.UsageReportRow{Key: &allotv1.UsageReportKey{Value: &allotv1.UsageReportKey_Unattributed{Unattributed: true}},
			Metrics: metricsAnswer(&a.Rows[i].Sum)}
		if a.Rows[i].Key != (domain.UsageKey{}) {
			row.Key = key(a.Rows[i].Key)
		}
		o.Rows = append(o.Rows, row)
	}
	if a.More {
		o.NextPageToken = writePageToken(a.Rows[len(a.Rows)-1].Key, v)
	}
	return o
}

// metricsAnswer leaves out what isn't known. Nobody sends costs so far, so
// there are none.
func metricsAnswer(s *domain.UsageSum) *allotv1.UsageMetrics {
	m := &allotv1.UsageMetrics{Input: s.Known(s.Input), CachedInput: s.Known(s.CachedInput),
		CacheWrite_5M: s.Known(s.CacheWrite5m), CacheWrite_1H: s.Known(s.CacheWrite1h),
		Output: s.Known(s.Output), Reasoning: s.Known(s.Reasoning), Total: s.Known(s.Total)}
	if s.ResponseCount > 0 {
		m.ResponseCount = &s.ResponseCount
	}
	if s.TurnCount > 0 {
		m.TurnCount, m.ErrorTurnCount = &s.TurnCount, &s.ErrorTurnCount
	}
	return m
}
