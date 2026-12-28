// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

// keyPrefix starts every access key.
const keyPrefix = "alk_"

// Access decides what a caller may do.
type Access struct {
	keys   domain.KeyStore
	usage  domain.UsageStore
	grants domain.GrantStore
}

// NewAccess returns an Access over the stores.
func NewAccess(keys domain.KeyStore, usage domain.UsageStore, grants domain.GrantStore) *Access {
	return &Access{keys, usage, grants}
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
// the policy. A key may use any, and so may a super admin. A certificate may
// use what the policy says, which is read each time, so that a new one counts
// at once; one that can't be read allows nothing.
func (a *Access) Refused(ctx context.Context, p domain.Principal, wanted ...domain.Capability) ([]domain.Capability, error) {
	if p.Type == domain.PrincipalKey {
		return nil, nil
	}
	admin, err := a.grants.HasRole(ctx, p, domain.RoleSuperAdmin)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	if admin {
		return nil, nil
	}
	if p.Type != domain.PrincipalMTLS {
		return wanted, nil
	}
	settings, err := a.usage.Settings(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStore, err)
	}
	policy, err := domain.ParsePolicy(settings[domain.SettingPolicy])
	if err != nil {
		return wanted, nil //nolint:nilerr // whoever may write the policy sees why; callers are only refused
	}
	var refused []domain.Capability
	for _, c := range wanted {
		if !policy.Allows(p.Name, c) {
			refused = append(refused, c)
		}
	}
	return refused, nil
}
