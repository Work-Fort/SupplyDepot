// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"strings"
	"testing"
)

func TestTokenCaps(t *testing.T) {
	const good = `{"openai-chatgpt": [{"account": "kim", "windows": {"5h": 100}}]} // caps`
	if caps := ParseTokenCaps(good); len(caps) != 1 || caps["kim"] != (TokenCap{InShort: 100}) {
		t.Errorf("caps: %v", caps)
	}
	for _, text := range []string{"", "{", `{"claude": []}`, `{"openai-chatgpt": [{"account": "kim", "windows": {}}]}`,
		strings.Replace(good, "100", "0", 1), strings.Replace(good, "100", "1.5", 1), strings.Replace(good, "5h", "6h", 1)} {
		if caps := ParseTokenCaps(text); len(caps) != 0 {
			t.Errorf("%s: %v", text, caps)
		}
	}
}
