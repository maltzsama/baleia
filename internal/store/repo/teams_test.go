package repo

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/testdb"
)

func TestTeamsRoundTrip(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)

	ctx := context.Background()
	store := NewTeams(gdb)
	owner := createAPIKeyUser(t, gdb, "team-owner@example.test")
	member := createAPIKeyUser(t, gdb, "team-member@example.test")
	ownerID := PGUUID(string(owner.ID))
	memberID := PGUUID(string(member.ID))

	team, err := store.CreateTeam(ctx, db.CreateTeamParams{Name: "Data", CreatedBy: ownerID})
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if _, err := store.GetTeamByID(ctx, team.ID); err != nil {
		t.Fatalf("GetTeamByID: %v", err)
	}
	if list, err := store.ListTeams(ctx); err != nil || len(list) != 1 {
		t.Fatalf("ListTeams = %v, %v", list, err)
	}

	if _, err := store.AddTeamMember(ctx, db.AddTeamMemberParams{TeamID: team.ID, UserID: ownerID, Role: "owner"}); err != nil {
		t.Fatalf("AddTeamMember: %v", err)
	}
	if _, err := store.AddTeamMember(ctx, db.AddTeamMemberParams{TeamID: team.ID, UserID: memberID, Role: "member"}); err != nil {
		t.Fatalf("AddTeamMember: %v", err)
	}
	members, err := store.ListTeamMembers(ctx, team.ID)
	if err != nil || len(members) != 2 {
		t.Fatalf("ListTeamMembers = %v, %v", members, err)
	}
	teams, err := store.ListTeamsByUser(ctx, memberID)
	if err != nil || len(teams) != 1 {
		t.Fatalf("ListTeamsByUser = %v, %v", teams, err)
	}

	if _, err := store.UpdateTeamMemberRole(ctx, db.UpdateTeamMemberRoleParams{TeamID: team.ID, UserID: memberID, Role: "owner"}); err != nil {
		t.Fatalf("UpdateTeamMemberRole: %v", err)
	}
	repo := New(gdb)
	role, err := repo.GetTeamMemberRole(ctx, db.GetTeamMemberRoleParams{TeamID: team.ID, UserID: memberID})
	if err != nil || role != "owner" {
		t.Fatalf("GetTeamMemberRole = %q, %v; want owner", role, err)
	}
	if _, err := repo.GetTeamMemberRole(ctx, db.GetTeamMemberRoleParams{TeamID: team.ID, UserID: PGUUID(NewUUID())}); !errors.Is(err, db.ErrNoRows) {
		t.Fatalf("GetTeamMemberRole(non-member) = %v, want db.ErrNoRows", err)
	}
	if n, err := store.RemoveTeamMember(ctx, db.RemoveTeamMemberParams{TeamID: team.ID, UserID: memberID}); err != nil || n != 1 {
		t.Fatalf("RemoveTeamMember = %d, %v", n, err)
	}
	if err := store.DeleteTeam(ctx, team.ID); err != nil {
		t.Fatalf("DeleteTeam: %v", err)
	}
}

func TestTeams_UpdateTeamMemberRole(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	ctx := context.Background()
	store := NewTeams(gdb)
	repo := New(gdb)
	user := createAPIKeyUser(t, gdb, "role-change@example.test")
	userID := PGUUID(string(user.ID))
	team, err := store.CreateTeam(ctx, db.CreateTeamParams{Name: "Data", CreatedBy: userID})
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	key := db.GetTeamMemberRoleParams{TeamID: team.ID, UserID: userID}
	update := func(role string) (db.TeamMember, error) {
		return store.UpdateTeamMemberRole(ctx, db.UpdateTeamMemberRoleParams{TeamID: team.ID, UserID: userID, Role: role})
	}

	if _, err := update("owner"); !errors.Is(err, db.ErrNoRows) {
		t.Fatalf("update(non-member) = %v, want db.ErrNoRows", err)
	}
	if _, err := repo.GetTeamMemberRole(ctx, key); !errors.Is(err, db.ErrNoRows) {
		t.Fatalf("role after update(non-member) = %v, want db.ErrNoRows", err)
	}

	if _, err := store.AddTeamMember(ctx, db.AddTeamMemberParams{TeamID: team.ID, UserID: userID, Role: "member"}); err != nil {
		t.Fatalf("AddTeamMember: %v", err)
	}
	// The unchanged role comes first: MySQL reports no affected rows for it.
	for _, want := range []string{"member", "owner"} {
		row, err := update(want)
		if err != nil || row.Role != want {
			t.Fatalf("update(%s) = %q, %v", want, row.Role, err)
		}
		if role, err := repo.GetTeamMemberRole(ctx, key); err != nil || role != want {
			t.Fatalf("stored role = %q, %v; want %s", role, err, want)
		}
	}
}

// An update racing the member's insert either misses it or changes its role.
func TestTeams_UpdateRoleRacingAddMember(t *testing.T) {
	t.Parallel()
	gdb := testdb.New(t)
	ctx := context.Background()
	store := NewTeams(gdb)
	repo := New(gdb)
	owner := createAPIKeyUser(t, gdb, "role-race@example.test")
	team, err := store.CreateTeam(ctx, db.CreateTeamParams{Name: "Data", CreatedBy: PGUUID(string(owner.ID))})
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}

	for i := range 100 {
		user := createAPIKeyUser(t, gdb, fmt.Sprintf("role-race-%d@example.test", i))
		userID := PGUUID(string(user.ID))

		start := make(chan struct{})
		var addErr, updateErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, addErr = store.AddTeamMember(ctx, db.AddTeamMemberParams{TeamID: team.ID, UserID: userID, Role: "member"})
		}()
		go func() {
			defer wg.Done()
			<-start
			_, updateErr = store.UpdateTeamMemberRole(ctx, db.UpdateTeamMemberRoleParams{TeamID: team.ID, UserID: userID, Role: "owner"})
		}()
		close(start)
		wg.Wait()

		if addErr != nil {
			t.Fatalf("round %d: AddTeamMember: %v", i, addErr)
		}
		want := "owner"
		if errors.Is(updateErr, db.ErrNoRows) {
			want = "member"
		} else if updateErr != nil {
			t.Fatalf("round %d: UpdateTeamMemberRole: %v", i, updateErr)
		}
		role, err := repo.GetTeamMemberRole(ctx, db.GetTeamMemberRoleParams{TeamID: team.ID, UserID: userID})
		if err != nil || role != want {
			t.Fatalf("round %d: stored role = %q, %v; want %s (update err: %v)", i, role, err, want, updateErr)
		}
	}
}
