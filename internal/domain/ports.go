// SPDX-License-Identifier: Apache-2.0

package domain

import "context"

// Pinger checks that the database answers.
type Pinger interface {
	Ping(ctx context.Context) error
}

// GrantStore keeps who holds which role.
type GrantStore interface {
	// ImportBootstrapAdmins grants RoleSuperAdmin to admins the first time it
	// is called with any, and reports whether it did. Later calls change
	// nothing, so an admin revoked at runtime stays revoked after a restart.
	ImportBootstrapAdmins(ctx context.Context, admins []Principal) (bool, error)
	HasRole(ctx context.Context, p Principal, role Role) (bool, error)
}

// TokenVerifier turns a bearer token into the principal it names. It must not
// wait for the network. Its errors wrap ErrUnauthenticated or ErrKeysPending.
type TokenVerifier interface {
	Verify(token string) (Principal, error)
}
