// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Work-Fort/SupplyDepot/internal/domain"
)

func TestPolicyRevisions(t *testing.T) {
	s, ctx := open(t, filepath.Join(t.TempDir(), "x.db")), t.Context()
	if head, err := s.PolicyHead(ctx); head != 0 || err != nil {
		t.Errorf("head: %d, %v", head, err)
	}
	if r, err := s.PolicyRevision(ctx, 1); r != nil || err != nil {
		t.Errorf("no revision: %v, %v", r, err)
	}
	for i := range int64(3) {
		in := domain.PolicyRevision{Text: "{}", By: "user:kim", Note: "n", RolledBackFrom: i}
		saved, err := s.SavePolicy(ctx, i, in)
		if err != nil || saved.Revision != i+1 || len(saved.SHA256) != 64 {
			t.Fatalf("save: %+v, %v", saved, err)
		}
		if got, err := s.PolicyRevision(ctx, i+1); err != nil || !reflect.DeepEqual(got, saved) {
			t.Errorf("read: %+v, not %+v, %v", got, saved, err)
		}
	}
	if _, err := s.SavePolicy(ctx, 2, domain.PolicyRevision{Text: "{}"}); !errors.Is(err, domain.ErrPolicyMoved) {
		t.Errorf("save on an old one: %v", err)
	}
	if list, err := s.PolicyRevisions(ctx, 3, 1); err != nil || len(list) != 1 || list[0].Revision != 2 {
		t.Errorf("list: %+v, %v", list, err)
	}
}

func TestOldPolicyIsAdoptedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	s := open(t, path)
	set := func(text string) {
		t.Helper()
		if _, err := s.write.Exec("INSERT INTO settings VALUES (?, ?)", domain.SettingPolicy, text); err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
		s = open(t, path)
	}
	set(`{`)
	if head, err := s.PolicyHead(t.Context()); head != 0 || err != nil {
		t.Errorf("adopted what can't be read: %d, %v", head, err)
	}
	if _, err := s.write.Exec("DELETE FROM settings"); err != nil {
		t.Fatal(err)
	}
	const text = `{"allot": []} // ours`
	set(text)
	if r, err := s.PolicyRevision(t.Context(), 1); err != nil || r == nil || r.Text != text {
		t.Errorf("adopted: %+v, %v", r, err)
	}
	if settings, err := s.Settings(t.Context()); err != nil || len(settings) != 0 {
		t.Errorf("the setting stays: %v, %v", settings, err)
	}
}

func TestDirectoryIsKept(t *testing.T) {
	s, ctx, at := open(t, filepath.Join(t.TempDir(), "x.db")), t.Context(), time.UnixMilli(5000)
	d := &domain.Directory{ETag: "1", Teams: []domain.HiveTeam{{ID: "tm_1", Slug: "a",
		Members: []domain.Principal{{Type: domain.PrincipalUser, Name: "kim"}}}}}
	if err := s.SaveDirectory(ctx, "a", d, at); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveDirectory(ctx, "a", nil, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, checked, err := s.LoadDirectory(ctx, "a"); err != nil || !reflect.DeepEqual(got, d) || !checked.Equal(at.Add(time.Second)) {
		t.Errorf("kept: %+v at %v, %v", got, checked, err)
	}
	if got, _, err := s.LoadDirectory(ctx, "another"); got != nil || err != nil {
		t.Errorf("another Hive's: %+v, %v", got, err)
	}
}
