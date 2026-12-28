// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// ErrNoRevision means that there is no such revision of the policy.
var ErrNoRevision = errors.New("there is no such revision of the policy")

// NotAllowedError says why a caller may not change the policy so.
type NotAllowedError struct{ Why string }

func (e *NotAllowedError) Error() string { return "Only a policy admin may do this: " + e.Why }

// Policies lets admins read and change the policy.
type Policies struct{ access *Access }

// NewPolicies returns the Policies that access decides by.
func NewPolicies(access *Access) *Policies { return &Policies{access} }

// PolicyVersion is a revision and what it says; Policy is empty when the
// document can't be read any more.
type PolicyVersion struct {
	domain.PolicyRevision
	Policy domain.Policy
}

// PolicyDraft is a proposed policy: a document, or a policy to put in the one
// in force.
type PolicyDraft struct {
	Text   string
	Policy *domain.Policy
	// Issues are what the caller found wrong already.
	Issues []domain.PolicyIssue
}

// PolicyReport is what is wrong with a draft.
type PolicyReport struct {
	Valid           bool
	Issues          []domain.PolicyIssue
	Tests           []domain.TestResult
	CommentsDropped int
}

// InForce is the current policy.
func (p *Policies) InForce(ctx context.Context) (*PolicyVersion, error) {
	policy, err := p.access.inForce(ctx)
	if err != nil {
		return nil, err
	}
	v := &PolicyVersion{PolicyRevision: *policy.revision}
	if policy.document != nil {
		v.Policy = policy.document.Policy
	}
	return v, nil
}

// Revision is an earlier policy, or ErrNoRevision.
func (p *Policies) Revision(ctx context.Context, revision int64) (*PolicyVersion, error) {
	r, err := p.access.policies.PolicyRevision(ctx, revision)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	if r == nil {
		return nil, ErrNoRevision
	}
	v := &PolicyVersion{PolicyRevision: *r}
	if d, _, err := domain.ReadPolicy(p.access.codec, r.Text); err == nil {
		v.Policy = d.Policy
	}
	return v, nil
}

// Revisions lists revisions older than before (0: all), newest first.
func (p *Policies) Revisions(ctx context.Context, before int64, limit int) ([]domain.PolicyRevision, error) {
	list, err := p.access.policies.PolicyRevisions(ctx, before, limit)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	return list, nil
}

// read turns a draft into a document. It is nil when the report has errors.
func (p *Policies) read(ctx context.Context, now *policyInForce, draft PolicyDraft) (*domain.PolicyDocument, *PolicyReport, error) {
	report := &PolicyReport{Issues: draft.Issues}
	text := draft.Text
	if draft.Policy != nil {
		if now.document == nil {
			report.Issues = append(report.Issues, domain.PolicyIssue{Code: "syntax",
				Message: "the document in force can't be read, so only a whole document can take its place"})
			return nil, report, nil
		}
		var err error
		if text, err = p.access.codec.Update(now.document, *draft.Policy); err != nil {
			return nil, nil, err
		}
		report.CommentsDropped = max(0, p.access.codec.Comments(now.document.Text())-p.access.codec.Comments(text))
	}
	document, issues, _ := domain.ReadPolicy(p.access.codec, text)
	report.Issues = append(report.Issues, issues...)
	if slices.ContainsFunc(report.Issues, func(i domain.PolicyIssue) bool { return !i.Warning }) {
		return nil, report, nil
	}
	book, err := p.access.rulebook(ctx, document)
	if err != nil {
		return nil, nil, err
	}
	report.Tests = book.Run(document.Policy.Tests)
	report.Valid = !slices.ContainsFunc(report.Tests, func(r domain.TestResult) bool { return !r.Passed() })
	return document, report, nil
}

// needsAdmin says why the change is only a policy admin's, or "" when who may
// make it.
func (p *Policies) needsAdmin(ctx context.Context, who domain.Principal, now *policyInForce, next *domain.PolicyDocument) (string, error) {
	refused, err := p.access.Refused(ctx, who, domain.CapPolicyAdmin)
	if err != nil || len(refused) == 0 {
		return "", err
	}
	if refused, err = p.access.Refused(ctx, who, domain.CapPolicyOperate); err != nil {
		return "", err
	}
	if len(refused) > 0 || now.document == nil {
		return "you may not change the policy", nil
	}
	supers, err := p.access.superAdmins(ctx)
	if err != nil {
		return "", err
	}
	return now.document.NeedsPolicyAdmin(next, who, supers, p.access.teams.Current()), nil
}

// Validate checks a draft without saving it.
func (p *Policies) Validate(ctx context.Context, who domain.Principal, draft PolicyDraft) (*PolicyReport, error) {
	now, err := p.access.inForce(ctx)
	if err != nil {
		return nil, err
	}
	document, report, err := p.read(ctx, now, draft)
	if err != nil || document == nil {
		return report, err
	}
	why, err := p.needsAdmin(ctx, who, now, document)
	if err != nil {
		return nil, err
	}
	if why != "" {
		report.Valid = false
		report.Issues = append(report.Issues, domain.PolicyIssue{Code: "policy_admin_required", Message: why})
	}
	return report, nil
}

// Replace puts a draft in force. base, unless nil, is the revision that it was
// made from; when another is in force the error is domain.ErrPolicyMoved.
// Without a revision the draft wasn't valid and nothing was saved.
func (p *Policies) Replace(ctx context.Context, who domain.Principal, draft PolicyDraft, base *int64, note string) (*domain.PolicyRevision, *PolicyReport, error) {
	return p.save(ctx, who, draft, base, domain.PolicyRevision{Note: note})
}

// Rollback puts an earlier revision in force again, as a new one.
func (p *Policies) Rollback(ctx context.Context, who domain.Principal, revision int64, base *int64, note string) (*domain.PolicyRevision, *PolicyReport, error) {
	old, err := p.Revision(ctx, revision)
	if err != nil {
		return nil, nil, err
	}
	return p.save(ctx, who, PolicyDraft{Text: old.Text}, base, domain.PolicyRevision{Note: note, RolledBackFrom: revision})
}

func (p *Policies) save(ctx context.Context, who domain.Principal, draft PolicyDraft, base *int64, r domain.PolicyRevision) (*domain.PolicyRevision, *PolicyReport, error) {
	// Whoever may do it is decided by the same revision that is replaced: when
	// another comes between, the store refuses.
	now, err := p.access.inForce(ctx)
	if err != nil {
		return nil, nil, err
	}
	if base != nil && *base != now.revision.Revision {
		return nil, nil, domain.ErrPolicyMoved
	}
	document, report, err := p.read(ctx, now, draft)
	if err != nil {
		return nil, nil, err
	}
	if document == nil {
		return nil, report, nil
	}
	why, err := p.needsAdmin(ctx, who, now, document)
	if err != nil {
		return nil, nil, err
	}
	if why != "" {
		return nil, nil, &NotAllowedError{why}
	}
	if !report.Valid {
		return nil, report, nil
	}
	r.Text, r.By = document.Text(), who.String()
	saved, err := p.access.policies.SavePolicy(ctx, now.revision.Revision, r)
	if errors.Is(err, domain.ErrPolicyMoved) {
		return nil, nil, err
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	slog.Info("the policy was changed", "by", r.By, "revision", saved.Revision, "rolled_back_from", r.RolledBackFrom)
	return saved, report, nil
}

// Question asks the policy in force, or a draft, who may do what.
type Question struct {
	Principal  *domain.Principal // nil: who may use Capability
	Capability domain.Capability // "": everything that Principal may do
	Draft      *PolicyDraft
}

// Answer has the decisions, by the policy at Revision and the teams at
// Directory.
type Answer struct {
	Revision  int64
	Directory string
	Decisions []domain.PolicyDecision
	Report    *PolicyReport // of a draft with errors, which decides nothing
}

// Ask answers a question.
func (p *Policies) Ask(ctx context.Context, q Question) (*Answer, error) {
	now, err := p.access.inForce(ctx)
	if err != nil {
		return nil, err
	}
	a := &Answer{Revision: now.revision.Revision}
	if d := p.access.teams.Current(); d != nil {
		a.Directory = d.ETag
	}
	document := now.document
	if q.Draft != nil {
		if document, a.Report, err = p.read(ctx, now, *q.Draft); err != nil || document == nil {
			return a, err
		}
		a.Report = nil
	}
	book, err := p.access.rulebook(ctx, document)
	if err != nil {
		return nil, err
	}
	switch {
	case q.Principal == nil:
		a.Decisions = book.WhoMay(q.Capability)
	case q.Capability != "":
		a.Decisions = []domain.PolicyDecision{book.Decide(*q.Principal, q.Capability)}
	default:
		for _, c := range domain.Capabilities() {
			a.Decisions = append(a.Decisions, book.Decide(*q.Principal, c.Name))
		}
	}
	return a, nil
}
