// Typed fixtures for page tests (#106). Every factory returns a complete object
// with sensible defaults; pass overrides for the case under test.
import type { components } from '#lib/api/schema.js';

type Workspace = components['schemas']['Workspace'];
type ApiKey = components['schemas']['ApiKey'];
type Execution = components['schemas']['Execution'];
type TableSnapshot = components['schemas']['TableSnapshot'];
type SavedQuery = components['schemas']['SavedQuery'];
type SemanticModel = components['schemas']['SemanticModel'];
type SemanticMetric = components['schemas']['SemanticMetric'];
type Space = components['schemas']['Space'];
type SpaceMember = components['schemas']['SpaceMember'];
type Favorite = components['schemas']['Favorite'];
type QueryFolder = components['schemas']['QueryFolder'];
type Engine = components['schemas']['Engine'];
type Me = components['schemas']['Me'];
type WorkspaceMember = components['schemas']['WorkspaceMember'];
type MetadataCatalog = components['schemas']['MetadataCatalog'];
type MetadataCatalogBinding = components['schemas']['MetadataCatalogBinding'];
type MetadataTableDetail = components['schemas']['MetadataTableDetail'];
type MetadataSearchResult = components['schemas']['MetadataSearchResult'];
type WorkspaceSearchItem = components['schemas']['WorkspaceSearchItem'];
type WorkspaceSearchResponse = components['schemas']['WorkspaceSearchResponse'];
type SearchGlossaryEntry = components['schemas']['SearchGlossaryEntry'];
type ConnectionProvider = components['schemas']['ConnectionProvider'];
type ConnectionCategory = components['schemas']['ConnectionCategory'];
type CatalogConnection = components['schemas']['CatalogConnection'];
type CatalogConnectionCreated = components['schemas']['CatalogConnectionCreated'];
type Catalog = components['schemas']['Catalog'];
type CatalogSummary = components['schemas']['CatalogSummary'];
type CatalogBinding = components['schemas']['CatalogBinding'];
type BindingSupport = components['schemas']['BindingSupport'];
type TestCatalogConnectionResult = components['schemas']['TestCatalogConnectionResult'];
type TableHealth = components['schemas']['TableHealth'];
type MaintenanceRun = components['schemas']['MaintenanceRun'];
type MaintenanceSettings = components['schemas']['MaintenanceSettings'];
type MaintenancePolicy = components['schemas']['MaintenancePolicy'];
type StoredMaintenancePolicy = components['schemas']['StoredMaintenancePolicy'];
type MaintenancePlan = components['schemas']['MaintenancePlan'];
type TableMaintenance = components['schemas']['TableMaintenance'];
type DataPolicy = components['schemas']['DataPolicy'];
type DataPolicyRevision = components['schemas']['DataPolicyRevision'];
type DataPolicyPreview = components['schemas']['DataPolicyPreview'];
type DataPolicyPublished = components['schemas']['DataPolicyPublished'];
type DataPolicyChanges = components['schemas']['DataPolicyChanges'];
type DataPolicyChange = components['schemas']['DataPolicyChange'];
type DataPolicyRevisionDetail = components['schemas']['DataPolicyRevisionDetail'];
type DataPolicyStatus = components['schemas']['DataPolicyStatus'];

/** An API key or service account token that has never been used. */
export function makeApiKey(overrides: Partial<ApiKey> = {}): ApiKey {
	return {
		id: '00000000-0000-0000-0000-0000000000e1',
		name: 'ci-pipeline',
		key_prefix: 'bal_abc',
		expires_at: null,
		last_used_at: null,
		usage_tracked: true,
		created_at: '2026-01-01T00:00:00Z',
		...overrides
	};
}

/** A finished run in the workspace history. */
export function makeExecution(overrides: Partial<Execution> = {}): Execution {
	return {
		id: '00000000-0000-0000-0000-0000000000f1',
		workspace_id: '00000000-0000-0000-0000-000000000001',
		status: 'finished',
		sql: 'SELECT * FROM sales.orders',
		started_at: '2026-01-01T00:00:00Z',
		user_name: 'Ada',
		duration_ms: 1200,
		rows_returned: 3,
		...overrides
	} as Execution;
}

export function makeWorkspace(overrides: Partial<Workspace> = {}): Workspace {
	return {
		id: '00000000-0000-0000-0000-000000000001',
		name: 'Personal',
		type: 'personal',
		polaris_catalog_name: '',
		description: null,
		default_binding_id: null,
		default_schema: null,
		owner_user_id: null,
		owner_team_id: null,
		created_at: '2026-01-01T00:00:00Z',
		updated_at: '2026-01-01T00:00:00Z',
		bi_enabled: true,
		allowed_actions: [
			'view',
			'update',
			'delete',
			'manage_grants',
			'set_defaults',
			'create_space',
			'edit_content'
		],
		...overrides
	};
}

export function makeSavedQuery(overrides: Partial<SavedQuery> = {}): SavedQuery {
	return {
		id: '00000000-0000-0000-0000-000000000002',
		workspace_id: '00000000-0000-0000-0000-000000000001',
		space_id: '00000000-0000-0000-0000-000000000006',
		slug: 'revenue',
		version: 1,
		name: 'Revenue',
		sql: 'SELECT 1',
		folder_id: null,
		created_by: '00000000-0000-0000-0000-000000000003',
		created_at: '2026-01-01T00:00:00Z',
		updated_at: '2026-01-01T00:00:00Z',
		...overrides
	};
}

export function makeFavorite(overrides: Partial<Favorite> = {}): Favorite {
	return {
		kind: 'saved_query',
		resource_id: '00000000-0000-0000-0000-000000000002',
		name: 'Revenue',
		space_id: '00000000-0000-0000-0000-000000000006',
		created_at: '2026-01-01T00:00:00Z',
		...overrides
	};
}

export function makeSpace(overrides: Partial<Space> = {}): Space {
	return {
		id: '00000000-0000-0000-0000-000000000006',
		workspace_id: '00000000-0000-0000-0000-000000000001',
		name: 'General',
		slug: 'general',
		description: null,
		visibility: 'workspace',
		default_role: 'editor',
		is_default: true,
		my_role: 'manager',
		allowed_actions: ['view', 'edit_content'],
		created_by: null,
		created_at: '2026-01-01T00:00:00Z',
		updated_at: '2026-01-01T00:00:00Z',
		...overrides
	};
}

export function makeFolder(overrides: Partial<QueryFolder> = {}): QueryFolder {
	return {
		id: '00000000-0000-0000-0000-000000000007',
		name: 'Monthly',
		workspace_id: '00000000-0000-0000-0000-000000000001',
		space_id: '00000000-0000-0000-0000-000000000006',
		slug: 'monthly',
		parent_id: null,
		created_at: '2026-01-01T00:00:00Z',
		...overrides
	};
}

export function makeSpaceMember(overrides: Partial<SpaceMember> = {}): SpaceMember {
	return {
		principal_type: 'user',
		principal_id: '00000000-0000-0000-0000-000000000003',
		role: 'viewer',
		granted_by: null,
		granted_at: '2026-01-01T00:00:00Z',
		...overrides
	};
}

export function makeEngine(overrides: Partial<Engine> = {}): Engine {
	return {
		id: '00000000-0000-0000-0000-000000000004',
		name: 'trino',
		kind: 'trino',
		class: 'federated',
		connection_id: '00000000-0000-0000-0000-000000000005',
		identity_mode: 'service',
		enabled: true,
		data_policies: false,
		created_at: '2026-01-01T00:00:00Z',
		allowed_actions: ['view', 'update', 'delete', 'test', 'reconcile', 'bind_into'],
		...overrides
	} as Engine;
}

export function makeMe(overrides: Partial<Me> = {}): Me {
	return {
		id: '00000000-0000-0000-0000-000000000003',
		name: 'Ada Lovelace',
		email: 'ada@example.com',
		role: 'admin',
		auth_provider: 'local',
		created_at: '2026-01-01T00:00:00Z',
		features: { agents: false, assistant: false, bi_gateway: false, retrievers: true },
		global_actions: [
			'create_connection',
			'create_workspace',
			'manage_users',
			'manage_identity',
			'view_all_audit',
			'view_system'
		],
		...overrides
	} as Me;
}

export function makeMetadataBinding(
	overrides: Partial<MetadataCatalogBinding> = {}
): MetadataCatalogBinding {
	return {
		binding_id: '00000000-0000-0000-0000-0000000000b1',
		engine_id: '00000000-0000-0000-0000-000000000004',
		engine_name: 'trino',
		engine_kind: 'trino',
		engine_catalog_name: 'lake_t',
		mode: 'adopted',
		status: 'active',
		...overrides
	};
}

export function makeMetadataCatalog(overrides: Partial<MetadataCatalog> = {}): MetadataCatalog {
	return {
		id: '00000000-0000-0000-0000-0000000000c1',
		name: 'lake',
		origin: 'native',
		provider_kind: 'polaris',
		table_health: false,
		read_only: false,
		metadata_synced_at: '2026-01-01T00:00:00Z',
		metadata_sync_status: 'finished',
		bindings: [makeMetadataBinding()],
		...overrides
	};
}

export function makeTableDetail(overrides: Partial<MetadataTableDetail> = {}): MetadataTableDetail {
	return {
		freshness: { metadata_synced_at: '2026-01-01T00:00:00Z' },
		id: '00000000-0000-0000-0000-0000000000d1',
		catalog_id: '00000000-0000-0000-0000-0000000000c1',
		namespace: ['sales'],
		name: 'orders',
		kind: 'table',
		properties: { format: 'iceberg', location: 's3://lake/orders' },
		last_changed_at: '2026-01-01T00:00:00Z',
		removed_at: null,
		binding_id: '00000000-0000-0000-0000-0000000000b1',
		qualified_name: '"lake_t"."sales"."orders"',
		preview_sql: 'SELECT * FROM "lake_t"."sales"."orders" LIMIT 100',
		columns: [
			{
				ordinal: 1,
				name: 'id',
				native_type: 'long',
				type_system: 'iceberg',
				display_type: 'bigint',
				nullable: false,
				column_id: 1,
				tags: []
			},
			{
				ordinal: 2,
				name: 'order_note',
				native_type: 'string',
				type_system: 'iceberg',
				display_type: 'varchar',
				nullable: true,
				comment: 'Free text',
				column_id: 2,
				tags: []
			}
		],
		...overrides
	};
}

export function makeSearchResult(
	overrides: Partial<MetadataSearchResult> = {}
): MetadataSearchResult {
	return {
		kind: 'table',
		table_id: '00000000-0000-0000-0000-0000000000d1',
		catalog_id: '00000000-0000-0000-0000-0000000000c1',
		namespace: ['sales'],
		table: 'orders',
		column: null,
		native_type: null,
		score: 0.9,
		metadata_synced_at: '2026-01-01T00:00:00Z',
		...overrides
	};
}

/** A table hit of the workspace search; pass `kind` and the nested hit for others. */
export function makeSearchItem(overrides: Partial<WorkspaceSearchItem> = {}): WorkspaceSearchItem {
	const metadata = makeSearchResult();
	return {
		kind: 'table',
		id: metadata.table_id,
		title: metadata.table,
		subtitle: metadata.namespace.join('.'),
		score: 0.9,
		metadata,
		doc: null,
		content: null,
		...overrides
	};
}

/** A content hit (saved query by default) of the workspace search. */
export function makeContentSearchItem(
	kind: 'saved_query' | 'semantic_metric' | 'semantic_model' | 'folder',
	id: string,
	title: string
): WorkspaceSearchItem {
	return {
		kind,
		id,
		title,
		subtitle: 'Finance',
		score: 0.9,
		metadata: null,
		doc: null,
		content: {
			kind,
			id,
			slug: title.toLowerCase().replaceAll(' ', '_'),
			title,
			space: { id: '00000000-0000-0000-0000-0000000000f1', name: 'Finance' },
			folder_path: [],
			updated_at: '2026-01-01T00:00:00Z'
		}
	};
}

export function makeSearchResponse(
	items: WorkspaceSearchItem[],
	overrides: Partial<WorkspaceSearchResponse> = {}
): WorkspaceSearchResponse {
	const counts = new Map<WorkspaceSearchItem['kind'], number>();
	for (const item of items) counts.set(item.kind, (counts.get(item.kind) ?? 0) + 1);
	return {
		items,
		facets: [...counts].map(([kind, count]) => ({ kind, count })),
		expanded_with: [],
		...overrides
	};
}

export function makeGlossaryEntry(
	overrides: Partial<SearchGlossaryEntry> = {}
): SearchGlossaryEntry {
	return {
		id: '00000000-0000-0000-0000-0000000000e1',
		term: 'receita',
		synonyms: ['faturamento', 'revenue'],
		created_at: '2026-01-01T00:00:00Z',
		updated_at: '2026-01-01T00:00:00Z',
		...overrides
	};
}

/** asViewer narrows a resource's allowed_actions to read-only. */
export function asViewer<T extends { allowed_actions?: string[] }>(resource: T): T {
	return { ...resource, allowed_actions: ['view'] };
}

/** asOwner grants the full action list a resource supports. */
export function asOwner<T extends { allowed_actions?: string[] }>(resource: T): T {
	return resource;
}

export function makeProvider(overrides: Partial<ConnectionProvider> = {}): ConnectionProvider {
	return {
		kind: 'testdb',
		label: 'Test Database',
		family: 'database',
		category: 'relational',
		access_modes: ['direct', 'federated'],
		roles: ['metadata', 'direct_engine', 'federated_engine'],
		status: { state: 'supported' },
		config_schema: [
			{ key: 'host', label: 'Host', type: 'text', required: true, secret: false },
			{ key: 'port', label: 'Port', type: 'int', required: false, secret: false, default: '5432' },
			{ key: 'database', label: 'Database', type: 'text', required: true, secret: false },
			{ key: 'password', label: 'Password', type: 'secret', required: true, secret: true }
		],
		catalog_schema: [],
		...overrides
	};
}

export function makeCategory(overrides: Partial<ConnectionCategory> = {}): ConnectionCategory {
	return {
		category: 'relational',
		label: 'Relational databases',
		description: 'SQL databases.',
		order: 0,
		...overrides
	};
}

export function makeConnection(overrides: Partial<CatalogConnection> = {}): CatalogConnection {
	return {
		id: '00000000-0000-0000-0000-0000000000e1',
		name: 'analytics',
		type: 'testdb',
		url: 'jdbc:testdb://db:5432/analytics',
		config: { host: 'db', port: '5432', database: 'analytics' },
		has_credentials: true,
		credentials_read_only: false,
		created_at: '2026-01-01T00:00:00Z',
		updated_at: '2026-01-01T00:00:00Z',
		allowed_actions: ['view', 'update', 'delete', 'test', 'create_catalog'],
		...overrides
	};
}

/** The 201 of POST /catalog-connections: the connection with what its creation made. */
export function makeCreatedConnection(
	overrides: Partial<CatalogConnectionCreated> = {}
): CatalogConnectionCreated {
	return { ...makeConnection(), catalogs: [], engine: null, ...overrides };
}

export function makeCatalog(overrides: Partial<Catalog> = {}): Catalog {
	return {
		id: '00000000-0000-0000-0000-0000000000e2',
		connection_id: '00000000-0000-0000-0000-0000000000e1',
		name: 'analytics',
		trino_catalog_name: 'analytics',
		warehouse: 'analytics',
		connector: 'testdb',
		enabled: true,
		discoverable: false,
		metadata_sync_status: 'finished',
		metadata_synced_at: '2026-01-01T00:00:00Z',
		allowed_actions: [
			'view',
			'browse',
			'update',
			'delete',
			'sync_metadata',
			'grant',
			'create_binding'
		],
		...overrides
	};
}

/** A catalog detail read (`GET /catalogs/{catalog_id}`), with its `allowed_actions`. */
export function makeCatalogSummary(overrides: Partial<CatalogSummary> = {}): CatalogSummary {
	return {
		...makeCatalog(),
		origin: 'source',
		provider_kind: 'polaris',
		table_health: true,
		read_only: false,
		connection: null,
		source_ref: null,
		bindings: [],
		needs_attention: false,
		namespace_count: 1,
		table_count: 1,
		...overrides
	};
}

export function makeCatalogBinding(overrides: Partial<CatalogBinding> = {}): CatalogBinding {
	return {
		id: '00000000-0000-0000-0000-0000000000e3',
		catalog_id: '00000000-0000-0000-0000-0000000000e2',
		engine_id: '00000000-0000-0000-0000-000000000004',
		engine_catalog_name: 'analytics',
		connector: 'testdb',
		mode: 'managed',
		enabled: true,
		lifecycle_state: 'active',
		sync_status: 'synced',
		allowed_actions: ['view', 'update', 'delete', 'sync'],
		...overrides
	};
}

export function makeBindingSupport(overrides: Partial<BindingSupport> = {}): BindingSupport {
	return {
		connectors: ['testdb'],
		protected_key_patterns: [],
		reserved_names: [],
		...overrides
	};
}

export function makeTestResult(
	overrides: Partial<TestCatalogConnectionResult> = {}
): TestCatalogConnectionResult {
	return {
		success: true,
		latency_ms: 12,
		checks: [
			{ name: 'metadata', ok: true, detail: '1 catalogs' },
			{ name: 'direct_engine', ok: true }
		],
		...overrides
	};
}

export function makeSemanticModel(overrides: Partial<SemanticModel> = {}): SemanticModel {
	return {
		id: '00000000-0000-0000-0000-0000000000d1',
		workspace_id: '00000000-0000-0000-0000-000000000001',
		space_id: '00000000-0000-0000-0000-000000000011',
		slug: 'orders',
		label: 'Orders',
		description: '',
		certified: false,
		catalog_id: '00000000-0000-0000-0000-0000000000e2',
		binding_id: '00000000-0000-0000-0000-0000000000e3',
		definition: {
			source: { kind: 'table', namespace: ['public'], table: 'orders' },
			primary_key: ['id'],
			dimensions: [
				{ name: 'id', type: 'int64' },
				{ name: 'status', label: 'Status', type: 'string' },
				{ name: 'created_at', label: 'Created at', type: 'timestamp', grains: ['day', 'month'] }
			],
			metrics: [{ name: 'revenue', label: 'Revenue', aggregation: 'sum', dimension: 'id' }]
		},
		format_version: 1,
		updated_at: '2026-01-01T00:00:00Z',
		version: 1,
		allowed_actions: ['view', 'update', 'delete'],
		...overrides
	};
}

export function makeSemanticMetric(overrides: Partial<SemanticMetric> = {}): SemanticMetric {
	return {
		id: '00000000-0000-0000-0000-0000000000a9',
		workspace_id: '00000000-0000-0000-0000-000000000001',
		space_id: '00000000-0000-0000-0000-000000000011',
		slug: 'revenue',
		label: 'Revenue',
		description: '',
		certified: false,
		catalog_id: '00000000-0000-0000-0000-0000000000e2',
		namespace: ['public'],
		table: 'orders',
		binding_id: '00000000-0000-0000-0000-0000000000e3',
		definition: { type: 'simple', aggregation: 'sum', column: 'amount' },
		format_version: 1,
		updated_at: '2026-01-01T00:00:00Z',
		version: 1,
		allowed_actions: ['view', 'update', 'delete'],
		...overrides
	};
}

export function makeTableSnapshot(overrides: Partial<TableSnapshot> = {}): TableSnapshot {
	return {
		snapshot_id: '8124759283746501923',
		committed_at: '2026-01-01T00:00:00Z',
		operation: 'append',
		current: false,
		refs: [],
		summary: {},
		...overrides
	};
}

export function makeTableHealth(overrides: Partial<TableHealth> = {}): TableHealth {
	return {
		catalog_id: '00000000-0000-0000-0000-0000000000c1',
		catalog_name: 'lake',
		namespace: 'sales',
		table_name: 'orders',
		health_score: 80,
		needs_compaction: false,
		needs_snapshot_expiry: false,
		due_operations: [],
		...overrides
	};
}

export function makeMaintenanceRun(overrides: Partial<MaintenanceRun> = {}): MaintenanceRun {
	return {
		id: '00000000-0000-0000-0000-0000000000a9',
		catalog_id: '00000000-0000-0000-0000-0000000000c1',
		namespace: 'sales',
		table_name: 'orders',
		operations: ['optimize'],
		status: 'finished',
		started_at: '2026-10-01T12:00:00Z',
		finished_at: '2026-10-01T12:05:00Z',
		workflow_id: 'wf-1',
		trigger: 'manual',
		reason: {},
		attempts: 1,
		...overrides
	};
}

export function makeMaintenanceSettings(
	overrides: Partial<MaintenanceSettings> = {}
): MaintenanceSettings {
	return {
		enabled: false,
		trigger: {},
		min_interval_seconds: 3600,
		max_interval_seconds: null,
		window: null,
		timeout_seconds: 1800,
		on_conflict: 'retry_with_backoff',
		params: {},
		...overrides
	};
}

export function makeMaintenancePolicy(
	overrides: Partial<MaintenancePolicy> = {}
): MaintenancePolicy {
	return {
		mode: 'managed',
		writer_commit_interval_seconds: 60,
		optimize: makeMaintenanceSettings(),
		optimize_manifests: makeMaintenanceSettings(),
		expire_snapshots: makeMaintenanceSettings({
			enabled: true,
			trigger: { snapshots: 100 },
			params: { retention_seconds: 86400, retain_last: 10 }
		}),
		remove_orphan_files: makeMaintenanceSettings(),
		...overrides
	};
}

export function makeStoredMaintenancePolicy(
	overrides: Partial<StoredMaintenancePolicy> = {}
): StoredMaintenancePolicy {
	return {
		...makeMaintenancePolicy(),
		revision: 1,
		created_at: '2026-10-01T12:00:00Z',
		updated_at: '2026-10-01T12:00:00Z',
		updated_by: null,
		...overrides
	};
}

export function makeMaintenancePlan(overrides: Partial<MaintenancePlan> = {}): MaintenancePlan {
	return {
		evaluated_at: '2026-10-01T12:00:00Z',
		policy_revision: 1,
		plan: [
			{ operation: 'optimize', due: false, would_run: false, reason: { blocked: 'disabled' } },
			{
				operation: 'optimize_manifests',
				due: false,
				would_run: false,
				reason: { blocked: 'disabled' }
			},
			{
				operation: 'expire_snapshots',
				due: true,
				would_run: true,
				reason: { fired: 'snapshots', measured: 140, threshold: 100 }
			},
			{
				operation: 'remove_orphan_files',
				due: false,
				would_run: false,
				reason: { blocked: 'disabled' }
			}
		],
		...overrides
	};
}

export function makeTableMaintenance(overrides: Partial<TableMaintenance> = {}): TableMaintenance {
	return {
		catalog_id: '00000000-0000-0000-0000-0000000000c1',
		namespace: 'sales',
		table_name: 'orders',
		retention_floor_seconds: 3600,
		format_version: 2,
		allowed_actions: ['view', 'update'],
		runs: [],
		policy: null,
		plan: null,
		...overrides
	};
}

type LineageGraph = components['schemas']['LineageGraph'];
type LineageNode = components['schemas']['LineageNode'];

export function makeLineageGraph(overrides: Partial<LineageGraph> = {}): LineageGraph {
	return {
		nodes: [makeLineageNode({ kind: 'table', id: 'table:t', label: 'orders' })],
		edges: [],
		...overrides
	};
}

export function makeLineageNode(overrides: Partial<LineageNode> = {}): LineageNode {
	return {
		kind: 'model',
		id: 'model:00000000-0000-0000-0000-0000000000d1',
		label: 'Orders',
		detail: 'orders',
		href: '/models/00000000-0000-0000-0000-0000000000d1',
		...overrides
	};
}

export function makeWorkspaceMember(overrides: Partial<WorkspaceMember> = {}): WorkspaceMember {
	return {
		user: {
			id: '00000000-0000-0000-0000-0000000000a1',
			name: 'Grace Hopper',
			email: 'grace@example.com',
			role: 'member',
			auth_provider: 'local',
			status: 'active',
			locale: null,
			created_at: '2026-01-01T00:00:00Z'
		},
		role: 'editor',
		source: 'team',
		role_set: false,
		...overrides
	} as WorkspaceMember;
}

type BIGatewayStatus = components['schemas']['BIGatewayStatus'];

export function makeBIGatewayStatus(overrides: Partial<BIGatewayStatus> = {}): BIGatewayStatus {
	return {
		configured: true,
		listener_configured: true,
		secret_configured: true,
		public_url_ready: true,
		public_url: 'https://bi.example.com',
		enabled: true,
		state: 'ready',
		blocked_by: [],
		health: { status: 'ok', checked_at: '2026-01-01T00:00:00Z' },
		concurrency: { max_per_key: 5, max_per_workspace: 20, running: 0 },
		...overrides
	};
}

type MonitoringSettings = components['schemas']['MonitoringSettings'];

export function makeMonitoringSettings(
	overrides: Partial<MonitoringSettings> = {}
): MonitoringSettings {
	return {
		cluster_poll_seconds: 30,
		query_poll_seconds: 30,
		min_seconds: 5,
		max_seconds: 600,
		default_seconds: 30,
		...overrides
	};
}

type BiKey = components['schemas']['BiKey'];
type WorkspaceBIStatus = components['schemas']['WorkspaceBIStatus'];

export function makeBiKey(overrides: Partial<BiKey> = {}): BiKey {
	return {
		id: '00000000-0000-0000-0000-0000000000e1',
		name: 'Tableau',
		key_prefix: 'bal_abc...',
		workspace_id: '00000000-0000-0000-0000-000000000001',
		engine_id: '00000000-0000-0000-0000-000000000004',
		owner_id: '00000000-0000-0000-0000-000000000003',
		owner_email: 'ada@example.com',
		expires_at: null,
		created_at: '2026-01-01T00:00:00Z',
		last_used_at: null,
		...overrides
	};
}

export function makeWorkspaceBIStatus(
	overrides: Partial<WorkspaceBIStatus> = {}
): WorkspaceBIStatus {
	return {
		workspace_bi_enabled: true,
		gateway: {
			configured: true,
			listener_configured: true,
			secret_configured: true,
			public_url_ready: true,
			public_url: 'https://bi.example.com',
			enabled: true,
			state: 'ready',
			blocked_by: []
		},
		trino_targets: { available: true, count: 1 },
		can_create_keys: true,
		can_manage_keys: true,
		state: 'ready',
		blocked_by: [],
		...overrides
	};
}

type WorkspaceTarget = components['schemas']['WorkspaceTarget'];

export function makeWorkspaceTarget(overrides: Partial<WorkspaceTarget> = {}): WorkspaceTarget {
	return {
		binding_id: '00000000-0000-0000-0000-0000000000b1',
		catalog_id: '00000000-0000-0000-0000-0000000000c1',
		catalog_name: 'analytics',
		engine_id: '00000000-0000-0000-0000-000000000004',
		engine_name: 'trino',
		engine_kind: 'trino',
		engine_catalog_name: 'lake',
		mode: 'native',
		is_default: true,
		...overrides
	};
}

export function makeDataPolicy(overrides: Partial<DataPolicy> = {}): DataPolicy {
	return {
		id: '00000000-0000-0000-0000-0000000000d1',
		catalog_id: '00000000-0000-0000-0000-0000000000e2',
		name: 'eu-only',
		description: '',
		kind: 'row_filter',
		schema: 'sales',
		table: 'customers',
		column: null,
		mode: 'permissive',
		priority: 0,
		subjects: [{ user: '00000000-0000-0000-0000-000000000003' }],
		expression: "region = 'EU'",
		compiled: "region = 'EU'",
		template: null,
		state: 'enabled',
		validation: 'valid',
		invalid_reason: null,
		invalid_detail: null,
		writes: { insert: 'checked', update: 'refused', delete: 'visible_rows', merge: 'refused' },
		version: 1,
		created_by: null,
		created_at: '2026-01-01T00:00:00Z',
		updated_at: '2026-01-01T00:00:00Z',
		allowed_actions: ['update', 'delete'],
		...overrides
	};
}

export function makeDataPolicyPreview(
	overrides: Partial<DataPolicyPreview> = {}
): DataPolicyPreview {
	return {
		identity: { teams: [], assumed_groups: [], missing: ['groups'] },
		referenced_groups: [],
		draft: { tables: [], excluded: [] },
		published: null,
		published_revision_id: null,
		...overrides
	};
}

export function makeDataPolicyRevision(
	overrides: Partial<DataPolicyRevision> = {}
): DataPolicyRevision {
	return {
		id: '00000000-0000-0000-0000-0000000000f1',
		number: 1,
		reason: 'publish',
		source_id: null,
		digest: 'abcdef0123456789abcdef0123456789',
		not_after: '2026-01-02T00:00:00Z',
		created_by: null,
		created_at: '2026-01-01T00:00:00Z',
		published: true,
		...overrides
	};
}

/** A policy as a revision holds it: a row filter unless `kind` says otherwise. */
export function makeDataPolicyPublished(
	overrides: Partial<DataPolicyPublished> = {}
): DataPolicyPublished {
	return {
		kind: 'row_filter',
		schema: 'sales',
		table: 'customers',
		column: null,
		name: 'eu-only',
		mode: 'permissive',
		priority: null,
		subjects: [{ everyone: true }],
		expression: "region = 'EU'",
		...overrides
	};
}

export const catalogOfChanges = '00000000-0000-0000-0000-0000000000e2';

/** The changes of one catalog: `policies` are what the review lists. */
export function makeDataPolicyChanges(
	policies: DataPolicyChange[] = [
		{ change: 'added', after: makeDataPolicyPublished(), fields: [] }
	],
	overrides: Partial<DataPolicyChanges> = {}
): DataPolicyChanges {
	return {
		review: 'review-1',
		catalogs: policies.length
			? [
					{
						catalog_id: catalogOfChanges,
						catalog_name: 'governed',
						names_from: [],
						names_to: [],
						policies
					}
				]
			: [],
		shared_warehouses: [],
		...overrides
	};
}

export function makeDataPolicyRevisionDetail(
	overrides: Partial<DataPolicyRevisionDetail> = {}
): DataPolicyRevisionDetail {
	return {
		revision: makeDataPolicyRevision(),
		catalogs: [
			{
				catalog_id: catalogOfChanges,
				catalog_name: 'governed',
				names: ['lake'],
				policies: [makeDataPolicyPublished()]
			}
		],
		...overrides
	};
}

export function makeDataPolicyStatus(overrides: Partial<DataPolicyStatus> = {}): DataPolicyStatus {
	return {
		enabled: true,
		published: makeDataPolicyRevision(),
		expected_policy_digest: 'rego-digest',
		engines: [
			{
				engine_id: '00000000-0000-0000-0000-0000000000a1',
				engine_name: 'trino',
				data_policies: true,
				health: 'healthy',
				reason: null,
				active_revision: '00000000-0000-0000-0000-0000000000f1',
				reported_at: '2026-01-01T00:00:00Z'
			}
		],
		...overrides
	};
}
