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

// stack is what the tests work on: a user signed in through Keycloak, with the
// lake catalog of Polaris granted to their workspace.
type stack struct {
	admin, user *client
	workspace   string
	connection  string
	catalog     string
}

// setUp creates, over the API, what is not there yet, so the suite runs again
// on the database of an earlier run.
func setUp(t *testing.T) stack {
	t.Helper()
	s := stack{admin: newClient(t), user: newClient(t)}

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
	// A sign-in through the provider gives no workspace of its own.
	var mine []named
	s.user.do(http.MethodGet, "/workspaces", nil, &mine)
	if s.workspace = find(mine, "sqe-e2e"); s.workspace == "" {
		s.workspace = s.shareWorkspace(t)
	}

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

	var grants []struct {
		CatalogID string `json:"catalog_id"`
	}
	s.admin.do(http.MethodGet, "/workspaces/"+s.workspace+"/catalog-access", nil, &grants)
	if len(grants) == 0 {
		s.admin.do(http.MethodPost, "/workspaces/"+s.workspace+"/catalog-access", map[string]string{"catalog_id": s.catalog}, nil)
	}
	return s
}

// shareWorkspace puts the user in the shared workspace of the suite.
func (s stack) shareWorkspace(t *testing.T) string {
	t.Helper()
	var teams, workspaces []named
	s.admin.do(http.MethodGet, "/teams", nil, &teams)
	team := find(teams, "sqe-e2e")
	if team == "" {
		var created named
		s.admin.do(http.MethodPost, "/teams", map[string]string{"name": "sqe-e2e"}, &created)
		team = created.ID
	}
	var me struct{ ID string }
	s.user.do(http.MethodGet, "/auth/me", nil, &me)
	// A run that stopped halfway leaves the user in the team.
	status, body := s.admin.call(http.MethodPost, "/teams/"+team+"/members", map[string]string{"user_id": me.ID, "role": "member"})
	if status != http.StatusCreated && status != http.StatusConflict {
		t.Fatalf("add the user to the team: HTTP %d: %s", status, body)
	}
	s.admin.do(http.MethodGet, "/workspaces", nil, &workspaces)
	id := find(workspaces, "sqe-e2e")
	if id == "" {
		var created named
		s.admin.do(http.MethodPost, "/workspaces", map[string]string{"name": "sqe-e2e", "type": "shared", "owner_team_id": team}, &created)
		id = created.ID
	}
	s.admin.do(http.MethodPost, "/workspaces/"+id+"/members",
		map[string]string{"email": userName + "@sqe.e2e.test", "role": "editor"}, nil)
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
