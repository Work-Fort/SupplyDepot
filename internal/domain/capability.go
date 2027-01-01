// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"slices"
	"strings"
)

// PolicyService is the first part of every capability's name. It is that of
// workfort.allot.v1, the contract this service answers.
const PolicyService = "allot"

// Capability is something that a caller may do, by its full name.
type Capability string

// The capabilities. Readings set every pool's headroom, so pushing them needs
// more trust than pushing usage.
const (
	CapPush         Capability = "allot:usage:push"
	CapPushReadings Capability = "allot:readings:push"
	// CapPushLimits is for limits that are believed without proof that the
	// sender uses the account, so it holds back any account.
	CapPushLimits Capability = "allot:limits:push"
	CapPools      Capability = "allot:pools:read"
	CapRead       Capability = "allot:usage:read"
	// CapReports is for one's own teams only; CapRead is for everyone's usage.
	CapReports    Capability = "allot:reports:read"
	CapPolicyRead Capability = "allot:policy:read"
	// CapPolicyOperate is the delegated admin's: every capability but
	// CapPolicyAdmin, those added later included.
	CapPolicyOperate Capability = "allot:policy:operate"
	// CapPolicyAdmin is every capability. Only its holders may grant, change or
	// revoke it.
	CapPolicyAdmin Capability = "allot:policy:admin"
)

// CapabilityInfo describes a capability to whoever edits the policy.
type CapabilityInfo struct {
	Name        Capability
	Aliases     []string // older names, still accepted in rules
	Label       string
	Description string
	Category    string
	// Privileged ones have to be granted by name or by "*": other wildcards
	// leave them out, an access key never has them, and a hub's "*" doesn't
	// become them. Who edits the policy sees them marked.
	Privileged bool
	// Implies are what its holders may do besides. The admin tiers don't list
	// theirs: see gives.
	Implies []Capability
}

// Capabilities lists every capability that the service checks.
func Capabilities() []CapabilityInfo { return slices.Clone(capabilities) }

var capabilities = []CapabilityInfo{
	{Name: CapPush, Aliases: []string{"usage:push"}, Label: "Push usage", Category: "Usage",
		Description: "Send a machine's responses and limits. A certificate pushes only as its own machine."},
	{Name: CapPushReadings, Aliases: []string{"readings:push"}, Label: "Push plan readings", Category: "Usage",
		Description: "Send the percentages that providers report. They set every account's headroom, and so where work goes."},
	{Name: CapPushLimits, Aliases: []string{"limits:push"}, Label: "Push trusted limits", Category: "Usage", Privileged: true,
		Description: "Hold any account until a given time, without having used it. For orchestrators; it allows no usage or readings."},
	{Name: CapPools, Aliases: []string{"pools:read"}, Label: "See the pools", Category: "Usage",
		Description: "See how much is left in each account."},
	{Name: CapRead, Aliases: []string{"usage:read"}, Label: "Read usage and budgets", Category: "Usage", Implies: []Capability{CapPools, CapReports},
		Description: "Read everyone's usage reports, ask for budgets and select accounts. Includes seeing the pools."},
	{Name: CapReports, Aliases: []string{"reports:read"}, Label: "Read own usage reports", Category: "Usage",
		Description: "Read the usage reports of one's own Hive teams, and an agent its own."},
	{Name: CapPolicyRead, Aliases: []string{"policy:read"}, Label: "Read the policy", Category: "Policy", Privileged: true,
		Description: "See who may do what, and every earlier version of it."},
	{Name: CapPolicyOperate, Aliases: []string{"policy:operate"}, Label: "Manage the policy", Category: "Policy",
		Privileged:  true,
		Description: "Do everything in this service, including changing the policy and rolling it back, except granting or revoking policy admin rights."},
	{Name: CapPolicyAdmin, Aliases: []string{"policy:admin"}, Label: "Administer the policy", Category: "Policy",
		Privileged:  true,
		Description: "Do everything in this service, including granting or revoking policy admin rights."},
}

// FindCapability finds a capability by its name or an alias.
func FindCapability(name string) (info CapabilityInfo, ok bool) {
	i := slices.IndexFunc(capabilities, func(c CapabilityInfo) bool {
		return string(c.Name) == name || slices.Contains(c.Aliases, name)
	})
	if i < 0 {
		return CapabilityInfo{}, false
	}
	return capabilities[i], true
}

// named reports whether a grant, as a rule writes it, names c: by its name, an
// alias or a wildcard. A wildcard resource never names a privileged one.
func (c *CapabilityInfo) named(grant string) bool {
	if grant == "*" || grant == string(c.Name) || slices.Contains(c.Aliases, grant) {
		return true
	}
	want, got := strings.Split(string(c.Name), ":"), strings.Split(grant, ":")
	return len(got) == 3 && got[2] == want[2] && (got[0] == "*" || got[0] == want[0]) &&
		(got[1] == want[1] || (got[1] == "*" && !c.Privileged))
}

// gives reports whether a grant, as a rule writes it, lets its holder do c. The
// admin tiers give what nobody listed too, so that a new capability needs no
// change to them or to a policy.
func gives(grant string, c Capability) bool {
	return slices.ContainsFunc(capabilities, func(info CapabilityInfo) bool {
		if !info.named(grant) {
			return false
		}
		switch info.Name {
		case CapPolicyAdmin:
			return true
		case CapPolicyOperate:
			return c != CapPolicyAdmin
		default:
			return info.Name == c || slices.Contains(info.Implies, c)
		}
	})
}

// grantsPolicyAdmin reports whether a grant, as a rule writes it, makes its
// holder a policy admin.
func grantsPolicyAdmin(grant string) bool { return gives(grant, CapPolicyAdmin) }
