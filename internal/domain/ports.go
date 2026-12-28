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

// Settings that the service reads for every request, by their keys.
const (
	SettingBudgets   = "budgets"
	SettingPolicy    = "hub.policy"
	SettingAliases   = "hub.aliases"
	SettingFreshFor  = "hub.fresh_for_ms"
	SettingTokenCaps = "hub.token_caps"
)

// StoredMessage is a message and the number of its row.
type StoredMessage struct {
	Seq int64
	Message
}

// StoredReading is a reading and the number of its row.
type StoredReading struct {
	Seq int64
	Reading
}

// AccountSpan is when an account of a provider first and last answered.
type AccountSpan struct {
	Provider, Account string
	First             int64 // in a session; 0 when never in one
	Last              int64
}

// Changes are the rows that pushes wrote, up to and including push Rev.
type Changes struct {
	Rev      int64
	Messages []StoredMessage
	Readings []StoredReading
	// Shares counts, by provider, the corrections that made its shares wrong.
	Shares map[string]int64
}

// Snapshot is the usage to start following Changes from.
type Snapshot struct {
	Changes                  // only what is recent enough for a report
	Accounts []AccountSpan   // over the whole history
	Latest   []StoredReading // the newest of each account and window
	Resets   []StoredReading // the newest of each account and window with a reset
	Memory   map[WindowKey]WindowMemory
}

// UsageStore keeps every machine's usage. Its reads for routing use indexes
// only; Snapshot, EachMessage and TokenTotals read the whole history.
type UsageStore interface {
	// Ingest stores a batch whole or not at all. A row that is there already
	// stays, except that its machine may correct a message's project and add
	// its account.
	Ingest(ctx context.Context, b Batch, at int64) (Written, error)
	HasUsage(ctx context.Context, provider, account, machine string) (bool, error)
	LatestLimits(ctx context.Context, provider string) ([]Limit, error)
	Settings(ctx context.Context) (map[string]string, error)
	Machines(ctx context.Context) (map[string]int64, error)

	Snapshot(ctx context.Context, messagesSince, readingsSince int64) (*Snapshot, error)
	ChangesAfter(ctx context.Context, rev int64) (Changes, error)
	// SessionAccount is the account that a session last answered as at a
	// moment, or failing that the first it did after it; "" when none is known.
	SessionAccount(ctx context.Context, provider string, key SessionKey, at int64) (account string, after bool, err error)
	// ProjectUsed reports whether a message of project names one of accounts.
	ProjectUsed(ctx context.Context, provider, project string, accounts []string) (bool, error)
	// EachMessage calls f with every message of a provider that names a
	// session, by session and then time.
	EachMessage(ctx context.Context, provider string, f func(*Message)) error
	// TokenTotals adds up a provider's messages by account, project and model.
	TokenTotals(ctx context.Context, provider string, f func(account, project, model string, t Tokens, last int64)) error
	// SaveMemory keeps memory, but no shares of a provider whose Shares count
	// moved on.
	SaveMemory(ctx context.Context, memory map[WindowKey]WindowMemory, shares map[string]int64) error
}

// KeyStore finds access keys.
type KeyStore interface {
	// KeyNamed is the name of the key in use with this SHA-256 (hex), or "".
	KeyNamed(ctx context.Context, hash string) (string, error)
}
