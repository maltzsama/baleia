package config

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/clientip"
)

// DefaultJWTSecret is the insecure placeholder shipped for local development.
// It signs JWTs, so ValidateSecret rejects it.
const DefaultJWTSecret = "change-me-in-production"

// MinJWTSecretLen is the minimum accepted length for JWT_SECRET. Short secrets
// are guessable.
const MinJWTSecretLen = 16

// DefaultUmamiScriptURL is Umami Cloud's tracker script, the default of
// BALEIA_ANALYTICS_UMAMI_SCRIPT_URL.
const DefaultUmamiScriptURL = "https://cloud.umami.is/script.js"

// MinEncryptionKeyLen is the minimum accepted length for BALEIA_ENCRYPTION_KEY.
const MinEncryptionKeyLen = 32

// Authentication token and password defaults (#51). A zero field means the
// default below, so a Config built without Load still gets safe values.
const (
	DefaultAccessTokenTTL  = 15 * time.Minute
	DefaultRefreshTokenTTL = 30 * 24 * time.Hour
	DefaultResetTokenTTL   = 30 * time.Minute

	// DefaultBcryptCost is the production default. MinBcryptCost is bcrypt's
	// own lower bound; MaxBcryptCost keeps a bad configuration from making
	// every login pathologically slow.
	DefaultBcryptCost = 12
	MinBcryptCost     = 10
	MaxBcryptCost     = 31
)

type Config struct {
	Port        string
	DatabaseURL string
	// BIGatewayAddr is the BI gateway's own listener (BALEIA_BI_GATEWAY_ADDR,
	// e.g. ":8443"); empty disables the gateway (ADR 0017).
	BIGatewayAddr string
	// BIGatewayURL is the externally reachable base URL of that listener, used
	// to rewrite Trino URIs and, later, BI files. Empty derives the scheme and
	// host from each request.
	BIGatewayURL string
	// BIGatewaySecret is the HMAC key shared by every gateway replica
	// (BALEIA_BI_GATEWAY_SECRET); required when the listener is enabled.
	BIGatewaySecret string
	// BIMaxConcurrentPerKey and BIMaxConcurrentPerWorkspace bound the
	// gateway's running statements (ADR 0017); 0 disables that limit.
	BIMaxConcurrentPerKey       int
	BIMaxConcurrentPerWorkspace int
	TemporalHost                string
	// TemporalUIURL opens a maintenance run's workflow in the Temporal UI; empty
	// disables the link. TemporalNamespace is the namespace those runs live in.
	TemporalUIURL     string
	TemporalNamespace string
	// RedisURL is the shared real-time, cache and rate-limit backbone
	// (ADR 0022). Empty disables it and the app falls back to in-process
	// state; a multi-replica deployment must set it.
	RedisURL string
	// RedisPrefix namespaces Redis keys and channels when one instance serves
	// more than one deployment. Empty uses "baleia".
	RedisPrefix string
	// WebhooksEnabled turns on workspace webhook registration and delivery
	// (ADR 0022). Off drops webhook events at the producer.
	WebhooksEnabled bool
	PolarisURL      string
	// PolarisClientID/Secret seed the credentials of a polaris connection
	// created without any (POLARIS_CLIENT_ID, POLARIS_CLIENT_SECRET).
	PolarisClientID     string
	PolarisClientSecret string
	// TrinoURL is the default coordinator (TRINO_URL). Unset means the local
	// development default; set but empty means there is no Trino, see HasTrino.
	TrinoURL string
	// TrinoDBPassword is the password for the dedicated baleia_trino role, from
	// the same env var the Trino plugin reads. Empty means "leave it unchanged".
	TrinoDBPassword string
	// TrinoAdminUser runs catalog DDL, reconciliation and Lens maintenance.
	// Never used to run user SQL.
	TrinoAdminUser string
	// TrinoServiceUser is the fallback identity for executions when per-user
	// identity is disabled.
	TrinoServiceUser string
	// TrinoPassword is the password of TrinoAdminUser, the login Baleia
	// authenticates to TRINO_URL with; it impersonates the service and per-user
	// identities (#646). Empty means no authentication. It is read from the
	// environment only and never stored in the database.
	TrinoPassword string
	// TrinoCAFile is a PEM bundle trusted for the coordinator's certificate,
	// besides the system roots. Empty uses the system roots only.
	TrinoCAFile string
	// DefaultEngineID is the id the default Trino engine's OPA reports its
	// status under (BALEIA_DEFAULT_ENGINE_ID, a UUID, ADR 0028). The chart
	// generates it once and gives it to Baleia and to that OPA; Baleia records
	// those reports on the default engine, whatever the engine's own id. It
	// must not be another engine's id. Empty turns it off.
	DefaultEngineID string
	// TrinoUserIdentity selects how a logged-in Baleia user maps to a Trino
	// identity for their queries: "uuid" (u_<uuid>) or "email".
	TrinoUserIdentity string
	// PluginVersion is the pinned baleia-trino-catalog-store release reported
	// by the system status (#291).
	PluginVersion string
	// DataPolicies turns on row filters and column masks for the deployment
	// (BALEIA_DATA_POLICIES, ADR 0028 and 0033): DataPoliciesOff (the default),
	// DataPoliciesOPA (Baleia runs OPA) or DataPoliciesExternal (the customer's
	// own OPA governs). Empty means off. Each engine also states whether it
	// enforces them.
	DataPolicies string
	// DataPolicyLease is how long a published revision's bundle stays valid
	// (BALEIA_DATA_POLICY_LEASE, default 24h): the longest a revocation can
	// take while OPA cannot reach Baleia, and the longest OPA serves users
	// while Baleia is down. Baleia re-issues the revision before it ends.
	DataPolicyLease time.Duration
	// DataPolicySigningKey is the PEM RSA private key that signs the bundle
	// (BALEIA_DATA_POLICY_SIGNING_KEY), normally an @baleia-secret reference
	// to a mounted Secret; OPA verifies with its public key.
	DataPolicySigningKey string
	// OPAToken is the bearer token OPA sends to fetch the bundle and report
	// its status (BALEIA_OPA_TOKEN).
	OPAToken string
	// DataPolicyRegoDigest overrides the digest of the Rego engines must run
	// (BALEIA_DATA_POLICY_REGO_DIGEST), for an operator's own Rego; empty
	// expects the release package.
	DataPolicyRegoDigest string
	// OPAValidatorURL is the internal address of the OPA validator service
	// (BALEIA_OPA_VALIDATOR_URL), which the worker calls to check a catalog's
	// hosted Rego (ADR 0034). Empty leaves hosted Rego validation unavailable.
	OPAValidatorURL string
	// RequireCatalogScope fails user queries when the pinned plugin does not
	// enforce the baleia.catalogs workspace scope (ADR 0018 §5). Off by
	// default, the API/worker only log a startup error in that case.
	RequireCatalogScope bool
	JWTSecret           string
	// AccessTokenTTL, RefreshTokenTTL and ResetTokenTTL configure token
	// lifetimes (#51); zero means the default.
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	ResetTokenTTL   time.Duration
	// BcryptCost is the password-hashing cost (#51); zero means the default.
	BcryptCost int
	// EncryptionKey seals connection credentials at rest. It is deliberately
	// separate from JWTSecret so rotating the signing secret never touches stored
	// credentials. EncryptionKeyPrevious is set only during a key rotation.
	EncryptionKey         string
	EncryptionKeyPrevious string
	// RegistryKey seals catalog-registry values at rest (Phase B of #31 / D4).
	// A dedicated key, never derived from JWTSecret or EncryptionKey. Empty
	// disables Phase B encryption (rows stay plaintext); RegistryKeyPrevious is
	// set only during a key rotation.
	RegistryKey         string
	RegistryKeyPrevious string
	PublicURL           string
	SMTPHost            string
	SMTPPort            string
	SMTPUser            string
	SMTPPassword        string
	SMTPFrom            string
	// DefaultLocale is the fallback for localized e-mails when the recipient
	// has no users.locale (#67).
	DefaultLocale string
	S3Endpoint    string
	S3AccessKey   string
	S3SecretKey   string
	S3Bucket      string
	// S3Region is the signing region; empty lets the client discover it (#510).
	S3Region string
	S3UseSSL bool
	// StatementTimeout bounds a single statement execution. The script
	// activity enforces it per statement and passes it to the engine (Trino:
	// query_max_execution_time) so the engine enforces it too.
	StatementTimeout time.Duration
	// ExecutionTimeout caps a whole script (every statement of an
	// execution, run in one activity, #27).
	ExecutionTimeout time.Duration
	// WorkloadEnabled turns on workload management (#399, ADR 0014). Off by
	// default: a run starts immediately and is never `queued`.
	WorkloadEnabled bool
	// TrinoResourceGroupsEnvironment is the `environment` Baleia writes its
	// managed Trino resource groups under (#599, #635). It must match the
	// handed-over cluster's node.environment; Trino's default is production.
	TrinoResourceGroupsEnvironment string
	// WorkloadAdaptive* are the adaptive admission gate thresholds (#551,
	// #579): the cluster's queued and blocked queries, and the memory headroom
	// percentage below which only interactive work is admitted. A zero value
	// disables that trigger.
	WorkloadAdaptiveQueuedThreshold   int
	WorkloadAdaptiveBlockedThreshold  int
	WorkloadAdaptiveMemoryHeadroomPct int
	// MaintenanceMaxConcurrentRuns bounds the automatic Iceberg maintenance
	// runs in progress at once, across tables (#500).
	MaintenanceMaxConcurrentRuns int
	// TableHealthMaxEngineTables bounds the tables one health pass reads
	// through the engine, for a metastore catalog (#997); the tables past it
	// are skipped and logged.
	TableHealthMaxEngineTables int
	// IcebergMaintenanceMinRetention is projected into managed Iceberg
	// catalogs as Trino's minimum retention for expire_snapshots and
	// remove_orphan_files (#500); shorter retentions are refused at save.
	IcebergMaintenanceMinRetention time.Duration
	// MetadataSyncInterval is how often every catalog's metadata snapshot is
	// refreshed (#17).
	MetadataSyncInterval time.Duration
	// ReconcileMaxActions bounds the changes of one reconcile run (#37);
	// ReconcileInterval schedules runs, none when 0 (the default).
	ReconcileMaxActions int
	ReconcileInterval   time.Duration
	// ResultMaxRows / ResultMaxBytes cap one statement's result. When a cap is
	// hit the remaining query is killed and the result is marked truncated.
	ResultMaxRows  int64
	ResultMaxBytes int64
	// SchedulesEnabled drives whether the worker ensures its recurring Temporal
	// Schedules at boot. Disabled for tests and local dev that lack Temporal.
	SchedulesEnabled bool
	RateLimitRPS     int
	RateLimitBurst   int
	// Connections* configure the dialer every connection provider uses to
	// reach user-supplied hosts (docs/adr/0011). The dialer hardcodes nothing:
	// what is denied or allowed is decided by these lists, with safe defaults
	// shipped as Helm chart values rather than code.
	ConnectionsDenyCIDRs  []string
	ConnectionsAllowCIDRs []string
	// ConnectionsCreate is who may create and edit connections: "admins"
	// (the default) or "everyone" (#512, #610). The dialer lists apply to
	// admins too, so this is what keeps self-service users off internal
	// addresses.
	ConnectionsCreate string
	// SQLiteRoot confines SQLite connections to files under it; empty
	// disables the SQLite provider. SQLiteAllowWrite lets a connection that
	// asks for it open its file read-write.
	SQLiteRoot       string
	SQLiteAllowWrite bool
	// AllowAmbientAWSCredentials lets a Glue connection with no explicit keys
	// or role use the host's default AWS credential chain (#86). Off by
	// default: any connection owner could otherwise use the platform's IAM role.
	AllowAmbientAWSCredentials bool
	// GlueAllowInsecureEndpoint lets a Glue connection use an http:// endpoint
	// override (a local emulator such as moto). Off in production: an external
	// AWS Glue catalog is always https and never needs it.
	GlueAllowInsecureEndpoint bool
	// Metrics (#87): /metrics on the API (MetricsEnabled, optional bearer
	// MetricsToken) and the worker's own listener (WorkerMetricsAddr).
	MetricsEnabled    bool
	MetricsToken      string
	WorkerMetricsAddr string
	// TracingEnabled installs the OpenTelemetry tracer provider (#47). Off by
	// default; the OTLP endpoint and service name come from the standard OTEL_*
	// environment variables.
	TracingEnabled bool
	// AuditExport* ship audit events to an OpenSearch-compatible store (#50).
	// URL empty disables the export.
	AuditExportURL      string
	AuditExportIndex    string
	AuditExportAuth     string
	AuditExportUser     string
	AuditExportPassword string
	AuditExportToken    string
	AuditExportCAFile   string
	AuditExportBatch    int
	AuditExportInterval time.Duration
	// Cold retention (ADR 0024): the audit trail and query history are
	// offloaded to S3 and pruned after their hot windows.
	AuditRetention         time.Duration
	AuditColdBucket        string
	AuditColdPrefix        string
	AuditColdGrace         time.Duration
	QueryHistoryRetention  time.Duration
	QueryHistoryColdBucket string
	QueryHistoryColdPrefix string
	QueryHistoryColdGrace  time.Duration
	PruneMaxPartitions     int
	// ResultRetention is how long stored query results are kept: after it their
	// data keys and objects are deleted.
	ResultRetention time.Duration
	// PartitionDaysAhead is how many days past today audit-partitions keeps
	// provisioned (ADR 0026).
	PartitionDaysAhead int

	// AuditRetentionCadence and QueryHistoryRetentionCadence say how often each
	// stream's retention runs: daily, weekly (the default) or a five-field cron
	// expression in UTC (ADR 0026).
	AuditRetentionCadence        string
	QueryHistoryRetentionCadence string
	// AuditDropWithoutOffload and QueryHistoryDropWithoutOffload are
	// BALEIA_*_OFFLOAD_BEFORE_DROP=false: partitions are dropped on age alone,
	// with no cold copy to gate on. The zero value, false, keeps the gate, so a
	// Config that was never loaded can only be fail-closed.
	AuditDropWithoutOffload        bool
	QueryHistoryDropWithoutOffload bool

	// ColdS3 and DataPolicyS3 are the stores or credentials of the cold copies
	// and of the data policy bundles (storage.go).
	ColdS3       S3Override
	DataPolicyS3 S3Override

	// problems are the settings Load could not read; Validate reports them.
	problems []string

	// Baleia's database pool; DBMaxConns 0 means the process default (api 20,
	// worker 10).
	DBMaxConns          int
	DBMinConns          int
	DBMaxConnLifetime   time.Duration
	DBMaxConnIdleTime   time.Duration
	DBHealthCheckPeriod time.Duration
	// Server-side guards on the pool's sessions (#377); 0 disables one.
	DBStatementTimeout time.Duration
	DBIdleInTxTimeout  time.Duration
	DBLockTimeout      time.Duration
	// SecretFileBaseDir is where file: secret references resolve
	// (BALEIA_SECRET_FILE_BASE_DIR); empty refuses them.
	SecretFileBaseDir string
	// SecretEnvAllow, when set, restricts the variables env: secret
	// references of a connection may read to the ones it lists
	// (BALEIA_SECRET_ENV_ALLOW, comma-separated names or prefixes ending in
	// *). Unset, any variable but Baleia's own configuration may be read.
	// Parsed by connections.ParseEnvAllow at startup.
	SecretEnvAllow string
	// OracleLOBMaxBytes caps a LOB value an Oracle engine reads into Arrow
	// (BALEIA_LOB_MAX_BYTES); 0 keeps the engine's default (1 MiB).
	OracleLOBMaxBytes int
	// WorkerHealthPort is the worker's liveness listener (WORKER_HEALTH_PORT).
	WorkerHealthPort string
	// TrinoEventsToken is the bearer token Trino's HTTP event listener sends
	// to /internal/trino/query-events (BALEIA_TRINO_EVENTS_TOKEN, #406);
	// empty turns the endpoint off.
	TrinoEventsToken string
	// PprofAddr is where the api and the worker serve the runtime profiles
	// (BALEIA_PPROF_ADDR, e.g. 127.0.0.1:6060); empty, the default, serves
	// none. The listener is unauthenticated (#380).
	PprofAddr string
	// LogLevel is the lowest level the api and worker log (BALEIA_LOG_LEVEL:
	// debug, info, warn or error); see SlogLevel.
	LogLevel string
	// HTTP* bound the API listener (#372). There is no server-wide read or
	// write timeout: result downloads, SSE and WebSockets are long-lived.
	HTTPReadHeaderTimeout time.Duration
	HTTPIdleTimeout       time.Duration
	HTTPShutdownTimeout   time.Duration
	// HTTPMaxBodyBytes caps a request body of the API (BALEIA_HTTP_MAX_BODY_BYTES);
	// zero, as in a Config built without Load, is DefaultHTTPMaxBodyBytes. A
	// few operations with large bodies get a multiple of it.
	HTTPMaxBodyBytes int64
	// TrustedProxyCIDRs are the reverse proxies whose X-Forwarded-For is read
	// to find the client address (BALEIA_TRUSTED_PROXY_CIDRS). Empty, the
	// default, uses the peer address of the connection.
	TrustedProxyCIDRs []string
	// FrameAncestors are the origins allowed to embed the app in a frame
	// (BALEIA_FRAME_ANCESTORS, space or comma separated); 'self' allows the
	// app's own origin. Empty, the default, forbids framing.
	FrameAncestors []string
	// AgentsEnabled mounts the agent management API and /mcp (#59). Off by
	// default: no agent token exists until an administrator enables it.
	AgentsEnabled bool
	// SQEEnabled is BALEIA_SQE_ENABLED, off by default: it offers the
	// experimental SQE engine (ADR 0032).
	SQEEnabled bool
	// SQEScopeKey is the PEM EC P-256 private key that signs the SQE catalog
	// scope (BALEIA_SQE_SCOPE_KEY), and SQEScopeKeySecondary a key that is
	// published beside it and never signs, for rotation. Both are normally
	// @baleia-secret references (ADR 0032).
	SQEScopeKey          string
	SQEScopeKeySecondary string
	// AgentTokenDefaultTTL / AgentTokenMaxTTL bound the `expires_in_days`
	// accepted when a user mints an agent token (#59).
	AgentTokenDefaultTTL time.Duration
	AgentTokenMaxTTL     time.Duration
	// Agent policy ceilings (#60). A stored policy above a ceiling is rejected
	// on save and clamped at evaluation time.
	AgentMaxRows                int
	AgentMaxResultBytes         int
	AgentMaxQueryRuntimeSeconds int
	AgentMaxConcurrentQueries   int
	AgentMaxQueriesPerHour      int
	AgentMaxToolCallsPerMinute  int
	// MCPAllowedOrigins is the Origin allow-list for /mcp; empty rejects any
	// request that carries an Origin header (native MCP clients omit it).
	MCPAllowedOrigins []string
	// AnalyticsUmamiWebsiteID turns on the Umami tracker in the app shell
	// (BALEIA_ANALYTICS_UMAMI_WEBSITE_ID). It is the operator's own measurement,
	// such as a public demo: empty (the default) sends nothing anywhere.
	AnalyticsUmamiWebsiteID string
	// AnalyticsUmamiScriptURL is the tracker script
	// (BALEIA_ANALYTICS_UMAMI_SCRIPT_URL): Umami Cloud's by default, or a
	// self-hosted Umami's own.
	AnalyticsUmamiScriptURL string
}

func Load() *Config {
	st := &settings{}
	cfg := &Config{
		Port:                              getEnv("PORT", "8080"),
		BIGatewayAddr:                     getEnv("BALEIA_BI_GATEWAY_ADDR", ""),
		AnalyticsUmamiWebsiteID:           getEnv("BALEIA_ANALYTICS_UMAMI_WEBSITE_ID", ""),
		AnalyticsUmamiScriptURL:           getEnv("BALEIA_ANALYTICS_UMAMI_SCRIPT_URL", DefaultUmamiScriptURL),
		BIGatewayURL:                      getEnv("BALEIA_BI_GATEWAY_URL", ""),
		BIGatewaySecret:                   getEnv("BALEIA_BI_GATEWAY_SECRET", ""),
		BIMaxConcurrentPerKey:             getEnvInt("BALEIA_BI_MAX_CONCURRENT_PER_KEY", 5),
		BIMaxConcurrentPerWorkspace:       getEnvInt("BALEIA_BI_MAX_CONCURRENT_PER_WORKSPACE", 20),
		DatabaseURL:                       getEnv("DATABASE_URL", "postgresql://baleia:baleia@localhost:5432/baleia?sslmode=disable"),
		TemporalHost:                      getEnv("TEMPORAL_HOST", "localhost:7233"),
		TemporalUIURL:                     getEnv("BALEIA_TEMPORAL_UI_URL", ""),
		TemporalNamespace:                 getEnv("BALEIA_TEMPORAL_NAMESPACE", "default"),
		RedisURL:                          getEnv("BALEIA_REDIS_URL", ""),
		RedisPrefix:                       getEnv("BALEIA_REDIS_PREFIX", "baleia"),
		WebhooksEnabled:                   getEnv("BALEIA_WEBHOOKS_ENABLED", "true") == "true",
		PolarisURL:                        getEnv("POLARIS_URL", "http://localhost:8181"),
		PolarisClientID:                   getEnv("POLARIS_CLIENT_ID", ""),
		PolarisClientSecret:               getEnv("POLARIS_CLIENT_SECRET", ""),
		WorkerHealthPort:                  getEnv("WORKER_HEALTH_PORT", "8081"),
		LogLevel:                          getEnv("BALEIA_LOG_LEVEL", "info"),
		PprofAddr:                         getEnv("BALEIA_PPROF_ADDR", ""),
		TrinoEventsToken:                  getEnv("BALEIA_TRINO_EVENTS_TOKEN", ""),
		OracleLOBMaxBytes:                 getEnvInt("BALEIA_LOB_MAX_BYTES", 0),
		SecretFileBaseDir:                 getEnv("BALEIA_SECRET_FILE_BASE_DIR", ""),
		SecretEnvAllow:                    getEnv("BALEIA_SECRET_ENV_ALLOW", ""),
		TrinoURL:                          trinoURL(),
		TrinoDBPassword:                   getEnv("BALEIA_TRINO_DB_PASSWORD", ""),
		TrinoAdminUser:                    getEnv("BALEIA_TRINO_ADMIN_USER", "baleia_admin"),
		TrinoServiceUser:                  getEnv("BALEIA_TRINO_SERVICE_USER", "baleia"),
		TrinoPassword:                     getEnv("BALEIA_TRINO_PASSWORD", ""),
		TrinoCAFile:                       getEnv("BALEIA_TRINO_CA_FILE", ""),
		DefaultEngineID:                   getEnv("BALEIA_DEFAULT_ENGINE_ID", ""),
		TrinoUserIdentity:                 getEnv("BALEIA_TRINO_USER_IDENTITY", "uuid"),
		DataPolicies:                      getEnv("BALEIA_DATA_POLICIES", DataPoliciesOff),
		DataPolicyLease:                   st.positiveDuration("BALEIA_DATA_POLICY_LEASE", DefaultDataPolicyLease),
		DataPolicySigningKey:              getEnv("BALEIA_DATA_POLICY_SIGNING_KEY", ""),
		OPAToken:                          getEnv("BALEIA_OPA_TOKEN", ""),
		DataPolicyRegoDigest:              getEnv("BALEIA_DATA_POLICY_REGO_DIGEST", ""),
		OPAValidatorURL:                   getEnv("BALEIA_OPA_VALIDATOR_URL", ""),
		PluginVersion:                     getEnv("BALEIA_PLUGIN_VERSION", MinScopePluginVersion),
		RequireCatalogScope:               getEnv("BALEIA_REQUIRE_CATALOG_SCOPE", "false") == "true",
		JWTSecret:                         getEnv("JWT_SECRET", DefaultJWTSecret),
		AccessTokenTTL:                    getEnvDuration("BALEIA_ACCESS_TOKEN_TTL", DefaultAccessTokenTTL),
		RefreshTokenTTL:                   getEnvDuration("BALEIA_REFRESH_TOKEN_TTL", DefaultRefreshTokenTTL),
		ResetTokenTTL:                     getEnvDuration("BALEIA_RESET_TOKEN_TTL", DefaultResetTokenTTL),
		BcryptCost:                        getEnvInt("BALEIA_BCRYPT_COST", DefaultBcryptCost),
		EncryptionKey:                     getEnv("BALEIA_ENCRYPTION_KEY", ""),
		EncryptionKeyPrevious:             getEnv("BALEIA_ENCRYPTION_KEY_PREVIOUS", ""),
		RegistryKey:                       getEnv("BALEIA_REGISTRY_KEY", ""),
		RegistryKeyPrevious:               getEnv("BALEIA_REGISTRY_KEY_PREVIOUS", ""),
		PublicURL:                         getEnv("PUBLIC_URL", "http://localhost:8080"),
		SMTPHost:                          getEnv("SMTP_HOST", ""),
		SMTPPort:                          getEnv("SMTP_PORT", ""),
		SMTPUser:                          getEnv("SMTP_USER", ""),
		SMTPPassword:                      getEnv("SMTP_PASSWORD", ""),
		SMTPFrom:                          getEnv("SMTP_FROM", ""),
		DefaultLocale:                     getEnv("BALEIA_DEFAULT_LOCALE", "en"),
		S3Endpoint:                        getEnv("S3_ENDPOINT", "localhost:9000"),
		S3AccessKey:                       getEnv("S3_ACCESS_KEY", "rustfsadmin"),
		S3SecretKey:                       getEnv("S3_SECRET_KEY", "rustfsadmin"),
		S3Bucket:                          getEnv("S3_BUCKET", "baleia"),
		S3Region:                          getEnv("S3_REGION", ""),
		S3UseSSL:                          getEnv("S3_USE_SSL", "false") == "true",
		StatementTimeout:                  getEnvDuration("BALEIA_STATEMENT_TIMEOUT", 30*time.Minute),
		ExecutionTimeout:                  getEnvDuration("BALEIA_EXECUTION_TIMEOUT", 2*time.Hour),
		WorkloadEnabled:                   getEnv("BALEIA_WORKLOAD_ENABLED", "false") == "true",
		TrinoResourceGroupsEnvironment:    getEnv("BALEIA_TRINO_RESOURCE_GROUPS_ENVIRONMENT", "production"),
		WorkloadAdaptiveQueuedThreshold:   getEnvInt("BALEIA_WORKLOAD_ADAPTIVE_QUEUED_THRESHOLD", 20),
		WorkloadAdaptiveBlockedThreshold:  getEnvInt("BALEIA_WORKLOAD_ADAPTIVE_BLOCKED_THRESHOLD", 10),
		WorkloadAdaptiveMemoryHeadroomPct: getEnvInt("BALEIA_WORKLOAD_ADAPTIVE_MEMORY_HEADROOM_PCT", 10),
		MetadataSyncInterval:              getEnvDuration("BALEIA_METADATA_SYNC_INTERVAL", 15*time.Minute),
		MaintenanceMaxConcurrentRuns:      getEnvInt("BALEIA_MAINTENANCE_MAX_CONCURRENT_RUNS", 4),
		TableHealthMaxEngineTables:        getEnvInt("BALEIA_TABLE_HEALTH_MAX_ENGINE_TABLES", DefaultTableHealthMaxEngineTables),
		IcebergMaintenanceMinRetention:    getEnvDuration("BALEIA_ICEBERG_MAINTENANCE_MIN_RETENTION", time.Hour),
		ReconcileMaxActions:               getEnvInt("BALEIA_RECONCILE_MAX_ACTIONS", 20),
		ReconcileInterval:                 getEnvDuration("BALEIA_RECONCILE_INTERVAL", 0),
		ResultMaxRows:                     getEnvInt64("BALEIA_RESULT_MAX_ROWS", 1000000),
		ResultMaxBytes:                    getEnvInt64("BALEIA_RESULT_MAX_BYTES", 536870912),
		SchedulesEnabled:                  getEnv("BALEIA_SCHEDULES_ENABLED", "true") == "true",
		RateLimitRPS:                      getEnvInt("RATE_LIMIT_RPS", 60),
		RateLimitBurst:                    getEnvInt("RATE_LIMIT_BURST", 10),

		ConnectionsDenyCIDRs:        splitList(getEnv("BALEIA_CONNECTIONS_DENY_CIDRS", "")),
		ConnectionsAllowCIDRs:       splitList(getEnv("BALEIA_CONNECTIONS_ALLOW_CIDRS", "")),
		ConnectionsCreate:           getEnv("BALEIA_CONNECTIONS_CREATE", "admins"),
		SQLiteRoot:                  getEnv("BALEIA_SQLITE_ROOT", ""),
		SQLiteAllowWrite:            getEnv("BALEIA_SQLITE_ALLOW_WRITE", "false") == "true",
		AllowAmbientAWSCredentials:  getEnv("BALEIA_ALLOW_AMBIENT_AWS_CREDENTIALS", "false") == "true",
		GlueAllowInsecureEndpoint:   getEnv("BALEIA_GLUE_ALLOW_INSECURE_ENDPOINT", "false") == "true",
		MetricsEnabled:              getEnv("BALEIA_METRICS_ENABLED", "true") == "true",
		MetricsToken:                getEnv("BALEIA_METRICS_TOKEN", ""),
		WorkerMetricsAddr:           getEnv("BALEIA_WORKER_METRICS_ADDR", ":9090"),
		TracingEnabled:              getEnv("BALEIA_TRACING_ENABLED", "false") == "true",
		AgentsEnabled:               getEnv("BALEIA_AGENTS_ENABLED", "false") == "true",
		SQEEnabled:                  getEnv("BALEIA_SQE_ENABLED", "false") == "true",
		SQEScopeKey:                 getEnv("BALEIA_SQE_SCOPE_KEY", ""),
		SQEScopeKeySecondary:        getEnv("BALEIA_SQE_SCOPE_KEY_SECONDARY", ""),
		AgentTokenDefaultTTL:        getEnvDuration("BALEIA_AGENT_TOKEN_DEFAULT_TTL", 30*24*time.Hour),
		AgentTokenMaxTTL:            getEnvDuration("BALEIA_AGENT_TOKEN_MAX_TTL", 90*24*time.Hour),
		AgentMaxRows:                getEnvInt("BALEIA_AGENT_MAX_ROWS", 5000),
		AgentMaxResultBytes:         getEnvInt("BALEIA_AGENT_MAX_RESULT_BYTES", 1<<20),
		AgentMaxQueryRuntimeSeconds: getEnvInt("BALEIA_AGENT_MAX_QUERY_RUNTIME_SECONDS", 900),
		AgentMaxConcurrentQueries:   getEnvInt("BALEIA_AGENT_MAX_CONCURRENT_QUERIES", 10),
		AgentMaxQueriesPerHour:      getEnvInt("BALEIA_AGENT_MAX_QUERIES_PER_HOUR", 2000),
		AgentMaxToolCallsPerMinute:  getEnvInt("BALEIA_AGENT_MAX_TOOL_CALLS_PER_MINUTE", 600),
		MCPAllowedOrigins:           splitList(getEnv("BALEIA_MCP_ALLOWED_ORIGINS", "")),
		AuditExportURL:              getEnv("BALEIA_AUDIT_EXPORT_URL", ""),
		AuditExportIndex:            getEnv("BALEIA_AUDIT_EXPORT_INDEX", "baleia-audit"),
		AuditExportAuth:             getEnv("BALEIA_AUDIT_EXPORT_AUTH", "none"),
		AuditExportUser:             getEnv("BALEIA_AUDIT_EXPORT_USER", ""),
		AuditExportPassword:         getEnv("BALEIA_AUDIT_EXPORT_PASSWORD", ""),
		AuditExportToken:            getEnv("BALEIA_AUDIT_EXPORT_TOKEN", ""),
		AuditExportCAFile:           getEnv("BALEIA_AUDIT_EXPORT_CA_FILE", ""),
		AuditExportBatch:            getEnvInt("BALEIA_AUDIT_EXPORT_BATCH", 500),
		AuditExportInterval:         getEnvDuration("BALEIA_AUDIT_EXPORT_INTERVAL", 30*time.Second),
		ResultRetention:             st.retention("BALEIA_RESULT_RETENTION", DefaultResultRetention),
		AuditRetention:              st.retention("BALEIA_AUDIT_RETENTION", DefaultRetention),
		AuditColdBucket:             getEnv("BALEIA_AUDIT_COLD_BUCKET", ""),
		AuditColdPrefix:             getEnv("BALEIA_AUDIT_COLD_PREFIX", "audit"),
		AuditColdGrace:              st.positiveDuration("BALEIA_AUDIT_COLD_GRACE", DefaultColdGrace),
		QueryHistoryRetention:       st.retention("BALEIA_QUERY_HISTORY_RETENTION", DefaultRetention),
		QueryHistoryColdBucket:      getEnv("BALEIA_QUERY_HISTORY_COLD_BUCKET", ""),
		QueryHistoryColdPrefix:      getEnv("BALEIA_QUERY_HISTORY_COLD_PREFIX", "query_history"),
		QueryHistoryColdGrace:       st.positiveDuration("BALEIA_QUERY_HISTORY_COLD_GRACE", DefaultColdGrace),
		ColdS3:                      loadS3Override(coldS3Prefix),
		DataPolicyS3:                loadDataPolicyS3(),
		PruneMaxPartitions:          st.positiveInt("BALEIA_PRUNE_MAX_PARTITIONS", DefaultPruneMaxPartitions),
		PartitionDaysAhead:          getEnvInt("BALEIA_PARTITION_DAYS_AHEAD", 14),
		DBMaxConns:                  getEnvInt("BALEIA_DB_MAX_CONNS", 0),
		DBMinConns:                  getEnvInt("BALEIA_DB_MIN_CONNS", 2),
		DBMaxConnLifetime:           getEnvDuration("BALEIA_DB_MAX_CONN_LIFETIME", time.Hour),
		DBMaxConnIdleTime:           getEnvDuration("BALEIA_DB_MAX_CONN_IDLE_TIME", 30*time.Minute),
		DBHealthCheckPeriod:         getEnvDuration("BALEIA_DB_HEALTH_CHECK_PERIOD", time.Minute),
		DBStatementTimeout:          getEnvDuration("BALEIA_DB_STATEMENT_TIMEOUT", time.Minute),
		DBIdleInTxTimeout:           getEnvDuration("BALEIA_DB_IDLE_IN_TX_TIMEOUT", time.Minute),
		DBLockTimeout:               getEnvDuration("BALEIA_DB_LOCK_TIMEOUT", 30*time.Second),
		HTTPReadHeaderTimeout:       getEnvDuration("BALEIA_HTTP_READ_HEADER_TIMEOUT", 10*time.Second),
		HTTPIdleTimeout:             getEnvDuration("BALEIA_HTTP_IDLE_TIMEOUT", 2*time.Minute),
		HTTPShutdownTimeout:         getEnvDuration("BALEIA_HTTP_SHUTDOWN_TIMEOUT", 20*time.Second),
		HTTPMaxBodyBytes:            int64(st.positiveInt("BALEIA_HTTP_MAX_BODY_BYTES", DefaultHTTPMaxBodyBytes)),
		TrustedProxyCIDRs:           splitList(getEnv("BALEIA_TRUSTED_PROXY_CIDRS", "")),
		FrameAncestors:              splitSources(getEnv("BALEIA_FRAME_ANCESTORS", "")),

		AuditRetentionCadence:          getEnv("BALEIA_AUDIT_RETENTION_CADENCE", CadenceWeekly),
		QueryHistoryRetentionCadence:   getEnv("BALEIA_QUERY_HISTORY_RETENTION_CADENCE", CadenceWeekly),
		AuditDropWithoutOffload:        !st.boolean("BALEIA_AUDIT_OFFLOAD_BEFORE_DROP", true),
		QueryHistoryDropWithoutOffload: !st.boolean("BALEIA_QUERY_HISTORY_OFFLOAD_BEFORE_DROP", true),
	}
	cfg.problems = st.problems
	return cfg
}

// Validate rejects configuration that must not reach production: a missing or
// default JWT_SECRET would let anyone with the database recover stored
// credentials and forge tokens.
// ValidateSecret reports why s is unacceptable as JWT_SECRET, or nil when it is
// safe for signing and credential encryption.
func ValidateSecret(s string) error {
	if s == "" || s == DefaultJWTSecret {
		return errors.New("JWT_SECRET must be set to a non-default, high-entropy value")
	}
	if len(s) < MinJWTSecretLen {
		return fmt.Errorf("JWT_SECRET must be at least %d characters", MinJWTSecretLen)
	}
	return nil
}

// ValidateEncryptionKeys checks the credential-encryption keys when set. An
// absent key is not an error here: whether one is required depends on whether
// the database already holds credentials (see bootstrap.LoadKeyring).
func (c *Config) ValidateEncryptionKeys() error {
	if c.EncryptionKey == "" {
		if c.EncryptionKeyPrevious != "" {
			return errors.New("BALEIA_ENCRYPTION_KEY_PREVIOUS is set without BALEIA_ENCRYPTION_KEY")
		}
		return nil
	}
	if len(c.EncryptionKey) < MinEncryptionKeyLen {
		return fmt.Errorf("BALEIA_ENCRYPTION_KEY must be at least %d characters", MinEncryptionKeyLen)
	}
	if c.EncryptionKey == c.JWTSecret {
		return errors.New("BALEIA_ENCRYPTION_KEY must differ from JWT_SECRET")
	}
	if c.EncryptionKeyPrevious != "" && len(c.EncryptionKeyPrevious) < MinEncryptionKeyLen {
		return fmt.Errorf("BALEIA_ENCRYPTION_KEY_PREVIOUS must be at least %d characters", MinEncryptionKeyLen)
	}
	return nil
}

// ValidateRegistryKey checks the catalog-registry encryption keys when set.
// An absent key is valid: Phase B (#200) is opt-in, and rows stay plaintext
// until an operator enables it.
func (c *Config) ValidateRegistryKey() error {
	if c.RegistryKey == "" {
		if c.RegistryKeyPrevious != "" {
			return errors.New("BALEIA_REGISTRY_KEY_PREVIOUS is set without BALEIA_REGISTRY_KEY")
		}
		return nil
	}
	if len(c.RegistryKey) < MinEncryptionKeyLen {
		return fmt.Errorf("BALEIA_REGISTRY_KEY must be at least %d characters", MinEncryptionKeyLen)
	}
	if c.RegistryKey == c.JWTSecret {
		return errors.New("BALEIA_REGISTRY_KEY must differ from JWT_SECRET")
	}
	if c.RegistryKey == c.EncryptionKey {
		return errors.New("BALEIA_REGISTRY_KEY must differ from BALEIA_ENCRYPTION_KEY")
	}
	if c.RegistryKeyPrevious != "" && len(c.RegistryKeyPrevious) < MinEncryptionKeyLen {
		return fmt.Errorf("BALEIA_REGISTRY_KEY_PREVIOUS must be at least %d characters", MinEncryptionKeyLen)
	}
	return nil
}

// Values of BALEIA_DATA_POLICIES.
const (
	DataPoliciesOff      = "off"
	DataPoliciesOPA      = "opa"
	DataPoliciesExternal = "external"
)

// Data policy lease bounds: the default, and the shortest accepted, which
// leaves the worker's re-issue cadence room to act before the lease ends.
const (
	DefaultDataPolicyLease = 24 * time.Hour
	MinDataPolicyLease     = 15 * time.Minute
)

// DataPoliciesEnabled reports BALEIA_DATA_POLICIES=opa: Baleia's OPA
// publishes and distributes the bundle. It is false in external mode, where the
// customer's OPA governs and Baleia serves no bundle of its own.
func (c *Config) DataPoliciesEnabled() bool { return c.DataPolicies == DataPoliciesOPA }

// DataPoliciesOn reports whether data policies are on, governed by Baleia's OPA
// (opa) or the customer's (external).
func (c *Config) DataPoliciesOn() bool {
	return c.DataPolicies == DataPoliciesOPA || c.DataPolicies == DataPoliciesExternal
}

// validateDataPolicies checks what data policies need once they are on.
func (c *Config) validateDataPolicies() error {
	switch c.DataPolicies {
	case "", DataPoliciesOff, DataPoliciesExternal:
		return nil
	case DataPoliciesOPA:
	default:
		return fmt.Errorf("BALEIA_DATA_POLICIES must be %q, %q or %q (got %q)", DataPoliciesOff, DataPoliciesOPA, DataPoliciesExternal, c.DataPolicies)
	}
	if len(c.OPAToken) < MinJWTSecretLen {
		return fmt.Errorf("BALEIA_OPA_TOKEN must be set, at least %d characters, when BALEIA_DATA_POLICIES=opa", MinJWTSecretLen)
	}
	if c.DataPolicySigningKey == "" {
		return errors.New("BALEIA_DATA_POLICY_SIGNING_KEY must be set when BALEIA_DATA_POLICIES=opa")
	}
	if c.DataPolicyLease < MinDataPolicyLease {
		return fmt.Errorf("BALEIA_DATA_POLICY_LEASE must be at least %s (got %s)", MinDataPolicyLease, c.DataPolicyLease)
	}
	return nil
}

// Validate rejects configuration that must not reach production.
func (c *Config) Validate() error {
	if err := ValidateSecret(c.JWTSecret); err != nil {
		return err
	}
	if err := c.validateStorage(); err != nil {
		return err
	}
	if err := c.validateDataPolicies(); err != nil {
		return err
	}
	if c.SQEEnabled && c.SQEScopeKey == "" {
		return errors.New("BALEIA_SQE_SCOPE_KEY must be set when BALEIA_SQE_ENABLED=true: Baleia signs the SQE catalog scope with it")
	}
	if c.DefaultEngineID != "" {
		// The nil UUID would turn the default engine's OPA reports off.
		if id, err := uuid.Parse(c.DefaultEngineID); err != nil || id == uuid.Nil {
			return fmt.Errorf("BALEIA_DEFAULT_ENGINE_ID must be a non-nil UUID (got %q)", c.DefaultEngineID)
		}
	}
	if _, err := c.SlogLevel(); err != nil {
		return err
	}
	if t := c.TrinoEventsToken; t != "" && len(t) < MinJWTSecretLen {
		return fmt.Errorf("BALEIA_TRINO_EVENTS_TOKEN must be at least %d characters", MinJWTSecretLen)
	}
	if err := c.ValidateEncryptionKeys(); err != nil {
		return err
	}
	if err := c.validateTrinoAuth(); err != nil {
		return err
	}
	if err := c.ValidateRegistryKey(); err != nil {
		return err
	}
	switch c.ConnectionsCreate {
	case "", "everyone", "admins":
	default:
		return fmt.Errorf("BALEIA_CONNECTIONS_CREATE must be everyone or admins (got %q)", c.ConnectionsCreate)
	}
	if c.ReconcileInterval != 0 && c.ReconcileInterval < 5*time.Minute {
		return fmt.Errorf("BALEIA_RECONCILE_INTERVAL must be at least 5m (got %s)", c.ReconcileInterval)
	}
	if err := c.validateRetention(); err != nil {
		return err
	}
	// Zero means the default, as for the other limits.
	if c.PartitionDaysAhead < 0 {
		return fmt.Errorf("BALEIA_PARTITION_DAYS_AHEAD must be at least 1 (got %d)", c.PartitionDaysAhead)
	}
	if c.MaintenanceMaxConcurrentRuns < 0 {
		return fmt.Errorf("BALEIA_MAINTENANCE_MAX_CONCURRENT_RUNS must be at least 1 (got %d)", c.MaintenanceMaxConcurrentRuns)
	}
	if c.TableHealthMaxEngineTables < 0 {
		return fmt.Errorf("BALEIA_TABLE_HEALTH_MAX_ENGINE_TABLES must be at least 1 (got %d)", c.TableHealthMaxEngineTables)
	}
	if c.IcebergMaintenanceMinRetention != 0 && c.IcebergMaintenanceMinRetention < time.Minute {
		return fmt.Errorf("BALEIA_ICEBERG_MAINTENANCE_MIN_RETENTION must be at least 1m (got %s)", c.IcebergMaintenanceMinRetention)
	}
	if c.MetadataSyncInterval < 0 || (c.MetadataSyncInterval > 0 && c.MetadataSyncInterval < 5*time.Minute) {
		return fmt.Errorf("BALEIA_METADATA_SYNC_INTERVAL must be at least 5m (got %s)", c.MetadataSyncInterval)
	}
	if c.StatementTimeout != 0 && c.StatementTimeout < time.Minute {
		return fmt.Errorf("BALEIA_STATEMENT_TIMEOUT must be at least 1m (got %s)", c.StatementTimeout)
	}
	if c.ExecutionTimeout != 0 && c.ExecutionTimeout < time.Minute {
		return fmt.Errorf("BALEIA_EXECUTION_TIMEOUT must be at least 1m (got %s)", c.ExecutionTimeout)
	}
	for _, ttl := range []struct {
		name string
		v    time.Duration
	}{
		{"BALEIA_ACCESS_TOKEN_TTL", c.AccessTokenTTL},
		{"BALEIA_REFRESH_TOKEN_TTL", c.RefreshTokenTTL},
		{"BALEIA_RESET_TOKEN_TTL", c.ResetTokenTTL},
		{"BALEIA_DB_STATEMENT_TIMEOUT", c.DBStatementTimeout},
		{"BALEIA_DB_IDLE_IN_TX_TIMEOUT", c.DBIdleInTxTimeout},
		{"BALEIA_DB_LOCK_TIMEOUT", c.DBLockTimeout},
		{"BALEIA_HTTP_READ_HEADER_TIMEOUT", c.HTTPReadHeaderTimeout},
		{"BALEIA_HTTP_IDLE_TIMEOUT", c.HTTPIdleTimeout},
		{"BALEIA_HTTP_SHUTDOWN_TIMEOUT", c.HTTPShutdownTimeout},
	} {
		if ttl.v < 0 {
			return fmt.Errorf("%s must be positive (got %s)", ttl.name, ttl.v)
		}
	}
	if c.HTTPMaxBodyBytes < 0 {
		return fmt.Errorf("BALEIA_HTTP_MAX_BODY_BYTES must be positive (got %d)", c.HTTPMaxBodyBytes)
	}
	if _, err := clientip.ParseCIDRs(c.TrustedProxyCIDRs); err != nil {
		return fmt.Errorf("BALEIA_TRUSTED_PROXY_CIDRS: %w", err)
	}
	if _, err := NormalizeFrameAncestors(c.FrameAncestors); err != nil {
		return fmt.Errorf("BALEIA_FRAME_ANCESTORS: %w", err)
	}
	if c.BcryptCost != 0 && (c.BcryptCost < MinBcryptCost || c.BcryptCost > MaxBcryptCost) {
		return fmt.Errorf("BALEIA_BCRYPT_COST must be between %d and %d (got %d)", MinBcryptCost, MaxBcryptCost, c.BcryptCost)
	}
	return c.validateAnalytics()
}

// validateAnalytics checks the Umami settings only when the tracker is on: a
// typo must stop the server at startup, not silently drop the analytics.
func (c *Config) validateAnalytics() error {
	id := c.AnalyticsUmamiWebsiteID
	if id == "" {
		return nil
	}
	if _, err := uuid.Parse(id); err != nil || len(id) != len(uuid.Nil.String()) {
		return fmt.Errorf("BALEIA_ANALYTICS_UMAMI_WEBSITE_ID must be a UUID (got %q)", id)
	}
	u, err := url.Parse(c.AnalyticsUmamiScriptURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return errors.New("BALEIA_ANALYTICS_UMAMI_SCRIPT_URL must be an absolute http(s) URL without credentials")
	}
	return nil
}

// PolarisDefaultCredentials returns the polaris credentials from the
// environment, or nil unless both are set.
func (c *Config) PolarisDefaultCredentials() map[string]string {
	if c.PolarisClientID == "" || c.PolarisClientSecret == "" {
		return nil
	}
	return map[string]string{"client_id": c.PolarisClientID, "client_secret": c.PolarisClientSecret}
}

// DefaultHTTPMaxBodyBytes is the request body cap of the API: eight times the
// 1 MiB the spec allows for a SQL field, which leaves room for JSON escaping.
const DefaultHTTPMaxBodyBytes = 8 << 20

// MaxBodyBytes is the request body cap of the API.
func (c *Config) MaxBodyBytes() int64 {
	if c.HTTPMaxBodyBytes <= 0 {
		return DefaultHTTPMaxBodyBytes
	}
	return c.HTTPMaxBodyBytes
}

// AccessTTL is the access-token lifetime; zero means DefaultAccessTokenTTL.
func (c *Config) AccessTTL() time.Duration {
	if c.AccessTokenTTL <= 0 {
		return DefaultAccessTokenTTL
	}
	return c.AccessTokenTTL
}

// RefreshTTL is the refresh-token lifetime; zero means DefaultRefreshTokenTTL.
func (c *Config) RefreshTTL() time.Duration {
	if c.RefreshTokenTTL <= 0 {
		return DefaultRefreshTokenTTL
	}
	return c.RefreshTokenTTL
}

// ResetTTL is the password-reset token lifetime; zero means
// DefaultResetTokenTTL.
func (c *Config) ResetTTL() time.Duration {
	if c.ResetTokenTTL <= 0 {
		return DefaultResetTokenTTL
	}
	return c.ResetTokenTTL
}

// PasswordCost is the bcrypt cost; zero means DefaultBcryptCost.
func (c *Config) PasswordCost() int {
	if c.BcryptCost <= 0 {
		return DefaultBcryptCost
	}
	return c.BcryptCost
}

// splitList splits a comma-separated list, ignoring blanks.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// splitSources splits a list separated by commas or white space.
func splitSources(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
}

// hostChars are the characters of a host, an IPv6 literal and a port; nothing
// that could end a Content-Security-Policy source or start another directive.
var hostChars = regexp.MustCompile(`^[A-Za-z0-9.:\[\]-]+$`)

// NormalizeFrameAncestors checks the sources of BALEIA_FRAME_ANCESTORS and
// returns them as a Content-Security-Policy frame-ancestors list. A source is
// self (written with or without quotes) or an http(s) origin: a scheme, a host
// that may start with a *. wildcard, and an optional port, with no path.
func NormalizeFrameAncestors(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, src := range in {
		if src == "self" || src == "'self'" {
			out = append(out, "'self'")
			continue
		}
		u, err := url.Parse(src)
		host := ""
		if err == nil {
			host = strings.TrimPrefix(u.Host, "*.")
		}
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || host == "" || strings.Contains(host, "*") ||
			!hostChars.MatchString(host) || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
			return nil, fmt.Errorf("%q is not 'self' or an http(s) origin such as https://portal.example.com", src)
		}
		out = append(out, u.Scheme+"://"+u.Host)
	}
	return out, nil
}

// SlogLevel parses LogLevel; empty, as in a Config built without Load, is
// info.
func (c *Config) SlogLevel() (slog.Level, error) {
	if c.LogLevel == "" {
		return slog.LevelInfo, nil
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(c.LogLevel)); err != nil {
		return slog.LevelInfo, fmt.Errorf("BALEIA_LOG_LEVEL must be debug, info, warn or error (got %q)", c.LogLevel)
	}
	return level, nil
}

// HasTrino reports whether a default Trino coordinator is configured.
func (c *Config) HasTrino() bool { return c.TrinoURL != "" }

// trinoURL reads TRINO_URL. Unlike other variables, set but empty is not the
// same as unset: it is how a deployment says it has no Trino.
func trinoURL() string {
	v, ok := os.LookupEnv("TRINO_URL")
	switch {
	case !ok:
		return "http://localhost:8088"
	case strings.TrimSpace(v) == "":
		return ""
	}
	return v
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvDuration(key string, fallback time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}

func getEnvInt64(key string, fallback int64) int64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

// PoolSize is DBMaxConns, or the process default when unset.
func (c *Config) PoolSize(processDefault int) int32 {
	size := processDefault
	if c.DBMaxConns > 0 {
		size = c.DBMaxConns
	}
	if size > math.MaxInt32 {
		return math.MaxInt32
	}
	if size < 0 {
		return 0
	}
	return int32(size)
}

// DefaultMetadataSyncInterval is used when BALEIA_METADATA_SYNC_INTERVAL is
// 0 or unset.
const DefaultMetadataSyncInterval = 15 * time.Minute

// MetadataSyncEvery is the metadata-sync schedule's interval: 0 means the
// default, never "no interval" (a schedule needs one).
func (c *Config) MetadataSyncEvery() time.Duration {
	if c.MetadataSyncInterval <= 0 {
		return DefaultMetadataSyncInterval
	}
	return c.MetadataSyncInterval
}

// DefaultTableHealthMaxEngineTables is the tables a health pass reads through
// the engine when BALEIA_TABLE_HEALTH_MAX_ENGINE_TABLES is unset.
const DefaultTableHealthMaxEngineTables = 500

// TableHealthEngineTableLimit is TableHealthMaxEngineTables, the default when
// unset.
func (c *Config) TableHealthEngineTableLimit() int {
	if c == nil || c.TableHealthMaxEngineTables <= 0 {
		return DefaultTableHealthMaxEngineTables
	}
	return c.TableHealthMaxEngineTables
}

// MaintenanceConcurrency is MaintenanceMaxConcurrentRuns, 4 when unset.
func (c *Config) MaintenanceConcurrency() int {
	if c == nil || c.MaintenanceMaxConcurrentRuns <= 0 {
		return 4
	}
	return c.MaintenanceMaxConcurrentRuns
}

// MaintenanceMinRetention is IcebergMaintenanceMinRetention, 1h when unset.
func (c *Config) MaintenanceMinRetention() time.Duration {
	if c == nil || c.IcebergMaintenanceMinRetention <= 0 {
		return time.Hour
	}
	return c.IcebergMaintenanceMinRetention
}

// MinScopePluginVersion is the first baleia-trino-catalog-store release whose
// guard enforces the baleia.catalogs workspace scope (ADR 0018 §5).
const MinScopePluginVersion = "0.10.2"

// CatalogScopeEnforced reports whether the pinned plugin release enforces the
// workspace catalog scope, i.e. PluginVersion >= MinScopePluginVersion. A
// release with no guard, or an external Trino without Baleia's guard, is not
// enforced.
func (c *Config) CatalogScopeEnforced() bool {
	return versionAtLeast(c.PluginVersion, MinScopePluginVersion)
}

// CatalogScopeWarning returns a non-empty startup warning when the pinned
// plugin does not enforce the workspace catalog scope. With
// RequireCatalogScope set, the same condition is a hard refusal instead of a
// warning.
func (c *Config) CatalogScopeWarning() string {
	if c.CatalogScopeEnforced() {
		return ""
	}
	if c.RequireCatalogScope {
		return fmt.Sprintf("BALEIA_PLUGIN_VERSION %s is below %s and BALEIA_REQUIRE_CATALOG_SCOPE=true: user queries are refused", c.PluginVersion, MinScopePluginVersion)
	}
	return fmt.Sprintf("BALEIA_PLUGIN_VERSION %s is below %s: the Trino guard does not enforce the catalog scope (set BALEIA_REQUIRE_CATALOG_SCOPE=true to fail closed)", c.PluginVersion, MinScopePluginVersion)
}

// versionAtLeast reports whether semver-ish a >= b. A "+build" suffix and
// non-numeric components are ignored, so "0.10.2" and "0.10.2+trino484" both
// compare as 0.10.2.
func versionAtLeast(a, b string) bool {
	pa := strings.SplitN(a, "+", 2)[0]
	pb := strings.SplitN(b, "+", 2)[0]
	aa := strings.Split(pa, ".")
	bb := strings.Split(pb, ".")
	for i := 0; i < len(bb); i++ {
		if i >= len(aa) {
			return false
		}
		na, err := strconv.Atoi(aa[i])
		if err != nil {
			return false
		}
		nb, err := strconv.Atoi(bb[i])
		if err != nil {
			return false
		}
		if na != nb {
			return na > nb
		}
	}
	return true
}

// validateTrinoAuth checks the default cluster's authentication (#646): Trino
// accepts passwords over HTTPS only, and the default engine keeps a sealed
// reference to the password, so the keyring must be configured.
func (c *Config) validateTrinoAuth() error {
	if c.TrinoPassword == "" {
		return nil
	}
	u, err := url.Parse(c.TrinoURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return errors.New("BALEIA_TRINO_PASSWORD needs an https TRINO_URL")
	}
	if c.EncryptionKey == "" {
		return errors.New("BALEIA_TRINO_PASSWORD needs BALEIA_ENCRYPTION_KEY")
	}
	return nil
}
