// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	allotv1 "github.com/Work-Fort/Proto/gen/go/workfort/allot/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// usageDimensions are what usage can be grouped by, in the web UI's order. All
// but the times are filters too.
var usageDimensions = []struct {
	name, key, label string
	filter           func(*allotv1.UsageReportRequest) *string
}{
	{"team", "flow_team_id", "TEAM", func(q *allotv1.UsageReportRequest) *string { return &q.FlowTeamId }},
	{"project", "flow_project_id", "PROJECT", func(q *allotv1.UsageReportRequest) *string { return &q.FlowProjectId }},
	{"board", "flow_instance_id", "BOARD", func(q *allotv1.UsageReportRequest) *string { return &q.FlowInstanceId }},
	{"work-item", "flow_work_item_id", "WORK ITEM", func(q *allotv1.UsageReportRequest) *string { return &q.FlowWorkItemId }},
	{"agent", "agent_id", "AGENT", func(q *allotv1.UsageReportRequest) *string { return &q.AgentId }},
	{"run", "flow_worker_run_id", "RUN", func(q *allotv1.UsageReportRequest) *string { return &q.FlowWorkerRunId }},
	{"runtime", "runtime", "RUNTIME", func(q *allotv1.UsageReportRequest) *string { return &q.Runtime }},
	{"provider", "provider", "PROVIDER", func(q *allotv1.UsageReportRequest) *string { return &q.Provider }},
	{"account", "account", "ACCOUNT", func(q *allotv1.UsageReportRequest) *string { return &q.Account }},
	{"model", "model", "MODEL", func(q *allotv1.UsageReportRequest) *string { return &q.Model }},
	{"day", "day", "DAY (UTC)", nil},
	{"hour", "hour", "HOUR (UTC)", nil},
}

// usageWindow are the flags that say which time a report is of.
type usageWindow struct{ span, day, start, end string }

func usageCommand() *cobra.Command {
	var window usageWindow
	var by string
	var allColumns bool
	var question allotv1.UsageReportRequest
	cmd := clientCommand("usage", "Report who used what", func(cmd *cobra.Command, c *client) ([]byte, string, error) {
		label := ""
		for _, d := range usageDimensions {
			if by == d.name || by == d.key {
				label = d.label
				question.GroupBy = allotv1.UsageGroupBy(allotv1.UsageGroupBy_value["USAGE_GROUP_BY_"+strings.ToUpper(d.key)])
			}
		}
		if label == "" {
			return nil, "", fmt.Errorf("--by is one of %s", dimensionNames())
		}
		if question.Account != "" && question.Provider == "" {
			return nil, "", errors.New("--account needs --provider")
		}
		start, end, err := window.times(time.Now())
		if err != nil {
			return nil, "", err
		}
		// The service takes a page's token only with the times of the page before.
		if question.PageToken != "" && window.day == "" && window.start == "" {
			return nil, "", errors.New("--page-token needs the --day, or the --start and --end, of the page before")
		}
		question.Start, question.End = timestamppb.New(start), timestamppb.New(end)
		query, err := usageQuery(&question)
		if err != nil {
			return nil, "", err
		}
		var answer allotv1.UsageReportResponse
		raw, err := c.get(cmd.Context(), "/v1/reports/usage", query, &answer)
		return raw, fmt.Sprintf("From %s to %s\n", query.Get("start"), query.Get("end")) + usageText(&answer, label, allColumns), err
	})
	flags := cmd.Flags()
	flags.StringVar(&window.span, "range", "7d", "time until now: 24h, 7d or 30d")
	flags.StringVar(&window.day, "day", "", "one day in UTC, as YYYY-MM-DD")
	flags.StringVar(&window.start, "start", "", "start of the time, as RFC 3339; needs --end")
	flags.StringVar(&window.end, "end", "", "end of the time, as RFC 3339; needs --start")
	cmd.MarkFlagsRequiredTogether("start", "end")
	cmd.MarkFlagsMutuallyExclusive("range", "day", "start")
	cmd.MarkFlagsMutuallyExclusive("range", "day", "end")
	flags.StringVar(&by, "by", "team", "what to group by: "+dimensionNames())
	for _, d := range usageDimensions {
		if d.filter != nil {
			usage := "only usage of this " + strings.ReplaceAll(d.name, "-", " ")
			if d.name == "account" {
				usage += "; needs --provider"
			}
			flags.StringVar(d.filter(&question), d.name, "", usage)
		}
	}
	flags.Int32Var(&question.PageSize, "page-size", 0, "most rows on a page (default: the service's)")
	flags.StringVar(&question.PageToken, "page-token", "", "next page token of the page before; needs the same times and filters")
	flags.BoolVar(&allColumns, "all-columns", false, "show every column")
	return cmd
}

func dimensionNames() string {
	names := make([]string, len(usageDimensions))
	for i, d := range usageDimensions {
		names[i] = d.name
	}
	return strings.Join(names, ", ")
}

func (w usageWindow) times(now time.Time) (start, end time.Time, err error) {
	const day = 24 * time.Hour
	switch {
	case w.day != "":
		if start, err = time.Parse(time.DateOnly, w.day); err != nil {
			return start, end, errors.New("--day is a day such as 2026-12-27")
		}
		return start, start.Add(day), nil
	case w.start != "" || w.end != "":
		if start, err = time.Parse(time.RFC3339, w.start); err != nil {
			return start, end, errors.New("--start is a time such as 2026-12-27T00:00:00Z")
		}
		if end, err = time.Parse(time.RFC3339, w.end); err != nil {
			return start, end, errors.New("--end is a time such as 2026-12-28T00:00:00Z")
		}
		if !end.After(start) {
			return start, end, errors.New("--end must be after --start")
		}
		return start, end, nil
	}
	long, ok := map[string]time.Duration{"24h": day, "7d": 7 * day, "30d": 30 * day}[w.span]
	if !ok {
		return start, end, errors.New("--range is one of 24h, 7d, 30d")
	}
	end = now.UTC().Truncate(time.Millisecond) // what the service counts in
	return end.Add(-long), end, nil
}

// usageQuery writes q as the query of a request: its fields by their Proto
// names, and as ProtoJSON has their values.
func usageQuery(q *allotv1.UsageReportRequest) (url.Values, error) {
	text, err := wire.Marshal(q)
	if err != nil {
		return nil, err
	}
	in := json.NewDecoder(strings.NewReader(string(text)))
	in.UseNumber()
	var fields map[string]any
	if err := in.Decode(&fields); err != nil {
		return nil, err
	}
	query := url.Values{}
	for name, value := range fields {
		query.Set(name, fmt.Sprint(value))
	}
	return query, nil
}

// usageColumns are in the web UI's order. Those that aren't brief are shown only
// with --all-columns.
var usageColumns = []struct {
	name  string
	brief bool
	of    func(*allotv1.UsageMetrics) string
}{
	{"TOTAL", true, func(m *allotv1.UsageMetrics) string { return count(m.Total) }},
	{"INPUT", true, func(m *allotv1.UsageMetrics) string { return count(m.Input) }},
	{"CACHED INPUT", false, func(m *allotv1.UsageMetrics) string { return count(m.CachedInput) }},
	{"CACHE WRITE 5M", false, func(m *allotv1.UsageMetrics) string { return count(m.CacheWrite_5M) }},
	{"CACHE WRITE 1H", false, func(m *allotv1.UsageMetrics) string { return count(m.CacheWrite_1H) }},
	{"OUTPUT", true, func(m *allotv1.UsageMetrics) string { return count(m.Output) }},
	{"REASONING", false, func(m *allotv1.UsageMetrics) string { return count(m.Reasoning) }},
	{"RESPONSES", false, func(m *allotv1.UsageMetrics) string { return count(m.ResponseCount) }},
	{"TURNS", true, turns},
	{"COST", true, func(m *allotv1.UsageMetrics) string { return costs(m.Costs) }},
}

func usageText(a *allotv1.UsageReportResponse, label string, allColumns bool) string {
	var b strings.Builder
	b.WriteString(ingestText(a) + "\n")
	totals := a.Totals
	if totals == nil {
		totals = &allotv1.UsageMetrics{}
	}
	fmt.Fprintf(&b, "Tokens: %s  Responses: %s  Turns: %s  Cost: %s\n\n",
		count(totals.Total), count(totals.ResponseCount), turns(totals), costs(totals.Costs))
	if len(a.Rows) == 0 {
		b.WriteString("No usage that you may see matches this.\n")
	} else {
		head := []string{label}
		for _, c := range usageColumns {
			if c.brief || allColumns {
				head = append(head, c.name)
			}
		}
		rows := [][]string{head}
		for _, r := range a.Rows {
			metrics := r.Metrics
			if metrics == nil {
				metrics = &allotv1.UsageMetrics{}
			}
			row := []string{keyText(r.Key)}
			for _, c := range usageColumns {
				if c.brief || allColumns {
					row = append(row, c.of(metrics))
				}
			}
			rows = append(rows, row)
		}
		b.WriteString(table(rows))
	}
	if a.NextPageToken != "" {
		b.WriteString("\nNext page token: " + clean(a.NextPageToken) + "\n")
	}
	return b.String()
}

// ingestText says whether the machines still send usage.
func ingestText(a *allotv1.UsageReportResponse) string {
	if a.LastSuccessfulIngestAt == nil {
		return "Freshness not known"
	}
	text := freshness(a.Freshness == allotv1.UsageFreshness_USAGE_FRESHNESS_FRESH) + ", last usage came in " +
		span(a.GeneratedAt.AsTime().Sub(a.LastSuccessfulIngestAt.AsTime())) + " ago"
	if a.Freshness == allotv1.UsageFreshness_USAGE_FRESHNESS_STALE {
		text += ". Recent usage may be missing."
	}
	return text
}

func turns(m *allotv1.UsageMetrics) string {
	if m.GetErrorTurnCount() > 0 {
		return count(m.TurnCount) + " (" + count(m.ErrorTurnCount) + " failed)"
	}
	return count(m.TurnCount)
}

// costs shows amounts in different currencies side by side; they are never added.
func costs(list []*allotv1.UsageCost) string {
	if len(list) == 0 {
		return unknown
	}
	parts := make([]string, len(list))
	for i, c := range list {
		parts[i] = strconv.FormatFloat(float64(c.GetMicros())/1e6, 'f', 2, 64) + " " + c.Currency
	}
	return clean(strings.Join(parts, " + "))
}

func keyText(k *allotv1.UsageReportKey) string {
	switch v := k.GetValue().(type) {
	case *allotv1.UsageReportKey_FlowTeamId:
		return v.FlowTeamId
	case *allotv1.UsageReportKey_FlowProjectId:
		return v.FlowProjectId
	case *allotv1.UsageReportKey_FlowInstanceId:
		return v.FlowInstanceId
	case *allotv1.UsageReportKey_FlowWorkItemId:
		return v.FlowWorkItemId
	case *allotv1.UsageReportKey_FlowWorkerRunId:
		return v.FlowWorkerRunId
	case *allotv1.UsageReportKey_AgentId:
		return v.AgentId
	case *allotv1.UsageReportKey_Runtime:
		return v.Runtime
	case *allotv1.UsageReportKey_Provider:
		return v.Provider
	case *allotv1.UsageReportKey_Account:
		return v.Account.GetProvider() + " / " + v.Account.GetAccount()
	case *allotv1.UsageReportKey_Model:
		return v.Model
	case *allotv1.UsageReportKey_HourStart:
		return v.HourStart.AsTime().Format("2006-01-02 15:04")
	case *allotv1.UsageReportKey_DayStart:
		return v.DayStart.AsTime().Format(time.DateOnly)
	}
	return "Unattributed"
}
