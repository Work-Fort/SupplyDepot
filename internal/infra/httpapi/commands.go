// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

const (
	commandsPath      = "/v1/commands"
	quotasCommandPath = commandsPath + "/quotas"

	// maxCommandAnswer is how much JSON readers of a SlashCommandAnswer take.
	maxCommandAnswer = 32 << 10
	// maxCommandText is how many characters of a name are shown.
	maxCommandText = 120
)

// The tones of a SlashCommandMeter.
const (
	toneNeutral = "neutral"
	toneSuccess = "success"
	toneWarning = "warning"
	toneDanger  = "danger"
)

// commandRoutes adds the slash commands that Scope offers. Any caller may see
// which there are.
func (a *API) commandRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+commandsPath, a.answer(a.commands))
	mux.HandleFunc("GET "+quotasCommandPath, a.may(a.quotasCommand, domain.CapPools))
}

func (a *API) commands(w http.ResponseWriter, _ *http.Request) (fields, error) {
	body, err := commandJSON(&commonv1.SlashCommandManifest{Version: 1, Commands: []*commonv1.SlashCommand{{
		Name:        "quotas",
		Description: "See how much of each account is used",
		Usage:       "/quotas",
		RequiresArg: false,
		Shareable:   proto.Bool(true),
		Action:      &commonv1.SlashCommandAction{Kind: "markdown", Endpoint: quotasCommandPath, Title: "AI Usage"},
	}}})
	if err != nil {
		return nil, err
	}
	send(w, http.StatusOK, "no-cache", body)
	return nil, nil
}

func (a *API) quotasCommand(w http.ResponseWriter, r *http.Request) (fields, error) {
	answer, err := a.Hub.Pools(r.Context())
	if err != nil {
		return nil, err
	}
	body, err := quotasJSON(answer)
	if err != nil {
		return nil, err
	}
	send(w, http.StatusOK, "no-store", body)
	return nil, nil
}

// commandJSON leaves out what is empty: an action has either a body or an
// endpoint, so an empty body next to an endpoint could be taken for both.
func commandJSON(m proto.Message) ([]byte, error) {
	body, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("encode a command: %w", err)
	}
	var compact bytes.Buffer // protojson varies its whitespace on purpose
	if err := json.Compact(&compact, body); err != nil {
		return nil, fmt.Errorf("encode a command: %w", err)
	}
	return compact.Bytes(), nil
}

// quotasJSON is the answer to /quotas with as many pools as fit.
func quotasJSON(a *app.PoolsAnswer) ([]byte, error) {
	var failed error
	encode := func(shown int) []byte {
		body, err := commandJSON(quotasAnswer(a, shown))
		if err != nil {
			failed = err
		}
		return body
	}
	body := encode(len(a.Pools))
	if len(body) > maxCommandAnswer {
		// Without any pool it always fits.
		tooMany := 1 + sort.Search(len(a.Pools)-1, func(i int) bool { return len(encode(i+1)) > maxCommandAnswer })
		body = encode(tooMany - 1)
	}
	return body, failed
}

// quotasAnswer shows the first pools, as Markdown and as meters.
func quotasAnswer(a *app.PoolsAnswer, shown int) *commonv1.SlashCommandAnswer {
	answer := &commonv1.SlashCommandAnswer{Title: "AI Usage", Shareable: proto.Bool(true)}
	if len(a.Pools) == 0 {
		answer.Body = proto.String("No account has reported its quota yet.")
		return answer
	}
	var body strings.Builder
	var groups []*commonv1.SlashCommandGroup
	if shown > 0 {
		body.WriteString("| Account | Left | Window | Used | Pace | Resets |\n|---|---|---|---|---|---|\n")
	}
	for i := range a.Pools[:shown] {
		p := &a.Pools[i]
		writePool(&body, p, a.At)
		groups = append(groups, poolGroup(p, a.At))
	}
	if hidden := len(a.Pools) - shown; hidden > 0 {
		noun := "accounts"
		if hidden == 1 {
			noun = "account"
		}
		fmt.Fprintf(&body, "\n%d more %s not shown here. Open AI Usage to see them all.\n", hidden, noun)
	}
	answer.Body = proto.String(strings.TrimSpace(body.String()))
	if len(groups) > 0 { // readers ignore a summary without groups
		answer.Summary = &commonv1.SlashCommandSummary{Groups: groups, ObservedAt: timestamppb.New(time.UnixMilli(a.At)), Route: "/"}
	}
	return answer
}

// writePool writes a pool's rows, one for each window.
func writePool(out *strings.Builder, p *domain.Pool, now int64) {
	left := "unknown"
	if p.HeadroomKnown() {
		left = percentText(p.Headroom)
	}
	if note := poolNote(p); note != "" {
		left += " (" + note + ")"
	}
	account := markdownText(p.Account) + " (" + markdownText(p.Provider) + ")"
	if len(p.Windows) == 0 {
		fmt.Fprintf(out, "| %s | %s | — | — | — | — |\n", account, left)
	}
	for _, w := range p.Windows {
		pace, resets := paceText(w), resetText(w, now)
		if pace == "" {
			pace = "—"
		}
		if resets == "" {
			resets = "—"
		}
		fmt.Fprintf(out, "| %s | %s | %s | %s | %s | %s |\n", account, left, markdownText(windowLabel(w)), usedText(w), pace, resets)
		account, left = "", "" // said once
	}
}

func poolGroup(p *domain.Pool, now int64) *commonv1.SlashCommandGroup {
	g := &commonv1.SlashCommandGroup{Title: plainText(p.Account), Subtitle: plainText(p.Provider), Stale: !p.Fresh}
	if note := poolNote(p); note != "" {
		g.Subtitle += " · " + note
	}
	for _, w := range p.Windows {
		m := &commonv1.SlashCommandMeter{Label: plainText(windowLabel(w)), Detail: usedText(w), Tone: windowTone(p, w),
			State: windowState(p, w), TargetHint: targetHint(w)}
		if w.PercentKnown() {
			m.Percent = barPercent(w.Percent)
		}
		if w.PacePercent != nil {
			m.TargetPercent = barPercent(*w.PacePercent)
		}
		if w.ResetsAt > now {
			m.ResetsAt = timestamppb.New(time.UnixMilli(w.ResetsAt))
		} else if w.ResetsAt > 0 {
			m.Detail += ", " + resetText(w, now)
		}
		g.Meters = append(g.Meters, m)
	}
	return g
}

// poolNote says what is special about a pool, or "".
func poolNote(p *domain.Pool) string {
	switch {
	case p.Limited && p.RetryAt > 0:
		return "limit reached until " + iso(p.RetryAt)
	case p.Limited:
		return "limit reached"
	case !p.Fresh:
		return "stale, last read " + iso(p.UpdatedAt)
	}
	return ""
}

// windowTone goes by the pace. Without one it goes by the level, as the web UI
// does.
func windowTone(p *domain.Pool, w domain.PoolWindow) string {
	switch {
	case p.Limited:
		return toneDanger
	case !w.PercentKnown():
		return toneNeutral
	case w.PacePercent == nil && w.Percent >= 90:
		return toneDanger
	case w.PacePercent == nil && w.Percent >= 70:
		return toneWarning
	}
	switch w.Pace {
	case domain.PaceCritical:
		return toneDanger
	case domain.PaceOver:
		return toneWarning
	case domain.PaceIdle, domain.PaceOn, domain.PaceUnder:
	}
	return toneSuccess
}

// windowState is a short label for how a window is doing, or "" when its pace
// isn't known.
func windowState(p *domain.Pool, w domain.PoolWindow) string {
	if p.Limited || (w.PercentKnown() && w.Percent >= 100) {
		return "Limit reached"
	}
	switch w.Pace {
	case domain.PaceOver, domain.PaceCritical:
		return "Over pace"
	case domain.PaceUnder:
		return "Under pace"
	case domain.PaceOn:
		return "On pace"
	case domain.PaceIdle:
	}
	return ""
}

func windowLabel(w domain.PoolWindow) string {
	if w.Label == "" {
		return w.Window
	}
	return w.Label
}

func usedText(w domain.PoolWindow) string {
	switch {
	case w.PercentKnown() && w.Estimated:
		return percentText(w.Percent) + " used (estimated)"
	case w.PercentKnown():
		return percentText(w.Percent) + " used"
	}
	return tokensText(*w.Tokens) + " tokens used"
}

// paceText compares the use with the time gone, or is "" when that isn't known.
// A used up window is over pace however close the two are, so it is never
// called on pace: a gap too small to count is left out.
func paceText(w domain.PoolWindow) string {
	if w.PaceDelta == nil {
		return ""
	}
	over := w.Pace == domain.PaceOver || w.Pace == domain.PaceCritical
	gap := math.Round(math.Abs(*w.PaceDelta))
	points := strconv.FormatFloat(gap, 'f', -1, 64) + " points"
	if gap == 1 {
		points = "1 point"
	}
	switch {
	case *w.PaceDelta > 5, over && *w.PaceDelta > 0 && gap > 0:
		return points + " over pace"
	case *w.PaceDelta < -5:
		return points + " under pace"
	case over:
		return ""
	}
	return "on pace"
}

// targetHint is paceText on its own, so it starts with a capital.
func targetHint(w domain.PoolWindow) string {
	if pace := paceText(w); pace != "on pace" {
		return pace
	}
	return "On pace"
}

func resetText(w domain.PoolWindow, now int64) string {
	if w.ResetsAt > 0 && w.ResetsAt <= now {
		return "has reset since"
	}
	return iso(w.ResetsAt)
}

// percentText rounds to tenths, but never up to 100% or down to 0%.
func percentText(v float64) string {
	rounded := math.Round(v*10) / 10
	switch {
	case v > 0 && rounded == 0:
		return "<0.1%"
	case v < 100 && rounded == 100:
		return ">99.9%"
	}
	return strconv.FormatFloat(rounded, 'f', -1, 64) + "%"
}

func tokensText(n int64) string {
	for _, unit := range []struct {
		size int64
		name string
	}{{1e9, "B"}, {1e6, "M"}, {1e4, "k"}} {
		if n >= unit.size {
			size := float64(unit.size)
			if unit.name == "k" {
				size = 1e3
			}
			return strconv.FormatFloat(math.Floor(float64(n)/size*10)/10, 'f', -1, 64) + unit.name
		}
	}
	return strconv.FormatInt(n, 10)
}

// barPercent is a finite percentage from 0 to 100, or nil. One that isn't
// makes readers ignore the whole summary.
func barPercent(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	v = math.Round(min(max(v, 0), 100)*100) / 100
	return &v
}

// plainText is a name on one line, cut when it is very long.
func plainText(s string) string {
	runes := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD")))
	if len(runes) > maxCommandText {
		runes = append(runes[:maxCommandText-1], '…')
	}
	return string(runes)
}

var markdownEscapes = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`,
	"<", `\<`, ">", `\>`, "|", `\|`, "~", `\~`, "#", `\#`, "&", `\&`)

// markdownText is plainText for a cell of a table.
func markdownText(s string) string { return markdownEscapes.Replace(plainText(s)) }
