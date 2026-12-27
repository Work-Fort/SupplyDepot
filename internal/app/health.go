// SPDX-License-Identifier: Apache-2.0

// Package app holds Supply Depot's use cases. It reaches adapters only through
// the ports in internal/domain.
package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

const pingTimeout = 2 * time.Second

// Health says whether the service can do its work.
type Health struct{ db domain.Pinger }

// NewHealth returns a Health that checks db.
func NewHealth(db domain.Pinger) *Health { return &Health{db: db} }

// OK reports whether the database answers. The cause of a failure is logged
// and not returned, since the health endpoints need no sign-in.
func (h *Health) OK(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := h.db.Ping(ctx); err != nil {
		slog.Warn("health check: database does not answer", "err", err)
		return false
	}
	return true
}
