// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// keyPrefix starts every access key.
const keyPrefix = "alk_"

// Access decides what a caller may do.
type Access struct {
	keys     domain.KeyStore
	policies domain.PolicyStore
	grants   domain.GrantStore
	codec    domain.PolicyCodec
	teams    *Directory

	mu     sync.Mutex
	cached *policyInForce
}

// policyInForce is a revision, read. Its document is nil when it has errors.
type policyInForce struct {
	revision *domain.PolicyRevision
	document *domain.PolicyDocument
}

// NewAccess returns an Access over the stores, whose policies codec reads. teams
// is nil without a Hive.
func NewAccess(keys domain.KeyStore, policies domain.PolicyStore, grants domain.GrantStore, codec domain.PolicyCodec, teams *Directory) *Access {
	return &Access{keys: keys, policies: policies, grants: grants, codec: codec, teams: teams}
}

// IsKey reports whether a bearer token has the form of an access key.
func IsKey(token string) bool { return strings.HasPrefix(token, keyPrefix) }

// Key names the caller that holds an access key.
func (a *Access) Key(ctx context.Context, key string) (domain.Principal, error) {
	sum := sha256.Sum256([]byte(key))
	name, err := a.keys.KeyNamed(ctx, hex.EncodeToString(sum[:]))
	if err != nil {
		return domain.Principal{}, fmt.Errorf("%w: %w", ErrStore, err)
	}
	if name == "" {
		return domain.Principal{}, domain.ErrUnauthenticated
	}
	return domain.Principal{Type: domain.PrincipalKey, Name: name}, nil
}

// Refused returns those of wanted that p may not use, all by one reading of
// the policy, which is the one in force now. An access key may use every
// capability that isn't privileged, as in allot-hub.
func (a *Access) Refused(ctx context.Context, p domain.Principal, wanted ...domain.Capability) ([]domain.Capability, error) {
	var refused []domain.Capability
	if p.Type == domain.PrincipalKey {
		for _, c := range wanted {
			if info, ok := domain.FindCapability(string(c)); !ok || info.Privileged {
				refused = append(refused, c)
			}
		}
		return refused, nil
	}
	policy, err := a.inForce(ctx)
	if err != nil {
		return nil, err
	}
	book, err := a.rulebook(ctx, policy.document)
	if err != nil {
		return nil, err
	}
	for _, c := range wanted {
		if !book.Decide(p, c).Allowed {
			refused = append(refused, c)
		}
	}
	return refused, nil
}

// inForce reads the policy in force. Revisions never change, so only a new one
// is read again.
func (a *Access) inForce(ctx context.Context) (*policyInForce, error) {
	head, err := a.policies.PolicyHead(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	a.mu.Lock()
	cached := a.cached
	a.mu.Unlock()
	if cached != nil && cached.revision.Revision == head {
		return cached, nil
	}
	revision := &domain.PolicyRevision{Text: domain.EmptyPolicy}
	if head != 0 {
		if revision, err = a.policies.PolicyRevision(ctx, head); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrStore, err)
		}
		if revision == nil {
			return nil, fmt.Errorf("%w: policy revision %d is gone", ErrStore, head)
		}
	}
	document, _, err := domain.ReadPolicy(a.codec, revision.Text)
	if err != nil {
		slog.Error("the policy in force can't be read and allows nothing", "revision", head)
	}
	policy := &policyInForce{revision, document}
	a.mu.Lock()
	a.cached = policy
	a.mu.Unlock()
	return policy, nil
}

// rulebook compiles a document, or one that allows nothing when it is nil.
func (a *Access) rulebook(ctx context.Context, d *domain.PolicyDocument) (*domain.Rulebook, error) {
	supers, err := a.superAdmins(ctx)
	if err != nil {
		return nil, err
	}
	var policy domain.Policy
	if d != nil {
		policy = d.Policy
	}
	return domain.NewRulebook(policy, supers, a.teams.Current()), nil
}

func (a *Access) superAdmins(ctx context.Context) ([]domain.Principal, error) {
	supers, err := a.grants.RoleHolders(ctx, domain.RoleSuperAdmin)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	return supers, nil
}
