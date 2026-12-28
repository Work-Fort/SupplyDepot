// SPDX-License-Identifier: Apache-2.0

package domain

import "testing"

func TestPushLimitsIsPrivileged(t *testing.T) {
	for _, name := range []string{"allot:limits:push", "limits:push"} {
		if info, ok := FindCapability(name); !ok || info.Name != CapPushLimits || !info.Privileged || len(info.Implies) != 0 {
			t.Errorf("%s: %+v", name, info)
		}
	}
	for grant, want := range map[string]bool{"allot:limits:push": true, "*": true, "allot:*:push": false, "usage:push": false, "policy:operate": false} {
		if got := gives(grant, CapPushLimits); got != want {
			t.Errorf("%s gives it: %v", grant, got)
		}
	}
}
