// SPDX-License-Identifier: Apache-2.0

package domain

// MaxMonthlyTarget is the largest monthly target in millionths of a dollar: the
// last whole number that JavaScript, and so the UI, holds exactly.
const MaxMonthlyTarget = 1<<53 - 1

// UserPreferences are what a caller set for its own view of the UI. They limit
// nothing.
type UserPreferences struct {
	// MonthlyTargetUSDMicros is an amount to read the month's cost against, in
	// millionths of a dollar; nil when none is set.
	MonthlyTargetUSDMicros *int64
}

// Valid reports whether they can be saved.
func (p UserPreferences) Valid() bool {
	t := p.MonthlyTargetUSDMicros
	return t == nil || (*t > 0 && *t <= MaxMonthlyTarget)
}
