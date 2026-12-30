// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/dustin/go-humanize"
)

// unknown is shown for what isn't known, which is never the same as 0.
const unknown = "—"

// clean makes a name from the service safe to show in a terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return unicode.ReplacementChar
		}
		return r
	}, s)
}

// table aligns rows, the first of which has the headings.
func table(rows [][]string) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, cell := range row {
			cells[i] = clean(cell)
		}
		_, _ = fmt.Fprintln(w, strings.Join(cells, "\t")) // a Builder takes everything
	}
	_ = w.Flush()
	lines := strings.Split(b.String(), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.Join(lines, "\n")
}

func count(n *int64) string {
	if n == nil {
		return unknown
	}
	return humanize.Comma(*n)
}

func percent(v *float64) string {
	if v == nil {
		return unknown
	}
	return strconv.FormatFloat(math.Round(*v*100)/100, 'f', -1, 64) + "%"
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func freshness(fresh bool) string {
	if fresh {
		return "fresh"
	}
	return "stale"
}

// span is a duration in its largest unit, as the web UI shows it: "5 min".
func span(d time.Duration) string {
	minutes := int64(d.Abs() / time.Minute)
	switch hours := minutes / 60; {
	case minutes < 1:
		return "less than a minute"
	case hours < 1:
		return fmt.Sprintf("%d min", minutes)
	case hours < 48:
		return fmt.Sprintf("%d h", hours)
	default:
		return fmt.Sprintf("%d days", hours/24)
	}
}

func millis(ms int64) time.Duration { return time.Duration(ms) * time.Millisecond }

// instant shows a time in milliseconds, which may be unknown.
func instant(ms *int64) string {
	if ms == nil || *ms <= 0 {
		return unknown
	}
	return time.UnixMilli(*ms).UTC().Format(time.RFC3339)
}

// textOr shows a text that may be unknown.
func textOr(s string) string {
	if s == "" {
		return unknown
	}
	return s
}
