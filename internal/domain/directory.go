// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// IDs of Hive. They never change, unlike names, so match by them only. They
// are types of their own, so that an ID of Flow, whose projects are other
// ones, can't be taken for one.
type (
	HiveTeamID    string
	HiveProjectID string
)

// HiveProject is a project that a team owns in Hive.
type HiveProject struct {
	ID           HiveProjectID
	Name         string // for display; it can change
	LeadAgentIDs []string
}

// HiveTeam is a team of Hive.
type HiveTeam struct {
	ID       HiveTeamID
	Slug     string // doesn't change either; the policy names teams by it
	Name     string // for display; it can change
	Members  []Principal
	Projects []HiveProject
}

// Directory is what Hive says of its teams, at one version.
type Directory struct {
	ETag  string // to ask Hive with
	Teams []HiveTeam
}

// Check refuses a directory that can't be right, so that a broken answer never
// takes the place of a good one.
func (d *Directory) Check() error {
	if d.ETag == "" {
		return errors.New("the directory has no etag")
	}
	teams, slugs, projects := map[HiveTeamID]bool{}, map[string]bool{}, map[HiveProjectID]bool{}
	for _, t := range d.Teams {
		if t.ID == "" || t.Slug == "" || teams[t.ID] || slugs[t.Slug] {
			return fmt.Errorf("team %q (%s) lacks an ID or slug of its own", t.Slug, t.ID)
		}
		teams[t.ID], slugs[t.Slug] = true, true
		for _, p := range t.Projects {
			if p.ID == "" || projects[p.ID] {
				return fmt.Errorf("project %q of team %s lacks an ID of its own", p.ID, t.ID)
			}
			projects[p.ID] = true
		}
	}
	return nil
}

// Team finds a team by its ID.
func (d *Directory) Team(id HiveTeamID) (HiveTeam, bool) {
	return d.team(func(t HiveTeam) bool { return t.ID == id })
}

func (d *Directory) team(is func(HiveTeam) bool) (HiveTeam, bool) {
	if d == nil {
		return HiveTeam{}, false
	}
	i := slices.IndexFunc(d.Teams, is)
	if i < 0 {
		return HiveTeam{}, false
	}
	return d.Teams[i], true
}

// Project finds a project by its ID, and the team that owns it.
func (d *Directory) Project(id HiveProjectID) (p HiveProject, owner HiveTeam, ok bool) {
	is := func(p HiveProject) bool { return p.ID == id }
	owner, ok = d.team(func(t HiveTeam) bool { return slices.ContainsFunc(t.Projects, is) })
	if !ok {
		return HiveProject{}, HiveTeam{}, false
	}
	return owner.Projects[slices.IndexFunc(owner.Projects, is)], owner, true
}

// Members implements Teams. Without a directory no team is known; with one, a
// team that it lacks has nobody.
func (d *Directory) Members(slug string) ([]Principal, bool) {
	t, _ := d.team(func(t HiveTeam) bool { return t.Slug == slug })
	return t.Members, d != nil
}

// TeamsOf lists the teams that somebody is in.
func (d *Directory) TeamsOf(p Principal) []HiveTeamID {
	var teams []HiveTeamID
	if d != nil {
		for _, t := range d.Teams {
			if slices.Contains(t.Members, p) {
				teams = append(teams, t.ID)
			}
		}
	}
	return teams
}

// HiveAssociation is what Hive says of an agent now.
type HiveAssociation struct {
	Teams   []HiveTeamID    // that the agent is in
	LeadsOf []HiveProjectID // that name the agent as a Lead
}

// Agent finds an agent's teams and the projects that it leads. Hive doesn't
// say here which project another agent works on, and that is never guessed.
func (d *Directory) Agent(id string) HiveAssociation {
	var a HiveAssociation
	if d == nil || id == "" {
		return a
	}
	agent := Principal{Type: PrincipalMTLS, Name: strings.ToLower(id)}
	for _, t := range d.Teams {
		if slices.Contains(t.Members, agent) {
			a.Teams = append(a.Teams, t.ID)
		}
		for _, p := range t.Projects {
			if slices.Contains(p.LeadAgentIDs, id) {
				a.LeadsOf = append(a.LeadsOf, p.ID)
			}
		}
	}
	return a
}

// FlowOwnership says whose run it was: a snapshot that Flow took when it
// started the run, from FLOW_TEAM_ID, FLOW_PROJECT_ID and FLOW_INSTANCE_ID.
// Its project is one of Flow's, which is no project of Hive even when a board
// is named after one. "" is not known and stays so.
type FlowOwnership struct {
	TeamID     string
	ProjectID  string
	InstanceID string
}

// Attribution keeps the two apart: a run belongs to what Flow recorded, and
// what Hive says of the agent is only shown beside it.
type Attribution struct {
	Flow FlowOwnership
	Hive HiveAssociation
}

// Attribute puts together what is known of a run by an agent. Neither side
// fills in what the other lacks.
func Attribute(flow FlowOwnership, agentID string, d *Directory) Attribution {
	return Attribution{Flow: flow, Hive: d.Agent(agentID)}
}
