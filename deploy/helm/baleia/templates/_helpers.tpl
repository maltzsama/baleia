{{- define "baleia.name" }}{{ .Chart.Name | trunc 63 | trimSuffix "-" }}{{ end }}

{{- define "baleia.fullname" -}}
{{- if .Values.fullnameOverride }}{{ .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}{{ .Values.nameOverride | default .Chart.Name | trunc 63 | trimSuffix "-" }}{{ end }}
{{- end }}

{{- define "baleia.labels" -}}
app.kubernetes.io/name: {{ include "baleia.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "baleia.selectorLabels" -}}
app.kubernetes.io/name: {{ include "baleia.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "baleia.image" -}}
{{- if .Values.image.fullImageName }}{{ .Values.image.fullImageName }}
{{- else }}{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}{{ end }}
{{- end }}

{{- define "baleia.trinoService" }}baleia-trino.{{ .Release.Namespace }}.svc.cluster.local{{ end }}
{{- define "baleia.polarisService" }}baleia-polaris.{{ .Release.Namespace }}.svc.cluster.local{{ end }}
{{- define "baleia.temporalService" }}temporal.{{ .Release.Namespace }}.svc.cluster.local{{ end }}

{{- define "baleia.trinoURL" -}}
{{- if .Values.config.TRINO_URL }}{{ .Values.config.TRINO_URL }}
{{- else if and .Values.trino.enabled (include "baleia.trinoAuth" .) }}https://{{ include "baleia.trinoService" . }}:8443
{{- else if .Values.trino.enabled }}http://{{ include "baleia.trinoService" . }}:8080
{{- end }}
{{- end }}

{{/* Non-empty when the deployment has a Trino: the in-chart one or
config.TRINO_URL. */}}
{{- define "baleia.hasTrino" -}}
{{- if include "baleia.trinoURL" . }}true{{ end }}
{{- end }}

{{/* Fail the render for settings that cannot work without a Trino, with every
way out in the message. */}}
{{- define "baleia.validateTrino" -}}
{{- if not (include "baleia.hasTrino" .) -}}
{{- $ways := "set trino.enabled=true, or config.TRINO_URL to your own Trino, or" -}}
{{- if .Values.biGateway.enabled -}}
{{- fail (printf "biGateway.enabled needs a Trino: %s biGateway.enabled=false to run without one" $ways) -}}
{{- end -}}
{{- if .Values.trino.dataPolicies.enabled -}}
{{- fail (printf "trino.dataPolicies.enabled needs a Trino: %s trino.dataPolicies.enabled=false to run without one (data policies are enforced by the in-chart Trino only, so keeping them needs trino.enabled=true)" $ways) -}}
{{- end -}}
{{- if eq (toString .Values.config.BALEIA_DATA_POLICIES) "opa" -}}
{{- fail (printf "config.BALEIA_DATA_POLICIES=opa needs a Trino: %s remove config.BALEIA_DATA_POLICIES to run without one" $ways) -}}
{{- end -}}
{{- if .Values.trino.queryEvents.enabled -}}
{{- fail (printf "trino.queryEvents.enabled needs a Trino: %s trino.queryEvents.enabled=false to run without one (query events come from the in-chart Trino only, so keeping them needs trino.enabled=true)" $ways) -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/* The config keys the ConfigMap renders and the pods reference, as a sorted
JSON list, so that no configMapKeyRef can point at a missing key.
TRINO_URL is always one of them, even when null removed it from config: the
binary reads an empty value as "no Trino" and an unset one as
http://localhost:8088. Without a Trino the other Trino settings are dropped;
BALEIA_TRINO_USER_IDENTITY and BALEIA_TRINO_RESOURCE_GROUPS_ENVIRONMENT stay,
since they also apply to Trino engines registered in the UI. An empty CA file
is never rendered: it would override the in-chart one. */}}
{{- define "baleia.configKeys" -}}
{{- $trinoOnly := list "BALEIA_TRINO_ADMIN_USER" "BALEIA_TRINO_SERVICE_USER" "BALEIA_TRINO_CA_FILE" "BALEIA_PLUGIN_VERSION" "BALEIA_TRINO_EVENTS_TOKEN" "BALEIA_TRINO_PASSWORD" "BALEIA_TRINO_DB_PASSWORD" -}}
{{- $hasTrino := include "baleia.hasTrino" . -}}
{{- $keys := list "TRINO_URL" -}}
{{- range $key, $value := .Values.config -}}
{{- if and (ne $key "TRINO_URL") (or $value (ne $key "BALEIA_TRINO_CA_FILE")) (or $hasTrino (not (has $key $trinoOnly))) -}}
{{- $keys = append $keys $key -}}
{{- end -}}
{{- end -}}
{{- if include "baleia.opaValidator" . -}}
{{- $keys = append $keys "BALEIA_OPA_VALIDATOR_URL" -}}
{{- end -}}
{{- $keys | sortAlpha | toJson -}}
{{- end }}

{{- define "baleia.polarisURL" -}}
{{- if .Values.config.POLARIS_URL }}{{ .Values.config.POLARIS_URL }}
{{- else }}http://{{ include "baleia.polarisService" . }}:8181{{ end }}
{{- end }}

{{/* The shared backbone URL (ADR 0022): an explicit one wins, then the
in-chart Redis, else empty (no shared layer). */}}
{{- define "baleia.redisURL" -}}
{{- if .Values.config.BALEIA_REDIS_URL }}{{ .Values.config.BALEIA_REDIS_URL }}
{{- else if .Values.redis.enabled }}redis://{{ include "baleia.fullname" . }}-redis.{{ .Release.Namespace }}.svc.cluster.local:6379/0
{{- else }}{{ .Values.config.BALEIA_REDIS_URL }}{{ end }}
{{- end }}

{{- define "baleia.pluginURL" -}}
{{- if .Values.trino.plugin.url }}{{ .Values.trino.plugin.url }}
{{- else if .Values.trino.plugin.version }}https://github.com/maltzsama/baleia-trino-catalog-store/releases/download/v{{ .Values.trino.plugin.version }}/baleia-catalog-store-{{ .Values.trino.plugin.version }}+trino{{ .Values.trino.image.tag }}.tar.gz
{{- else }}{{ fail "trino.plugin.version is required when trino.enabled is true" }}{{ end }}
{{- end }}

{{- define "baleia.requireSecret" -}}
{{- if not .Values.existingSecret }}{{ if not .Values.secrets.create }}{{ fail "existingSecret or secrets.create=true is required" }}{{ end }}{{ end }}
{{- end -}}

{{- define "baleia.secretName" -}}
{{- if .Values.existingSecret }}{{ .Values.existingSecret }}
{{- else }}{{ include "baleia.fullname" . }}-secret{{ end }}
{{- end }}

{{- define "baleia.secretEnv" -}}
{{- $name := include "baleia.secretName" . -}}
{{- $hasTrino := include "baleia.hasTrino" . -}}
- name: JWT_SECRET
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: JWT_SECRET }
- name: BALEIA_ENCRYPTION_KEY
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: BALEIA_ENCRYPTION_KEY, optional: true }
- name: BALEIA_ENCRYPTION_KEY_PREVIOUS
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: BALEIA_ENCRYPTION_KEY_PREVIOUS, optional: true }
- name: BALEIA_REGISTRY_KEY
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: BALEIA_REGISTRY_KEY, optional: true }
- name: BALEIA_REGISTRY_KEY_PREVIOUS
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: BALEIA_REGISTRY_KEY_PREVIOUS, optional: true }
- name: DATABASE_URL
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: DATABASE_URL }
{{- if $hasTrino }}
- name: BALEIA_TRINO_DB_PASSWORD
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: BALEIA_TRINO_DB_PASSWORD, optional: true }
{{- end }}
- name: S3_ACCESS_KEY
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: S3_ACCESS_KEY }
- name: S3_SECRET_KEY
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: S3_SECRET_KEY }
{{- /* Credentials of their own for the cold copies and the data policy
bundles, each pair optional: unset, they use the S3_* one. */}}
{{- range $key := list "BALEIA_COLD_S3_ACCESS_KEY" "BALEIA_COLD_S3_SECRET_KEY" "BALEIA_DATA_POLICY_S3_ACCESS_KEY" "BALEIA_DATA_POLICY_S3_SECRET_KEY" }}
{{- if or $.Values.existingSecret (index $.Values.secrets.values $key) }}
- name: {{ $key }}
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: {{ $key }}, optional: true }
{{- end }}
{{- end }}
- name: SMTP_PASSWORD
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: SMTP_PASSWORD, optional: true }
- name: BALEIA_METRICS_TOKEN
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: BALEIA_METRICS_TOKEN, optional: true }
{{- /* SQE scope keys (ADR 0032), with or without a Trino. A created Secret holds
only the keys that are set; the keys of existingSecret are unknown here. */}}
{{- range $key := list "BALEIA_SQE_SCOPE_KEY" "BALEIA_SQE_SCOPE_KEY_SECONDARY" }}
{{- if and (not (hasKey $.Values.config $key)) (or $.Values.existingSecret (index $.Values.secrets.values $key)) }}
- name: {{ $key }}
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: {{ $key }}, optional: true }
{{- end }}
{{- end }}
{{- /* Not even optional references without a Trino: a password left in
existingSecret would stop the start, as it needs an https TRINO_URL. */}}
{{- if $hasTrino }}
- name: BALEIA_TRINO_EVENTS_TOKEN
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: BALEIA_TRINO_EVENTS_TOKEN, optional: true }
- name: BALEIA_TRINO_PASSWORD
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: BALEIA_TRINO_PASSWORD, optional: true }
{{- /* Data policies (ADR 0028). Optional so a deployment without them keeps
booting; with them on, the API and worker refuse to start without the token
and the key. config may name the key with an @baleia-secret reference instead. */}}
- name: BALEIA_OPA_TOKEN
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: BALEIA_OPA_TOKEN, optional: true }
{{- if not (hasKey .Values.config "BALEIA_DATA_POLICY_SIGNING_KEY") }}
- name: BALEIA_DATA_POLICY_SIGNING_KEY
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: BALEIA_DATA_POLICY_SIGNING_KEY, optional: true }
{{- end }}
- name: BALEIA_DEFAULT_ENGINE_ID
  valueFrom:
    secretKeyRef: { name: {{ $name }}, key: BALEIA_DEFAULT_ENGINE_ID, optional: true }
{{- end }}
{{- end }}

{{- define "baleia.podSecurityContext" -}}
securityContext:
  runAsNonRoot: true
  runAsUser: 10001
  runAsGroup: 10001
  fsGroup: 10001
{{- end }}

{{- define "baleia.containerSecurityContext" -}}
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
{{- end -}}
{{/* Non-empty when the in-chart Trino enforces data policies through an OPA
sidecar (ADR 0028). */}}
{{- define "baleia.dataPolicies" -}}
{{- if and .Values.trino.enabled .Values.trino.dataPolicies.enabled }}true{{ end }}
{{- end }}

{{/* Non-empty when config turns data policies on for an OPA the chart does not
run (ADR 0028). Without a Trino, baleia.validateTrino refuses the render. */}}
{{- define "baleia.externalOPA" -}}
{{- if and (not (include "baleia.dataPolicies" .)) (include "baleia.hasTrino" .) (eq (toString .Values.config.BALEIA_DATA_POLICIES) "opa") }}true{{ end }}
{{- end }}

{{/* BALEIA_DATA_POLICIES for the API and worker, when the chart renders it and
config does not list it (the deployments already reference every config key). */}}
{{/* Non-empty when hosted Rego validation is on (BALEIA_DATA_POLICIES=opa):
the OPA validator service runs, and the worker gets its address (ADR 0034). */}}
{{- define "baleia.opaValidator" -}}
{{- if or (include "baleia.dataPolicies" .) (eq (toString .Values.config.BALEIA_DATA_POLICIES) "opa") }}true{{ end }}
{{- end }}

{{- define "baleia.opaValidatorURL" -}}
http://{{ include "baleia.fullname" . }}-opa-validator.{{ .Release.Namespace }}.svc.cluster.local:8080
{{- end }}

{{- define "baleia.dataPoliciesEnv" -}}
{{- if and (include "baleia.dataPolicies" .) (not (hasKey .Values.config "BALEIA_DATA_POLICIES")) }}
- name: BALEIA_DATA_POLICIES
  valueFrom:
    configMapKeyRef:
      name: {{ include "baleia.fullname" . }}-config
      key: BALEIA_DATA_POLICIES
{{- end }}
{{- end }}

{{/* Pod annotation that rolls the API and worker when the data policy key or
OPA token given in secrets.values change: both are read from the environment
once, at start, so a running pod would keep signing with the old key or
checking the old token. With existingSecret, restart them yourself. */}}
{{- define "baleia.dataPolicySecretsChecksum" -}}
{{- $external := and (include "baleia.externalOPA" .) (not .Values.existingSecret) }}
{{- if and (or (include "baleia.dataPolicies" .) $external) .Values.secrets.create }}
checksum/data-policy-secrets: {{ printf "%s\n%s" (.Values.secrets.values.BALEIA_DATA_POLICY_SIGNING_KEY | default "") (.Values.secrets.values.BALEIA_OPA_TOKEN | default "") | sha256sum | quote }}
{{- end }}
{{- end }}

{{/* Pod annotation that rolls the API and worker when an SQE scope key given in
secrets.values changes: they read the keys once, at start. */}}
{{- define "baleia.sqeScopeKeysChecksum" -}}
{{- $primary := .Values.secrets.values.BALEIA_SQE_SCOPE_KEY | default "" }}
{{- $secondary := .Values.secrets.values.BALEIA_SQE_SCOPE_KEY_SECONDARY | default "" }}
{{- if and .Values.secrets.create (or $primary $secondary) -}}
checksum/sqe-scope-keys: {{ printf "%s\n%s" $primary $secondary | sha256sum | quote }}
{{- end }}
{{- end }}

{{/* Non-empty when the in-chart Trino requires authentication (#647). */}}
{{- define "baleia.trinoAuth" -}}
{{- if and .Values.trino.enabled .Values.trino.auth.enabled }}true{{ end }}
{{- end }}

{{/* The Secret holding the in-chart Trino's tls.crt, tls.key and ca.crt. */}}
{{- define "baleia.trinoTLSSecret" -}}
{{- if .Values.trino.auth.tls.existingSecret }}{{ .Values.trino.auth.tls.existingSecret }}
{{- else }}{{ include "baleia.fullname" . }}-trino-tls{{ end }}
{{- end }}

{{/* Where the API and worker find the in-chart Trino's CA bundle. */}}
{{- define "baleia.trinoCAFile" }}/etc/baleia/in-chart-trino-ca/ca.crt{{ end }}

{{/* The CA volume and mount of the API and worker, when Trino is authenticated. */}}
{{- define "baleia.trinoCAMount" -}}
{{- if include "baleia.trinoAuth" . }}
- name: baleia-in-chart-trino-ca
  mountPath: /etc/baleia/in-chart-trino-ca
  readOnly: true
{{- end }}
{{- end }}
{{- define "baleia.trinoCAVolume" -}}
{{- if include "baleia.trinoAuth" . }}
- name: baleia-in-chart-trino-ca
  secret:
    secretName: {{ include "baleia.trinoTLSSecret" . }}
    items: [{ key: ca.crt, path: ca.crt }]
{{- end }}
{{- end }}

{{/* BALEIA_TRINO_CA_FILE for the in-chart Trino's CA, unless config sets a
non-empty one or TRINO_URL points at another Trino. */}}
{{- define "baleia.trinoCAEnv" -}}
{{- $inChart := or (not .Values.config.TRINO_URL) (eq .Values.config.TRINO_URL (printf "https://%s:8443" (include "baleia.trinoService" .))) }}
{{- if and (include "baleia.trinoAuth" .) $inChart (not .Values.config.BALEIA_TRINO_CA_FILE) }}
- name: BALEIA_TRINO_CA_FILE
  value: {{ include "baleia.trinoCAFile" . | quote }}
{{- end }}
{{- end }}

{{/* BALEIA_BI_GATEWAY_ADDR (ADR 0017): empty when the gateway is off. The port
comes from biGateway.port so the listener and its Service cannot disagree. */}}
{{- define "baleia.biGatewayAddr" -}}
{{- if .Values.biGateway.enabled }}:{{ .Values.biGateway.port | int }}{{ end }}
{{- end }}

{{/* BALEIA_BI_GATEWAY_URL: the base URL the gateway rewrites Trino URIs to; the
BI tool follows those URIs. biGateway.publicURL when set, else the gateway
Service's in-cluster address. */}}
{{- define "baleia.biGatewayURL" -}}
{{- if .Values.biGateway.enabled }}{{ .Values.biGateway.publicURL | default (printf "http://%s-bi-gateway.%s.svc.cluster.local:%d" (include "baleia.fullname" .) .Release.Namespace (.Values.biGateway.port | int)) }}{{ end }}
{{- end }}

{{/* Reject a public URL the application cannot serve (ADR 0017): it must be an
http(s) origin with no path and no embedded credentials. The BI data-source
files carry only host and port, so the backend derives them from this origin. */}}
{{- define "baleia.validateBIGatewayURL" -}}
{{- $url := .Values.biGateway.publicURL -}}
{{- if and .Values.biGateway.enabled $url -}}
{{- if not (or (hasPrefix "http://" $url) (hasPrefix "https://" $url)) -}}
{{- fail "biGateway.publicURL must start with http:// or https://" -}}
{{- end -}}
{{- $rest := trimPrefix "https://" (trimPrefix "http://" $url) -}}
{{- if contains "@" $rest -}}
{{- fail "biGateway.publicURL must not carry credentials: BI tools sign in with a BI key, never a URL userinfo" -}}
{{- end -}}
{{- if contains "/" (trimSuffix "/" $rest) -}}
{{- fail "biGateway.publicURL must be an origin with no path (e.g. https://bi.example.com)" -}}
{{- end -}}
{{- end -}}
{{- end }}
