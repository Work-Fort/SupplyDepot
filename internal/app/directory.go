// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

const (
	directoryEvery = time.Minute
	// directoryMaxAge is how long a team's grants go on without word from Hive.
	directoryMaxAge = 15 * time.Minute
)

// Directory follows Hive's team directory. A nil one knows no team.
type Directory struct {
	source domain.DirectorySource
	cache  domain.DirectoryCache
	now    func() time.Time

	mu      sync.Mutex
	last    *domain.Directory
	checked time.Time // when Hive last said that last holds
}

// NewDirectory returns a Directory with what cache has kept of source's.
func NewDirectory(ctx context.Context, source domain.DirectorySource, cache domain.DirectoryCache, now func() time.Time) *Directory {
	d := &Directory{source: source, cache: cache, now: now}
	last, at, err := cache.LoadDirectory(ctx, source.URL())
	if err != nil {
		slog.Warn("hive: the kept directory can't be used", "err", err)
		return d
	}
	d.last, d.checked = last, at
	return d
}

// Run follows Hive until ctx ends. When Hive can't be asked, or sends what
// can't be right, the last directory stays.
func (d *Directory) Run(ctx context.Context) {
	timer := time.NewTicker(directoryEvery)
	defer timer.Stop()
	for {
		if err := d.Sync(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("hive: could not read the team directory", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

// Sync asks Hive once.
func (d *Directory) Sync(ctx context.Context) error {
	d.mu.Lock()
	etag := ""
	if d.last != nil {
		etag = d.last.ETag
	}
	d.mu.Unlock()
	at := d.now() // before asking, so that an answer never seems newer than it is
	next, err := d.source.Fetch(ctx, etag)
	if err != nil {
		return err
	}
	if next != nil {
		if err := next.Check(); err != nil {
			return err
		}
	}
	d.mu.Lock()
	if next != nil {
		d.last = next
	}
	d.checked = at
	d.mu.Unlock()
	return d.cache.SaveDirectory(ctx, d.source.URL(), next, at)
}

// Current is the directory if Hive confirmed it recently enough to decide by,
// else nil.
func (d *Directory) Current() *domain.Directory {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if age := d.now().Sub(d.checked); age > directoryMaxAge || age < -directoryMaxAge {
		return nil
	}
	return d.last
}

// Checked is when Hive last confirmed the directory; zero when never.
func (d *Directory) Checked() time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.checked
}
