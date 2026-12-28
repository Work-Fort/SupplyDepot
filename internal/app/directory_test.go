// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

type fakeHive struct {
	next  *domain.Directory
	err   error
	asked string
}

func (*fakeHive) URL() string { return "https://hive.example" }

func (h *fakeHive) Fetch(_ context.Context, etag string) (*domain.Directory, error) {
	h.asked = etag
	return h.next, h.err
}

type fakeCache struct {
	d  *domain.Directory
	at time.Time
}

func (c *fakeCache) SaveDirectory(_ context.Context, _ string, d *domain.Directory, at time.Time) error {
	if d != nil {
		c.d = d
	}
	c.at = at
	return nil
}

func (c *fakeCache) LoadDirectory(context.Context, string) (*domain.Directory, time.Time, error) {
	return c.d, c.at, nil
}

func TestDirectoryGoesStale(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	clock := func() time.Time { return now }
	first := &domain.Directory{ETag: "1", Teams: []domain.HiveTeam{{ID: "tm_1", Slug: "moose"}}}
	hive, cache := &fakeHive{next: first}, &fakeCache{}
	d := NewDirectory(t.Context(), hive, cache, clock)
	sync := func(ok bool) {
		t.Helper()
		if err := d.Sync(t.Context()); (err == nil) != ok {
			t.Errorf("sync: %v", err)
		}
	}
	if d.Current() != nil {
		t.Error("a directory before the first answer")
	}
	sync(true)
	if d.Current() != first {
		t.Error("not the first directory")
	}

	hive.next = &domain.Directory{} // broken
	sync(false)
	hive.next, hive.err = nil, errors.New("away")
	now = now.Add(directoryMaxAge)
	sync(false)
	if d.Current() != first || hive.asked != "1" {
		t.Errorf("a short outage: %v, asked with %q", d.Current(), hive.asked)
	}
	now = now.Add(time.Second)
	if d.Current() != nil {
		t.Error("decides by a stale directory")
	}
	if again := NewDirectory(t.Context(), hive, cache, clock); again.Current() != nil {
		t.Error("a restart made it fresh")
	}

	hive.err = nil // not modified
	sync(true)
	if d.Current() != first {
		t.Error("not confirmed")
	}
	if again := NewDirectory(t.Context(), hive, cache, clock); again.Current() != first {
		t.Error("not kept across a restart")
	}
}
