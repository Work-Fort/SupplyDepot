// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	allotv1 "github.com/Work-Fort/Proto/gen/go/workfort/allot/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/spf13/cobra"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// ask asks the service, and returns its answer as JSON and as text.
type ask func(cmd *cobra.Command, c *client) (raw []byte, text string, err error)

// clientCommands are the commands that ask a running service.
func clientCommands() []*cobra.Command {
	return []*cobra.Command{healthCommand(), poolsCommand(), usageCommand(), statusCommand(), budgetCommand(), selectCommand()}
}

func clientCommand(use, short string, do ask) *cobra.Command {
	cmd := &cobra.Command{Use: use, Short: short, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		c, err := newClient(cmd)
		if err != nil {
			return err
		}
		raw, text, err := do(cmd, c)
		if err != nil {
			return err
		}
		if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
			text = string(bytes.TrimSpace(raw)) + "\n"
		}
		_, err = io.WriteString(cmd.OutOrStdout(), text)
		return err
	}}
	addConnectionFlags(cmd)
	return cmd
}

func healthCommand() *cobra.Command {
	return clientCommand("health", "Check that Supply Depot is up", func(cmd *cobra.Command, c *client) ([]byte, string, error) {
		var answer allotv1.HubHealthResponse
		raw, err := c.get(cmd.Context(), "/v1/health", nil, &answer)
		if err == nil && !answer.Ok {
			err = errors.New("supply depot is not healthy")
		}
		return raw, "ok\n", err
	})
}

func poolsCommand() *cobra.Command {
	var search, provider string
	cmd := clientCommand("pools", "Show what is left in each account", func(cmd *cobra.Command, c *client) ([]byte, string, error) {
		var answer allotv1.ListPoolsResponse
		raw, err := c.get(cmd.Context(), "/v1/pools", nil, &answer)
		if err != nil {
			return nil, "", err
		}
		words := strings.Fields(strings.ToLower(search))
		found := func(p *allotv1.QuotaPool) bool {
			name := strings.ToLower(p.Provider + " " + p.Account)
			return ofProvider(p, provider) && !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(name, w) })
		}
		raw, err = filterPools(raw, found)
		return raw, poolsText(&answer, found), err
	})
	cmd.Flags().StringVar(&search, "search", "", "only accounts whose provider and name have all these words")
	cmd.Flags().StringVar(&provider, "provider", "", "only accounts of this provider")
	return cmd
}

// ofProvider reports whether p is of provider, which may be an alias, or "" for
// any.
func ofProvider(p *allotv1.QuotaPool, provider string) bool {
	return provider == "" || p.Provider == domain.CanonicalProvider(provider)
}

// filterPools leaves out pools of the answer raw, and nothing else of it.
func filterPools(raw []byte, found func(*allotv1.QuotaPool) bool) ([]byte, error) {
	var answer map[string]json.RawMessage
	if err := json.Unmarshal(raw, &answer); err != nil {
		return nil, err
	}
	var pools []json.RawMessage
	if err := json.Unmarshal(answer["pools"], &pools); err != nil {
		return nil, err
	}
	kept := []json.RawMessage{}
	for _, text := range pools {
		var p allotv1.QuotaPool
		if err := wire.Unmarshal(text, &p); err != nil {
			return nil, err
		}
		if found(&p) {
			kept = append(kept, text)
		}
	}
	if len(kept) == len(pools) {
		return raw, nil
	}
	var err error
	if answer["pools"], err = json.Marshal(kept); err != nil {
		return nil, err
	}
	return json.Marshal(answer)
}

func poolsText(a *allotv1.ListPoolsResponse, found func(*allotv1.QuotaPool) bool) string {
	if len(a.Pools) == 0 {
		return "No account has reported its quota yet.\n"
	}
	rows := [][]string{{"ACCOUNT", "PROVIDER", "HEADROOM", "TIGHTEST WINDOW", "FRESHNESS", "FLAGS"}}
	for _, p := range a.Pools {
		if !found(p) {
			continue
		}
		var flags []string
		if a.Recommended != nil && p.Id == *a.Recommended {
			flags = append(flags, "recommended")
		}
		rows = append(rows, []string{p.Account, p.Provider, percent(p.Headroom), tightest(p),
			freshness(p.Fresh) + ", read " + span(millis(p.AgeSeconds*1000)) + " ago",
			strings.Join(append(flags, poolFlags(p, a.At)...), ", ")})
	}
	text := ""
	if len(rows) > 1 {
		text = table(rows) + "\n"
	}
	return text + fmt.Sprintf("%d of %d pools\n", len(rows)-1, len(a.Pools))
}

func tightest(p *allotv1.QuotaPool) string {
	for _, w := range p.Windows {
		if w.Window == p.Tightest {
			return textOr(cmp.Or(w.Label, w.Window))
		}
	}
	return textOr(p.Tightest)
}

func poolFlags(p *allotv1.QuotaPool, now int64) (flags []string) {
	if p.Limited {
		limit := "limit reached"
		if p.GetRetryAt() > now {
			limit += " (" + span(millis(p.GetRetryAt()-now)) + " left)"
		}
		flags = append(flags, limit)
	}
	if slices.ContainsFunc(p.Windows, func(w *allotv1.QuotaWindow) bool { return w.Estimated }) {
		flags = append(flags, "estimated")
	}
	return flags
}

// accountFlags name one account.
func accountFlags(cmd *cobra.Command, query url.Values) {
	for name, usage := range map[string]string{"provider": "provider of the account", "account": "name of the account"} {
		cmd.Flags().Var(queryFlag{query, name}, name, usage+" (required)")
		_ = cmd.MarkFlagRequired(name) // the flag is there
	}
}

// queryFlag is a flag that becomes a query parameter when it is given.
type queryFlag struct {
	query url.Values
	name  string
}

func (f queryFlag) String() string {
	if f.query == nil { // pflag asks a zero one for its default
		return ""
	}
	return f.query.Get(f.name)
}
func (f queryFlag) Set(s string) error { f.query.Set(f.name, s); return nil }
func (queryFlag) Type() string         { return "string" }

func statusCommand() *cobra.Command {
	query := url.Values{}
	cmd := clientCommand("status", "Show an account's use by window and project", func(cmd *cobra.Command, c *client) ([]byte, string, error) {
		var answer allotv1.AccountReport
		raw, err := c.get(cmd.Context(), "/v1/status", query, &answer)
		return raw, statusText(&answer), err
	})
	accountFlags(cmd, query)
	return cmd
}

func statusText(a *allotv1.AccountReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s / %s\n", clean(a.Provider), clean(a.GetAccount().GetId()))
	windows := [][]string{{"WINDOW", "USED", "RESETS", "RESERVE", "RESERVE STATE"}}
	for _, w := range a.Windows {
		if r := a.WindowReports[w.Id]; r != nil && w.Listed {
			windows = append(windows, []string{cmp.Or(w.Label, w.Id), percent(r.Percent), textOr(r.ResetsAt), percent(r.Reserve), textOr(r.ReserveState)})
		}
	}
	if len(windows) > 1 {
		b.WriteString("\n" + table(windows))
	}
	if p := a.Pool; p != nil { // a plan that reports no percentages
		pool := [][]string{{"WINDOW", "USED", "TOKENS", "RESETS"}}
		for _, w := range p.Windows {
			pool = append(pool, []string{cmp.Or(w.Label, w.Window), percent(w.Percent), count(w.Tokens), instant(w.ResetsAt)})
		}
		b.WriteString("\n" + table(pool))
		if flags := poolFlags(p, p.UpdatedAt+p.AgeSeconds*1000); len(flags) > 0 {
			b.WriteString(strings.Join(flags, ", ") + "\n")
		}
	}
	projects := [][]string{{"PROJECT", "STATE", "LAST ACTIVE", "TOTAL TOKENS"}}
	for _, p := range a.Projects {
		var total *int64
		if p.AllTime != nil {
			total = &p.AllTime.Total
		}
		projects = append(projects, []string{cmp.Or(p.Name, p.Path), textOr(p.State), textOr(p.LastActive), count(total)})
	}
	if len(projects) > 1 {
		b.WriteString("\n" + table(projects))
	}
	machines := [][]string{{"MACHINE", "LAST PUSH"}}
	for _, m := range a.Machines {
		machines = append(machines, []string{m.Name, textOr(m.LastPush)})
	}
	if len(machines) > 1 {
		b.WriteString("\n" + table(machines))
	}
	return b.String()
}

func budgetCommand() *cobra.Command {
	query := url.Values{}
	cmd := clientCommand("budget", "Say whether work may start on an account", func(cmd *cobra.Command, c *client) ([]byte, string, error) {
		var a allotv1.CheckBudgetResponse
		raw, err := c.get(cmd.Context(), "/v1/budget", query, &a)
		if err != nil {
			return nil, "", err
		}
		return raw, fmt.Sprintf("%s / %s\n", clean(a.Provider), clean(a.Account)) + table([][]string{
			{"May start:", yesNo(a.Allow)}, {"Verdict:", a.Verdict}, {"Project:", textOr(a.Project)}, {"Priority:", a.Priority},
			{"Readings:", freshness(a.Fresh)}, {"Resets:", instant(a.ResetsAt)}, {"Reason:", a.Reason}}), nil
	})
	accountFlags(cmd, query)
	cmd.Flags().Var(queryFlag{query, "project"}, "project", "project that the work is for")
	cmd.Flags().Var(queryFlag{query, "priority"}, "priority", "low, normal, high or critical")
	cmd.Flags().Var(queryFlag{query, "group"}, "group", "quota group")
	return cmd
}

func selectCommand() *cobra.Command {
	var provider string
	var exclude []string
	var question allotv1.SelectAccountRequest
	cmd := clientCommand("select", "Choose the account that work should start on", func(cmd *cobra.Command, c *client) ([]byte, string, error) {
		// The service chooses among candidates, which are the accounts it knows.
		var pools allotv1.ListPoolsResponse
		if _, err := c.get(cmd.Context(), "/v1/pools", nil, &pools); err != nil {
			return nil, "", err
		}
		question.Candidates = nil
		for _, p := range pools.Pools {
			if ofProvider(p, provider) && !slices.Contains(exclude, p.Account) && !slices.Contains(exclude, p.Provider+"/"+p.Account) {
				question.Candidates = append(question.Candidates,
					&allotv1.SelectCandidate{Id: p.Id, Allot: &allotv1.QuotaAccount{Provider: p.Provider, Account: p.Account}})
			}
		}
		if len(question.Candidates) == 0 {
			return nil, "", errors.New("no account to choose from")
		}
		body, err := wire.Marshal(&question)
		if err != nil {
			return nil, "", err
		}
		var answer allotv1.SelectAccountResponse
		raw, err := c.do(cmd.Context(), http.MethodPost, "/v1/select", nil, body, &answer)
		return raw, selectText(&answer), err
	})
	flags := cmd.Flags()
	flags.StringVar(&provider, "provider", "", "only accounts of this provider")
	flags.StringArrayVar(&exclude, "exclude", nil, "account to leave out, as ACCOUNT or PROVIDER/ACCOUNT; can be repeated")
	flags.StringVar(&question.Project, "project", "", "project that the work is for")
	flags.StringVar(&question.Priority, "priority", "", "low, normal, high or critical")
	flags.StringVar(&question.Strategy, "strategy", "", "drain_soonest_reset, sequential or balance")
	return cmd
}

func selectText(a *allotv1.SelectAccountResponse) string {
	chosen := "none"
	if s := a.Selected; s != nil {
		chosen = clean(s.Provider) + " / " + clean(s.Account)
	}
	rows := [][]string{{"ACCOUNT", "PROVIDER", "MAY START", "HEADROOM", "VERDICT", "READINGS", "RESETS"}}
	for _, r := range a.Ranked {
		rows = append(rows, []string{r.Account, r.Provider, yesNo(r.Allow), percent(r.Headroom), r.Verdict, freshness(r.Fresh), instant(r.ResetsAt)})
	}
	return fmt.Sprintf("Selected: %s\nReason: %s\n\n%s", chosen, clean(a.Reason), table(rows))
}
