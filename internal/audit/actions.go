package audit

// Action is one entry of the bounded audit vocabulary: <resource>.<verb>.
// Adding an action means adding it here and to allActions
// (TestActionsAreBounded).
type Action string

const (
	ConnectionCreate Action = "connection.create"
	ConnectionUpdate Action = "connection.update"
	ConnectionDelete Action = "connection.delete"
	ConnectionTest   Action = "connection.test"

	CatalogCreate    Action = "catalog.create"
	CatalogUpdate    Action = "catalog.update"
	CatalogRename    Action = "catalog.rename"
	CatalogDelete    Action = "catalog.delete"
	CatalogSync      Action = "catalog.sync"
	CatalogReconcile Action = "catalog.reconcile"

	BindingCreate Action = "binding.create"
	BindingUpdate Action = "binding.update"
	BindingDelete Action = "binding.delete"
	BindingSync   Action = "binding.sync"

	GrantCreate Action = "grant.create"
	GrantRevoke Action = "grant.revoke"

	// Data policies (ADR 0028): every publish, rollback and failed publish is
	// audited with the actor, the revision and the affected catalog.
	DataPolicyCreate   Action = "data_policy.create"
	DataPolicyUpdate   Action = "data_policy.update"
	DataPolicyDelete   Action = "data_policy.delete"
	DataPolicyPublish  Action = "data_policy.publish"
	DataPolicyRollback Action = "data_policy.rollback"
	// DataPolicyTagsUpdate records a write of column tags through the catalog
	// (ADR 0033).
	DataPolicyTagsUpdate Action = "data_policy.tags_update"
	// DataPolicyPreview records who previewed what the policies do for which
	// subject. The preview reads no data.
	DataPolicyPreview Action = "data_policy.preview"

	WorkspaceUpdate       Action = "workspace.update"
	WorkspaceMemberSet    Action = "workspace.member_set"
	WorkspaceMemberRemove Action = "workspace.member_remove"
	WorkspaceDelete       Action = "workspace.delete"
	SemanticDocCertify    Action = "semantic_doc.certify"
	SemanticDocUncertify  Action = "semantic_doc.uncertify"

	ServiceAccountCreate      Action = "service_account.create"
	ServiceAccountUpdate      Action = "service_account.update"
	ServiceAccountDelete      Action = "service_account.delete"
	ServiceAccountTokenCreate Action = "service_account.token_create"
	ServiceAccountTokenRevoke Action = "service_account.token_revoke"

	TeamMemberAdd    Action = "team.member_add"
	TeamMemberRemove Action = "team.member_remove"
	TeamRoleChange   Action = "team.role_change"

	UserInvite     Action = "user.invite"
	UserRoleChange Action = "user.role_change"
	UserDisable    Action = "user.disable"
	UserSuspend    Action = "user.suspend"
	UserReinstate  Action = "user.reinstate"

	IdentityProviderCreate Action = "identity_provider.create"
	IdentityProviderUpdate Action = "identity_provider.update"
	IdentityProviderDelete Action = "identity_provider.delete"

	AuthLogin                Action = "auth.login"
	AuthLogout               Action = "auth.logout"
	AuthRefresh              Action = "auth.refresh"
	AuthPasswordResetRequest Action = "auth.password_reset_request"
	AuthPasswordResetConfirm Action = "auth.password_reset_confirm"

	APIKeyCreate Action = "api_key.create"
	APIKeyRevoke Action = "api_key.revoke"

	AgentCreate            Action = "agent.create"
	AgentUpdate            Action = "agent.update"
	AgentDisable           Action = "agent.disable"
	AgentDelete            Action = "agent.delete"
	AgentTokenCreate       Action = "agent_token.create"
	AgentTokenRevoke       Action = "agent_token.revoke"
	AgentToolCall          Action = "agent.tool_call"
	AgentPolicyUpdate      Action = "agent_policy.update"
	AuthAgentTokenRejected Action = "auth.agent_token_rejected"

	AssistantSettingsUpdate Action = "assistant.settings_update"

	ExecutionCreate Action = "execution.create"
	ExecutionCancel Action = "execution.cancel"
	// QueryKill cancels a running query observed through engine monitoring.
	QueryKill Action = "query.kill"

	ResultsDownload Action = "results.download"

	MaintenanceTrigger Action = "maintenance.trigger"
	// Per-table maintenance parameters and runs (#500).
	MaintenanceParametersSet     Action = "maintenance.parameters_set"
	MaintenanceParametersRemoved Action = "maintenance.parameters_removed"
	MaintenanceRunRequested      Action = "maintenance.run_requested"

	RetrieverCreate  Action = "retriever.create"
	RetrieverUpdate  Action = "retriever.update"
	RetrieverDelete  Action = "retriever.delete"
	RetrieverRefresh Action = "retriever.refresh"

	MetadataSync Action = "metadata.sync"

	SpaceCreate       Action = "space.create"
	SpaceUpdate       Action = "space.update"
	SpaceDelete       Action = "space.delete"
	SpaceMemberSet    Action = "space.member_set"
	SpaceMemberRemove Action = "space.member_remove"

	SavedQueryCreate Action = "saved_query.create"
	SavedQueryUpdate Action = "saved_query.update"
	SavedQueryDelete Action = "saved_query.delete"
	FolderCreate     Action = "folder.create"
	FolderDelete     Action = "folder.delete"

	WorkloadUpdate Action = "workload.update"

	// BIGatewayUpdate changes the global BI gateway switch (ADR 0017).
	BIGatewayUpdate Action = "bi_gateway.update"
	// BISemanticCatalogRead is a read of the semantic catalog through the BI
	// gateway by a BI key (ADR 0030).
	BISemanticCatalogRead Action = "bi_gateway.semantic_read"

	// MonitoringSettingsUpdate changes how often the Lens pollers run (#1335).
	MonitoringSettingsUpdate Action = "monitoring.settings_update"

	WorkloadRuleCreate Action = "workload.rule_create"
	WorkloadRuleUpdate Action = "workload.rule_update"
	WorkloadRuleDelete Action = "workload.rule_delete"

	// PartitionDrop records a retention drop that no cold copy preceded: the
	// stream's BALEIA_*_OFFLOAD_BEFORE_DROP is false (ADR 0026).
	PartitionDrop Action = "partition.drop"
)

// allActions is the whole vocabulary.
var allActions = []Action{
	ConnectionCreate, ConnectionUpdate, ConnectionDelete, ConnectionTest,
	CatalogCreate, CatalogUpdate, CatalogRename, CatalogDelete, CatalogSync, CatalogReconcile,
	BindingCreate, BindingUpdate, BindingDelete, BindingSync,
	GrantCreate, GrantRevoke,
	DataPolicyCreate, DataPolicyUpdate, DataPolicyDelete, DataPolicyPublish, DataPolicyRollback, DataPolicyPreview, DataPolicyTagsUpdate,
	WorkspaceUpdate, WorkspaceMemberSet, WorkspaceMemberRemove,
	TeamMemberAdd, TeamMemberRemove, TeamRoleChange,
	ServiceAccountCreate, ServiceAccountUpdate, ServiceAccountDelete, ServiceAccountTokenCreate, ServiceAccountTokenRevoke,
	UserInvite, UserRoleChange, UserDisable, UserSuspend, UserReinstate,
	IdentityProviderCreate, IdentityProviderUpdate, IdentityProviderDelete,
	AuthLogin, AuthLogout, AuthRefresh, AuthPasswordResetRequest, AuthPasswordResetConfirm,
	APIKeyCreate, APIKeyRevoke,
	AgentCreate, AgentUpdate, AgentDisable, AgentDelete,
	AgentTokenCreate, AgentTokenRevoke, AuthAgentTokenRejected,
	AgentToolCall, AgentPolicyUpdate,
	AssistantSettingsUpdate,
	PartitionDrop,
	ExecutionCreate, ExecutionCancel, QueryKill,
	ResultsDownload,
	MaintenanceTrigger, MaintenanceParametersSet, MaintenanceParametersRemoved, MaintenanceRunRequested,
	RetrieverCreate, RetrieverUpdate, RetrieverDelete, RetrieverRefresh,
	MetadataSync,
	SpaceCreate, SpaceUpdate, SpaceDelete, SpaceMemberSet, SpaceMemberRemove,
	SavedQueryCreate, SavedQueryUpdate, SavedQueryDelete, FolderCreate, FolderDelete,
	WorkloadUpdate,
	BIGatewayUpdate, BISemanticCatalogRead, MonitoringSettingsUpdate,
	WorkloadRuleCreate, WorkloadRuleUpdate, WorkloadRuleDelete,
}

// Actions returns the vocabulary.
func Actions() []Action { return append([]Action(nil), allActions...) }

// Known reports whether a is in the vocabulary.
func Known(a Action) bool {
	for _, k := range allActions {
		if k == a {
			return true
		}
	}
	return false
}
