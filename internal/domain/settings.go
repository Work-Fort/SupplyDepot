// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"bytes"
	"encoding/json"
	"strings"
)

// plainJSON blanks out comments and trailing commas. What it can't make sense
// of stays, for the JSON reader to refuse.
func plainJSON(text string) []byte {
	out := []byte(text)
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			if out[i] != '\n' {
				out[i] = ' '
			}
		}
	}
	comma, last := -1, byte(0) // the last comma after a value; the last character that counts
	for i := 0; i < len(text); {
		rest := text[i:]
		end := 0
		if strings.HasPrefix(rest, "//") {
			if end = strings.IndexByte(rest, '\n'); end < 0 {
				end = len(rest)
			}
		} else if strings.HasPrefix(rest, "/*") {
			end = max(0, strings.Index(rest[2:], "*/")+4)
			if end == 3 {
				end = 0 // it never closes
			}
		}
		if end > 0 {
			blank(i, i+end)
			i += end
			continue
		}
		c := text[i]
		i++
		switch c {
		case ' ', '\t', '\r', '\n':
			continue
		case '}', ']':
			if comma >= 0 {
				blank(comma, comma+1)
			}
		case '"':
			for i < len(text) && text[i] != '"' {
				if text[i] == '\\' {
					i++
				}
				i++
			}
			i++
		}
		if comma = -1; c == ',' && last != 0 && !strings.ContainsRune("[{,:", rune(last)) {
			comma = i - 1
		}
		last = c
	}
	return out
}

// ParseAliases reads the accounts' names in the fleet. Entries that aren't
// names are left out.
func ParseAliases(text string) Aliases {
	var doc map[string]any
	if json.Unmarshal([]byte(text), &doc) != nil {
		return nil
	}
	aliases := Aliases{}
	for from, to := range doc {
		if name, _ := to.(string); name != "" {
			aliases[from] = name
		}
	}
	return aliases
}

// ParseTokenCaps reads the caps of the token provider's accounts, by their
// names in the fleet. A document that isn't valid sets none.
func ParseTokenCaps(text string) map[string]TokenCap {
	if text == "" || len(text) > maxPolicyBytes {
		return nil
	}
	var doc map[string][]struct {
		Account string           `json:"account"`
		Windows map[string]int64 `json:"windows"`
	}
	in := json.NewDecoder(bytes.NewReader(plainJSON(text)))
	in.DisallowUnknownFields()
	if in.Decode(&doc) != nil || len(doc) != 1 || len(doc[TokenProvider]) > maxPolicyEntries {
		return nil
	}
	caps := map[string]TokenCap{}
	for _, entry := range doc[TokenProvider] {
		if len(entry.Windows) == 0 {
			return nil
		}
		for window, tokens := range entry.Windows {
			if (window != "5h" && window != "7d") || tokens <= 0 {
				return nil
			}
		}
		if _, twice := caps[entry.Account]; twice || strings.TrimSpace(entry.Account) == "" {
			return nil
		}
		caps[entry.Account] = TokenCap{InShort: entry.Windows["5h"], InLong: entry.Windows["7d"]}
	}
	return caps
}
