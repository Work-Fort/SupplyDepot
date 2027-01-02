// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"context"
	"errors"
	"time"
)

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
	// RoleHolders lists who holds a role.
	RoleHolders(ctx context.Context, role Role) ([]Principal, error)
}

// ErrPolicyMoved means that another policy was saved in the meantime.
var ErrPolicyMoved = errors.New("the policy was changed in the meantime")

// PolicyRevision is a policy document as it was saved. Revisions never change.
type PolicyRevision struct {
	Revision       int64
	SHA256         string // of Text, in hex
	Text           string
	By             string
	Note           string
	At             time.Time
	RolledBackFrom int64 // 0 when it isn't a rollback
}

// PolicyStore keeps every version of the policy.
type PolicyStore interface {
	// PolicyHead is the revision in force, or 0 when none was saved.
	PolicyHead(ctx context.Context) (int64, error)
	// PolicyRevision finds a revision; it is nil when there is none.
	PolicyRevision(ctx context.Context, revision int64) (*PolicyRevision, error)
	// PolicyRevisions lists revisions older than before (0: all), newest
	// first and without their text.
	PolicyRevisions(ctx context.Context, before int64, limit int) ([]PolicyRevision, error)
	// SavePolicy puts r in force after revision base, and fills in what the
	// store decides. It returns ErrPolicyMoved when base isn't in force.
	SavePolicy(ctx context.Context, base int64, r PolicyRevision) (*PolicyRevision, error)
}

// PolicyCodec reads and writes the syntax of policy documents. What a document
// means, and whether it is allowed, is ReadPolicy's to say.
type PolicyCodec interface {
	// Parse reads a document. Its error is meant for the document's author.
	Parse(text string) (PolicyNode, error)
	// Update returns d's text with p for its groups, rules and tests.
	// Everything else stays, and so do the comments in and above a group or
	// rule that is the same, and those above one that has the same name or ID.
	// p isn't checked; ReadPolicy does that with the text.
	Update(d *PolicyDocument, p Policy) (string, error)
	// Comments counts the comments in a document.
	Comments(text string) int
}

// PolicyNode is a value in a parsed policy document.
type PolicyNode interface {
	// Offset is the byte of the text at which it starts.
	Offset() int
	// Text is the value of a string; ok is false for anything else.
	Text() (s string, ok bool)
	// Members are those of an object, in order and with any duplicates; ok is
	// false for anything else.
	Members() (list []PolicyMember, ok bool)
	// Elements are those of a list; ok is false for anything else.
	Elements() (list []PolicyNode, ok bool)
	// Decode returns the value as encoding/json decodes it into an any.
	Decode() (any, error)
}

// PolicyMember is a member of an object in a policy document.
type PolicyMember struct {
	Name     string
	NameNode PolicyNode // where the name is
	Value    PolicyNode
}

// DirectorySource asks Hive for its team directory.
type DirectorySource interface {
	// Fetch returns nil when the directory still has this etag.
	Fetch(ctx context.Context, etag string) (*Directory, error)
	// URL says where it comes from.
	URL() string
}

// DirectoryCache keeps the last directory across restarts.
type DirectoryCache interface {
	// SaveDirectory keeps d as what source answered at a moment. A nil d says
	// that the kept one still held then.
	SaveDirectory(ctx context.Context, source string, d *Directory, at time.Time) error
	// LoadDirectory returns nil when there is none from source.
	LoadDirectory(ctx context.Context, source string) (d *Directory, at time.Time, err error)
}

// TokenVerifier turns a bearer token into the principal it names. It must not
// wait for the network. Its errors wrap ErrUnauthenticated or ErrKeysPending.
type TokenVerifier interface {
	Verify(token string) (Principal, error)
}

// Settings that the service reads for every request, by their keys.
const (
	SettingBudgets   = "budgets"
	SettingPolicy    = "hub.policy" // of allot-hub; adopted as the first revision
	SettingAliases   = "hub.aliases"
	SettingFreshFor  = "hub.fresh_for_ms"
	SettingTokenCaps = "hub.token_caps"
)

// StoredMessage is a message and the number of its row.
type StoredMessage struct {
	Seq int64
	// Failed is a counted turn that didn't end well, perhaps at a limit.
	Failed bool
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
	Last              int64 // but for Failed turns; 0 when there is nothing else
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

// SessionResponse is what a report over all time needs of a message.
type SessionResponse struct {
	At      int64
	Project string
	Account string // as the machine names it; "" when not known
	Tokens  Tokens
}

// SessionChange is a session that pushes wrote to. Since is the time of the
// earliest message that is new or changed.
type SessionChange struct {
	Key   SessionKey
	Since int64
}

// TotalKey is what usage is added up by. Account is as the machine names it;
// it and Model are "" when not known.
type TotalKey struct{ Account, Project, Model string }

// TotalsMark is how far totals go. The zero one is before everything.
type TotalsMark struct {
	Seq         int64 // of the last message
	Corrections int64 // how many pushes changed what older messages add up to
}

// UsageStore keeps every machine's usage. Its reads for routing use indexes
// only; Snapshot, EachResponse and the first TotalsAfter read the whole history.
type UsageStore interface {
	// Ingest stores a batch whole or not at all. A row that is there already
	// stays, except that its machine may correct a message's project, and add
	// its account and what is missing of its attribution.
	//
	// b.Unproven are stored too if the machine is seen using the account after
	// all. Else they wait, without any effect, until RecordTurn or a Proven
	// batch shows that it does, or until Limit.ProvableUntil.
	Ingest(ctx context.Context, b Batch, at int64) (Written, error)
	// RecordTurn stores a turn and what it adds to the usage, unless its source
	// already sent this event. It reports whether the turn is new.
	RecordTurn(ctx context.Context, t Turn, at int64) (bool, error)
	// HasUsage reports whether a machine pushed a response of an account.
	HasUsage(ctx context.Context, provider, account, machine string) (bool, error)
	// LatestLimits are the newest limits of each account of a provider, or of
	// every provider when it is "". Those of one moment are all there.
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
	// EachResponse calls f with every message of a provider that names a session
	// and counts, by session, then time, then ID. All pushes up to rev are in it.
	EachResponse(ctx context.Context, provider string, f func(SessionKey, SessionResponse)) (rev int64, err error)
	// SessionsAfter are the sessions of a provider that pushes after rev wrote
	// to, up to and including push now.
	SessionsAfter(ctx context.Context, provider string, rev int64) (now int64, changes []SessionChange, err error)
	// SessionResponses calls f with what EachResponse has of one session, from
	// the moment since on.
	SessionResponses(ctx context.Context, provider string, key SessionKey, since int64, f func(SessionResponse)) error
	// TotalsAfter adds up a provider's messages by account, project and model:
	// those that came in after a mark, or all of them when the new mark has other
	// Corrections. It calls f once for each key.
	TotalsAfter(ctx context.Context, provider string, after TotalsMark, f func(TotalKey, ProjectTotal)) (TotalsMark, error)
	// SaveMemory keeps memory, but no shares of a provider whose Shares count
	// moved on.
	SaveMemory(ctx context.Context, memory map[WindowKey]WindowMemory, shares map[string]int64) error
}

// ReportStore answers usage reports. It reads the records of the window asked
// for, on connections that no routing question waits for.
type ReportStore interface {
	// SumUsage calls f with the sums of each value of q.By, any number of times
	// for the same one. Accounts are as the machines name them.
	SumUsage(ctx context.Context, q UsageQuery, f func(UsageKey, UsageSum)) error
	// LastStored is when any usage in the scope was last stored; 0 when that
	// isn't known.
	LastStored(ctx context.Context, scope UsageScope) (int64, error)
	Settings(ctx context.Context) (map[string]string, error)
}

// KeyStore finds access keys.
type KeyStore interface {
	// KeyNamed is the name of the key in use with this SHA-256 (hex), or "".
	KeyNamed(ctx context.Context, hash string) (string, error)
}

// PreferenceStore keeps each principal's own preferences.
type PreferenceStore interface {
	// UserPreferences are the zero ones when p saved none.
	UserPreferences(ctx context.Context, p Principal) (UserPreferences, error)
	// SaveUserPreferences puts prefs in place of all that p had.
	SaveUserPreferences(ctx context.Context, p Principal, prefs UserPreferences, at int64) error
}
