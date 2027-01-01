package api

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// This file is the guard rail of the authorization rework (#16): every
// operation of the generated StrictServerInterface and every hand-registered
// chi route must be listed below with how it is protected. A new handler that
// is not listed fails the build, and a listed handler whose body no longer
// contains the check it declares fails too, so the table cannot drift into
// documentation.
//
// The check is structural (the handler's body must call the named guard), not a
// behavioral proof: the behavior of each guard is pinned by the handler tests
// and by internal/authz.

type accessKind string

const (
	// kindPublic is reachable without a token. For strict operations it must match
	// publicOps in internal/server/server.go.
	kindPublic accessKind = "public"
	// kindAuthenticated needs a valid token and nothing else (the data is not
	// sensitive or the action only affects the caller's own session). The reason
	// is required.
	kindAuthenticated accessKind = "authenticated"
	// kindSelf scopes everything to the caller.
	kindSelf accessKind = "self"
	// kindAdmin is for global administrators only.
	kindAdmin accessKind = "admin"
	// kindChecked runs the listed guards (authz checks, workspace membership).
	kindChecked accessKind = "checked"
	// kindStub is a placeholder that answers a constant; it must not touch the
	// receiver (no database, no Trino).
	kindStub accessKind = "stub"
)

type access struct {
	kind  accessKind
	calls []string // calls the handler body must contain
	why   string   // required for kindAuthenticated
	pkg   string   // routes only: directory of the handler, default "."
	order []string // calls that must occur in this order
}

// authorizationMatrixRow is the reviewable contract for one protected entry.
// The named handler guard remains the source of truth for checked operations;
// this row records what the coverage audit knows about the enforcement plane
// without introducing a second authorization implementation.
type authorizationMatrixRow struct {
	name          string
	actor         string
	globalRole    string
	workspaceRole string
	scope         string
	denial        string
	action        string
}

func hasCall(a access, names ...string) bool {
	for _, wanted := range names {
		for _, call := range a.calls {
			if call == wanted {
				return true
			}
		}
	}
	return false
}

func matrixRow(name string, a access) authorizationMatrixRow {
	row := authorizationMatrixRow{name: name}
	switch a.kind {
	case kindPublic:
		row.actor = "anonymous"
		row.globalRole = "none"
		row.workspaceRole = "none"
		row.scope = "public"
		row.denial = "none"
		row.action = "public"
	case kindAuthenticated:
		row.actor = "authenticated user"
		row.globalRole = "any"
		row.workspaceRole = "none"
		row.scope = "caller-independent"
		row.denial = "401"
		row.action = "none (no allowed_actions/global_actions projection)"
	case kindSelf:
		row.actor = "authenticated user"
		row.globalRole = "any"
		row.workspaceRole = "none"
		row.scope = "caller"
		row.denial = "401 or resource-specific"
		row.action = "none (no allowed_actions/global_actions projection)"
	case kindAdmin:
		row.actor = "human user"
		row.globalRole = "admin"
		row.workspaceRole = "none"
		row.scope = "global administration"
		row.denial = "403"
		row.action = "global_actions (admin plane)"
	case kindChecked:
		row.actor = "authenticated principal"
		row.globalRole = "not required unless the guard says admin"
		row.workspaceRole = "not required unless the guard says workspace role"
		row.denial = "guard-defined 403/404"
		row.action = "none (handler-level guard)"
		switch {
		case hasCall(a, "RequireAdmin", "RoleFromContext"):
			row.scope = "global administration"
			row.globalRole = "admin"
			row.workspaceRole = "none"
			row.denial = "403"
			row.action = "global_actions (admin plane)"
		case hasCall(a, "authorizeMemberWrite"):
			row.scope = "workspace administration"
			row.globalRole = "none"
			row.workspaceRole = "workspace admin"
			row.denial = "404 when workspace is invisible; 403 otherwise"
		case hasCall(a, "bindingAccess", "managedBinding"):
			row.scope = "admin plane resource ownership"
			row.globalRole = "admin or catalog and engine owner"
			row.workspaceRole = "none"
			row.denial = "404 when invisible; 403 when visible but insufficient"
		case hasCall(a, "dataPolicyCatalog", "policyAccess"):
			row.scope = "admin plane resource ownership"
			row.globalRole = "admin or owner of the catalog's connection"
			row.workspaceRole = "none"
			row.denial = "404 when invisible; 403 when visible but insufficient"
		case hasCall(a, "globalAdmin"):
			row.scope = "global administration"
			row.globalRole = "admin"
			row.workspaceRole = "none"
			row.denial = "403"
		case hasCall(a, "authorized"):
			row.actor = "OPA bundle token"
			row.globalRole = "none"
			row.workspaceRole = "none"
			row.scope = "data policy bundle and status"
			row.denial = "401, or 404 while data policies are off"
		case hasCall(a, "maintenanceTable", "catalogForMonitoring"):
			row.scope = "catalog monitoring resource"
			row.globalRole = "admin or catalog owner"
			row.workspaceRole = "none"
			row.denial = "404 when invisible; 403 when visible but insufficient"
		case hasCall(a, "Team"):
			row.scope = "team visibility"
			row.globalRole = "admin or team member"
			row.workspaceRole = "none"
			row.denial = "404 when invisible; 403 when visible but insufficient"
		case hasCall(a, "Handler"):
			row.actor = "agent token"
			row.globalRole = "none"
			row.workspaceRole = "agent-scoped"
			row.scope = "MCP agent authentication"
			row.denial = "401 or resource-specific 404"
		case hasCall(a, "ConstantTimeCompare"):
			row.actor = "internal event token"
			row.globalRole = "none"
			row.workspaceRole = "none"
			row.scope = "internal event ingestion"
			row.denial = "401"
		case hasCall(a, "MayStream"):
			row.actor = "authenticated session"
			row.globalRole = "none, or admin"
			row.workspaceRole = "workspace member who ran it, or workspace owner"
			row.scope = "execution stream"
			row.denial = "401 or 404"
		case hasCall(a, "Connection", "Catalog", "CatalogOfConnection", "Engine"):
			row.scope = "admin plane resource ownership"
			row.globalRole = "admin or resource owner"
			row.workspaceRole = "none"
			row.denial = "404 when invisible; 403 when visible but insufficient"
		case hasCall(a, "serviceAccountManager", "managedServiceAccount"):
			row.scope = "service-account management plane"
			row.globalRole = "admin or workspace manager"
			row.workspaceRole = "workspace admin where applicable"
			row.denial = "404 when invisible; 403 when visible but insufficient"
		case hasCall(a, "webhookManager"):
			row.scope = "workspace administration"
			row.globalRole = "admin where applicable"
			row.workspaceRole = "workspace admin"
			row.denial = "404 when invisible; 403 when below admin"
		case hasCall(a, "contentSpace", "spaceForWrite", "requireSpace"):
			row.scope = "workspace data plane plus space ceiling"
			row.workspaceRole = "workspace role capped by space role"
			row.denial = "404 when invisible; 403 when below required role"
		case hasCall(a, "metadataWorkspace", "requireWorkspaceAccess", "Workspace", "wsMember"):
			row.scope = "workspace data plane"
			row.workspaceRole = "workspace member or stronger"
			row.denial = "404 when not a member; 403 when visible but insufficient"
		case hasCall(a, "PrincipalFromContext"):
			row.scope = "caller or resource guard"
			row.denial = "guard-defined 403/404"
		default:
			row.scope = "named handler guards"
		}
	case kindStub:
		row.actor = "none"
		row.globalRole = "none"
		row.workspaceRole = "none"
		row.scope = "constant response"
		row.denial = "none"
		row.action = "none (stub)"
	}
	if a.kind == kindChecked {
		switch {
		case hasCall(a, "workspaceAdmin", "catalogOwner"):
			row.action = "allowed_actions:catalog_grant.*"
		case hasCall(a, "authorizeMemberWrite"):
			row.action = "allowed_actions:workspace.manage_members"
		case hasCall(a, "bindingAccess", "managedBinding"):
			row.action = "allowed_actions:catalog_binding.*"
		case hasCall(a, "serviceAccountManager", "managedServiceAccount"):
			row.action = "allowed_actions:service_account.*"
		case hasCall(a, "asAgentOwner", "agentScope", "agentOwned"):
			row.action = "allowed_actions:agent.*"
		case hasCall(a, "Connection"):
			row.action = "allowed_actions:catalog_connection.*"
		case hasCall(a, "Catalog", "CatalogOfConnection"):
			row.action = "allowed_actions:catalog.*"
		case hasCall(a, "Engine"):
			row.action = "allowed_actions:engine.*"
		case hasCall(a, "contentSpace", "spaceForWrite", "requireSpace"):
			row.action = "allowed_actions:workspace/content.*"
		case hasCall(a, "Workspace", "metadataWorkspace", "requireWorkspaceAccess", "wsMember"):
			row.action = "allowed_actions:workspace.*"
		case hasCall(a, "maintenanceTable", "catalogForMonitoring"):
			row.action = "allowed_actions:table_maintenance.*"
		case hasCall(a, "dataPolicyCatalog", "policyAccess"):
			row.action = "allowed_actions:catalog.manage_data_policies"
		case hasCall(a, "globalAdmin"):
			row.action = "global_actions:manage_data_policies"
		}
	}
	return row
}

func TestAuthorizationMatrix(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		access access
		want   authorizationMatrixRow
	}{
		"global admin": {
			access: access{kind: kindAdmin, calls: []string{"RoleFromContext"}},
			want: authorizationMatrixRow{
				actor: "human user", globalRole: "admin", workspaceRole: "none",
				scope: "global administration", denial: "403", action: "global_actions (admin plane)",
			},
		},
		"admin plane owner": {
			access: checked("Catalog"),
			want: authorizationMatrixRow{
				actor: "authenticated principal", globalRole: "admin or resource owner",
				workspaceRole: "none", scope: "admin plane resource ownership",
				denial: "404 when invisible; 403 when visible but insufficient",
				action: "allowed_actions:catalog.*",
			},
		},
		"workspace data plane": {
			access: checked("metadataWorkspace"),
			want: authorizationMatrixRow{
				actor:         "authenticated principal",
				globalRole:    "not required unless the guard says admin",
				workspaceRole: "workspace member or stronger",
				scope:         "workspace data plane",
				denial:        "404 when not a member; 403 when visible but insufficient",
				action:        "allowed_actions:workspace.*",
			},
		},
		"space ceiling": {
			access: checked("contentSpace", "spaceForWrite"),
			want: authorizationMatrixRow{
				actor:         "authenticated principal",
				globalRole:    "not required unless the guard says admin",
				workspaceRole: "workspace role capped by space role",
				scope:         "workspace data plane plus space ceiling",
				denial:        "404 when invisible; 403 when below required role",
				action:        "allowed_actions:workspace/content.*",
			},
		},
		"workspace member set": {
			access: checked("authorizeMemberWrite", "GetUserByID"),
			want: authorizationMatrixRow{
				actor:         "authenticated principal",
				globalRole:    "none",
				workspaceRole: "workspace admin",
				scope:         "workspace administration",
				denial:        "404 when workspace is invisible; 403 otherwise",
				action:        "allowed_actions:workspace.manage_members",
			},
		},
		"workspace member add": {
			access: checked("authorizeMemberWrite", "GetUserByEmail"),
			want: authorizationMatrixRow{
				actor:         "authenticated principal",
				globalRole:    "none",
				workspaceRole: "workspace admin",
				scope:         "workspace administration",
				denial:        "404 when workspace is invisible; 403 otherwise",
				action:        "allowed_actions:workspace.manage_members",
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := matrixRow(name, tc.access)
			if got.actor != tc.want.actor || got.globalRole != tc.want.globalRole ||
				got.workspaceRole != tc.want.workspaceRole || got.scope != tc.want.scope ||
				got.denial != tc.want.denial || got.action != tc.want.action {
				t.Fatalf("matrixRow() = %#v, want fields %#v", got, tc.want)
			}
		})
	}
}

var (
	selfID        = []string{"UserIDFromContext"}
	selfPrincipal = []string{"PrincipalFromContext"}
	adminRole     = []string{"RoleFromContext"}
	wsMember      = []string{"requireWorkspaceAccess"}
)

func checked(calls ...string) access {
	return access{kind: kindChecked, calls: calls, order: calls}
}

func checkedBefore(calls ...string) access {
	return access{kind: kindChecked, calls: calls, order: calls}
}

var operationAccess = map[string]access{
	// ── public (see publicOps in internal/server/server.go)
	"GetSetupStatus":       {kind: kindPublic},
	"GetSQEScopeKeys":      {kind: kindPublic},
	"CreateFirstAdmin":     {kind: kindPublic},
	"Login":                {kind: kindPublic},
	"ListAuthProviders":    {kind: kindPublic},
	"ListOIDCProviders":    {kind: kindPublic},
	"OidcRedirect":         {kind: kindPublic},
	"OidcCallback":         {kind: kindPublic},
	"RequestPasswordReset": {kind: kindPublic},
	"ConfirmPasswordReset": {kind: kindPublic},
	"RefreshToken":         {kind: kindPublic},
	"Logout":               {kind: kindPublic},

	// ── any valid token
	"ListConnectionProviders":  {kind: kindAuthenticated, why: "static provider metadata (kinds and config schemas), no tenant data"},
	"ListConnectionCategories": {kind: kindAuthenticated, why: "static category metadata (display names, descriptions, ordering), no tenant data"},
	"GetDialect":               {kind: kindAuthenticated, why: "static dialect metadata (keyword and function lists), no tenant data"},
	"SplitStatements":          {kind: kindAuthenticated, why: "splits the caller's own text with static rules; reads no data"},
	"PreviewCron":              {kind: kindAuthenticated, why: "parses the caller's own cron expression with static rules; reads no data"},
	"ExplainSQL":               {kind: kindAuthenticated, why: "rewrites the caller's own text with static dialect rules; reads no data"},
	"GenerateViewSQL":          {kind: kindAuthenticated, why: "wraps the caller's own query in a CREATE VIEW with static dialect rules; reads no data and runs nothing"},
	"IssueWsTicket":            {kind: kindAuthenticated, why: "issues a single-use ticket for the caller's own session"},

	// ── scoped to the caller
	"GetMe":                   {kind: kindSelf, calls: selfID},
	"GetProfile":              {kind: kindSelf, calls: selfID},
	"UpdateProfile":           {kind: kindSelf, calls: selfID},
	"UpdatePassword":          {kind: kindSelf, calls: selfID},
	"ListApiKeys":             {kind: kindSelf, calls: selfID},
	"CreateApiKey":            {kind: kindSelf, calls: selfID},
	"DeleteApiKey":            {kind: kindSelf, calls: selfID},
	"ListWorkspaces":          {kind: kindSelf, calls: selfID},
	"ListCatalogConnections":  {kind: kindSelf, calls: selfPrincipal},                  // the caller's connections; admin sees all
	"CreateCatalogConnection": checked("PrincipalFromContext", "mayManageConnections"), // admins by default; "everyone" with BALEIA_CONNECTIONS_CREATE=everyone, #512; becomes the owner
	"ListTeams":               {kind: kindSelf, calls: selfPrincipal},                  // the caller's teams; admin sees all
	"ListAttention":           {kind: kindSelf, calls: selfPrincipal},                  // items scoped to what the caller can act on
	"ListEngines":             {kind: kindSelf, calls: selfPrincipal},                  // engines on the caller's connections; admin sees all
	"ListAgents":              {kind: kindSelf, calls: selfPrincipal},                  // the caller's agents; admin may list all with all=true
	"CreateAgent":             {kind: kindSelf, calls: selfPrincipal},                  // owner is the caller
	"GetAgent":                {kind: kindSelf, calls: selfPrincipal},                  // owner or admin
	"UpdateAgent":             {kind: kindSelf, calls: selfPrincipal},                  // owner; admin may only disable
	"DeleteAgent":             {kind: kindSelf, calls: selfPrincipal},                  // owner or admin
	"ListAgentTokens":         {kind: kindSelf, calls: selfPrincipal},                  // owner or admin; never the secret
	"CreateAgentToken":        {kind: kindSelf, calls: selfPrincipal},                  // owner only
	"RevokeAgentToken":        {kind: kindSelf, calls: selfPrincipal},                  // owner only
	"GetAgentPolicy":          {kind: kindSelf, calls: selfPrincipal},                  // owner or admin
	"PutAgentPolicy":          {kind: kindSelf, calls: selfPrincipal},                  // owner or admin
	"GetAgentsMeta":           {kind: kindSelf, calls: selfPrincipal},                  // any authenticated user; static metadata
	"GetAgentEligibility":     {kind: kindSelf, calls: selfPrincipal},                  // owner or admin

	// ── assistant (#62)
	"GetAssistantStatus":          {kind: kindSelf, calls: selfPrincipal},
	"ListAssistantConversations":  checked("PrincipalFromContext", "requireWorkspaceAccess"),
	"CreateAssistantConversation": checked("PrincipalFromContext", "requireWorkspaceAccess"),
	"GetAssistantConversation":    {kind: kindSelf, calls: selfPrincipal}, // service scopes to the caller
	"DeleteAssistantConversation": {kind: kindSelf, calls: selfPrincipal}, // service scopes to the caller
	"RenameAssistantConversation": {kind: kindSelf, calls: selfPrincipal}, // service scopes to the caller
	"PreviewAssistantContext":     checked("PrincipalFromContext", "requireWorkspaceAccess"),
	"GetAssistantSettings":        {kind: kindAdmin, calls: adminRole},
	"PutAssistantSettings":        {kind: kindAdmin, calls: adminRole},
	"TestAssistant":               {kind: kindAdmin, calls: adminRole},
	"SendAssistantMessage":        {kind: kindSelf, calls: selfPrincipal},
	"CancelAssistantTurn":         {kind: kindSelf, calls: selfPrincipal},
	"StreamAssistantConversation": {kind: kindSelf, calls: selfPrincipal},

	// ── global administrators
	"ListUsers":                     {kind: kindAdmin, calls: adminRole},
	"InviteUser":                    {kind: kindAdmin, calls: adminRole},
	"RemoveUser":                    {kind: kindAdmin, calls: adminRole},
	"UpdateUserRole":                {kind: kindAdmin, calls: adminRole},
	"SuspendUser":                   {kind: kindAdmin, calls: adminRole},
	"ReinstateUser":                 {kind: kindAdmin, calls: adminRole},
	"ListDirectoryReconcileRuns":    {kind: kindAdmin, calls: []string{"RequireAdmin"}},
	"CreateTeam":                    {kind: kindAdmin, calls: adminRole},
	"DeleteTeam":                    {kind: kindAdmin, calls: adminRole},
	"AddTeamMember":                 {kind: kindAdmin, calls: adminRole},
	"RemoveTeamMember":              {kind: kindAdmin, calls: adminRole},
	"UpdateTeamMemberRole":          {kind: kindAdmin, calls: adminRole},
	"ReconcileTrino":                {kind: kindAdmin, calls: []string{"RequireAdmin"}},
	"ReconcileEngine":               {kind: kindAdmin, calls: []string{"RequireAdmin"}},
	"ListReconcileRuns":             {kind: kindAdmin, calls: []string{"RequireAdmin"}},
	"ListIdentityProviders":         {kind: kindAdmin, calls: adminRole},
	"CreateIdentityProvider":        {kind: kindAdmin, calls: adminRole},
	"GetIdentityProvider":           {kind: kindAdmin, calls: adminRole},
	"UpdateIdentityProvider":        {kind: kindAdmin, calls: adminRole},
	"DeleteIdentityProvider":        {kind: kindAdmin, calls: adminRole},
	"TestIdentityProvider":          {kind: kindAdmin, calls: adminRole},
	"TestIdentityProviderTransient": {kind: kindAdmin, calls: adminRole},
	"PreviewIdentityMapping":        {kind: kindAdmin, calls: adminRole},
	"GetSystemStatus":               {kind: kindAdmin, calls: []string{"RequireAdmin"}},
	"GetBIGateway":                  {kind: kindAdmin, calls: adminRole},
	"PutBIGateway":                  {kind: kindAdmin, calls: adminRole},
	"GetMonitoringSettings":         {kind: kindAdmin, calls: adminRole},
	"PutMonitoringSettings":         {kind: kindAdmin, calls: adminRole},

	// ── workload management (#399, #539)
	"ListWorkloadRules":  {kind: kindAdmin, calls: adminRole},
	"CreateWorkloadRule": {kind: kindAdmin, calls: adminRole},
	"UpdateWorkloadRule": {kind: kindAdmin, calls: adminRole},
	"DeleteWorkloadRule": {kind: kindAdmin, calls: adminRole},
	"TestWorkloadRule":   {kind: kindAdmin, calls: adminRole},

	// ── connections and catalogs (internal/authz)
	"GetCatalogConnection":    checked("Connection"),
	"UpdateCatalogConnection": checked("mayManageConnections", "Connection"),
	"DeleteCatalogConnection": checked("Connection"),
	"TestCatalogConnection":   checked("Connection"),
	// Dials a host the editor chose with the stored credentials: the gate of saving the edit.
	"TestCatalogConnectionChanges": checked("mayManageConnections", "Connection"),
	// Any signed-in user tests settings they hold; bind: intents go through the engine check.
	"TestConnectionDraft": checked("PrincipalFromContext", "mayManageConnections", "planTest"),
	"CreateEngine":        checked("PrincipalFromContext", "mayManageConnections"), // registers the engine-family connection and its engine together; the caller owns both
	"GetEngine":           checked("Engine"),
	"UpdateEngine":        checked("Engine"),
	"DeleteEngine":        checked("Engine"),
	"ListEngineBindings":  checked("Engine"),
	"ListCatalogBindings": checked("Catalog"),
	// bindingAccess and managedBinding run Catalog and Engine with ActWrite
	// (handlers_bindings.go; TestBindingAPI_Authz).
	"CreateCatalogBinding": checked("bindingAccess"),

	// Data policies (ADR 0028): the catalog's admin plane (connection owner or
	// global admin), each policy through its catalog, revisions and status
	// for global admins.
	"ListCatalogDataPolicies":     checked("dataPolicyCatalog"),
	"CreateDataPolicy":            checked("dataPolicyCatalog"),
	"PublishCatalogDataPolicies":  checked("dataPolicyCatalog"),
	"ListCatalogDefinerViews":     checked("dataPolicyCatalog"),
	"GetDataPolicy":               checked("policyAccess"),
	"UpdateDataPolicy":            checked("policyAccess"),
	"DeleteDataPolicy":            checked("policyAccess"),
	"GetCatalogDataPolicyChanges": checked("dataPolicyCatalog"),
	"PreviewCatalogDataPolicies":  checked("dataPolicyCatalog"),
	"GetCatalogDataPolicyRego":    checked("dataPolicyCatalog"),
	"PutCatalogDataPolicyRego":    checked("dataPolicyCatalog"),
	"DeleteCatalogDataPolicyRego": checked("dataPolicyCatalog"),
	"UpdateTableColumnTags":       checked("dataPolicyCatalog"),
	"GetDataPolicyRevision":       checked("globalAdmin"),
	"CompareDataPolicyRevisions":  checked("globalAdmin"),
	"PreviewDataPolicyRollback":   checked("globalAdmin"),
	"ListDataPolicyRevisions":     checked("globalAdmin"),
	"RollbackDataPolicyRevision":  checked("globalAdmin"),
	"GetDataPolicyStatus":         checked("globalAdmin"),
	"UpdateCatalogBinding":        checked("managedBinding"),
	"DeleteCatalogBinding":        checked("managedBinding"),
	"SyncCatalogBinding":          checked("managedBinding"),
	"GetEngineBindingSupport":     checked("Engine"),
	"GetEngineReadiness":          checked("PrincipalFromContext", "Engine"),
	"ListCatalogs":                checked("Connection"),
	"CreateCatalog":               checked("Connection"),
	"GetCatalog":                  checked("CatalogOfConnection"),
	"UpdateCatalog":               checked("CatalogOfConnection"),
	"DeleteCatalog":               checked("CatalogOfConnection"),
	"SyncCatalog":                 checked("Catalog"),
	"SyncCatalogMetadata":         checked("Catalog"),
	"ListCatalogMetadataSyncRuns": checked("Catalog"),

	// ── teams and workspaces
	"GetTeam":                    checked("Team"),
	"ListTeamMembers":            checked("Team"),
	"CreateWorkspace":            {kind: kindChecked, calls: []string{"RoleFromContext", "UserIDFromContext"}}, // shared needs an admin
	"GetWorkspace":               {kind: kindChecked, calls: wsMember},
	"ListWorkspaceTargets":       {kind: kindChecked, calls: wsMember},
	"ListWorkspaceEngines":       {kind: kindChecked, calls: wsMember},
	"ListBiKeys":                 {kind: kindChecked, calls: wsMember},
	"GetWorkspaceBIStatus":       {kind: kindChecked, calls: []string{"requireWorkspaceAccess", "PrincipalFromContext"}},
	"GetWorkspaceBIFile":         {kind: kindChecked, calls: wsMember},
	"CreateBiKey":                {kind: kindChecked, calls: []string{"requireWorkspaceAccess", "PrincipalFromContext"}},
	"DeleteBiKey":                {kind: kindChecked, calls: []string{"requireWorkspaceAccess", "PrincipalFromContext"}},
	"UpdateWorkspace":            checked("Workspace"),
	"ListWorkspaceCatalogAccess": checked("Workspace"),
	"GrantCatalogAccess":         checked("Workspace", "Catalog"),
	"RevokeCatalogAccess":        checked("Workspace", "Catalog"),
	"ListCatalogGrantItems":      checked("PrincipalFromContext", "Workspace", "catalogOwner"),
	"CreateCatalogGrant":         checked("PrincipalFromContext", "workspaceAdmin", "catalogOwner"),
	"ApproveCatalogGrant":        checked("PrincipalFromContext", "workspaceAdmin", "catalogOwner", "GetCatalogGrantRequest"),
	"DeleteCatalogGrant":         checked("PrincipalFromContext", "workspaceAdmin", "catalogOwner"),
	"ListGrantableWorkspaces":    checked("PrincipalFromContext", "catalogOwner"),
	"ListRequestableCatalogs":    checked("PrincipalFromContext", "workspaceAdmin"),
	"SetCatalogDiscoverable":     checked("PrincipalFromContext", "catalogOwner"),

	"ListWorkspaceWithheldCatalogs": {kind: kindChecked, calls: wsMember},

	// ── workspace members (query editor, retrievers)
	"ListExecutions":      {kind: kindChecked, calls: wsMember},
	"RunQuery":            checked("requireWorkspaceAccess", "requireSpace"),
	"GetExecution":        checked("requireWorkspaceAccess", "canSeeExecution"), // owner/admin or self (#611)
	"GetExecutionDetails": checked("requireWorkspaceAccess", "canSeeExecution"),
	"GetStatementPlan":    checked("requireWorkspaceAccess", "canSeeExecution"),
	"CancelExecution":     checked("requireWorkspaceAccess", "canSeeExecution"),
	"GetResults":          checked("requireWorkspaceAccess", "canSeeExecution", "canReadResults", "executionResultsCurrent"),
	"ListStatements":      checked("requireWorkspaceAccess", "canSeeExecution"),
	"GetStatementResults": checked("requireWorkspaceAccess", "canSeeExecution", "canReadResults", "resultsCurrent"),
	"ListFolders":         {kind: kindChecked, calls: wsMember},
	"CreateFolder":        checked("requireWorkspaceAccess", "spaceForWrite"),
	"DeleteFolder":        checked("requireWorkspaceAccess", "requireSpace"),
	"ListSavedQueries":    {kind: kindChecked, calls: wsMember},
	// A favorite is the caller's own row; what it names is resolved with the same
	// space and catalog-grant checks as opening the item, and left out when they fail.
	"ListFavorites":             checked("metadataWorkspace"),
	"AddFavorite":               checked("metadataWorkspace"),
	"RemoveFavorite":            checked("metadataWorkspace"),
	"CreateSavedQuery":          checked("requireWorkspaceAccess", "spaceForWrite", "savedQueryTargetFunc"),
	"DeleteSavedQuery":          checked("requireWorkspaceAccess", "requireSpace"),
	"GetSavedQuery":             checked("requireWorkspaceAccess", "requireSpace"),
	"UpdateSavedQuery":          checked("requireWorkspaceAccess", "requireSpace", "savedQueryTargetFunc"),
	"ListRetrievers":            {kind: kindChecked, calls: wsMember},
	"ListRetrieverDestinations": {kind: kindChecked, calls: wsMember},
	"ValidateRetriever":         {kind: kindChecked, calls: wsMember},
	"CreateRetriever":           checked("requireWorkspaceAccess", "requireWorkspaceRole"), // editors and up (#613, #653)
	"DeleteRetriever":           checked("requireWorkspaceAccess", "requireWorkspaceRole"),
	"GetRetriever":              {kind: kindChecked, calls: wsMember},
	"UpdateRetriever":           checked("requireWorkspaceAccess", "requireWorkspaceRole"),
	"GetRetrieverHistory":       {kind: kindChecked, calls: wsMember},
	"TriggerRetrieverRefresh":   checked("requireWorkspaceAccess", "requireWorkspaceRole"),

	// ── placeholders that answer a constant
	// Metadata snapshot reads (#18): workspace members (metadataWorkspace
	// wraps requireWorkspaceAccess), granted catalogs only (in each query).
	"ListMetadataCatalogs":   checked("metadataWorkspace"),
	"ListMetadataNamespaces": checked("metadataWorkspace", "browse.Namespaces"),
	"ListMetadataTables":     checked("metadataWorkspace", "browse.Tables"),
	"GetMetadataTable":       checked("metadataWorkspace", "browse.Table"),
	"SearchMetadata":         checked("metadataWorkspace", "browse.Search"),
	"ListPopularTables":      checked("metadataWorkspace"),
	"ListJoinSuggestions":    checked("metadataWorkspace", "grantedTable"),
	// The function catalog calls the engine, so it resolves the target (the
	// workspace's granted binding) instead of reading the snapshot.
	"ListMetadataFunctions": checked("metadataWorkspace", "ResolveTarget"),
	// Snapshots are read through the engine as the caller (#1215): the table
	// must be granted to the workspace and the binding resolved for it.
	"ListTableSnapshots":    checked("metadataWorkspace", "ResolveTarget"),
	"GetTableSnapshotQuery": checked("metadataWorkspace", "ResolveTarget"),
	"ListLineage":           checked("metadataWorkspace", "grantedTable"),
	// Semantic layer v1 (#33): workspace members; docs only on catalogs the
	// workspace may use (semanticCatalog wraps grantedCatalog). Docs are not
	// content items, so #40 does not add a space check here.
	"ListSemanticDocs":          checked("metadataWorkspace", "semanticCatalog"),
	"UpsertSemanticDoc":         checked("metadataWorkspace", "semanticCatalog"),
	"DeleteSemanticDoc":         checked("metadataWorkspace", "semanticCatalog"),
	"SearchSemanticDocs":        checked("metadataWorkspace", "docs.Search"),
	"SearchWorkspace":           checked("metadataWorkspace", "PrincipalFromContext", "federatedHitsFor"),
	"ListSearchGlossary":        checked("metadataWorkspace"),
	"SearchGlossaryInsights":    checked("metadataWorkspace"),
	"CreateSearchGlossaryEntry": checked("metadataWorkspace", "requireWorkspaceRole"),
	"UpdateSearchGlossaryEntry": checked("metadataWorkspace", "requireWorkspaceRole"),
	"DeleteSearchGlossaryEntry": checked("metadataWorkspace", "requireWorkspaceRole"),
	// Metrics are validated against a real engine in a read-only session
	// (validateSemanticMetric); the catalog must be granted and the caller
	// needs the space role (contentSpace wraps requireSpace).
	"ListSemanticMetrics":  checked("metadataWorkspace"),
	"GetSemanticMetric":    checked("metadataWorkspace", "metricDefs.Get", "contentSpace"),
	"CreateSemanticMetric": checked("metadataWorkspace", "semanticCatalog", "validateSemanticMetric", "contentSpace"),
	"UpdateSemanticMetric": checked("metadataWorkspace", "metricDefs.Get", "contentSpace", "semanticCatalog", "validateSemanticMetric"),
	"DeleteSemanticMetric": checked("metadataWorkspace", "metricDefs.Get", "contentSpace", "metricDefs.Delete"),
	"GetSemanticMetricSql": checked("metadataWorkspace", "metricDefs.Get", "semanticCatalog", "contentSpace", "semanticTarget"),
	// Semantic models v2 (#91) are content items; compile resolves visible
	// models and the base model's binding, then renders through the compiler.
	"ListSemanticModels":          checked("metadataWorkspace", "modelDefs.List"),
	"GetSemanticModel":            checked("metadataWorkspace", "modelDefs.Get", "contentSpace"),
	"CompileExploreQuery":         checked("metadataWorkspace", "modelDefs.List", "semanticTarget"),
	"CreateSemanticModel":         checked("metadataWorkspace", "semanticCatalog", "modelDefs.PrepareNew", "contentSpace"),
	"MigrateSemanticMetricsV1":    checked("metadataWorkspace", "metricDefs.List", "modelDefs.List", "modelDefs.Visible", "semanticCatalog", "contentSpace"),
	"UpdateSemanticModel":         checked("metadataWorkspace", "modelDefs.Get", "contentSpace", "semanticCatalog", "modelDefs.PrepareUpdate"),
	"DeleteSemanticModel":         checked("metadataWorkspace", "modelDefs.Get", "contentSpace", "modelDefs.Delete"),
	"ListSemanticModelVersions":   checked("history.SpaceOf", "contentSpace", "history.List"),
	"GetSemanticModelVersion":     checked("history.Get", "contentSpace"),
	"RestoreSemanticModelVersion": checked("history.Get", "contentSpace", "RestoreSemanticModel"),
	// Spaces (#40): the effective role comes from the SQL function through
	// internal/authz. Invisible is 404, below the required role is 403.
	"ListSpaces":        checked("PrincipalFromContext", "Workspace", "spaces.List"),
	"CreateSpace":       checked("PrincipalFromContext", "Workspace", "spaces.Create"),
	"GetSpace":          checked("requireSpace", "spaces.Get"),
	"UpdateSpace":       checked("requireSpace", "spaces.Update"),
	"DeleteSpace":       checked("requireSpace", "spaces.Delete"),
	"ListSpaceMembers":  checked("requireSpace", "spaces.Members"),
	"SetSpaceMember":    checked("PrincipalFromContext", "requireSpace", "spaces.SetMember"),
	"DeleteSpaceMember": checked("requireSpace", "spaces.RemoveMember"),
	// Content versions and trash (#34): viewer reads the history, editor
	// restores; a deleted entity is authorized against its last version's space.
	"ListSavedQueryVersions":       checked("history.SpaceOf", "contentSpace", "history.List"),
	"GetSavedQueryVersion":         checked("history.Get", "contentSpace"),
	"RestoreSavedQueryVersion":     checked("history.Get", "contentSpace", "RestoreSavedQuery"),
	"ListSemanticMetricVersions":   checked("history.SpaceOf", "contentSpace", "history.List"),
	"GetSemanticMetricVersion":     checked("history.Get", "contentSpace"),
	"RestoreSemanticMetricVersion": checked("history.Get", "contentSpace", "ParseMetricSnapshot", "validateSemanticMetric", "RestoreSemanticMetric"),
	"ListTrash":                    checked("requireWorkspaceAccess", "history.Trash"),
	"ExportSpaceBundle":            checked("contentSpace", "Export"),
	"ImportSpaceBundle":            checked("contentSpace", "Import"),
	// Audit trail (#45): admins see all, anyone else only their own events.
	"ListAuditEvents":  checked("PrincipalFromContext", "IsAdmin"),
	"ListAuditActions": {kind: kindAuthenticated, why: "static action vocabulary, no tenant data"},
	"ResolveAudit":     checked("PrincipalFromContext", "Workspace", "Connection"),
	"LookupResources":  {kind: kindAdmin, calls: adminRole},
	"ExportAuditCSV":   checked("PrincipalFromContext", "IsAdmin"),
	// Engine pages (#110).
	"TestEngine":             checked("PrincipalFromContext", "Engine"),
	"ListEngineObservations": checked("PrincipalFromContext", "Engine"),
	"GetEngineImpact":        checked("PrincipalFromContext", "Engine"),
	"DiscoverEngineCatalogs": checked("PrincipalFromContext", "Engine"),
	"GetEngineQueues":        checked("PrincipalFromContext", "Engine"),
	"PutEngineQueues":        checked("PrincipalFromContext", "Engine"),
	"GetReconcileRun":        checked("PrincipalFromContext", "RequireAdmin"),
	// Sources pages (#109).
	"ListAllCatalogs":             checked("PrincipalFromContext", "topology.VisibleCatalogs"),
	"GetCatalogDetail":            checked("PrincipalFromContext", "Catalog"),
	"UpdateCatalogDetail":         checked("PrincipalFromContext", "Catalog"),
	"DeleteCatalogDetail":         checked("PrincipalFromContext", "Catalog"),
	"GetCatalogImpact":            checked("PrincipalFromContext", "Catalog"),
	"GetCatalogConnectionImpact":  checked("PrincipalFromContext", "Connection"),
	"ListCatalogGrants":           checked("PrincipalFromContext", "Catalog"),
	"GetCatalogBinding":           checked("PrincipalFromContext", "Catalog"),
	"GetCatalogBindingProjection": checked("PrincipalFromContext", "Catalog"),
	// Content browser (#113).
	"SearchContent":           checked("PrincipalFromContext", "Workspace"),
	"ListWorkspacePrincipals": checked("PrincipalFromContext", "Workspace"),
	"UpdateFolder":            checked("PrincipalFromContext", "Workspace"),
	// Workspace settings (#108).
	"DeleteWorkspace":      checked("PrincipalFromContext", "Workspace"),
	"ListWorkspaceMembers": checked("PrincipalFromContext", "Workspace"),
	"ListWebhooks":         checked("webhookManager"),
	"CreateWebhook":        checked("webhookManager"),
	"DeleteWebhook":        checked("webhookManager"),
	// Service accounts (#653): people only; a global admin, or an admin of
	// the workspace the account was created in.
	"ListServiceAccounts":       checked("serviceAccountManager"),
	"CreateServiceAccount":      checked("serviceAccountManager"),
	"GetServiceAccount":         checked("managedServiceAccount"),
	"UpdateServiceAccount":      checked("managedServiceAccount"),
	"DeleteServiceAccount":      checked("managedServiceAccount"),
	"ListServiceAccountTokens":  checked("managedServiceAccount"),
	"CreateServiceAccountToken": checked("managedServiceAccount"),
	"RevokeServiceAccountToken": checked("managedServiceAccount"),
	"SetWorkspaceMember":        checkedBefore("authorizeMemberWrite", "GetUserByID", "setMember"),
	"AddWorkspaceMember":        checkedBefore("authorizeMemberWrite", "GetUserByEmail", "setMember"),
	"RemoveWorkspaceMember":     checked("PrincipalFromContext", "Workspace"),
	"GetWorkspaceImpact":        checked("PrincipalFromContext", "Workspace"),
	"GetCatalogAccessImpact":    checked("PrincipalFromContext", "Workspace"),
	// Semantic metrics (#115).
	"RenderSemanticMetric":             checked("metadataWorkspace", "semanticTarget"),
	"ValidateSemanticMetricDefinition": checked("metadataWorkspace", "validateSemanticMetric"),
	"ListSemanticTags":                 checked("metadataWorkspace", "docs.Tags"),
	// Engine-aware monitoring (#117).
	"ListMonitoringEngines":  checked("PrincipalFromContext", "Engine"),
	"GetEngineCluster":       checked("PrincipalFromContext", "engineForMonitoring"),
	"GetEngineWorkers":       checked("PrincipalFromContext", "engineForMonitoring"),
	"ListMonitoringQueries":  checked("PrincipalFromContext", "engineForMonitoring"),
	"GetMonitoringQuery":     checked("PrincipalFromContext", "engineForMonitoring"),
	"StreamMonitoringEvents": checked("PrincipalFromContext", "engineForMonitoring"),
	"KillMonitoringQuery":    checked("PrincipalFromContext", "engineForMonitoring"),
	"ListTableHealth":        checked("PrincipalFromContext", "catalogForMonitoring"),
	"CreateMaintenanceRun":   checked("PrincipalFromContext", "catalogForMonitoring"),
	"ListMaintenanceRuns":    checked("PrincipalFromContext", "catalogForMonitoring"),
	// Per-table maintenance (#500): maintenanceTable resolves the principal
	// and checks the catalog through catalogForMonitoring (view or write).
	"GetTableMaintenance":       checked("maintenanceTable"),
	"PutTableMaintenance":       checked("maintenanceTable"),
	"DeleteTableMaintenance":    checked("maintenanceTable"),
	"DryRunTableMaintenance":    checked("maintenanceTable"),
	"RunTableMaintenance":       checked("maintenanceTable"),
	"AnalyzeCatalogTableHealth": checked("maintenanceTable"),
	"AnalyzeTableHealth":        checked("maintenanceTable"),
	"GetCatalogMaintenancePlan": checked("maintenanceTable"),
	"StreamExecution":           {kind: kindStub}, // the real one is the ws route below
	"ListMigrations":            {kind: kindStub},
	"CreateMigration":           {kind: kindStub},
	"GetMigration":              {kind: kindStub},
	"CancelMigration":           {kind: kindStub},
	"ListMigrationItems":        {kind: kindStub},
	"StartMigration":            {kind: kindStub},
}

// routeAccess covers the routes registered by hand with chi (everything that is
// not generated from the OpenAPI document). Keys are "METHOD path" with the
// path as written at the registration site.
var routeAccess = map[string]access{
	"GET /healthz":      {kind: kindPublic},
	"GET /readyz":       {kind: kindPublic},
	"GET /openapi.yaml": {kind: kindPublic},
	// Prometheus cannot log in: /metrics carries no tenant data and is gated by
	// the optional BALEIA_METRICS_TOKEN instead of the JWT (#87).
	"GET /metrics": {kind: kindPublic},
	"ANY /*":       {kind: kindPublic}, // the web app

	// /mcp authenticates every request with an agent token inside the MCP
	// handler (#58); no JWT, API key or cookie is accepted there.
	"ANY /mcp": {kind: kindChecked, calls: []string{"Handler"}},

	// Trino's HTTP event listener posts completed queries with the
	// BALEIA_TRINO_EVENTS_TOKEN bearer token, compared in constant time (#406).
	"POST /internal/trino/query-events": {kind: kindChecked, pkg: "../monitoring/queryevents", calls: []string{"ConstantTimeCompare"}},
	// With ingestion off the path only answers 404 (http.NotFound).
	"ANY /internal/trino/query-events": {kind: kindPublic},

	// OPA downloads the data policy bundle and reports its status with the
	// BALEIA_OPA_TOKEN bearer token, compared in constant time (ADR 0028).
	"GET /opa/bundles/baleia.tar.gz": {kind: kindChecked, pkg: "../datapolicy", calls: []string{"authorized"}},
	"POST /opa/status":               {kind: kindChecked, pkg: "../datapolicy", calls: []string{"authorized"}},

	// The WebSocket authenticates with a single-use ticket issued by
	// POST /ws-tickets; the JWT never appears in the URL (#26).
	"GET /api/v1/ws/workspaces/{id}/executions/{execution_id}": {kind: kindChecked, pkg: "../ws", calls: []string{"Consume", "MayStream"}},

	"GET /workspaces/{id}/catalogs": checked("Workspace"),
}

// ── source model ─────────────────────────────────────────────────────────────

// funcBody is what the audit needs to know about one function.
type funcBody struct {
	calls        map[string]bool // names of every function or method called
	order        []string        // function calls in source traversal order
	usesReceiver bool
	file         string
}

// loadFuncs parses the non-test, non-generated Go files of dir and indexes the
// functions and methods by name. A name declared twice is recorded as ambiguous.
func loadFuncs(t *testing.T, dir string) (map[string]*funcBody, map[string]bool) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	out := map[string]*funcBody{}
	dup := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || strings.HasSuffix(f, ".gen.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			recv := ""
			if fd.Recv != nil && len(fd.Recv.List) == 1 && len(fd.Recv.List[0].Names) == 1 {
				recv = fd.Recv.List[0].Names[0].Name
			}
			fb := bodyOf(fd.Body, recv)
			fb.file = filepath.Base(f)
			if _, seen := out[fd.Name.Name]; seen {
				dup[fd.Name.Name] = true
			}
			out[fd.Name.Name] = fb
		}
	}
	return out, dup
}

func bodyOf(n ast.Node, recv string) *funcBody {
	fb := &funcBody{calls: map[string]bool{}}
	ast.Inspect(n, func(x ast.Node) bool {
		switch v := x.(type) {
		case *ast.CallExpr:
			switch fn := v.Fun.(type) {
			case *ast.Ident:
				fb.calls[fn.Name] = true
				fb.order = append(fb.order, fn.Name)
			case *ast.SelectorExpr:
				fb.calls[fn.Sel.Name] = true
				fb.order = append(fb.order, fn.Sel.Name)
				// h.svc.Method is also recorded as "svc.Method", so an entry
				// can name the service a scoped call goes through.
				if inner, ok := fn.X.(*ast.SelectorExpr); ok {
					qualified := inner.Sel.Name + "." + fn.Sel.Name
					fb.calls[qualified] = true
					fb.order = append(fb.order, qualified)
				}
			}
		case *ast.Ident:
			if recv != "" && v.Name == recv {
				fb.usesReceiver = true
			}
		}
		return true
	})
	return fb
}

type route struct {
	key     string // "METHOD path"
	handler string // function name, "" for a literal
	lit     *funcBody
}

// loadRoutes finds the routes registered with chi in the given files:
// calls like r.Get("/x", handler) with a string-literal path.
func loadRoutes(t *testing.T, files ...string) []route {
	t.Helper()
	methods := map[string]string{"Get": "GET", "Post": "POST", "Put": "PUT", "Patch": "PATCH", "Delete": "DELETE", "Handle": "ANY", "HandleFunc": "ANY"}
	var out []route
	fset := token.NewFileSet()
	for _, f := range files {
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			method, ok := methods[sel.Sel.Name]
			if !ok {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			path, err := strconv.Unquote(lit.Value)
			if err != nil || !strings.HasPrefix(path, "/") {
				return true
			}
			r := route{key: method + " " + path}
			switch h := call.Args[1].(type) {
			case *ast.SelectorExpr:
				r.handler = h.Sel.Name
			case *ast.Ident:
				r.handler = h.Name
			case *ast.FuncLit:
				r.lit = bodyOf(h, "")
			case *ast.CallExpr: // http.HandlerFunc(func...)
				if len(h.Args) == 1 {
					if fl, ok := h.Args[0].(*ast.FuncLit); ok {
						r.lit = bodyOf(fl, "")
					}
				}
			}
			out = append(out, r)
			return true
		})
	}
	return out
}

// publicOps reads the literal publicOps map of authMiddlewareFunc.
func publicOps(t *testing.T, serverFile string) map[string]bool {
	t.Helper()
	af, err := parser.ParseFile(token.NewFileSet(), serverFile, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	ast.Inspect(af, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != 1 {
			return true
		}
		if id, ok := as.Lhs[0].(*ast.Ident); !ok || id.Name != "publicOps" {
			return true
		}
		cl, ok := as.Rhs[0].(*ast.CompositeLit)
		if !ok {
			return true
		}
		for _, e := range cl.Elts {
			kv := e.(*ast.KeyValueExpr)
			k, _ := strconv.Unquote(kv.Key.(*ast.BasicLit).Value)
			out[k] = true
		}
		return false
	})
	return out
}

// ── the audit ────────────────────────────────────────────────────────────────

func validAccess(name string, a access) []string {
	var p []string
	switch a.kind {
	case kindPublic, kindStub:
	case kindAuthenticated:
		if a.why == "" {
			p = append(p, name+": kindAuthenticated needs a reason")
		}
	case kindSelf, kindAdmin, kindChecked:
		if len(a.calls) == 0 {
			p = append(p, name+": "+string(a.kind)+" must name the calls that enforce it")
		}
	default:
		p = append(p, name+": unknown kind "+string(a.kind))
	}
	return p
}

func validMatrixRow(row authorizationMatrixRow) []string {
	fields := map[string]string{
		"actor":          row.actor,
		"global role":    row.globalRole,
		"workspace role": row.workspaceRole,
		"scope":          row.scope,
		"denial":         row.denial,
		"action":         row.action,
	}
	var problems []string
	for field, value := range fields {
		if value == "" {
			problems = append(problems, row.name+": authorization matrix is missing "+field)
		}
	}
	if row.scope == "named handler guards" {
		problems = append(problems, row.name+": authorization matrix has unresolved scope")
	}
	return problems
}

func auditBody(name string, a access, fb *funcBody) []string {
	var p []string
	for _, c := range a.calls {
		if !fb.calls[c] {
			p = append(p, fmt.Sprintf("%s (%s, %s): body no longer calls %s", name, a.kind, fb.file, c))
		}
	}
	if len(a.order) > 1 {
		positions := make(map[string]int, len(fb.order))
		for i, call := range fb.order {
			if _, ok := positions[call]; !ok {
				positions[call] = i
			}
		}
		previous := -1
		for _, call := range a.order {
			position, ok := positions[call]
			if !ok {
				continue
			}
			if position <= previous {
				p = append(p, fmt.Sprintf("%s (%s, %s): authorization call order is %v, want %v", name, a.kind, fb.file, fb.order, a.order))
				break
			}
			previous = position
		}
	}
	if a.kind == kindStub && fb.usesReceiver {
		p = append(p, fmt.Sprintf("%s: a stub must not use its receiver (%s); give it a real access entry", name, fb.file))
	}
	return p
}

// auditOperations checks the strict-interface side.
func auditOperations(ops []string, table map[string]access, funcs map[string]*funcBody, dup map[string]bool, public map[string]bool) []string {
	var p []string
	listed := map[string]bool{}
	for _, op := range ops {
		listed[op] = true
		a, ok := table[op]
		if !ok {
			p = append(p, op+": operation has no entry in operationAccess (add how it is protected)")
			continue
		}
		p = append(p, validAccess(op, a)...)
		p = append(p, validMatrixRow(matrixRow(op, a))...)
		if (a.kind == kindPublic) != public[op] {
			p = append(p, op+": kindPublic must match publicOps in internal/server/server.go")
		}
		if dup[op] {
			p = append(p, op+": more than one function with this name; cannot audit")
			continue
		}
		fb, ok := funcs[op]
		if !ok {
			p = append(p, op+": no handler function found")
			continue
		}
		p = append(p, auditBody(op, a, fb)...)
	}
	for op := range table {
		if !listed[op] {
			p = append(p, op+": entry in operationAccess has no operation any more (remove it)")
		}
	}
	return p
}

// auditRoutes checks the hand-registered routes.
func auditRoutes(routes []route, table map[string]access, lookup func(pkg, name string) (*funcBody, bool, bool)) []string {
	var p []string
	seen := map[string]bool{}
	for _, r := range routes {
		seen[r.key] = true
		a, ok := table[r.key]
		if !ok {
			p = append(p, r.key+": route has no entry in routeAccess (add how it is protected)")
			continue
		}
		p = append(p, validAccess(r.key, a)...)
		p = append(p, validMatrixRow(matrixRow(r.key, a))...)
		fb := r.lit
		if fb == nil {
			var found, ambiguous bool
			fb, found, ambiguous = lookup(a.pkg, r.handler)
			if ambiguous {
				p = append(p, r.key+": handler "+r.handler+" is declared more than once; cannot audit")
				continue
			}
			if !found {
				p = append(p, r.key+": handler "+r.handler+" not found")
				continue
			}
		}
		p = append(p, auditBody(r.key, a, fb)...)
	}
	for k := range table {
		if !seen[k] {
			p = append(p, k+": entry in routeAccess has no route any more (remove it)")
		}
	}
	return p
}

func strictOperations() []string {
	typ := reflect.TypeOf((*StrictServerInterface)(nil)).Elem()
	out := make([]string, 0, typ.NumMethod())
	for i := 0; i < typ.NumMethod(); i++ {
		out = append(out, typ.Method(i).Name)
	}
	sort.Strings(out)
	return out
}

func TestAuthzCoverage(t *testing.T) {
	t.Parallel()
	funcs, dup := loadFuncs(t, ".")
	pkgs := map[string]struct {
		f map[string]*funcBody
		d map[string]bool
	}{".": {funcs, dup}}
	lookup := func(pkg, name string) (*funcBody, bool, bool) {
		if pkg == "" {
			pkg = "."
		}
		e, ok := pkgs[pkg]
		if !ok {
			f, d := loadFuncs(t, pkg)
			e = struct {
				f map[string]*funcBody
				d map[string]bool
			}{f, d}
			pkgs[pkg] = e
		}
		fb, found := e.f[name]
		return fb, found, e.d[name]
	}

	ops := strictOperations()
	if len(ops) < 50 {
		t.Fatalf("found only %d strict operations; the enumeration is broken", len(ops))
	}
	problems := auditOperations(ops, operationAccess, funcs, dup, publicOps(t, "../server/server.go"))

	routes := loadRoutes(t, "../server/server.go")
	if len(routes) < 10 {
		t.Fatalf("found only %d hand-registered routes; the enumeration is broken", len(routes))
	}
	problems = append(problems, auditRoutes(routes, routeAccess, lookup)...)

	sort.Strings(problems)
	for _, pr := range problems {
		t.Error(pr)
	}
}

func TestAuthzCoverage_QualifiedCallOrder(t *testing.T) {
	t.Parallel()
	funcs, dup := loadFuncs(t, ".")
	if dup["UpdateSemanticModel"] {
		t.Fatal("UpdateSemanticModel has more than one declaration")
	}
	fb := funcs["UpdateSemanticModel"]
	if fb == nil {
		t.Fatal("UpdateSemanticModel was not parsed")
	}
	if problems := auditBody("UpdateSemanticModel", operationAccess["UpdateSemanticModel"], fb); len(problems) != 0 {
		t.Fatalf("qualified authorization order was not enforced: %v", problems)
	}
	want := []string{"modelDefs.Get", "contentSpace", "semanticCatalog", "modelDefs.PrepareUpdate"}
	previous := -1
	for _, call := range want {
		found := -1
		for i := previous + 1; i < len(fb.order); i++ {
			if fb.order[i] == call {
				found = i
				break
			}
		}
		if found < 0 {
			t.Fatalf("qualified call %q missing from order %v", call, fb.order)
		}
		previous = found
	}
}

// TestAuthzCoverage_Detects proves the audit fails when it should: an unlisted
// operation, a stale entry, a guard that left the handler body, and a stub that
// grew logic.
func TestAuthzCoverage_Detects(t *testing.T) {
	t.Parallel()
	body := func(recv bool, calls ...string) *funcBody {
		fb := &funcBody{calls: map[string]bool{}, usesReceiver: recv, file: "x.go", order: calls}
		for _, c := range calls {
			fb.calls[c] = true
		}
		return fb
	}
	funcs := map[string]*funcBody{
		"Guarded":   body(true, "Connection"),
		"Unguarded": body(true),
		"Stub":      body(true, "Query"),
		"NewOne":    body(true),
	}
	table := map[string]access{
		"Guarded":   checked("Connection"),
		"Unguarded": checked("Connection"),
		"Stub":      {kind: kindStub},
		"Gone":      {kind: kindPublic},
	}
	got := strings.Join(auditOperations([]string{"Guarded", "Unguarded", "Stub", "NewOne"}, table, funcs, nil, map[string]bool{"Gone": true}), "\n")
	for _, want := range []string{
		"NewOne: operation has no entry",
		"Unguarded (checked, x.go): body no longer calls Connection",
		"Stub: a stub must not use its receiver",
		"Gone: entry in operationAccess has no operation any more",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("audit did not report %q; got:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Guarded (") {
		t.Errorf("a correctly guarded handler was reported:\n%s", got)
	}

	got = strings.Join(auditOperations(
		[]string{"Reordered"},
		map[string]access{"Reordered": checkedBefore("authorizeMemberWrite", "GetUserByID")},
		map[string]*funcBody{"Reordered": body(false, "GetUserByID", "authorizeMemberWrite")},
		nil,
		map[string]bool{},
	), "\n")
	if !strings.Contains(got, "authorization call order") {
		t.Errorf("authorization order regression was not reported:\n%s", got)
	}

	// A public flag that disagrees with publicOps is reported.
	got = strings.Join(auditOperations([]string{"Open"}, map[string]access{"Open": {kind: kindPublic}}, map[string]*funcBody{"Open": body(false)}, nil, map[string]bool{}), "\n")
	if !strings.Contains(got, "kindPublic must match publicOps") {
		t.Errorf("public/publicOps mismatch not reported:\n%s", got)
	}

	// Routes: unlisted, and a handler that lost its guard.
	routes := []route{{key: "GET /new", handler: "h"}, {key: "GET /old", handler: "h"}}
	lookup := func(_, name string) (*funcBody, bool, bool) { return body(false), name == "h", false }
	got = strings.Join(auditRoutes(routes, map[string]access{"GET /old": checked("Workspace")}, lookup), "\n")
	for _, want := range []string{"GET /new: route has no entry", "GET /old (checked, x.go): body no longer calls Workspace"} {
		if !strings.Contains(got, want) {
			t.Errorf("route audit did not report %q; got:\n%s", want, got)
		}
	}
}

// TestBodyOf_QualifiesServiceCalls: a call through a service field is
// recorded with the field, so an entry naming modelDefs.List is not met by
// some other List.
func TestBodyOf_QualifiesServiceCalls(t *testing.T) {
	t.Parallel()
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", `package x
func (h *H) F() { h.other.List(); h.modelDefs.Get() }`, 0)
	if err != nil {
		t.Fatal(err)
	}
	fb := bodyOf(f.Decls[0].(*ast.FuncDecl).Body, "h")
	if !fb.calls["other.List"] || !fb.calls["modelDefs.Get"] || !fb.calls["List"] {
		t.Fatalf("calls = %v; want the qualified and the bare names", fb.calls)
	}
	got := strings.Join(auditOperations([]string{"F"}, map[string]access{"F": checked("modelDefs.List")}, map[string]*funcBody{"F": fb}, nil, nil), "\n")
	if !strings.Contains(got, "body no longer calls modelDefs.List") {
		t.Errorf("an unrelated List met modelDefs.List:\n%s", got)
	}
}
