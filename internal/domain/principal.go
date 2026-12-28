// SPDX-License-Identifier: Apache-2.0

// Package domain holds Supply Depot's core types and the ports its adapters
// implement. It imports no other package of this module.
package domain

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrUnauthenticated means the caller did not prove who it is.
	ErrUnauthenticated = errors.New("unauthenticated")
	// ErrKeysPending means a token can't be judged yet, because the issuer's
	// keys are being fetched. Asking again shortly may work.
	ErrKeysPending = errors.New("signing keys are not available yet")
)

// PrincipalType says how a principal proves its name. The same name under two
// types is two principals.
type PrincipalType string

const (
	// PrincipalUser is named by the sub claim of an OIDC token.
	PrincipalUser PrincipalType = "user"
	// PrincipalMTLS is named by a DNS SAN of a client certificate.
	PrincipalMTLS PrincipalType = "mtls"
	// PrincipalKey is named by an access key. It can't be granted a role: a key
	// may do everything on the routes that take one.
	PrincipalKey PrincipalType = "key"
)

// Principal is an authenticated caller, or the subject of a grant.
type Principal struct {
	Type PrincipalType
	Name string
}

func (p Principal) String() string { return string(p.Type) + ":" + p.Name }

// ParsePrincipal reads "user:<sub>" or "mtls:<name>".
func ParsePrincipal(s string) (Principal, error) {
	kind, name, _ := strings.Cut(strings.TrimSpace(s), ":")
	p := Principal{Type: PrincipalType(kind), Name: strings.TrimSpace(name)}
	if p.Name == "" || (p.Type != PrincipalUser && p.Type != PrincipalMTLS) {
		return Principal{}, fmt.Errorf("invalid principal %q: want user:<sub> or mtls:<name>", s)
	}
	if p.Type == PrincipalMTLS {
		p.Name = strings.ToLower(p.Name) // DNS names ignore case
	}
	return p, nil
}

// Role is what a grant gives a principal.
type Role string

// RoleSuperAdmin may do everything, including changing grants.
const RoleSuperAdmin Role = "super_admin"

type principalKey struct{}

// ContextWithPrincipal returns ctx carrying the authenticated caller.
func ContextWithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFromContext returns the authenticated caller, if there is one.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}
