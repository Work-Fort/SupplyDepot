// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"reflect"
	"testing"
)

// TestAttribution: a board named after a product runs under Flow's umbrella
// project, and its agents belong to yet another project in Hive.
func cert(name string) Principal { return Principal{Type: PrincipalMTLS, Name: name} }

func TestAttribution(t *testing.T) {
	d := &Directory{ETag: "1", Teams: []HiveTeam{
		{ID: "tm_a", Slug: "moose", Members: []Principal{cert("elk-dev"), cert("elk-lead")}, Projects: []HiveProject{
			{ID: "prj_product", Name: "depot"}, {ID: "prj_home", Name: "elk", LeadAgentIDs: []string{"elk-lead"}}}},
		{ID: "tm_b", Slug: "other"},
	}}
	if err := d.Check(); err != nil {
		t.Fatal(err)
	}
	flow := FlowOwnership{TeamID: "tm_a", ProjectID: "prj_umbrella", InstanceID: "ins_depot"}
	if got := Attribute(flow, "elk-dev", d); !reflect.DeepEqual(got, Attribution{flow, HiveAssociation{Teams: []HiveTeamID{"tm_a"}}}) {
		t.Errorf("a worker: %+v", got)
	}
	if got := Attribute(flow, "elk-lead", d).Hive.LeadsOf; !reflect.DeepEqual(got, []HiveProjectID{"prj_home"}) {
		t.Errorf("a Lead: %+v", got)
	}
	// What isn't known stays unknown, on either side.
	if got := Attribute(FlowOwnership{InstanceID: "ins_depot"}, "elk-dev", d); got.Flow != (FlowOwnership{InstanceID: "ins_depot"}) {
		t.Errorf("Flow's side was filled in: %+v", got)
	}
	for _, agent := range []string{"", "depot", "moose", "stranger"} {
		if got := Attribute(flow, agent, d); !reflect.DeepEqual(got, Attribution{Flow: flow}) {
			t.Errorf("%q: %+v", agent, got)
		}
	}
	if got := Attribute(flow, "elk-dev", nil); !reflect.DeepEqual(got, Attribution{Flow: flow}) {
		t.Errorf("without a directory: %+v", got)
	}
	if _, _, ok := d.Project(HiveProjectID("prj_umbrella")); ok {
		t.Error("Flow's project was found in Hive")
	}
	if p, owner, ok := d.Project("prj_product"); !ok || p.Name != "depot" || owner.ID != "tm_a" {
		t.Errorf("project: %+v %+v", p, owner)
	}
	if team, ok := d.Team("tm_b"); !ok || team.Slug != "other" {
		t.Errorf("team: %+v", team)
	}
}

func TestBrokenDirectories(t *testing.T) {
	for name, d := range map[string]Directory{
		"no etag":     {},
		"no ID":       {ETag: "1", Teams: []HiveTeam{{Slug: "a"}}},
		"no slug":     {ETag: "1", Teams: []HiveTeam{{ID: "a"}}},
		"same slug":   {ETag: "1", Teams: []HiveTeam{{ID: "a", Slug: "x"}, {ID: "b", Slug: "x"}}},
		"two owners":  {ETag: "1", Teams: []HiveTeam{{ID: "a", Slug: "a", Projects: []HiveProject{{ID: "p"}}}, {ID: "b", Slug: "b", Projects: []HiveProject{{ID: "p"}}}}},
		"nameless ID": {ETag: "1", Teams: []HiveTeam{{ID: "a", Slug: "a", Projects: []HiveProject{{}}}}},
	} {
		if d.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
