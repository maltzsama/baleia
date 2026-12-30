// Querier is the store contract the API services consume. The GORM store in
// internal/store/repo implements it; tests use it for narrow fakes.
package db

import (
	"context"
	"time"

	"github.com/maltzsama/baleia/internal/persistence/partitioning"
)

type Querier interface {
	// Ends the statements still running after the script activity stopped
	// (cancel, crash, heartbeat timeout) and returns their handles so the engine
	// can be asked to stop them.
	AbandonRunningStatements(ctx context.Context, arg AbandonRunningStatementsParams) ([]AbandonRunningStatementsRow, error)
	AddAgentWorkspace(ctx context.Context, arg AddAgentWorkspaceParams) error
	AddTeamMember(ctx context.Context, arg AddTeamMemberParams) (TeamMember, error)
	// A run leaves the queue and starts: back to running, with the wait recorded.
	AdmitQueryExecution(ctx context.Context, id UUID) (QueryExecution, error)
	// Fired by the dispatcher when a refresh run is started: schedule the next run
	// from the cron expression immediately, so a long refresh never triggers a
	// burst of runs afterwards.
	AdvanceRetrieverSchedule(ctx context.Context, arg AdvanceRetrieverScheduleParams) error
	AgentWorkspaceBound(ctx context.Context, arg AgentWorkspaceBoundParams) (bool, error)
	// Sets the workspace roles a member's identity-provider groups give, at
	// sign-in (#653): see baleia_apply_group_workspace_roles (migration 00077).
	ApplyGroupWorkspaceRoles(ctx context.Context, arg ApplyGroupWorkspaceRolesParams) error
	// Age of the export cursor for the system status section (#291). Zero when no
	// cursor exists (nothing exported yet).
	AuditExportLagSeconds(ctx context.Context) (float64, error)
	// Conditional cancel: a running or queued execution transitions to cancelled,
	// so a concurrent completion or failure activity cannot be overwritten. Zero
	// matched rows (db.ErrNoRows) means the execution is gone, foreign, or
	// already terminal.
	CancelQueryExecution(ctx context.Context, arg CancelQueryExecutionParams) (QueryExecution, error)
	CatalogConnectionNameExists(ctx context.Context, name string) (bool, error)
	// True when the catalog is granted to a workspace the agent is bound to and the
	// agent's owner is still a member of that workspace (#59).
	CatalogGrantedToAgent(ctx context.Context, arg CatalogGrantedToAgentParams) (bool, error)
	CheckWorkspaceAccess(ctx context.Context, arg CheckWorkspaceAccessParams) (bool, error)
	ClearAgentWorkspaces(ctx context.Context, agentID UUID) error
	ClearWorkspaceDefaultForCatalog(ctx context.Context, arg ClearWorkspaceDefaultForCatalogParams) error
	// Single use: the row is deleted atomically, so a replayed state finds nothing.
	ConsumeOIDCLoginAttempt(ctx context.Context, state string) (OidcLoginAttempt, error)
	// Single use: only the first confirmation updates a row, so a replayed link
	// fails even before its expiry (#51).
	ConsumePasswordResetToken(ctx context.Context, tokenHash string) (PasswordResetToken, error)
	// Atomic rotation: of two concurrent refreshes with the same token, exactly one
	// updates a row (#51).
	CountActiveAgentTokens(ctx context.Context, agentID UUID) (int64, error)
	// Runs that still hold an agent concurrency slot: running or queued (#589).
	CountActiveExecutionsByAgent(ctx context.Context, agentID UUID) (int64, error)
	CountCatalogAccessImpact(ctx context.Context, arg CountCatalogAccessImpactParams) (CountCatalogAccessImpactRow, error)
	CountCatalogImpact(ctx context.Context, catalogID UUID) (CountCatalogImpactRow, error)
	CountConnectionImpact(ctx context.Context, connectionID UUID) (CountConnectionImpactRow, error)
	// What stops an engine from being deleted: managed bindings and executions
	// still running on it. Native bindings go with the engine.
	CountEngineBlockers(ctx context.Context, engineID UUID) (CountEngineBlockersRow, error)
	// What depends on an engine before disabling or deleting it (#110).
	CountEngineImpact(ctx context.Context, engineID UUID) (CountEngineImpactRow, error)
	CountExecutionsByAgentSince(ctx context.Context, arg CountExecutionsByAgentSinceParams) (int64, error)
	CountManagedBindingsByState(ctx context.Context) ([]CountManagedBindingsByStateRow, error)
	CountNamespacesByCatalog(ctx context.Context, catalogID UUID) (int64, error)
	CountRunningExecutionsByAgent(ctx context.Context, agentID UUID) (int64, error)
	CountRunningMaintenanceRuns(ctx context.Context) (int32, error)
	CountSpaceContent(ctx context.Context, spaceID UUID) (int32, error)
	CountSpaceContentKinds(ctx context.Context, spaceID UUID) (CountSpaceContentKindsRow, error)
	CountTablesByCatalog(ctx context.Context, catalogID UUID) (int64, error)
	// Delete of a provider (#285) refuses while users are still linked.
	CountUsersByAuthProvider(ctx context.Context, authProviderID UUID) (int64, error)
	CountWorkspaceImpact(ctx context.Context, workspaceID UUID) (CountWorkspaceImpactRow, error)
	CountWorkspaceRunningExecutions(ctx context.Context, workspaceID UUID) (int64, error)
	CreateAPIKey(ctx context.Context, arg CreateAPIKeyParams) (ApiKey, error)
	// Agents (#59). External agents only; assistant agents are managed by #62.
	CreateAgent(ctx context.Context, arg CreateAgentParams) (Agent, error)
	CreateAgentToken(ctx context.Context, arg CreateAgentTokenParams) (AgentToken, error)
	CreateAuthProvider(ctx context.Context, arg CreateAuthProviderParams) (AuthProvider, error)
	// A source catalog's source_ref is its warehouse (or database).
	CreateCatalog(ctx context.Context, arg CreateCatalogParams) (Catalog, error)
	// The id is generated by the caller: credentials are sealed with the row id as
	// additional authenticated data, so it must be known before the insert.
	CreateCatalogConnection(ctx context.Context, arg CreateCatalogConnectionParams) (CatalogConnection, error)
	// A pending offer (initiated_by_side 'catalog') or request ('workspace'). The
	// pair is unique: a new initiation from the other side flips the side.
	CreateCatalogGrantRequest(ctx context.Context, arg CreateCatalogGrantRequestParams) (CatalogGrantRequest, error)
	CreateDirectoryReconcileRun(ctx context.Context, providerID UUID) (DirectoryReconcileRun, error)
	CreateEngine(ctx context.Context, arg CreateEngineParams) (Engine, error)
	CreateMaintenanceRun(ctx context.Context, arg CreateMaintenanceRunParams) (MaintenanceRun, error)
	CreateManagedBinding(ctx context.Context, arg CreateManagedBindingParams) (CatalogBinding, error)
	CreateMigration(ctx context.Context, arg CreateMigrationParams) (Migration, error)
	CreateMigrationItem(ctx context.Context, arg CreateMigrationItemParams) (MigrationItem, error)
	CreateOIDCLoginAttempt(ctx context.Context, arg CreateOIDCLoginAttemptParams) error
	CreatePasswordResetToken(ctx context.Context, arg CreatePasswordResetTokenParams) error
	// A run with its trigger, reason and frozen parameters. A dry run is
	// recorded finished at once; any other run starts 'running'.
	CreatePlannedMaintenanceRun(ctx context.Context, arg CreatePlannedMaintenanceRunParams) (MaintenanceRun, error)
	// The target columns are the resolved execution target (#13); trino_catalog
	// keeps the engine catalog for the Trino workflow until it reads the target.
	CreateQueryExecution(ctx context.Context, arg CreateQueryExecutionParams) (QueryExecution, error)
	CreateQueryFolder(ctx context.Context, arg CreateQueryFolderParams) (QueryFolder, error)
	CreateQueryStatement(ctx context.Context, arg CreateQueryStatementParams) (QueryStatement, error)
	CreateRefreshToken(ctx context.Context, arg CreateRefreshTokenParams) (RefreshToken, error)
	CreateRetriever(ctx context.Context, arg CreateRetrieverParams) (Retriever, error)
	CreateRetrieverRefreshHistory(ctx context.Context, arg CreateRetrieverRefreshHistoryParams) (RetrieverRefreshHistory, error)
	CreateSavedQuery(ctx context.Context, arg CreateSavedQueryParams) (SavedQuery, error)
	CreateSemanticMetric(ctx context.Context, arg CreateSemanticMetricParams) (SemanticMetric, error)
	CreateSemanticModel(ctx context.Context, arg CreateSemanticModelParams) (SemanticModel, error)
	// A service account (#653): a user of kind 'service_account' with no password.
	// auth_provider is 'oidc' with external_id 'client:<client id>' when it is
	// linked to an identity provider, 'service' otherwise.
	CreateServiceAccount(ctx context.Context, arg CreateServiceAccountParams) (User, error)
	// Spaces (#40): named containers inside a workspace with their own access list.
	// The effective role is computed by baleia_effective_space_role so listing and
	// single-space checks share one rule (#16 matrix).
	CreateSpace(ctx context.Context, arg CreateSpaceParams) (Space, error)
	// No row comes back when the table already has parameters.
	CreateTableMaintenancePolicy(ctx context.Context, arg CreateTableMaintenancePolicyParams) (TableMaintenancePolicy, error)
	CreateTeam(ctx context.Context, arg CreateTeamParams) (Team, error)
	CreateUser(ctx context.Context, arg CreateUserParams) (User, error)
	CreateWorkloadRule(ctx context.Context, arg CreateWorkloadRuleParams) (WorkloadRule, error)
	CreateWorkspace(ctx context.Context, arg CreateWorkspaceParams) (Workspace, error)
	DeleteAPIKey(ctx context.Context, arg DeleteAPIKeyParams) error
	DeleteAPIKeysByAuthProvider(ctx context.Context, authProviderID UUID) error
	// Suspension revokes every API key of the user (#258).
	DeleteAPIKeysByUser(ctx context.Context, userID UUID) error
	DeleteAgent(ctx context.Context, id UUID) error
	DeleteAuthProvider(ctx context.Context, id UUID) error
	DeleteBinding(ctx context.Context, id UUID) error
	DeleteCatalog(ctx context.Context, id UUID) error
	DeleteCatalogConnection(ctx context.Context, id UUID) error
	DeleteCatalogGrantRequest(ctx context.Context, arg DeleteCatalogGrantRequestParams) (int64, error)
	DeleteEngine(ctx context.Context, id UUID) error
	DeleteEngineQueueCapacities(ctx context.Context, engineID UUID) error
	// Hard delete: the row holds real credentials. Permanent rows are never
	// matched.
	DeleteEphemeralRegistryRow(ctx context.Context, arg DeleteEphemeralRegistryRowParams) error
	DeleteExpiredOIDCLoginAttempts(ctx context.Context) error
	DeleteExpiredPasswordResetTokens(ctx context.Context) error
	DeleteExpiredRefreshTokens(ctx context.Context) error
	DeleteMetadataColumns(ctx context.Context, tableID UUID) error
	// A changed table's outgoing foreign keys are replaced with the pass's result.
	DeleteMetadataForeignKeys(ctx context.Context, tableID UUID) error
	// The native catalogs of an engine, deleted with it (their bindings cascade).
	DeleteNativeCatalogsOfEngine(ctx context.Context, engineID UUID) error
	DeleteQueryFolder(ctx context.Context, arg DeleteQueryFolderParams) (int64, error)
	// Its refresh history goes with it (ON DELETE CASCADE).
	DeleteRetriever(ctx context.Context, arg DeleteRetrieverParams) (int64, error)
	DeleteSavedQuery(ctx context.Context, arg DeleteSavedQueryParams) (int64, error)
	DeleteSemanticDoc(ctx context.Context, arg DeleteSemanticDocParams) (int64, error)
	DeleteSemanticMetric(ctx context.Context, arg DeleteSemanticMetricParams) (int64, error)
	DeleteSemanticModel(ctx context.Context, arg DeleteSemanticModelParams) (int64, error)
	DeleteServiceAccount(ctx context.Context, id UUID) (int64, error)
	DeleteSpace(ctx context.Context, arg DeleteSpaceParams) (int64, error)
	DeleteSpaceMember(ctx context.Context, arg DeleteSpaceMemberParams) (int64, error)
	DeleteStatementJoins(ctx context.Context, statementID UUID) error
	DeleteStatementColumns(ctx context.Context, statementID UUID) error
	// Statement references and equi-joins (B0, #530, #538).
	DeleteStatementReferences(ctx context.Context, statementID UUID) error
	DeleteTableMaintenancePolicy(ctx context.Context, arg DeleteTableMaintenancePolicyParams) (TableMaintenancePolicy, error)
	// Popular tables from query history (B7, #562).
	// The refresh replaces every row in one transaction with InsertTablePopularity.
	DeleteTablePopularity(ctx context.Context) error
	DeleteTeam(ctx context.Context, id UUID) error
	// Trino resource groups (#599, A-5.2): the write path Baleia uses to publish
	// the generated document (#598) into the tables Trino's db manager reads, plus
	// the revision log that makes a rollback possible.
	DeleteTrinoResourceGroups(ctx context.Context, environment *string) error
	DeleteUser(ctx context.Context, id UUID) error
	DeleteUserIDPToken(ctx context.Context, userID UUID) error
	DeleteUserIDPTokensByAuthProvider(ctx context.Context, authProviderID UUID) error
	DeleteWorkloadRule(ctx context.Context, id UUID) (int64, error)
	DeleteWorkspace(ctx context.Context, id UUID) (int64, error)
	DeleteWorkspaceCatalogGrant(ctx context.Context, arg DeleteWorkspaceCatalogGrantParams) (int64, error)
	DeleteWorkspaceMember(ctx context.Context, arg DeleteWorkspaceMemberParams) (int64, error)
	DisableManagedBindingsOfCatalog(ctx context.Context, catalogID UUID) error
	// Adopted catalogs the engine no longer reports are disabled, never deleted
	// (#17): their metadata and history stay.
	DisableMissingAdoptedBindings(ctx context.Context, engineID UUID) (int64, error)
	// Native catalogs an engine no longer reports are disabled, never deleted
	// (#17): their metadata and history stay.
	DisableMissingNativeBindings(ctx context.Context, arg DisableMissingNativeBindingsParams) (int64, error)
	// Creates the daily partitions of today and the next days ahead.
	EnsureAuditPartitions(ctx context.Context, daysAhead int) error
	// Partitions returns the existing partitions of table, and
	// DropPartitions drops the partitions covering [from, until) (ADR 0024).
	Partitions(ctx context.Context, table string) ([]partitioning.Partition, error)
	DropPartitions(ctx context.Context, table string, from, until time.Time) error
	// A run that failed before any statement ran (the admission queue) records its
	// error code here, where no statement can (#399).
	FailQueryExecution(ctx context.Context, arg FailQueryExecutionParams) (QueryExecution, error)
	// A run left running by a crashed worker ends failed when the next pass of
	// the same catalog starts (that pass holds the catalog sync lock).
	FailStaleMetadataSyncRuns(ctx context.Context, catalogID UUID) error
	FinishDirectoryReconcileRun(ctx context.Context, arg FinishDirectoryReconcileRunParams) error
	FinishMetadataSyncRun(ctx context.Context, arg FinishMetadataSyncRunParams) error
	FolderSlugExists(ctx context.Context, arg FolderSlugExistsParams) (bool, error)
	GetAPIKeyByHash(ctx context.Context, keyHash string) (ApiKey, error)
	GetAPIKeyByID(ctx context.Context, arg GetAPIKeyByIDParams) (ApiKey, error)
	GetAgentByID(ctx context.Context, id UUID) (Agent, error)
	GetAgentTokenByHash(ctx context.Context, tokenHash string) (AgentToken, error)
	GetAgentTokenByID(ctx context.Context, arg GetAgentTokenByIDParams) (AgentToken, error)
	// The properties Baleia wrote for the binding's catalog on its engine's
	// cluster, and whether the plugin confirmed loading them (#500).
	GetAppliedCatalogRetention(ctx context.Context, arg GetAppliedCatalogRetentionParams) (GetAppliedCatalogRetentionRow, error)
	// The age of the oldest audit event not yet exported (the lag the exporter
	// reports). NULL when nothing is pending.
	GetAttentionAuditExportLag(ctx context.Context) (Timestamptz, error)
	GetAuditExportCursor(ctx context.Context, stream, sink string) (GetAuditExportCursorRow, error)
	GetAuthProviderByID(ctx context.Context, id UUID) (AuthProvider, error)
	GetBinding(ctx context.Context, id UUID) (CatalogBinding, error)
	// Everything an execution target needs about a binding: its engine and its
	// logical catalog.
	GetBindingForTarget(ctx context.Context, id UUID) (GetBindingForTargetRow, error)
	GetBindingStatus(ctx context.Context, bindingID UUID) (BindingStatusV, error)
	GetBindingTargetNames(ctx context.Context, id UUID) (GetBindingTargetNamesRow, error)
	// An enabled binding of the catalog (the given one, else the first) and its
	// engine kind, to render types and names in that engine's dialect.
	GetCatalogBindingForDisplay(ctx context.Context, arg GetCatalogBindingForDisplayParams) (GetCatalogBindingForDisplayRow, error)
	GetCatalogByID(ctx context.Context, id UUID) (Catalog, error)
	GetCatalogByTrinoName(ctx context.Context, arg GetCatalogByTrinoNameParams) (Catalog, error)
	GetCatalogConnectionByID(ctx context.Context, id UUID) (CatalogConnection, error)
	// A catalog with what the sync needs to pick its source: the connection
	// kind and the reference inside it (warehouse, database).
	GetCatalogForSync(ctx context.Context, id UUID) (GetCatalogForSyncRow, error)
	GetCatalogGrantRequest(ctx context.Context, arg GetCatalogGrantRequestParams) (CatalogGrantRequest, error)
	GetCatalogNameByID(ctx context.Context, id UUID) (string, error)
	// The freshness of a catalog snapshot: its latest pass and the end of its
	// latest finished one.
	GetCatalogSyncState(ctx context.Context, catalogID UUID) (GetCatalogSyncStateRow, error)
	GetContentVersion(ctx context.Context, arg GetContentVersionParams) (GetContentVersionRow, error)
	GetDefaultSpace(ctx context.Context, workspaceID UUID) (Space, error)
	GetDefaultTrinoCluster(ctx context.Context) (TrinoCluster, error)
	// The engine linked to the 'default' Trino cluster, with its connection.
	GetDefaultTrinoEngine(ctx context.Context) (GetDefaultTrinoEngineRow, error)
	// Empty string when the caller has no role (the space is invisible).
	GetEffectiveSpaceRole(ctx context.Context, arg GetEffectiveSpaceRoleParams) (string, error)
	GetEngineByID(ctx context.Context, id UUID) (Engine, error)
	// The engine and the connection it runs on (decrypted by the caller, #19).
	GetEngineWithConnection(ctx context.Context, id UUID) (GetEngineWithConnectionRow, error)
	GetFolderBySlug(ctx context.Context, arg GetFolderBySlugParams) (QueryFolder, error)
	// A catalog the workspace may use, by its logical name.
	GetGrantedCatalogByName(ctx context.Context, arg GetGrantedCatalogByNameParams) (UUID, error)
	// A catalog the workspace may use, with its freshness; no row: not visible
	// from this workspace.
	GetGrantedMetadataCatalog(ctx context.Context, arg GetGrantedMetadataCatalogParams) (GetGrantedMetadataCatalogRow, error)
	// A table of a catalog the workspace may use (tombstoned ones too, with
	// removed_at), with its catalog freshness.
	GetGrantedMetadataTable(ctx context.Context, arg GetGrantedMetadataTableParams) (GetGrantedMetadataTableRow, error)
	GetLatestClusterSnapshot(ctx context.Context) (ClusterSnapshot, error)
	GetLatestClusterSnapshotByEngine(ctx context.Context, engineID UUID) (ClusterSnapshot, error)
	GetMaintenanceRun(ctx context.Context, id UUID) (MaintenanceRun, error)
	GetManagedBindingOfCatalog(ctx context.Context, arg GetManagedBindingOfCatalogParams) (CatalogBinding, error)
	// The connection behind a catalog an engine exposes through a managed binding
	// (#648): its catalog manager may authorize each user.
	GetManagedConnectionOfEngineCatalog(ctx context.Context, arg GetManagedConnectionOfEngineCatalogParams) (CatalogConnection, error)
	// A live table by its natural key, for the v1 -> v2 metric migration (#121).
	GetMetadataTableByName(ctx context.Context, arg GetMetadataTableByNameParams) (UUID, error)
	// Lineage (#558, B4): the tables a model, metric or saved query reads, and
	// the content that reads a table. Name resolution is best-effort: a reference
	// whose table no longer exists simply contributes no edge.
	// A live table by its natural key, to resolve a content reference.
	GetMetadataTableByRef(ctx context.Context, arg GetMetadataTableByRefParams) (GetMetadataTableByRefRow, error)
	GetMigrationByID(ctx context.Context, id UUID) (Migration, error)
	GetQueryExecutionByID(ctx context.Context, id UUID) (QueryExecution, error)
	// Workspace-scoped lookup: an execution id from another workspace must not be
	// readable. Callers use this instead of GetQueryExecutionByID for user-facing
	// reads so a cross-workspace id yields ErrNoRows (mapped to 404).
	GetQueryExecutionByIDAndWorkspace(ctx context.Context, arg GetQueryExecutionByIDAndWorkspaceParams) (QueryExecution, error)
	GetQueryFolderByID(ctx context.Context, arg GetQueryFolderByIDParams) (QueryFolder, error)
	// Single statement of an execution that belongs to the given workspace.
	GetQueryStatementByPosition(ctx context.Context, arg GetQueryStatementByPositionParams) (QueryStatement, error)
	GetReconcileRun(ctx context.Context, arg GetReconcileRunParams) (CatalogReconcileRun, error)
	GetRefreshTokenByHash(ctx context.Context, tokenHash string) (RefreshToken, error)
	// RotateRefreshToken revokes the live token with tokenHash and creates its
	// successor in the same family in one transaction, so a family never looks
	// dead while it rotates. ErrNoRows when no live token has the hash (#1030).
	RotateRefreshToken(ctx context.Context, arg RotateRefreshTokenParams) (ConsumeRefreshTokenRow, error)
	// LiveRefreshFamily reports whether the family still has a token that is
	// neither revoked nor expired: the session behind an access token (#1030).
	LiveRefreshFamily(ctx context.Context, familyID UUID) (bool, error)
	// Reuse detection looks up the row RotateRefreshToken refused, including a
	// revoked one (#51).
	GetRefreshTokenByHashAny(ctx context.Context, tokenHash string) (RefreshToken, error)
	GetRetrieverByID(ctx context.Context, arg GetRetrieverByIDParams) (Retriever, error)
	// Worker-only lookup: the refresh activity runs off a due list, so it does not
	// have (and must not trust) a caller-supplied workspace id.
	GetRetrieverForRefresh(ctx context.Context, id UUID) (Retriever, error)
	GetRunningMaintenanceRun(ctx context.Context, arg GetRunningMaintenanceRunParams) (MaintenanceRun, error)
	GetSavedQueryByID(ctx context.Context, arg GetSavedQueryByIDParams) (SavedQuery, error)
	GetSavedQueryBySlug(ctx context.Context, arg GetSavedQueryBySlugParams) (SavedQuery, error)
	GetSavedQueryForUpdate(ctx context.Context, arg GetSavedQueryForUpdateParams) (SavedQuery, error)
	GetSemanticDoc(ctx context.Context, arg GetSemanticDocParams) (SemanticDoc, error)
	GetSemanticMetric(ctx context.Context, arg GetSemanticMetricParams) (SemanticMetric, error)
	GetSemanticMetricBySlug(ctx context.Context, arg GetSemanticMetricBySlugParams) (SemanticMetric, error)
	GetSemanticMetricForUpdate(ctx context.Context, arg GetSemanticMetricForUpdateParams) (SemanticMetric, error)
	GetSemanticModel(ctx context.Context, arg GetSemanticModelParams) (SemanticModel, error)
	GetSemanticModelBySlug(ctx context.Context, arg GetSemanticModelBySlugParams) (SemanticModel, error)
	GetSemanticModelForUpdate(ctx context.Context, arg GetSemanticModelForUpdateParams) (SemanticModel, error)
	GetServiceAccount(ctx context.Context, id UUID) (User, error)
	// The active service account a client-credentials token of a provider
	// authenticates as.
	GetServiceAccountByClient(ctx context.Context, arg GetServiceAccountByClientParams) (User, error)
	GetSpace(ctx context.Context, arg GetSpaceParams) (Space, error)
	// The statement row and the workspace it belongs to, for the live persistence
	// path. It reads the workspace from the execution so V3's activity input does
	// not change (#538).
	GetStatementReferenceTarget(ctx context.Context, arg GetStatementReferenceTargetParams) (GetStatementReferenceTargetRow, error)
	// What the last passes stored, so a source can skip loading unchanged tables.
	GetTableFingerprints(ctx context.Context, catalogID UUID) ([]GetTableFingerprintsRow, error)
	GetTableHealthByTable(ctx context.Context, arg GetTableHealthByTableParams) (TableHealthSnapshot, error)
	GetTableHealthSnapshot(ctx context.Context, arg GetTableHealthSnapshotParams) (TableHealthSnapshot, error)
	// Per-table maintenance parameters and the runs they plan (#500).
	GetTableMaintenancePolicy(ctx context.Context, arg GetTableMaintenancePolicyParams) (TableMaintenancePolicy, error)
	GetTeamByID(ctx context.Context, id UUID) (Team, error)
	GetTeamMemberRole(ctx context.Context, arg GetTeamMemberRoleParams) (string, error)
	GetTrinoCatalogRegistryState(ctx context.Context, arg GetTrinoCatalogRegistryStateParams) (GetTrinoCatalogRegistryStateRow, error)
	GetTrinoClusterByEngine(ctx context.Context, engineID UUID) (TrinoCluster, error)
	GetTrinoClusterByID(ctx context.Context, id UUID) (TrinoCluster, error)
	GetTrinoQuerySnapshot(ctx context.Context, trinoQueryID string) (TrinoQuerySnapshot, error)
	GetTrinoQuerySnapshotByEngine(ctx context.Context, arg GetTrinoQuerySnapshotByEngineParams) (TrinoQuerySnapshot, error)
	GetTrinoResourceGroupRevision(ctx context.Context, arg GetTrinoResourceGroupRevisionParams) ([]byte, error)
	GetUserByEmail(ctx context.Context, email string) (User, error)
	GetUserByExternalID(ctx context.Context, arg GetUserByExternalIDParams) (User, error)
	GetUserByID(ctx context.Context, id UUID) (User, error)
	GetUserIDPToken(ctx context.Context, userID UUID) (UserIdpToken, error)
	// Serializes a refresh across processes: one refreshes, the others wait and
	// read its result.
	GetUserIDPTokenForUpdate(ctx context.Context, userID UUID) (UserIdpToken, error)
	GetWorkloadRule(ctx context.Context, id UUID) (WorkloadRule, error)
	GetWorkspaceByID(ctx context.Context, id UUID) (Workspace, error)
	GetWorkspaceByPolarisName(ctx context.Context, polarisCatalogName string) (Workspace, error)
	// The user's role in the workspace (#653): admin, editor or viewer; empty for
	// a non-member. A global admin is not a member by this query.
	GetWorkspaceMemberRole(ctx context.Context, arg GetWorkspaceMemberRoleParams) (string, error)
	HasUsers(ctx context.Context) (bool, error)
	InsertAuditEvent(ctx context.Context, arg InsertAuditEventParams) error
	InsertClusterSnapshot(ctx context.Context, arg InsertClusterSnapshotParams) (ClusterSnapshot, error)
	// Content versions (#34): append-only snapshots of saved queries and metrics.
	// The service writes the entity and its version in one transaction.
	InsertContentVersion(ctx context.Context, arg InsertContentVersionParams) (ContentVersion, error)
	// A connection test's short-lived catalog (#12): enabled (the plugin
	// resolves placeholders only from enabled rows) and expiring.
	InsertEphemeralRegistryRow(ctx context.Context, arg InsertEphemeralRegistryRowParams) error
	InsertMetadataColumns(ctx context.Context, arg InsertMetadataColumnsParams) error
	// One table's outgoing foreign keys, as JSON so multi-level referenced
	// namespaces stay arrays.
	InsertMetadataForeignKeys(ctx context.Context, arg InsertMetadataForeignKeysParams) error
	InsertReconcileRun(ctx context.Context, arg InsertReconcileRunParams) (InsertReconcileRunRow, error)
	InsertStatementJoin(ctx context.Context, arg InsertStatementJoinParams) error
	InsertStatementColumn(ctx context.Context, arg InsertStatementColumnParams) error
	InsertStatementReference(ctx context.Context, arg InsertStatementReferenceParams) error
	// Counts the reads of the last 30 days with a 7-day half-life decay. Only
	// finished statements and references with a catalog (a target) count.
	InsertTablePopularity(ctx context.Context) error
	InsertTrinoResourceGroup(ctx context.Context, arg InsertTrinoResourceGroupParams) (int64, error)
	InsertTrinoResourceGroupRevision(ctx context.Context, arg InsertTrinoResourceGroupRevisionParams) error
	InsertTrinoSelector(ctx context.Context, arg InsertTrinoSelectorParams) error
	// Whether the user is an admin of the workspace (#653): the owner of a
	// personal one, and a team owner of a shared one unless another role was set.
	IsWorkspaceOwner(ctx context.Context, arg IsWorkspaceOwnerParams) (bool, error)
	// The workspace's owner by structure, not by role: the user of a personal
	// workspace, an owner of the team of a shared one. Seeing other members'
	// executions and the workspace's audit stay with them (#36, #611); a workspace
	// admin role does not grant it (#653).
	IsWorkspaceStructuralOwner(ctx context.Context, arg IsWorkspaceStructuralOwnerParams) (bool, error)
	// The latest finished run of each operation on a table.
	LastSuccessfulMaintenanceByOperation(ctx context.Context, arg LastSuccessfulMaintenanceByOperationParams) ([]LastSuccessfulMaintenanceByOperationRow, error)
	LatestContentVersion(ctx context.Context, arg LatestContentVersionParams) (ContentVersion, error)
	// Newest run per engine for the system status section (#291).
	LatestReconcileRuns(ctx context.Context) ([]LatestReconcileRunsRow, error)
	LatestRetrieverRefresh(ctx context.Context, retrieverID UUID) (LatestRetrieverRefreshRow, error)
	LinkTrinoClusterEngine(ctx context.Context, arg LinkTrinoClusterEngineParams) error
	// LockEngineForUpdate reads an engine and locks its row until the
	// transaction ends, or returns ErrNoRows.
	LockEngineForUpdate(ctx context.Context, id UUID) (Engine, error)
	// LockPublishedPolicies locks the pointer to the published data policies
	// until the transaction ends. It comes before every other lock of a
	// transaction that changes a catalog's warehouse or enables one.
	LockPublishedPolicies(ctx context.Context) error
	// LockCatalogConnection locks a connection's row until the transaction
	// ends. It comes before the lock of any of its catalogs.
	LockCatalogConnection(ctx context.Context, id UUID) error
	// LockCatalogForUpdate locks a catalog's row until the transaction
	// ends, or returns ErrNoRows.
	LockCatalogForUpdate(ctx context.Context, id UUID) error
	// CatalogConnectionBacksEngine reports whether an engine runs on the
	// connection.
	CatalogConnectionBacksEngine(ctx context.Context, id UUID) (bool, error)
	// CatalogConnectionFeedsEngine reports whether an engine uses the catalogs
	// of the connection, which also keeps it from being deleted.
	CatalogConnectionFeedsEngine(ctx context.Context, id UUID) (bool, error)
	// ReplaceUserIDPGroups stores the identity-provider groups of a user's
	// latest sign-in, replacing the previous ones.
	ReplaceUserIDPGroups(ctx context.Context, userID UUID, groups []string) error
	ListAPIKeysByUser(ctx context.Context, userID UUID) ([]ApiKey, error)
	ListActiveTrinoQueries(ctx context.Context) ([]TrinoQuerySnapshot, error)
	// The workspaces the user administers (#653).
	ListAdminWorkspaceIDs(ctx context.Context, userID UUID) ([]UUID, error)
	ListAgentTokensByAgent(ctx context.Context, agentID UUID) ([]AgentToken, error)
	ListAgentWorkspaces(ctx context.Context, agentID UUID) ([]Workspace, error)
	ListAgentsByOwner(ctx context.Context, ownerID UUID) ([]Agent, error)
	ListAllAgents(ctx context.Context) ([]Agent, error)
	// Admin listing (#259): includes disabled providers so they can be re-enabled.
	ListAllAuthProviders(ctx context.Context) ([]AuthProvider, error)
	// Every visible folder of the workspace (or one space), not only the roots.
	ListAllVisibleQueryFolders(ctx context.Context, arg ListAllVisibleQueryFoldersParams) ([]QueryFolder, error)
	// Attention items (#261). Each query returns the raw candidates for one kind;
	// the handler filters them through the same authz predicates that guard the
	// fix, so an item is only shown to someone who can act on it.
	// A binding in error, or stuck deprovisioning for more than the grace period.
	ListAttentionBindingErrors(ctx context.Context) ([]ListAttentionBindingErrorsRow, error)
	// A syncable catalog whose last finished pass is older than the threshold
	// (3 x the sync interval). A catalog no pass syncs is not stale.
	ListAttentionMetadataStale(ctx context.Context, secs float64) ([]ListAttentionMetadataStaleRow, error)
	// The latest metadata pass of a catalog failed.
	ListAttentionMetadataSyncFailed(ctx context.Context) ([]ListAttentionMetadataSyncFailedRow, error)
	// The latest dry run per engine reports mutating actions.
	ListAttentionReconcileDrift(ctx context.Context) ([]ListAttentionReconcileDriftRow, error)
	// A scheduled materialization whose last refresh failed.
	ListAttentionRetrieverErrors(ctx context.Context) ([]ListAttentionRetrieverErrorsRow, error)
	// Newest first, keyset-paginated on (occurred_at, id): the cursor is the
	// last row of the previous page. Every filter is optional. A non-admin is
	// scoped to their own events and to events of workspaces they own (#49).
	ListAuditEvents(ctx context.Context, arg ListAuditEventsParams) ([]ListAuditEventsRow, error)
	// The batch after the cursor, before the safety-lag cutoff.
	ListAuditEventsForExport(ctx context.Context, arg ListAuditEventsForExportParams) ([]ListAuditEventsForExportRow, error)
	ListAuthProviders(ctx context.Context) ([]AuthProvider, error)
	ListBindingStatusByCatalog(ctx context.Context, catalogID UUID) ([]BindingStatusV, error)
	ListBindingsByCatalog(ctx context.Context, catalogID UUID) ([]CatalogBinding, error)
	ListBindingsByEngine(ctx context.Context, engineID UUID) ([]CatalogBinding, error)
	ListCatalogConnections(ctx context.Context, createdBy UUID) ([]CatalogConnection, error)
	ListCatalogGrantRequestsForCatalog(ctx context.Context, catalogID UUID) ([]ListCatalogGrantRequestsForCatalogRow, error)
	ListCatalogGrantRequestsForWorkspace(ctx context.Context, workspaceID UUID) ([]ListCatalogGrantRequestsForWorkspaceRow, error)
	ListCatalogGrants(ctx context.Context, catalogID UUID) ([]ListCatalogGrantsRow, error)
	// LastSuccessfulMaintenanceByOperation for every table of a catalog.
	ListCatalogLastSuccessfulMaintenance(ctx context.Context, catalogID UUID) ([]ListCatalogLastSuccessfulMaintenanceRow, error)
	// Each table's most recent run.
	ListCatalogLatestMaintenanceRuns(ctx context.Context, catalogID UUID) ([]MaintenanceRun, error)
	ListCatalogRunningMaintenance(ctx context.Context, catalogID UUID) ([]ListCatalogRunningMaintenanceRow, error)
	ListCatalogTableHealth(ctx context.Context, catalogID UUID) ([]TableHealthSnapshot, error)
	ListCatalogsByConnection(ctx context.Context, connectionID UUID) ([]Catalog, error)
	// The namespaces one level below parent ('{}' = the top level).
	ListChildNamespaces(ctx context.Context, arg ListChildNamespacesParams) ([][]string, error)
	ListClusterSnapshots(ctx context.Context, arg ListClusterSnapshotsParams) ([]ClusterSnapshot, error)
	ListClusterSnapshotsByEngine(ctx context.Context, arg ListClusterSnapshotsByEngineParams) ([]ClusterSnapshot, error)
	ListContentVersions(ctx context.Context, arg ListContentVersionsParams) ([]ListContentVersionsRow, error)
	// Entities whose latest delete/restore version is a delete (not restored yet).
	ListDeletedContent(ctx context.Context, arg ListDeletedContentParams) ([]ListDeletedContentRow, error)
	// provider_id NULL lists every provider; newest first.
	ListDirectoryReconcileRuns(ctx context.Context, arg ListDirectoryReconcileRunsParams) ([]DirectoryReconcileRun, error)
	// Catalogs a workspace admin may find to request: the owner marked them
	// discoverable (default off: a catalog name is itself information).
	ListDiscoverableCatalogs(ctx context.Context) ([]ListDiscoverableCatalogsRow, error)
	ListEnabledCatalogs(ctx context.Context) ([]Catalog, error)
	// Every enabled engine with its connection and, for a Trino engine, its
	// cluster: the metadata dispatcher refreshes their catalogs (#17).
	ListEnabledEnginesWithConnection(ctx context.Context) ([]ListEnabledEnginesWithConnectionRow, error)
	// Enabled source catalogs whose connection is one of kinds (the
	// Iceberg-family kinds of the connection registry), used by the Lens
	// table-health fan-out.
	ListEnabledIcebergCatalogs(ctx context.Context, kinds []string) ([]ListEnabledIcebergCatalogsRow, error)
	// Enabled source catalogs that get table health: those of restKinds, and
	// the Iceberg-connector catalogs of engineKinds, read through the engine
	// (#997).
	ListTableHealthCatalogs(ctx context.Context, restKinds, engineKinds []string) ([]ListEnabledIcebergCatalogsRow, error)
	ListEnabledLDAPProviders(ctx context.Context) ([]AuthProvider, error)
	// Live tables with columns of a catalog's metadata snapshot, ordered: the
	// Iceberg tables of a Hive Metastore catalog read through the engine
	// (#1005).
	ListSnapshotTablesWithColumns(ctx context.Context, catalogID UUID) ([]SnapshotTable, error)
	// Catalogs the engine reported, with the managed/adopted mode (#38).
	ListEngineObservations(ctx context.Context, engineID UUID) ([]EngineCatalogObservation, error)
	// Per-class capacities configured for one engine (#399).
	ListEngineQueueCapacities(ctx context.Context, engineID UUID) ([]EngineQueueCapacity, error)
	ListEngines(ctx context.Context) ([]Engine, error)
	// The engines a non-admin may see on the admin plane: those on connections
	// they own. Members reach engines through their workspace's data plane (ADR
	// 0018 §7.1), not here.
	ListEnginesVisibleToUser(ctx context.Context, userID UUID) ([]Engine, error)
	// Newest first, keyset-paginated on (started_at, id): the cursor is the last
	// row of the previous page. Every filter is optional; the handler narrows
	// user_id to the caller unless the caller owns the workspace or is an admin.
	ListExecutionHistory(ctx context.Context, arg ListExecutionHistoryParams) ([]ListExecutionHistoryRow, error)
	ListExpiredEphemeralRegistryRows(ctx context.Context) ([]ListExpiredEphemeralRegistryRowsRow, error)
	// Foreign keys between the two tables, oriented so the left column belongs to
	// @left_table and the right to @right_table. A key declared on the right
	// table (referencing the left) is flipped.
	ListForeignKeyJoinSuggestions(ctx context.Context, arg ListForeignKeyJoinSuggestionsParams) ([]ListForeignKeyJoinSuggestionsRow, error)
	// The workspaces a catalog owner may offer a catalog to (the offer picker).
	ListGrantableWorkspaces(ctx context.Context) ([]ListGrantableWorkspacesRow, error)
	ListGrantedCatalogsOfWorkspace(ctx context.Context, workspaceID UUID) ([]ListGrantedCatalogsOfWorkspaceRow, error)
	// Join suggestions from query history (B1, #554).
	// Equi-join conditions a workspace used between two tables over the last 90
	// days, ranked by a 30-day half-life decay. The pair is normalized so the
	// left column always belongs to @left_table and the right to @right_table,
	// whatever order the statements wrote them in.
	ListJoinSuggestions(ctx context.Context, arg ListJoinSuggestionsParams) ([]ListJoinSuggestionsRow, error)
	ListLastMaintenancePerOperation(ctx context.Context, arg ListLastMaintenancePerOperationParams) ([]ListLastMaintenancePerOperationRow, error)
	ListLastMaintenanceRuns(ctx context.Context, arg ListLastMaintenanceRunsParams) ([]ListLastMaintenanceRunsRow, error)
	// Every metric, to detect a base table that no longer exists.
	ListLineageBrokenMetrics(ctx context.Context) ([]ListLineageBrokenMetricsRow, error)
	// Every model, to detect a base table or column that no longer exists.
	ListLineageBrokenModels(ctx context.Context) ([]ListLineageBrokenModelsRow, error)
	// The metrics the caller can read in one workspace (#40 space role).
	ListLineageMetrics(ctx context.Context, arg ListLineageMetricsParams) ([]ListLineageMetricsRow, error)
	// The models the caller can read in one workspace (#40 space role).
	ListLineageModels(ctx context.Context, arg ListLineageModelsParams) ([]ListLineageModelsRow, error)
	// The saved queries the caller can read in one workspace, with the catalog
	// their target binding points at (NULL when they have no target).
	ListLineageSavedQueries(ctx context.Context, arg ListLineageSavedQueriesParams) ([]ListLineageSavedQueriesRow, error)
	ListMaintenanceRuns(ctx context.Context, arg ListMaintenanceRunsParams) ([]MaintenanceRun, error)
	// The managed bindings of an engine the reconciler checks (#37).
	ListManagedBindingsOfEngine(ctx context.Context, engineID UUID) ([]CatalogBinding, error)
	ListManagedMaintenancePolicies(ctx context.Context, catalogID UUID) ([]TableMaintenancePolicy, error)
	// The catalogs a workspace may use with their freshness and their enabled
	// bindings (what the editor's target selector offers, #24).
	ListMetadataCatalogs(ctx context.Context, workspaceID UUID) ([]ListMetadataCatalogsRow, error)
	ListMetadataColumns(ctx context.Context, tableID UUID) ([]ListMetadataColumnsRow, error)
	ListMetadataSyncRuns(ctx context.Context, arg ListMetadataSyncRunsParams) ([]ListMetadataSyncRunsRow, error)
	// One page of the tables in a namespace, by name, after the cursor.
	ListMetadataTablesPage(ctx context.Context, arg ListMetadataTablesPageParams) ([]ListMetadataTablesPageRow, error)
	ListMigrationItems(ctx context.Context, migrationID UUID) ([]MigrationItem, error)
	ListMigrations(ctx context.Context) ([]Migration, error)
	ListPendingMigrationItems(ctx context.Context, migrationID UUID) ([]MigrationItem, error)
	// The workspace's most used tables, live and granted only, best first.
	ListPopularTables(ctx context.Context, arg ListPopularTablesParams) ([]ListPopularTablesRow, error)
	ListQueryClasses(ctx context.Context, arg ListQueryClassesParams) ([]ListQueryClassesRow, error)
	ListQueryExecutionsByWorkspace(ctx context.Context, arg ListQueryExecutionsByWorkspaceParams) ([]QueryExecution, error)
	ListQueryStatements(ctx context.Context, executionID UUID) ([]QueryStatement, error)
	// Only returns statements of an execution that belongs to the given workspace.
	ListQueryStatementsByWorkspace(ctx context.Context, arg ListQueryStatementsByWorkspaceParams) ([]QueryStatement, error)
	ListReconcileRuns(ctx context.Context, arg ListReconcileRunsParams) ([]CatalogReconcileRun, error)
	// Bindings a retriever of the workspace may write to: a granted catalog, Iceberg
	// connector, active binding on an enabled federated engine (#118). Whether the
	// write succeeds is the engine's and the catalog manager's decision (#651).
	ListRetrieverDestinations(ctx context.Context, workspaceID UUID) ([]ListRetrieverDestinationsRow, error)
	ListRetrieverRefreshHistory(ctx context.Context, arg ListRetrieverRefreshHistoryParams) ([]RetrieverRefreshHistory, error)
	ListRetrieversByWorkspace(ctx context.Context, workspaceID UUID) ([]Retriever, error)
	ListRetrieversDue(ctx context.Context) ([]Retriever, error)
	ListRunningStatementHandles(ctx context.Context, executionID UUID) ([]ListRunningStatementHandlesRow, error)
	// Latest content version of every saved query in the workspace, in one query.
	ListSavedQueryVersions(ctx context.Context, workspaceID UUID) ([]ListSavedQueryVersionsRow, error)
	// Semantic layer v1 (#33): docs keyed by natural key, simple metrics keyed by
	// portable slug. Docs are workspace-scoped; the catalog must be granted to the
	// workspace (#16). Metrics become content items in #40 and are versioned in #34.
	// ── Docs ────────────────────────────────────────────────────────────────────────
	// Every doc of one table (table-level and per-column), optionally narrowed to
	// one column. The natural key is catalog + namespace + table [+ column].
	ListSemanticDocsForTable(ctx context.Context, arg ListSemanticDocsForTableParams) ([]SemanticDoc, error)
	// Latest content version of every metric in the workspace, in one query.
	ListSemanticMetricVersions(ctx context.Context, workspaceID UUID) ([]ListSemanticMetricVersionsRow, error)
	// Latest content version of every model in the workspace, in one query.
	ListSemanticModelVersions(ctx context.Context, workspaceID UUID) ([]ListSemanticModelVersionsRow, error)
	// Distinct tags of docs on catalogs the workspace may use (#116). Prefix
	// matches rank first.
	ListSemanticTags(ctx context.Context, arg ListSemanticTagsParams) ([]ListSemanticTagsRow, error)
	// Every service account, for a global admin.
	ListServiceAccounts(ctx context.Context) ([]User, error)
	// The service accounts created in, or members of, the given workspaces.
	ListServiceAccountsOfWorkspaces(ctx context.Context, workspaceIDs []UUID) ([]User, error)
	// Bundles (#34): deterministic, portable content-as-code. Items are matched by
	// (kind, slug), never by id; omitted items are never deleted.
	ListSpaceFolders(ctx context.Context, spaceID UUID) ([]QueryFolder, error)
	ListSpaceMembers(ctx context.Context, spaceID UUID) ([]SpaceMember, error)
	ListSpaceMetrics(ctx context.Context, spaceID UUID) ([]SemanticMetric, error)
	// Every model of one space, for bundles (#34/#91).
	ListSpaceModels(ctx context.Context, spaceID UUID) ([]SemanticModel, error)
	ListSpaceSavedQueries(ctx context.Context, spaceID UUID) ([]SavedQuery, error)
	// Every space of the workspace where the caller has at least viewer, with the
	// role. A space with no role is invisible (absent), never 403.
	ListSpacesForPrincipal(ctx context.Context, arg ListSpacesForPrincipalParams) ([]ListSpacesForPrincipalRow, error)
	// Keyset-paginated one-off backfill (#538). `cursor` is the last id of the
	// previous page.
	ListStatementsForReferenceBackfill(ctx context.Context, arg ListStatementsForReferenceBackfillParams) ([]ListStatementsForReferenceBackfillRow, error)
	// The catalog enabled bindings on enabled engines, oldest first: the
	// engine path introspects through the first one (a native catalog has only
	// its native binding).
	ListSyncBindings(ctx context.Context, catalogID UUID) ([]ListSyncBindingsRow, error)
	// Every catalog the scheduled sync refreshes: enabled, and readable from its
	// source or through at least one enabled binding.
	ListSyncableCatalogs(ctx context.Context) ([]UUID, error)
	ListTableHealthByCatalog(ctx context.Context, arg ListTableHealthByCatalogParams) ([]TableHealthSnapshot, error)
	ListTableHealthByConnection(ctx context.Context, arg ListTableHealthByConnectionParams) ([]TableHealthSnapshot, error)
	ListTableHealthSnapshots(ctx context.Context, arg ListTableHealthSnapshotsParams) ([]TableHealthSnapshot, error)
	ListTableMaintenancePolicies(ctx context.Context, catalogID UUID) ([]TableMaintenancePolicy, error)
	ListTableMaintenanceRuns(ctx context.Context, arg ListTableMaintenanceRunsParams) ([]MaintenanceRun, error)
	ListTeamMembers(ctx context.Context, teamID UUID) ([]ListTeamMembersRow, error)
	ListTeams(ctx context.Context) ([]Team, error)
	ListTeamsByUser(ctx context.Context, userID UUID) ([]Team, error)
	ListTrinoQuerySnapshots(ctx context.Context, arg ListTrinoQuerySnapshotsParams) ([]TrinoQuerySnapshot, error)
	ListTrinoQuerySnapshotsByEngine(ctx context.Context, arg ListTrinoQuerySnapshotsByEngineParams) ([]TrinoQuerySnapshot, error)
	ListTrinoQuerySnapshotsByUser(ctx context.Context, arg ListTrinoQuerySnapshotsByUserParams) ([]TrinoQuerySnapshot, error)
	ListUsers(ctx context.Context) ([]User, error)
	ListUsersByAuthProvider(ctx context.Context, authProviderID UUID) ([]User, error)
	// The connections the caller may view: their own, and every one for an admin
	// (as authz.Connection and ListVisibleCatalogs), including the bootstrap
	// connection that has no owner.
	ListVisibleCatalogConnections(ctx context.Context, arg ListVisibleCatalogConnectionsParams) ([]CatalogConnection, error)
	// Every catalog the caller may view on the admin plane (ADR 0018 §7.1): all
	// for an admin, and the caller's own connections' catalogs for an owner.
	// Workspace members see catalogs through the data plane, not here.
	ListVisibleCatalogs(ctx context.Context, arg ListVisibleCatalogsParams) ([]Catalog, error)
	// Only folders of spaces the caller can see; #16 says to filter in SQL, not in
	// a Go loop. space_id/folder_id narrow the listing when present.
	ListVisibleQueryFolders(ctx context.Context, arg ListVisibleQueryFoldersParams) ([]QueryFolder, error)
	// Only queries of spaces the caller can see; space_id/folder_id/q narrow it.
	ListVisibleSavedQueries(ctx context.Context, arg ListVisibleSavedQueriesParams) ([]SavedQuery, error)
	// ── Metrics ─────────────────────────────────────────────────────────────────────
	// Only metrics of spaces the caller can see (#40); space_id narrows it.
	ListVisibleSemanticMetrics(ctx context.Context, arg ListVisibleSemanticMetricsParams) ([]SemanticMetric, error)
	// ── Models (v2, #91) ───────────────────────────────────────────────────────────
	// Model visibility is space role (#40) AND a catalog grant (#16); space_id
	// narrows it.
	ListVisibleSemanticModels(ctx context.Context, arg ListVisibleSemanticModelsParams) ([]SemanticModel, error)
	// Ordered, admin-managed workload rules (#399, ADR 0014, #539).
	ListWorkloadRules(ctx context.Context) ([]WorkloadRule, error)
	// catalog_name is the Trino name of a source catalog (what the UI showed
	// before bindings) and the logical name of a native one.
	ListWorkspaceCatalogGrants(ctx context.Context, workspaceID UUID) ([]ListWorkspaceCatalogGrantsRow, error)
	// The members of a workspace with their role (#653): source is how they are
	// a member (owner of a personal workspace, member of the owning team, or
	// shared with them), role_set whether their role was set explicitly.
	ListWorkspaceMembers(ctx context.Context, workspaceID UUID) ([]ListWorkspaceMembersRow, error)
	// Users who are members of the workspace (#113, #653).
	ListWorkspacePrincipalUsers(ctx context.Context, arg ListWorkspacePrincipalUsersParams) ([]ListWorkspacePrincipalUsersRow, error)
	// Every binding of a catalog the workspace may use: the granted ones (ADR 0018).
	// A catalog linked to a workspace is reachable by the workspace's members
	// only; what they may read or write in it is the catalog manager's decision
	// (#651). Disabled bindings, engines and catalogs are included; callers filter.
	ListWorkspaceTargets(ctx context.Context, workspaceID UUID) ([]ListWorkspaceTargetsRow, error)
	// The workspaces a user is a member of (#653): their personal workspace,
	// personal workspaces shared with them and their teams' workspaces.
	ListWorkspacesByUser(ctx context.Context, userID UUID) ([]Workspace, error)
	// Serializes first-admin setup until the transaction ends (#375).
	LockFirstAdminSetup(ctx context.Context) error
	// Serializes the rounds' capacity check and run creation until the
	// transaction ends, so concurrent catalogs cannot overfill the limit.
	LockMaintenanceCapacity(ctx context.Context) error
	// Serializes the saves that decide who owns the Trino resource groups and
	// publish them (#635): held until the transaction ends.
	LockTrinoResourceGroups(ctx context.Context) error
	ManagedBindingNamesOfEngine(ctx context.Context, engineID UUID) ([]string, error)
	MarkDirectorySynced(ctx context.Context, id UUID) error
	MarkEngineCatalogManaged(ctx context.Context, arg MarkEngineCatalogManagedParams) error
	// Catalogs the engine no longer reports.
	MarkEngineCatalogsAbsent(ctx context.Context, arg MarkEngineCatalogsAbsentParams) error
	// Seconds since the stalest syncable catalog last finished a pass (never:
	// since it was created). One number, no catalog label (#87). Same
	// predicate as ListSyncableCatalogs: a catalog no pass syncs is not stale.
	MaxMetadataStalenessSeconds(ctx context.Context) (float64, error)
	MaxWorkloadRulePosition(ctx context.Context) (int32, error)
	// Counts for the system status section (#291): syncable catalogs, those whose
	// last finished pass is older than the threshold, and those whose last run
	// failed. Same predicate as ListSyncableCatalogs.
	MetadataStatusCounts(ctx context.Context, dollar_1 int32) (MetadataStatusCountsRow, error)
	MoveQueryFolderSubtree(ctx context.Context, arg MoveQueryFolderSubtreeParams) error
	MoveSavedQueriesInFolderSubtree(ctx context.Context, arg MoveSavedQueriesInFolderSubtreeParams) error
	NextContentVersion(ctx context.Context, arg NextContentVersionParams) (int32, error)
	NextTrinoResourceGroupRevision(ctx context.Context, engineID UUID) (int32, error)
	// Catalogs Baleia managed and still sees in the engine, though no managed
	// binding owns them any more (an old name that failed to drop): they stay
	// managed, never adopted, for the reconciler (#37) to drop.
	ObservedManagedNamesOfEngine(ctx context.Context, engineID UUID) ([]string, error)
	OldestExecutionByAgentSince(ctx context.Context, arg OldestExecutionByAgentSinceParams) (Timestamptz, error)
	PersonalWorkspaceID(ctx context.Context, ownerUserID UUID) (UUID, error)
	// Last time the plugin confirmed a registry write (#291). The writer is a
	// parameter because only the plugin may claim it (contract test).
	PluginLastConfirmation(ctx context.Context, updatedBy string) (Timestamptz, error)
	PurgeMetadataNamespaceTombstones(ctx context.Context, catalogID UUID) error
	// Tombstones older than 7 days go: the explorer shows "removed" for a while,
	// history does not grow forever.
	PurgeMetadataTableTombstones(ctx context.Context, catalogID UUID) error
	// A run enters its engine's admission queue (#399).
	QueueQueryExecution(ctx context.Context, id UUID) (QueryExecution, error)
	// Reconciliation only lifts its own suspensions (#257): an admin suspension
	// survives a directory pass.
	ReinstateDirectoryUser(ctx context.Context, id UUID) error
	ReinstateUser(ctx context.Context, id UUID) (User, error)
	ReleaseMetadataSyncLock(ctx context.Context, catalogID string) error
	RemoveTeamMember(ctx context.Context, arg RemoveTeamMemberParams) (int64, error)
	// Recreate a deleted saved query with its old id, so links and execution
	// history still line up.
	RestoreSavedQuery(ctx context.Context, arg RestoreSavedQueryParams) (SavedQuery, error)
	RestoreSemanticMetric(ctx context.Context, arg RestoreSemanticMetricParams) (SemanticMetric, error)
	// Recreate a deleted model with its old id, so versions and links still line up.
	RestoreSemanticModel(ctx context.Context, arg RestoreSemanticModelParams) (SemanticModel, error)
	RevokeAgentToken(ctx context.Context, arg RevokeAgentTokenParams) error
	RevokeRefreshFamily(ctx context.Context, familyID UUID) error
	RevokeRefreshToken(ctx context.Context, id UUID) error
	RevokeRefreshTokensByAuthProvider(ctx context.Context, authProviderID UUID) error
	RevokeUserRefreshTokens(ctx context.Context, userID UUID) error
	// Keeps a sign-in's tokens only while the account is active and its provider
	// enabled. The share locks make a concurrent suspension or provider disable,
	// which deletes the tokens in the same transaction as its update, win: this
	// insert waits for it and then finds nothing to insert.
	SaveUserIDPTokenOnSignIn(ctx context.Context, arg SaveUserIDPTokenOnSignInParams) (int64, error)
	SavedQuerySlugExists(ctx context.Context, arg SavedQuerySlugExistsParams) (bool, error)
	// Tables and columns of the catalogs the workspace may use whose names are
	// trigram-similar to q (or contain a word similar to it), best first.
	// Table-level docs carry the tags and the `certified` tag (B6, #534).
	// A popular table ranks before an equally similar one (B7, #562).
	SearchMetadata(ctx context.Context, arg SearchMetadataParams) ([]SearchMetadataRow, error)
	// Trigram search over docs of catalogs the workspace may use. A tag narrows
	// the result to docs carrying it.
	SearchSemanticDocs(ctx context.Context, arg SearchSemanticDocsParams) ([]SearchSemanticDocsRow, error)
	// Every visible saved query, optionally filtered by space and text (#113).
	SearchVisibleSavedQueries(ctx context.Context, arg SearchVisibleSavedQueriesParams) ([]SavedQuery, error)
	SetAgentStatus(ctx context.Context, arg SetAgentStatusParams) (Agent, error)
	SetAuditExportCursor(ctx context.Context, arg SetAuditExportCursorParams) error
	SetCatalogDiscoverable(ctx context.Context, arg SetCatalogDiscoverableParams) error
	SetCatalogEnabled(ctx context.Context, arg SetCatalogEnabledParams) error
	SetEngineMaxRunningTotal(ctx context.Context, arg SetEngineMaxRunningTotalParams) (Engine, error)
	SetEngineTrinoResourceGroups(ctx context.Context, arg SetEngineTrinoResourceGroupsParams) (Engine, error)
	SetExecutionResult(ctx context.Context, arg SetExecutionResultParams) error
	// Stores the resolved target of an execution. target_snapshot is immutable
	// context for history and carries no secret.
	SetExecutionTarget(ctx context.Context, arg SetExecutionTargetParams) error
	SetMaintenanceRunAttempts(ctx context.Context, arg SetMaintenanceRunAttemptsParams) error
	SetSemanticMetricCertification(ctx context.Context, arg SetSemanticMetricCertificationParams) (SemanticMetric, error)
	SetSemanticModelCertification(ctx context.Context, arg SetSemanticModelCertificationParams) (SemanticModel, error)
	SetSpaceMember(ctx context.Context, arg SetSpaceMemberParams) (SpaceMember, error)
	// Persists the engine's handle of a running statement as soon as it is known,
	// so the API can cancel it from another process.
	SetStatementQueryHandle(ctx context.Context, arg SetStatementQueryHandleParams) error
	// The detail payload Lens fetched from /v1/query/{id} (#532): the list entry
	// has no timeline, so the detail replaces the stored payload.
	SetTrinoQueryProfile(ctx context.Context, arg SetTrinoQueryProfileParams) error
	SetWorkspaceDefaultTarget(ctx context.Context, arg SetWorkspaceDefaultTargetParams) error
	// Whether two users are both members of one workspace, by the membership
	// rule of CheckWorkspaceAccess (#432).
	SharesWorkspace(ctx context.Context, arg SharesWorkspaceParams) (bool, error)
	// After a failure, a cancel or a crash the statements that never ran are
	// skipped.
	SkipPendingStatements(ctx context.Context, executionID UUID) error
	SoftDeleteTrinoCatalogRegistry(ctx context.Context, arg SoftDeleteTrinoCatalogRegistryParams) error
	SpaceSlugExists(ctx context.Context, arg SpaceSlugExistsParams) (bool, error)
	StartMetadataSyncRun(ctx context.Context, arg StartMetadataSyncRunParams) (StartMetadataSyncRunRow, error)
	// A pending statement becomes the running one. Zero rows means the
	// statement is no longer pending (already abandoned).
	StartQueryStatement(ctx context.Context, arg StartQueryStatementParams) (int64, error)
	// Suspension is the only disable switch (#54). The reason is bounded:
	// 'admin', 'policy' or 'directory'.
	SuspendUser(ctx context.Context, arg SuspendUserParams) (User, error)
	// Deleting a provider (#285) suspends and detaches its users first: the FK's
	// ON DELETE SET NULL would otherwise violate chk_oidc_auth/chk_ldap_auth. The
	// sentinel hash can never match a password, so a detached account cannot log in.
	SuspendUsersByAuthProvider(ctx context.Context, authProviderID UUID) error
	TombstoneMissingNamespaces(ctx context.Context, arg TombstoneMissingNamespacesParams) error
	// Tables the pass did not see were removed at the source.
	TombstoneMissingTables(ctx context.Context, arg TombstoneMissingTablesParams) (int64, error)
	TouchAPIKey(ctx context.Context, id UUID) error
	TouchAgentToken(ctx context.Context, id UUID) error
	// A table the source reported unchanged (same fingerprint, columns not
	// loaded): it is still there.
	TouchMetadataTable(ctx context.Context, arg TouchMetadataTableParams) (int64, error)
	// Moves a binding between lifecycle states, guarded by the expected ones; no
	// row means a concurrent change (#38).
	TransitionBinding(ctx context.Context, arg TransitionBindingParams) (CatalogBinding, error)
	// One sync per catalog at a time; a session-level lock released by
	// ReleaseMetadataSyncLock on the same connection.
	TryMetadataSyncLock(ctx context.Context, catalogID string) (bool, error)
	UpdateAgent(ctx context.Context, arg UpdateAgentParams) (Agent, error)
	// ── policy and quotas (#60) ──────────────────────────────────────────────────
	UpdateAgentPolicy(ctx context.Context, arg UpdateAgentPolicyParams) (Agent, error)
	UpdateAuthProvider(ctx context.Context, arg UpdateAuthProviderParams) (AuthProvider, error)
	// Writes the desired state and enters lifecycle_state, guarded by the states
	// a change may start from; no row means a concurrent change.
	UpdateBinding(ctx context.Context, arg UpdateBindingParams) (CatalogBinding, error)
	UpdateCatalog(ctx context.Context, arg UpdateCatalogParams) (Catalog, error)
	// Partial update: only fields present in the request are written. COALESCE with
	// a NULL narg leaves omitted columns untouched, so concurrent PATCH requests to
	// different fields no longer overwrite each other.
	UpdateCatalogConnection(ctx context.Context, arg UpdateCatalogConnectionParams) (CatalogConnection, error)
	UpdateCatalogMeta(ctx context.Context, arg UpdateCatalogMetaParams) (Catalog, error)
	UpdateEngine(ctx context.Context, arg UpdateEngineParams) (Engine, error)
	UpdateMaintenanceRun(ctx context.Context, arg UpdateMaintenanceRunParams) (MaintenanceRun, error)
	UpdateMigrationItem(ctx context.Context, arg UpdateMigrationItemParams) error
	UpdateMigrationProgress(ctx context.Context, arg UpdateMigrationProgressParams) error
	UpdateMigrationStatus(ctx context.Context, arg UpdateMigrationStatusParams) error
	// Only a running execution transitions, so a late completion or failure can
	// never overwrite a cancellation. Zero matched rows (db.ErrNoRows) means the
	// execution was already terminal; callers treat that as a no-op.
	UpdateQueryExecution(ctx context.Context, arg UpdateQueryExecutionParams) (QueryExecution, error)
	UpdateQueryFolder(ctx context.Context, arg UpdateQueryFolderParams) (QueryFolder, error)
	// Conditional update: only a running statement transitions, so a late
	// completion can never overwrite a cancellation. Zero matched rows means the
	// statement was already terminal; callers treat that as a no-op.
	UpdateQueryStatement(ctx context.Context, arg UpdateQueryStatementParams) (QueryStatement, error)
	UpdateRetriever(ctx context.Context, arg UpdateRetrieverParams) (Retriever, error)
	// Fired by the refresh activity when a run finishes: status flips to active or
	// error, last_refresh_at advances. next_refresh_at is advanced by the
	// dispatcher when the run is *started* (AdvanceRetrieverSchedule), never here.
	UpdateRetrieverAfterRefresh(ctx context.Context, arg UpdateRetrieverAfterRefreshParams) error
	UpdateRetrieverRefreshHistory(ctx context.Context, arg UpdateRetrieverRefreshHistoryParams) error
	UpdateSavedQuery(ctx context.Context, arg UpdateSavedQueryParams) (SavedQuery, error)
	UpdateSemanticMetric(ctx context.Context, arg UpdateSemanticMetricParams) (SemanticMetric, error)
	UpdateSemanticModel(ctx context.Context, arg UpdateSemanticModelParams) (SemanticModel, error)
	UpdateServiceAccount(ctx context.Context, arg UpdateServiceAccountParams) (User, error)
	UpdateSpace(ctx context.Context, arg UpdateSpaceParams) (Space, error)
	// No row comes back when the revision moved on (optimistic concurrency).
	UpdateTableMaintenancePolicy(ctx context.Context, arg UpdateTableMaintenancePolicyParams) (TableMaintenancePolicy, error)
	UpdateTeam(ctx context.Context, arg UpdateTeamParams) (Team, error)
	UpdateTeamMemberRole(ctx context.Context, arg UpdateTeamMemberRoleParams) (TeamMember, error)
	UpdateUser(ctx context.Context, arg UpdateUserParams) (User, error)
	// A refresh writes over the row it locked; it never recreates a deleted one.
	UpdateUserIDPToken(ctx context.Context, arg UpdateUserIDPTokenParams) error
	UpdateUserPassword(ctx context.Context, arg UpdateUserPasswordParams) error
	UpdateUserPersonalWorkspace(ctx context.Context, arg UpdateUserPersonalWorkspaceParams) error
	UpdateUserRole(ctx context.Context, arg UpdateUserRoleParams) error
	UpdateWorkloadRule(ctx context.Context, arg UpdateWorkloadRuleParams) (WorkloadRule, error)
	UpdateWorkspace(ctx context.Context, arg UpdateWorkspaceParams) (Workspace, error)
	// A catalog found in an engine that no managed binding created (#38, #13).
	// An adopted binding the engine reports again is enabled again; a managed
	// binding of the same name is never touched.
	UpsertAdoptedBinding(ctx context.Context, arg UpsertAdoptedBindingParams) error
	UpsertEngineCatalogObservation(ctx context.Context, arg UpsertEngineCatalogObservationParams) error
	UpsertEngineQueueCapacity(ctx context.Context, arg UpsertEngineQueueCapacityParams) error
	// The managed binding of a catalog on an engine (one per pair), entering
	// lifecycle_state with the projection version it wants (#38).
	UpsertManagedBinding(ctx context.Context, arg UpsertManagedBindingParams) (CatalogBinding, error)
	UpsertMetadataNamespace(ctx context.Context, arg UpsertMetadataNamespaceParams) error
	// Records a table seen by the pass. changed is true when the table is new,
	// came back from a tombstone or has a new fingerprint: its columns must be
	// replaced.
	UpsertMetadataTable(ctx context.Context, arg UpsertMetadataTableParams) (UpsertMetadataTableRow, error)
	// A native binding is enabled while its engine reports the catalog: native
	// bindings are only ever disabled by discovery (DisableMissingNativeBindings).
	UpsertNativeBinding(ctx context.Context, arg UpsertNativeBindingParams) (CatalogBinding, error)
	// A catalog found inside an engine, owned by the engine's connection.
	UpsertNativeCatalog(ctx context.Context, arg UpsertNativeCatalogParams) (Catalog, error)
	UpsertSemanticDoc(ctx context.Context, arg UpsertSemanticDocParams) (SemanticDoc, error)
	UpsertTableHealthSnapshot(ctx context.Context, arg UpsertTableHealthSnapshotParams) (TableHealthSnapshot, error)
	UpsertTeamMember(ctx context.Context, arg UpsertTeamMemberParams) error
	UpsertTrinoCatalogRegistry(ctx context.Context, arg UpsertTrinoCatalogRegistryParams) error
	// Monitoring snapshots (#117): every row is tagged with its engine or logical
	// catalog, so two engines never mix.
	// Two writers (the poller and the query events, #406). A poll read before the
	// query ended is stale once a terminal state is stored: it changes neither the
	// state nor the final figures, and only fills one still missing. Otherwise a
	// figure one writer does not know (the poller has no output rows) keeps the
	// other's.
	UpsertTrinoQuerySnapshot(ctx context.Context, arg UpsertTrinoQuerySnapshotParams) (TrinoQuerySnapshot, error)
	UpsertWorkspaceCatalogGrant(ctx context.Context, arg UpsertWorkspaceCatalogGrantParams) (WorkspaceCatalogGrant, error)
	// Writes nothing (0 rows) when the user cannot be a member: on a shared
	// workspace a person must be in its team (a service account need not). The share lock on their team row makes
	// a concurrent removal from the team either wait for this write or win.
	UpsertWorkspaceMember(ctx context.Context, arg UpsertWorkspaceMemberParams) (int64, error)
	UserOwnsTeam(ctx context.Context, userID UUID) (bool, error)
}
