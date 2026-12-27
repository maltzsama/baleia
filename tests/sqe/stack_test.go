//go:build sqee2e

package sqe_test

import (
	"net/http"
	"os"
	"slices"
	"testing"
)

const (
	adminEmail    = "admin@sqe.e2e.test"
	adminPassword = "sqe-e2e-admin-password"
	userName      = "alice"
	userPassword  = "sqe-e2e-password"
	lake          = "lake"
	vault         = "vault"
)

type named struct {
	ID   string
	Name string
	Kind string
}

// find returns the item of a list with this name, "" when there is none.
func find(items []named, name string) string {
	i := slices.IndexFunc(items, func(n named) bool { return n.Name == name })
	if i < 0 {
		return ""
	}
	return items[i].ID
}

// stack is what the tests work on: alice (user) and bob, signed in through
// Keycloak, and two workspaces. workspace has the lake catalog of Polaris only,
// and alice; both has lake and vault, and the two of them.
type stack struct {
	admin, user, bob *client
	workspace, both  string
	connection       string
	catalog, vault   string
}

// setUp creates, over the API, what is not there yet, so the suite runs again
// on the database of an earlier run.
func setUp(t *testing.T) stack {
	t.Helper()
	s := stack{admin: newClient(t), user: newClient(t), bob: newClient(t)}

	var session struct{ Token string }
	status, _ := s.admin.call(http.MethodPost, "/setup/admin", map[string]string{"name": "Admin", "email": adminEmail, "password": adminPassword})
	if status != http.StatusCreated && status != http.StatusConflict {
		t.Fatalf("create the first admin: HTTP %d", status)
	}
	s.admin.do(http.MethodPost, "/auth/login", map[string]string{"email": adminEmail, "password": adminPassword}, &session)
	s.admin.token = session.Token

	var providers []named
	s.admin.do(http.MethodGet, "/admin/identity-providers", nil, &providers)
	provider := find(providers, "keycloak")
	if provider == "" {
		var created named
		s.admin.do(http.MethodPost, "/admin/identity-providers", map[string]any{
			"name": "keycloak", "type": "oidc",
			"oidc": map[string]any{
				"issuer_url": "https://" + keycloakHost + "/realms/sqe-e2e",
				"client_id":  "baleia", "client_secret": "sqe-e2e-client-secret-not-for-production",
				"auto_create": true, "allowed_email_domains": []string{"sqe.e2e.test"}, "default_role": "member",
			},
		}, &created)
		provider = created.ID
	}

	s.user.signInWithKeycloak(provider, userName, userPassword)
	s.bob.signInWithKeycloak(provider, "bob", userPassword)
	// A sign-in through the provider gives no workspace of its own.
	s.workspace = s.shareWorkspace(t, "sqe-e2e", s.user)
	s.both = s.shareWorkspace(t, "sqe-e2e-vault", s.user, s.bob)

	registration := map[string]any{"catalogs": []map[string]string{{"name": lake}}, "warehouse": lake}
	var connections []named
	s.admin.do(http.MethodGet, "/catalog-connections", nil, &connections)
	if s.connection = find(connections, "lake-polaris"); s.connection == "" {
		var created named
		s.admin.do(http.MethodPost, "/catalog-connections", map[string]any{
			"name": "lake-polaris", "type": "polaris",
			"config": map[string]string{
				"url": "http://polaris:8181", "realm": "POLARIS", "client_id": "root", "user_identity": "true",
				"storage.endpoint": "http://rustfs:9000", "storage.region": "us-east-1", "storage.path_style": "true",
			},
			"credentials": map[string]string{"client_secret": "sqe-e2e-polaris-secret"},
			// Registered without a Trino name: no engine is involved yet.
			"catalog_registration": registration,
		}, &created)
		s.connection = created.ID
	}

	var catalogs []named
	s.admin.do(http.MethodGet, "/connections/"+s.connection+"/catalogs", nil, &catalogs)
	if s.catalog = find(catalogs, lake); s.catalog == "" {
		t.Fatalf("the connection has no %s catalog: %v", lake, catalogs)
	}

	// Another warehouse of the same Polaris is a registration of its own.
	if s.vault = find(catalogs, vault); s.vault == "" {
		var created []named
		s.admin.do(http.MethodPost, "/connections/"+s.connection+"/catalogs",
			map[string]any{"catalogs": []map[string]string{{"name": vault}}, "warehouse": vault}, &created)
		s.vault = find(created, vault)
	}

	s.grant(t, s.workspace, s.catalog)
	s.grant(t, s.both, s.catalog)
	s.grant(t, s.both, s.vault)
	return s
}

// grant gives a workspace a catalog it does not have yet.
func (s stack) grant(t *testing.T, workspaceID, catalogID string) {
	t.Helper()
	var grants []struct {
		CatalogID string `json:"catalog_id"`
	}
	s.admin.do(http.MethodGet, "/workspaces/"+workspaceID+"/catalog-access", nil, &grants)
	for _, g := range grants {
		if g.CatalogID == catalogID {
			return
		}
	}
	s.admin.do(http.MethodPost, "/workspaces/"+workspaceID+"/catalog-access", map[string]string{"catalog_id": catalogID}, nil)
}

// shareWorkspace puts the users in the shared workspace of this name.
func (s stack) shareWorkspace(t *testing.T, name string, users ...*client) string {
	t.Helper()
	var teams, workspaces []named
	s.admin.do(http.MethodGet, "/teams", nil, &teams)
	team := find(teams, "sqe-e2e")
	if team == "" {
		var created named
		s.admin.do(http.MethodPost, "/teams", map[string]string{"name": "sqe-e2e"}, &created)
		team = created.ID
	}
	s.admin.do(http.MethodGet, "/workspaces", nil, &workspaces)
	id := find(workspaces, name)
	for _, user := range users {
		var mine []named
		user.do(http.MethodGet, "/workspaces", nil, &mine)
		if found := find(mine, name); found != "" {
			id = found
			continue
		}
		var me struct{ ID, Email string }
		user.do(http.MethodGet, "/auth/me", nil, &me)
		// The user may be in the team for another workspace.
		status, body := s.admin.call(http.MethodPost, "/teams/"+team+"/members", map[string]string{"user_id": me.ID, "role": "member"})
		if status != http.StatusCreated && status != http.StatusConflict {
			t.Fatalf("add the user to the team: HTTP %d: %s", status, body)
		}
		if id == "" {
			var created named
			s.admin.do(http.MethodPost, "/workspaces", map[string]string{"name": name, "type": "shared", "owner_team_id": team}, &created)
			id = created.ID
		}
		s.admin.do(http.MethodPost, "/workspaces/"+id+"/members",
			map[string]string{"email": me.Email, "role": "editor"}, nil)
	}
	return id
}

// sqeEngine registers SQE, once, and returns its id.
func (s stack) sqeEngine(t *testing.T) string {
	t.Helper()
	var engines []named
	s.admin.do(http.MethodGet, "/engines", nil, &engines)
	if id := find(engines, "sqe"); id != "" {
		return id
	}
	var created named
	s.admin.do(http.MethodPost, "/engines", sqeRegistration(t, s.connection), &created)
	return created.ID
}

func sqeRegistration(t *testing.T, connectionID string) map[string]any {
	t.Helper()
	ca, err := os.ReadFile(env(t, "SQE_E2E_CA_FILE"))
	if err != nil {
		t.Fatalf("read the CA of the stack: %v", err)
	}
	return map[string]any{
		"name": "sqe", "catalog_connection_id": connectionID,
		"connection": map[string]any{
			"name": "sqe", "type": "sqe",
			"config": map[string]string{"host": "sqe", "port": "50051", "tls": "true", "ca_cert": string(ca)},
		},
	}
}

// trinoEngine returns the chart's Trino, with the lake catalog bound to it.
func (s stack) trinoEngine(t *testing.T) string {
	t.Helper()
	var engines []named
	s.admin.do(http.MethodGet, "/engines", nil, &engines)
	i := slices.IndexFunc(engines, func(n named) bool { return n.Kind == "trino" })
	if i < 0 {
		t.Fatalf("no Trino engine: %v", engines)
	}
	id := engines[i].ID
	var bindings []struct {
		EngineID string `json:"engine_id"`
	}
	s.admin.do(http.MethodGet, "/catalogs/"+s.catalog+"/bindings", nil, &bindings)
	if !slices.ContainsFunc(bindings, func(b struct {
		EngineID string `json:"engine_id"`
	}) bool {
		return b.EngineID == id
	}) {
		s.admin.do(http.MethodPost, "/catalogs/"+s.catalog+"/bindings", map[string]string{"engine_id": id, "engine_catalog_name": lake}, nil)
	}
	return id
}

// target runs on the lake catalog of one engine, in the schema of the tests.
func (s stack) target(engineID string) map[string]string {
	return map[string]string{"catalog_id": s.catalog, "engine_id": engineID, "schema": "e2e"}
}
