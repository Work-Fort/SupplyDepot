// SPDX-License-Identifier: Apache-2.0

package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"

	policyv1 "github.com/Work-Fort/Proto/gen/go/workfort/policy/v1"
	"github.com/Work-Fort/Proto/wire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/Work-Fort/SupplyDepot/internal/app"
	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

const (
	policyContract = "workfort.policy.v1"
	policyBase     = "/v1/policy/shared"

	maxPolicyBody    = 4 << 20
	defaultRevisions = 50
	maxRevisions     = 200
	defaultWhoMay    = 100
	maxWhoMay        = 500
)

// policyRoutes serves workfort.policy.v1, by which Scope edits the policy of
// every service.
func (a *API) policyRoutes(mux *http.ServeMux) {
	route := func(pattern string, c domain.Capability, do func(*http.Request, domain.Principal) (int, proto.Message, error)) {
		method, path, _ := strings.Cut(pattern, " ")
		mux.HandleFunc(method+" "+policyBase+path, func(w http.ResponseWriter, r *http.Request) {
			if !a.allowed(w, r, c) {
				return
			}
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, maxPolicyBody)
			}
			p, _ := domain.PrincipalFromContext(r.Context())
			code, answer, err := do(r, p)
			if err != nil {
				failPolicy(w, r, err)
				return
			}
			body, err := wire.Marshal(answer)
			if err != nil {
				slog.Error("encode response", "err", err)
				writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(code)
			_, _ = w.Write(body) // the caller may be gone
		})
	}
	route("GET /capabilities", domain.CapPolicyRead, a.policyCapabilities)
	route("GET ", domain.CapPolicyRead, a.policyGet)
	route("PUT ", domain.CapPolicyOperate, a.policyReplace)
	route("POST /validate", domain.CapPolicyRead, a.policyValidate)
	route("POST /eval", domain.CapPolicyRead, a.policyEval)
	route("GET /revisions", domain.CapPolicyRead, a.policyRevisions)
	route("GET /revisions/{revision}", domain.CapPolicyRead, a.policyRevision)
	route("POST /rollback", domain.CapPolicyOperate, a.policyRollback)
}

func failPolicy(w http.ResponseWriter, r *http.Request, err error) {
	var notAllowed *app.NotAllowedError
	switch {
	case errors.As(err, &notAllowed):
		writeError(w, http.StatusForbidden, notAllowed.Error())
	case errors.Is(err, domain.ErrPolicyMoved):
		writeError(w, http.StatusConflict, "The policy was changed in the meantime; read it again")
	case errors.Is(err, app.ErrNoRevision):
		writeError(w, http.StatusNotFound, "There is no such revision of the policy")
	default:
		fail(w, r, err)
	}
}

func readProto(r *http.Request, m proto.Message) error {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return &badRequest{http.StatusRequestEntityTooLarge, fmt.Sprintf("The body is at most %d bytes", maxPolicyBody)}
		}
		return badf("The body can't be read")
	}
	if err := wire.Unmarshal(body, m); err != nil {
		return badf("The body isn't a %s", m.ProtoReflect().Descriptor().Name())
	}
	return nil
}

func (a *API) policyCapabilities(*http.Request, domain.Principal) (int, proto.Message, error) {
	answer := &policyv1.ListCapabilitiesResponse{Service: domain.PolicyService, BundlesSupported: proto.Bool(false)}
	for _, c := range domain.Capabilities() {
		answer.Capabilities = append(answer.Capabilities, &policyv1.Capability{Name: string(c.Name), Label: c.Label,
			Description: c.Description, Aliases: c.Aliases, Privileged: c.Privileged, Category: c.Category})
	}
	return http.StatusOK, answer, nil
}

func (a *API) policyGet(r *http.Request, p domain.Principal) (int, proto.Message, error) {
	v, err := a.Policies.InForce(r.Context())
	if err != nil {
		return 0, nil, err
	}
	refused, err := a.Access.Refused(r.Context(), p, domain.CapPolicyOperate)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, &policyv1.GetPolicyResponse{Snapshot: snapshot(v), CanReplace: len(refused) == 0}, nil
}

func (a *API) policyReplace(r *http.Request, p domain.Principal) (int, proto.Message, error) {
	var q policyv1.ReplacePolicyRequest
	if err := readProto(r, &q); err != nil {
		return 0, nil, err
	}
	draft, err := readDraft(q.GetDraft())
	if err != nil {
		return 0, nil, err
	}
	saved, report, err := a.Policies.Replace(r.Context(), p, draft, q.BaseRevision, q.GetNote())
	if err != nil {
		return 0, nil, err
	}
	answer := &policyv1.ReplacePolicyResponse{Report: reportOf(report)}
	if saved == nil {
		return http.StatusUnprocessableEntity, answer, nil
	}
	answer.Saved, answer.Revision = true, revisionOf(saved)
	return http.StatusOK, answer, nil
}

func (a *API) policyRollback(r *http.Request, p domain.Principal) (int, proto.Message, error) {
	var q policyv1.RollbackPolicyRequest
	if err := readProto(r, &q); err != nil {
		return 0, nil, err
	}
	saved, report, err := a.Policies.Rollback(r.Context(), p, q.GetRevision(), q.BaseRevision, q.GetNote())
	if err != nil {
		return 0, nil, err
	}
	answer := &policyv1.RollbackPolicyResponse{Report: reportOf(report)}
	if saved == nil {
		return http.StatusUnprocessableEntity, answer, nil
	}
	answer.Saved, answer.Revision = true, revisionOf(saved)
	return http.StatusOK, answer, nil
}

func (a *API) policyValidate(r *http.Request, p domain.Principal) (int, proto.Message, error) {
	var q policyv1.ValidatePolicyRequest
	if err := readProto(r, &q); err != nil {
		return 0, nil, err
	}
	draft, err := readDraft(q.GetDraft())
	if err != nil {
		return 0, nil, err
	}
	report, err := a.Policies.Validate(r.Context(), p, draft)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, &policyv1.ValidatePolicyResponse{Report: reportOf(report)}, nil
}

func (a *API) policyRevisions(r *http.Request, _ domain.Principal) (int, proto.Message, error) {
	number := func(name string, otherwise, most int64) (int64, error) {
		text := r.URL.Query().Get(name)
		if text == "" {
			return otherwise, nil
		}
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil || n < 1 {
			return 0, badf("%s is a whole number from 1", name)
		}
		return min(n, most), nil
	}
	before, err := number("before", 0, math.MaxInt64)
	if err != nil {
		return 0, nil, err
	}
	limit, err := number("limit", defaultRevisions, maxRevisions)
	if err != nil {
		return 0, nil, err
	}
	list, err := a.Policies.Revisions(r.Context(), before, int(limit)+1)
	if err != nil {
		return 0, nil, err
	}
	answer := &policyv1.ListPolicyRevisionsResponse{}
	if len(list) > int(limit) {
		list = list[:limit]
		answer.NextBefore = proto.Int64(list[limit-1].Revision)
	}
	for i := range list {
		answer.Revisions = append(answer.Revisions, revisionOf(&list[i]))
	}
	return http.StatusOK, answer, nil
}

func (a *API) policyRevision(r *http.Request, _ domain.Principal) (int, proto.Message, error) {
	n, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil {
		return 0, nil, app.ErrNoRevision
	}
	v, err := a.Policies.Revision(r.Context(), n)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, &policyv1.GetPolicyRevisionResponse{Snapshot: snapshot(v)}, nil
}

func (a *API) policyEval(r *http.Request, _ domain.Principal) (int, proto.Message, error) {
	var q policyv1.EvalPolicyRequest
	if err := readProto(r, &q); err != nil {
		return 0, nil, err
	}
	if q.GetPrincipal() == "" && q.GetPermission() == "" {
		return 0, nil, badf("Name a principal, a permission or both")
	}
	if q.GetAnywhere() && len(q.GetResource()) > 0 {
		return 0, nil, badf("anywhere goes without a resource")
	}
	var question app.Question
	if name := q.GetPermission(); name != "" {
		c, ok := domain.FindCapability(name)
		if !ok {
			return 0, nil, badf("There is no permission %q", name)
		}
		question.Capability = c.Name
	}
	if name := q.GetPrincipal(); name != "" {
		p, err := domain.ParsePolicyPrincipal(name)
		if err != nil {
			return 0, nil, badf("%q: %v", name, err)
		}
		question.Principal = &p
	}
	if q.GetDraft() != nil {
		draft, err := readDraft(q.GetDraft())
		if err != nil {
			return 0, nil, err
		}
		question.Draft = &draft
	}
	found, err := a.Policies.Ask(r.Context(), question)
	if err != nil {
		return 0, nil, err
	}
	if found.Report != nil {
		return 0, nil, badf("The draft has errors; validate says which")
	}
	answer := &policyv1.EvalPolicyResponse{Permission: string(question.Capability), Resource: q.GetResource()}
	if question.Draft == nil {
		answer.Revision = proto.Int64(found.Revision)
	}
	decisions := found.Decisions
	if question.Principal == nil {
		if decisions, err = page(&q, found, answer); err != nil {
			return 0, nil, err
		}
	}
	for _, d := range decisions {
		answer.Decisions = append(answer.Decisions, &policyv1.EvalDecision{Principal: d.Principal, Allowed: d.Allowed,
			Sources: sourcesOf(d.Sources), DeniedReason: d.Reason, Permission: string(d.Capability)})
	}
	return http.StatusOK, answer, nil
}

// page cuts one page out of who may do something. Its token is
// "<state>.<query>.<offset>": the policy and the teams that it was made by, and
// the question.
func page(q *policyv1.EvalPolicyRequest, found *app.Answer, answer *policyv1.EvalPolicyResponse) ([]domain.PolicyDecision, error) {
	var matching []domain.PolicyDecision
	for _, d := range found.Decisions {
		if strings.Contains(strings.ToLower(d.Principal), strings.ToLower(q.GetPrincipalQuery())) {
			matching = append(matching, d)
		}
	}
	answer.Total = proto.Uint32(uint32(len(matching))) //nolint:gosec // bounded by the size of a policy
	digest := func(text string) string {
		sum := sha256.Sum256([]byte(text))
		return hex.EncodeToString(sum[:8])
	}
	same := proto.Clone(q).(*policyv1.EvalPolicyRequest)
	same.PageToken = nil
	text, err := wire.Marshal(same)
	if err != nil {
		return nil, err
	}
	state, query := digest(fmt.Sprintf("%d %s", found.Revision, found.Directory)), digest(string(text))
	from := 0
	if token := q.GetPageToken(); token != "" {
		parts := strings.Split(token, ".")
		if len(parts) != 3 || parts[1] != query {
			return nil, badf("page_token is not of this question")
		}
		if parts[0] != state {
			return nil, domain.ErrPolicyMoved
		}
		if from, err = strconv.Atoi(parts[2]); err != nil || from < 0 {
			return nil, badf("page_token is not of this question")
		}
	}
	size := defaultWhoMay
	if q.GetLimit() > 0 {
		size = int(min(q.GetLimit(), maxWhoMay))
	}
	from = min(from, len(matching))
	to := min(from+size, len(matching))
	if to < len(matching) {
		answer.NextPageToken = proto.String(fmt.Sprintf("%s.%s.%d", state, query, to))
	}
	return matching[from:to], nil
}

// readDraft reads a draft. What this service has no place for, it refuses
// rather than leaves out: a scope that is dropped would widen a grant.
func readDraft(d *policyv1.PolicyDraft) (app.PolicyDraft, error) {
	switch source := d.GetSource().(type) {
	case *policyv1.PolicyDraft_Hujson:
		return app.PolicyDraft{Text: source.Hujson}, nil
	case *policyv1.PolicyDraft_Policy:
		draft := app.PolicyDraft{Policy: &domain.Policy{}}
		bad := func(code, message, path string, args ...any) {
			draft.Issues = append(draft.Issues, domain.PolicyIssue{Code: code, Message: message, Path: fmt.Sprintf(path, args...)})
		}
		const noScopes = "permissions here have no scope"
		for i := range source.Policy.GetBundleAssignments() {
			bad("unknown_bundle", "this service takes no shared bundles", "bundle_assignments[%d].bundle", i)
		}
		for _, g := range source.Policy.GetGroups() {
			draft.Policy.Groups = append(draft.Policy.Groups, domain.PolicyGroup{Name: g.GetName(), Members: g.GetMembers()})
		}
		for i, rule := range source.Policy.GetRules() {
			to := domain.PolicyRule{ID: rule.GetId(), Description: rule.GetDescription(),
				Principals: append([]string{}, rule.GetPrincipals()...), Capabilities: []string{}}
			for j, g := range rule.GetGrants() {
				if len(g.GetScope()) > 0 {
					bad("unknown_scope_key", noScopes, "rules[%d].grants[%d].scope", i, j)
				}
				to.Capabilities = append(to.Capabilities, g.GetPermission())
			}
			draft.Policy.Rules = append(draft.Policy.Rules, to)
		}
		for i, t := range source.Policy.GetTests() {
			if len(t.GetResource()) > 0 {
				bad("unknown_scope_key", noScopes, "tests[%d].resource", i)
			}
			draft.Policy.Tests = append(draft.Policy.Tests, domain.PolicyTest{Name: t.GetName(), Principal: t.GetPrincipal(),
				Allow: t.GetAllow(), Deny: t.GetDeny()})
		}
		return draft, nil
	}
	return app.PolicyDraft{}, badf("A draft has a policy or hujson")
}

func snapshot(v *app.PolicyVersion) *policyv1.PolicySnapshot {
	p := &policyv1.Policy{}
	for _, g := range v.Policy.Groups {
		p.Groups = append(p.Groups, &policyv1.Group{Name: g.Name, Members: g.Members})
	}
	for _, r := range v.Policy.Rules {
		rule := &policyv1.Rule{Id: r.ID, Description: r.Description, Principals: r.Principals}
		for _, c := range r.Capabilities {
			rule.Grants = append(rule.Grants, &policyv1.Grant{Permission: c})
		}
		p.Rules = append(p.Rules, rule)
	}
	for _, t := range v.Policy.Tests {
		p.Tests = append(p.Tests, &policyv1.AssertionTest{Name: t.Name, Principal: t.Principal, Allow: t.Allow, Deny: t.Deny})
	}
	return &policyv1.PolicySnapshot{Revision: revisionOf(&v.PolicyRevision), Policy: p, Hujson: v.Text}
}

func revisionOf(r *domain.PolicyRevision) *policyv1.PolicyRevision {
	out := &policyv1.PolicyRevision{Revision: r.Revision, Sha256: r.SHA256, CreatedBy: r.By, Note: r.Note}
	if !r.At.IsZero() {
		out.CreatedAt = timestamppb.New(r.At)
	}
	if r.RolledBackFrom != 0 {
		out.RolledBackFrom = proto.Int64(r.RolledBackFrom)
	}
	return out
}

func reportOf(r *app.PolicyReport) *policyv1.ValidationReport {
	out := &policyv1.ValidationReport{Valid: r.Valid, CommentsDropped: uint32(r.CommentsDropped)} //nolint:gosec // bounded by the size of a policy
	for _, i := range r.Issues {
		issue := &policyv1.ValidationIssue{Severity: "error", Code: i.Code, Path: i.Path, Message: i.Message}
		if i.Warning {
			issue.Severity = "warning"
		}
		if i.Line > 0 {
			issue.Line, issue.Column = proto.Uint32(uint32(i.Line)), proto.Uint32(uint32(i.Column)) //nolint:gosec // bounded by the size of a policy
		}
		out.Issues = append(out.Issues, issue)
	}
	for _, t := range r.Tests {
		out.Tests = append(out.Tests, &policyv1.AssertionResult{TestIndex: uint32(t.Index), TestName: t.Test.Name, //nolint:gosec // bounded by the size of a policy
			Principal: t.Test.Principal, Permission: string(t.Decision.Capability), WantAllowed: t.Want,
			Allowed: t.Decision.Allowed, Passed: t.Passed(), Sources: sourcesOf(t.Decision.Sources)})
	}
	return out
}

func sourcesOf(sources []domain.GrantSource) []*policyv1.GrantSource {
	var out []*policyv1.GrantSource
	for _, s := range sources {
		source := &policyv1.GrantSource{Kind: "rule", Rule: s.Rule, MatchedPrincipal: s.Matched, Grant: &policyv1.Grant{Permission: s.Grant}}
		if s.SuperAdmin {
			source.Kind = "super_admin"
		}
		out = append(out, source)
	}
	return out
}
