// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"slices"
	"testing"
)

func TestPushLimitsIsPrivileged(t *testing.T) {
	for _, name := range []string{"allot:limits:push", "limits:push"} {
		if info, ok := FindCapability(name); !ok || info.Name != CapPushLimits || !info.Privileged || len(info.Implies) != 0 {
			t.Errorf("%s: %+v", name, info)
		}
	}
	for grant, want := range map[string]bool{"allot:limits:push": true, "*": true, "allot:*:push": false, "usage:push": false, "policy:operate": true, "policy:admin": true, "policy:read": false} {
		if got := gives(grant, CapPushLimits); got != want {
			t.Errorf("%s gives it: %v", grant, got)
		}
	}
}

// TestAdminTierAuthorizesAllNonSuperAdminCapabilities: policy:operate is enough
// for everything but policy:admin, also for a capability that nobody listed.
func TestAdminTierAuthorizesAllNonSuperAdminCapabilities(t *testing.T) {
	const future = Capability("allot:future:action")
	if _, ok := FindCapability(string(future)); ok {
		t.Fatalf("%s is no longer unknown", future)
	}
	all := []Capability{future}
	for _, info := range Capabilities() {
		all = append(all, info.Name)
	}
	if !slices.Contains(all, CapPolicyAdmin) || !slices.Contains(all, CapPolicyOperate) {
		t.Fatalf("the admin tiers aren't listed: %v", all)
	}
	who := Principal{Type: PrincipalMTLS, Name: "someone"}
	may := func(grant string, c Capability) bool {
		b := NewRulebook(Policy{Rules: []PolicyRule{{Principals: []string{"someone"}, Capabilities: []string{grant}}}}, nil, nil)
		allowed := b.Decide(who, c).Allowed
		if listed := len(b.WhoMay(c)) == 1; listed != allowed {
			t.Errorf("%s, %s: allowed %v, listed %v", grant, c, allowed, listed)
		}
		return allowed
	}
	for _, grant := range []string{"policy:operate", "allot:policy:operate", "*:policy:operate"} {
		for _, c := range all {
			if got := may(grant, c); got != (c != CapPolicyAdmin) {
				t.Errorf("%s gives %s: %v", grant, c, got)
			}
		}
		if grantsPolicyAdmin(grant) {
			t.Errorf("%s makes a policy admin", grant)
		}
	}
	for _, grant := range []string{"policy:admin", "allot:policy:admin", "*:policy:admin", "*"} {
		for _, c := range all {
			if !may(grant, c) {
				t.Errorf("%s doesn't give %s", grant, c)
			}
		}
		if !grantsPolicyAdmin(grant) {
			t.Errorf("%s makes no policy admin", grant)
		}
	}
	// Nothing else gives what it doesn't name, and no wildcard an admin tier.
	for _, grant := range []string{"usage:read", "policy:read", "allot:*:action", "allot:*:operate", "allot:*:admin"} {
		for _, c := range []Capability{future, CapPolicyOperate, CapPolicyAdmin} {
			if may(grant, c) {
				t.Errorf("%s gives %s", grant, c)
			}
		}
	}
}
