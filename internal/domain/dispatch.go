// SPDX-License-Identifier: Apache-2.0

package domain

import "slices"

// Priority says how much work matters.
type Priority int

// The priorities, lowest first.
const (
	PriorityLow Priority = iota
	PriorityNormal
	PriorityHigh
	PriorityCritical
)

var priorityNames = []string{"low", "normal", "high", "critical"}

func (p Priority) String() string { return priorityNames[p] }

// ParsePriority reads a priority's name.
func ParsePriority(name string) (Priority, bool) {
	i := slices.Index(priorityNames, name)
	return Priority(max(i, 0)), i >= 0
}

// Verdict says where a project stands.
type Verdict int

// The verdicts, best first.
const (
	VerdictOK Verdict = iota
	VerdictNear
	VerdictOver
	VerdictReserve
)

func (v Verdict) String() string { return []string{"ok", "near", "over", "reserve"}[v] }

func (v Verdict) allows(p Priority) bool {
	switch v {
	case VerdictOK:
		return true
	case VerdictNear:
		return p != PriorityLow
	}
	return p >= PriorityHigh
}

// Decision says whether work may start.
type Decision struct {
	Verdict      Verdict
	Priority     Priority
	Allow, Fresh bool
	ResetsAt     int64    // the latest reset of the windows behind the verdict
	Windows      []string // the windows behind the verdict; none when ok
	// Limited is set only on a plan that reports no percentages.
	Limited *bool
}

// dispatchWindows are the windows that count a model family's work.
func (r *Report) dispatchWindows(group string) []*WindowState {
	var found []*WindowState
	for _, w := range r.Windows {
		if w.Spec.Counts(group) {
			found = append(found, w)
		}
	}
	if len(found) == 0 && group == "" {
		return r.Windows
	}
	return found
}

// Decide says whether work of a priority may start for project. Without one,
// only the plan's reserve holds it. On stale readings everything may start.
func (r *Report) Decide(project *ProjectUsage, priority Priority, group string, fresh bool) Decision {
	d := Decision{Priority: priority, Fresh: fresh}
	for _, w := range r.dispatchWindows(group) {
		reserve, budget := w.ReserveState(), "none"
		if project != nil {
			reserve = ""
			if u := project.Windows[w.Spec.ID]; u != nil {
				reserve, budget = u.Reserve, u.budgetState()
			}
		}
		verdict := VerdictOK
		switch {
		case reserve == "reached":
			verdict = VerdictReserve
		case budget == "over":
			verdict = VerdictOver
		case budget == "near" || reserve == "near":
			verdict = VerdictNear
		}
		if verdict == VerdictOK || verdict < d.Verdict {
			continue
		}
		if verdict > d.Verdict {
			d.Verdict, d.Windows, d.ResetsAt = verdict, nil, 0
		}
		d.Windows = append(d.Windows, w.Spec.ID)
		d.ResetsAt = max(d.ResetsAt, w.ResetsAt)
	}
	d.Allow = !fresh || d.Verdict.allows(priority)
	return d
}

// DecideByLimit is the decision for a plan that reports no percentages: at its
// limit nothing may start, and otherwise anything may.
func DecideByLimit(p Pool, priority Priority) Decision {
	limited := p.Limited
	d := Decision{Priority: priority, Limited: &limited, Allow: !limited, Fresh: limited}
	if limited {
		d.Verdict, d.ResetsAt = VerdictOver, p.RetryAt
	}
	return d
}

// Project finds the usage that a question about project is decided on.
func (r *Report) Project(project string) *ProjectUsage {
	if project == "" {
		return nil
	}
	for _, p := range r.Projects {
		if p.Path == project {
			return p
		}
	}
	return r.find(project)
}
