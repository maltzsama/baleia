<script lang="ts">
	import XIcon from '@lucide/svelte/icons/x';
	import { untrack } from 'svelte';
	import { m } from '#lib/paraglide/messages.js';
	import type { components } from '#lib/api/schema.js';
	import { apiErrorMessage, client } from '#lib/api/client.js';
	import IdentityTestResult from './IdentityTestResult.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Checkbox from '#lib/ui/Checkbox.svelte';
	import IconButton from '#lib/ui/IconButton.svelte';
	import Input from '#lib/ui/Input.svelte';
	import ResourcePicker from '#lib/ui/patterns/ResourcePicker.svelte';
	import { resolveResources } from '#lib/lookup/client.js';
	import { createLatest } from '#lib/util/latest.js';
	import Modal from '#lib/ui/Modal.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Textarea from '#lib/ui/Textarea.svelte';
	import { trackChanges } from '#lib/util/changes.svelte.js';

	type Detail = components['schemas']['IdentityProviderDetail'];
	type Create = components['schemas']['CreateIdentityProviderRequest'];
	type Update = components['schemas']['UpdateIdentityProviderRequest'];
	type RoleMapping = { group: string; role: 'admin' | 'member' };
	type TeamMapping = { group: string; team_id: string; team_role: 'owner' | 'member' };
	type WorkspaceRole = components['schemas']['WorkspaceRole'];
	type WorkspaceMapping = { group: string; workspace_id: string; role: WorkspaceRole };
	type Preview = components['schemas']['IdentityMappingPreview'];
	type TestResult = components['schemas']['IdentityProviderTestResult'];

	let {
		open = $bindable(false),
		provider = null,
		onsubmit
	}: {
		open?: boolean;
		provider?: Detail | null;
		onsubmit: (body: Create | Update) => Promise<void>;
	} = $props();

	const roleOptions = [
		{
			value: 'member',
			get label() {
				return m.identity_identityproviderform_member();
			}
		},
		{
			value: 'admin',
			get label() {
				return m.identity_identityproviderform_admin();
			}
		}
	];
	const workspaceRoleOptions = [
		{
			value: 'viewer',
			get label() {
				return m.workspace_role_viewer();
			}
		},
		{
			value: 'editor',
			get label() {
				return m.workspace_role_editor();
			}
		},
		{
			value: 'admin',
			get label() {
				return m.workspace_role_admin();
			}
		}
	];

	const teamRoleOptions = [
		{
			value: 'member',
			get label() {
				return m.identity_identityproviderform_member();
			}
		},
		{
			value: 'owner',
			get label() {
				return m.identity_identityproviderform_owner();
			}
		}
	];

	let name = $state('');
	let type = $state<'oidc' | 'ldap'>('oidc');
	let enabled = $state(true);
	let busy = $state(false);
	let error = $state('');

	// OIDC
	let issuerUrl = $state('');
	let clientId = $state('');
	let clientSecret = $state('');
	let autoCreate = $state(false);
	let allowedDomains = $state('');
	let oidcDefaultRole = $state<'admin' | 'member'>('member');

	// LDAP
	let url = $state('');
	let startTls = $state(false);
	let caPem = $state('');
	let bindDn = $state('');
	let bindPassword = $state('');
	let baseDn = $state('');
	let userFilter = $state('(uid={{username}})');
	let groupAttribute = $state('');
	let emailAttribute = $state('');
	let nameAttribute = $state('');
	let nestedGroups = $state(false);
	let requiredGroup = $state('');
	let timeoutSeconds = $state('10');
	let ldapDefaultRole = $state<'admin' | 'member'>('member');

	let roleMappings = $state<RoleMapping[]>([]);
	let teamMappings = $state<TeamMapping[]>([]);
	let workspaceMappings = $state<WorkspaceMapping[]>([]);

	// Mapping preview (#264)
	let previewGroups = $state('');
	let preview = $state<Preview | null>(null);
	let previewError = $state('');
	let previewing = $state(false);

	// Test of the configuration as typed, before it is saved (#1261).
	const testRun = createLatest();
	let testUsername = $state('');
	let testResult = $state<TestResult | null>(null);
	let testing = $state(false);
	let testError = $state('');

	// What the probe reads: editing any of it makes the last result stale.
	const probedSettings = $derived(
		JSON.stringify([
			provider?.id ?? null,
			type,
			issuerUrl,
			clientId,
			clientSecret,
			autoCreate,
			allowedDomains,
			url,
			startTls,
			caPem,
			bindDn,
			bindPassword,
			baseDn,
			userFilter,
			groupAttribute,
			emailAttribute,
			nameAttribute,
			nestedGroups,
			requiredGroup,
			timeoutSeconds,
			testUsername
		])
	);
	$effect(() => {
		void probedSettings;
		untrack(() => {
			testRun.cancel();
			testing = false;
			testResult = null;
			testError = '';
		});
	});

	// Secrets count as a change without being copied into the baseline (#1236).
	const changes = trackChanges(() => ({
		name,
		type,
		enabled,
		issuerUrl,
		clientId,
		hasClientSecret: clientSecret !== '',
		autoCreate,
		allowedDomains,
		oidcDefaultRole,
		url,
		startTls,
		caPem,
		bindDn,
		hasBindPassword: bindPassword !== '',
		baseDn,
		userFilter,
		groupAttribute,
		emailAttribute,
		nameAttribute,
		nestedGroups,
		requiredGroup,
		timeoutSeconds,
		ldapDefaultRole,
		roleMappings,
		teamMappings,
		workspaceMappings
	}));

	let loadedKey = '';

	function populate(source: Detail | null) {
		name = source?.name ?? '';
		type = (source?.type as 'oidc' | 'ldap') ?? 'oidc';
		enabled = source?.enabled ?? true;
		error = '';
		preview = null;
		previewError = '';
		previewGroups = '';

		const oidc = source?.oidc;
		issuerUrl = oidc?.issuer_url ?? '';
		clientId = oidc?.client_id ?? '';
		clientSecret = '';
		autoCreate = oidc?.auto_create ?? false;
		allowedDomains = (oidc?.allowed_email_domains ?? []).join(', ');
		oidcDefaultRole = (oidc?.default_role as 'admin' | 'member') ?? 'member';

		const ldap = source?.ldap;
		url = ldap?.url ?? '';
		startTls = ldap?.start_tls ?? false;
		caPem = ldap?.ca_pem ?? '';
		bindDn = ldap?.bind_dn ?? '';
		bindPassword = '';
		baseDn = ldap?.base_dn ?? '';
		userFilter = ldap?.user_filter ?? '(uid={{username}})';
		groupAttribute = ldap?.group_attribute ?? '';
		emailAttribute = ldap?.email_attribute ?? '';
		nameAttribute = ldap?.name_attribute ?? '';
		nestedGroups = ldap?.nested_groups ?? false;
		requiredGroup = ldap?.required_group ?? '';
		timeoutSeconds = String(ldap?.timeout_seconds ?? 10);
		ldapDefaultRole = (ldap?.default_role as 'admin' | 'member') ?? 'member';

		roleMappings = (oidc?.role_mapping ?? ldap?.role_mapping ?? []).map((m) => ({
			group: m.group,
			role: m.role as 'admin' | 'member'
		}));
		teamMappings = (oidc?.team_mapping ?? ldap?.team_mapping ?? []).map((m) => ({
			group: m.group,
			team_id: m.team_id,
			team_role: m.team_role as 'owner' | 'member'
		}));
		workspaceMappings = (oidc?.workspace_mapping ?? ldap?.workspace_mapping ?? []).map((m) => ({
			group: m.group,
			workspace_id: m.workspace_id,
			role: m.role
		}));
		changes.markClean();
	}

	$effect(() => {
		if (!open) {
			loadedKey = '';
			return;
		}
		const key = provider?.id ?? 'new';
		if (loadedKey === key) return;
		loadedKey = key;
		populate(provider);
	});

	function addRole() {
		roleMappings = [...roleMappings, { group: '', role: 'member' }];
	}
	function removeRole(index: number) {
		roleMappings = roleMappings.filter((_, i) => i !== index);
	}
	function addTeam() {
		teamMappings = [...teamMappings, { group: '', team_id: '', team_role: 'member' }];
	}
	function removeTeam(index: number) {
		teamMappings = teamMappings.filter((_, i) => i !== index);
	}
	function addWorkspace() {
		workspaceMappings = [...workspaceMappings, { group: '', workspace_id: '', role: 'viewer' }];
	}
	function removeWorkspace(index: number) {
		workspaceMappings = workspaceMappings.filter((_, i) => i !== index);
	}

	function config() {
		if (type === 'oidc') {
			return {
				issuer_url: issuerUrl,
				client_id: clientId,
				client_secret: clientSecret,
				auto_create: autoCreate,
				allowed_email_domains: allowedDomains
					.split(',')
					.map((d) => d.trim())
					.filter(Boolean),
				default_role: oidcDefaultRole,
				role_mapping: roleMappings,
				team_mapping: teamMappings,
				workspace_mapping: workspaceMappings
			};
		}
		return {
			url,
			start_tls: startTls,
			ca_pem: caPem,
			bind_dn: bindDn,
			bind_password: bindPassword,
			base_dn: baseDn,
			user_filter: userFilter,
			group_attribute: groupAttribute,
			email_attribute: emailAttribute,
			name_attribute: nameAttribute,
			nested_groups: nestedGroups,
			required_group: requiredGroup,
			timeout_seconds: Number(timeoutSeconds) || 10,
			default_role: ldapDefaultRole,
			role_mapping: roleMappings,
			team_mapping: teamMappings,
			workspace_mapping: workspaceMappings
		};
	}

	async function runTest() {
		const current = testRun.begin();
		testing = true;
		testResult = null;
		testError = '';
		try {
			const body = {
				type,
				provider_id: provider?.id
			} as components['schemas']['TestIdentityProviderRequest'];
			if (type === 'oidc') body.oidc = config() as components['schemas']['OIDCConfig'];
			else {
				body.ldap = config() as components['schemas']['LDAPConfig'];
				if (testUsername.trim()) body.test_username = testUsername.trim();
			}
			const { data, error: err } = await client.POST('/admin/identity-providers/test', { body });
			if (!current()) return;
			if (err || !data) {
				const asksAgain =
					typeof err === 'object' &&
					err !== null &&
					'fields' in err &&
					Array.isArray(err.fields) &&
					err.fields.some(
						(f: { field?: string; code?: string }) =>
							(f.field === 'client_secret' || f.field === 'bind_password') && f.code === 'required'
					);
				testError = asksAgain
					? m.idtest_enter_secret_again()
					: apiErrorMessage(err, m.idtest_request_failed());
				return;
			}
			testResult = data;
		} catch (err) {
			if (current()) testError = apiErrorMessage(err, m.idtest_request_failed());
		} finally {
			if (current()) testing = false;
		}
	}

	async function submit() {
		if (busy) return;
		busy = true;
		error = '';
		try {
			if (!provider) {
				const body: Create = {
					name,
					type,
					enabled
				} as Create;
				if (type === 'oidc') body.oidc = config() as Create['oidc'];
				else body.ldap = config() as Create['ldap'];
				await onsubmit(body);
			} else {
				const body: Update = { name, enabled };
				if (type === 'oidc') {
					const cfg = config() as NonNullable<Update['oidc']>;
					// An empty secret keeps the stored one; omitted means keep.
					if (!clientSecret) delete cfg.client_secret;
					body.oidc = cfg;
				} else {
					const cfg = config() as NonNullable<Update['ldap']>;
					if (!bindPassword) delete cfg.bind_password;
					body.ldap = cfg;
				}
				await onsubmit(body);
			}
			open = false;
		} catch (err) {
			error = apiErrorMessage(err, m.identity_identityproviderform_could_not_save_the_provider());
		} finally {
			busy = false;
		}
	}

	// The preview names the teams and workspaces it matched; until the names
	// arrive, or when they cannot be read, it shows their ids (#1257).
	const previewRun = createLatest();
	let previewNames = $state.raw<Record<string, string>>({});
	async function nameThePreview(
		result: { teams: { team_id: string }[]; workspaces: { workspace_id: string }[] },
		current: () => boolean
	) {
		const [teams, workspaces] = await Promise.allSettled([
			resolveResources(
				'team',
				result.teams.map((t) => t.team_id)
			),
			resolveResources(
				'workspace',
				result.workspaces.map((w) => w.workspace_id)
			)
		]);
		const names: Record<string, string> = {};
		for (const answer of [teams, workspaces]) {
			if (answer.status !== 'fulfilled') continue;
			for (const item of Object.values(answer.value)) names[item.id] = item.name;
		}
		if (current()) previewNames = names;
	}

	async function runPreview() {
		const current = previewRun.begin();
		previewing = true;
		previewError = '';
		preview = null;
		previewNames = {};
		try {
			const { data, error: err } = await client.POST('/admin/identity-providers/mapping-preview', {
				body: {
					groups: previewGroups
						.split(',')
						.map((g) => g.trim())
						.filter(Boolean),
					role_mapping: roleMappings,
					team_mapping: teamMappings,
					workspace_mapping: workspaceMappings,
					default_role: type === 'oidc' ? oidcDefaultRole : ldapDefaultRole
				}
			});
			if (err || !data) {
				previewError = apiErrorMessage(
					err,
					m.identity_identityproviderform_could_not_preview_the_mapping()
				);
				return;
			}
			preview = data;
			void nameThePreview(data, current);
		} catch {
			previewError = m.identity_identityproviderform_could_not_preview_the_mapping();
		} finally {
			previewing = false;
		}
	}
</script>

<Modal
	bind:open
	size="lg"
	title={provider
		? m.identity_identityproviderform_edit_identity_provider()
		: m.identity_identityproviderform_add_identity_provider()}
	dirty={changes.dirty}
>
	<!-- The modal body is the one scroll region (#468). -->
	<div class="flex flex-col gap-3">
		{#if error}
			<p class="rounded-md border border-danger/40 bg-danger/5 px-3 py-2 text-[12px] text-danger">
				{error}
			</p>
		{/if}

		<div class="grid grid-cols-2 gap-3">
			<Input
				label={m.common_name()}
				bind:value={name}
				placeholder={m.identity_identityproviderform_okta()}
			/>
			{#if !provider}
				<Select
					label={m.identity_identityproviderform_type()}
					bind:value={type}
					options={[
						{ value: 'oidc', label: 'OIDC' },
						{ value: 'ldap', label: 'LDAP' }
					]}
				/>
			{:else}
				<Input label={m.identity_identityproviderform_type()} value={type.toUpperCase()} disabled />
			{/if}
		</div>

		<Checkbox label={m.common_enabled()} bind:checked={enabled} />
		{#if enabled && !testResult?.ok}
			<p class="text-[12px] text-warning" role="status">
				{testResult ? m.idtest_failed_enable() : m.idtest_untested_enable()}
			</p>
		{/if}

		{#if type === 'oidc'}
			<div class="grid grid-cols-2 gap-3">
				<Input
					label={m.identity_identityproviderform_issuer_url()}
					bind:value={issuerUrl}
					placeholder={m.identity_identityproviderform_https_idp_example_com()}
				/>
				<Input label={m.identity_identityproviderform_client_id()} bind:value={clientId} />
			</div>
			<Input
				label={provider
					? m.identity_identityproviderform_client_secret_leave_blank_to_keep()
					: m.identity_identityproviderform_client_secret()}
				type="password"
				bind:value={clientSecret}
			/>
			<Checkbox
				label={m.identity_identityproviderform_auto_create_users_from_allowed_domains()}
				bind:checked={autoCreate}
			/>
			<Input
				label={m.identity_identityproviderform_allowed_e_mail_domains_comma_separated()}
				bind:value={allowedDomains}
				placeholder={m.identity_identityproviderform_example_com_corp_example_com()}
			/>
			<Select label={m.common_default_role()} bind:value={oidcDefaultRole} options={roleOptions} />
		{:else}
			<div class="grid grid-cols-2 gap-3">
				<Input label="URL" bind:value={url} placeholder="ldaps://ldap.example.com:636" />
				<Input
					label={m.identity_identityproviderform_base_dn()}
					bind:value={baseDn}
					placeholder={m.identity_identityproviderform_dc_example_dc_com()}
				/>
			</div>
			<Checkbox
				label={m.identity_identityproviderform_starttls_required_for_ldap()}
				bind:checked={startTls}
			/>
			<Textarea label={m.identity_identityproviderform_ca_pem()} bind:value={caPem} rows={3} />
			<div class="grid grid-cols-2 gap-3">
				<Input label={m.identity_identityproviderform_bind_dn()} bind:value={bindDn} />
				<Input
					label={provider
						? m.identity_identityproviderform_bind_password_leave_blank_to_keep()
						: m.identity_identityproviderform_bind_password()}
					type="password"
					bind:value={bindPassword}
				/>
			</div>
			<Input
				label={m.identity_identityproviderform_user_filter()}
				bind:value={userFilter}
				placeholder={'(uid={{username}})'}
			/>
			<div class="grid grid-cols-3 gap-3">
				<Input
					label={m.identity_identityproviderform_group_attribute()}
					bind:value={groupAttribute}
					placeholder={m.identity_identityproviderform_memberof()}
				/>
				<Input
					label={m.identity_identityproviderform_e_mail_attribute()}
					bind:value={emailAttribute}
					placeholder="mail"
				/>
				<Input
					label={m.identity_identityproviderform_name_attribute()}
					bind:value={nameAttribute}
					placeholder="cn"
				/>
			</div>
			<div class="grid grid-cols-2 gap-3">
				<Input
					label={m.identity_identityproviderform_required_group()}
					bind:value={requiredGroup}
				/>
				<Input
					label={m.identity_identityproviderform_timeout_seconds()}
					type="number"
					bind:value={timeoutSeconds}
				/>
			</div>
			<Checkbox
				label={m.identity_identityproviderform_nested_groups_ad()}
				bind:checked={nestedGroups}
			/>
			<Select
				label={m.identity_identityproviderform_default_role()}
				bind:value={ldapDefaultRole}
				options={roleOptions}
			/>
		{/if}

		<div class="flex flex-col gap-2 rounded-md border border-border p-3">
			{#if type === 'ldap'}
				<Input
					label={m.idtest_username()}
					bind:value={testUsername}
					hint={m.idtest_username_help()}
				/>
			{/if}
			<div>
				<Button loading={testing} disabled={testing} onclick={runTest}>{m.idtest_button()}</Button>
			</div>
			{#if testError}
				<p class="text-[12px] text-danger" role="alert">{testError}</p>
			{/if}
			{#if testResult}
				<IdentityTestResult result={testResult} />
			{/if}
		</div>

		<div class="rounded-md border border-border p-3">
			<div class="mb-2 flex items-center justify-between">
				<p class="text-[11px] font-semibold uppercase tracking-wide text-text-muted">
					{m.identity_identityproviderform_role_mapping()}
				</p>
				<Button size="sm" variant="ghost" onclick={addRole}>
					{m.identity_identityproviderform_add_rule()}
				</Button>
			</div>
			{#each roleMappings as rule, index (index)}
				<div class="mb-2 grid grid-cols-[1fr_140px_32px] items-end gap-2">
					<Input
						label={m.identity_identityproviderform_directory_group()}
						bind:value={rule.group}
					/>
					<Select label={m.common_role()} bind:value={rule.role} options={roleOptions} />
					<IconButton
						label={m.identity_identityproviderform_remove_rule()}
						onclick={() => removeRole(index)}
					>
						<XIcon class="h-3.5 w-3.5" />
					</IconButton>
				</div>
			{/each}
			{#if roleMappings.length === 0}
				<p class="text-[11px] text-text-muted">
					{m.identity_identityproviderform_no_rules_the_default_role_applies()}
				</p>
			{/if}
		</div>

		<div class="rounded-md border border-border p-3">
			<div class="mb-2 flex items-center justify-between">
				<p class="text-[11px] font-semibold uppercase tracking-wide text-text-muted">
					{m.identity_identityproviderform_team_mapping()}
				</p>
				<Button size="sm" variant="ghost" onclick={addTeam}>
					{m.identity_identityproviderform_add_rule()}
				</Button>
			</div>
			{#each teamMappings as rule, index (index)}
				<div class="mb-2 grid grid-cols-[1fr_1fr_120px_32px] items-end gap-2">
					<Input
						label={m.identity_identityproviderform_directory_group()}
						bind:value={rule.group}
					/>
					<ResourcePicker
						kind="team"
						label={m.identity_identityproviderform_team_id()}
						bind:value={rule.team_id}
					/>
					<Select
						label={m.identity_identityproviderform_team_role()}
						bind:value={rule.team_role}
						options={teamRoleOptions}
					/>
					<IconButton
						label={m.identity_identityproviderform_remove_rule()}
						onclick={() => removeTeam(index)}
					>
						<XIcon class="h-3.5 w-3.5" />
					</IconButton>
				</div>
			{/each}
		</div>

		<div class="rounded-md border border-border p-3">
			<div class="mb-2 flex items-center justify-between">
				<p class="text-[11px] font-semibold uppercase tracking-wide text-text-muted">
					{m.identity_identityproviderform_workspace_mapping()}
				</p>
				<Button size="sm" variant="ghost" onclick={addWorkspace}>
					{m.identity_identityproviderform_add_rule()}
				</Button>
			</div>
			<p class="mb-2 text-[11px] text-text-muted">
				{m.identity_identityproviderform_workspace_mapping_hint()}
			</p>
			{#each workspaceMappings as rule, index (index)}
				<div class="mb-2 grid grid-cols-[1fr_1fr_120px_32px] items-end gap-2">
					<Input
						label={m.identity_identityproviderform_directory_group()}
						bind:value={rule.group}
					/>
					<ResourcePicker
						kind="workspace"
						label={m.identity_identityproviderform_workspace_id()}
						bind:value={rule.workspace_id}
					/>
					<Select
						label={m.workspace_members_role()}
						bind:value={rule.role}
						options={workspaceRoleOptions}
					/>
					<IconButton
						label={m.identity_identityproviderform_remove_rule()}
						onclick={() => removeWorkspace(index)}
					>
						<XIcon class="h-3.5 w-3.5" />
					</IconButton>
				</div>
			{/each}
		</div>

		<div class="rounded-md border border-border p-3">
			<p class="mb-2 text-[11px] font-semibold uppercase tracking-wide text-text-muted">
				{m.identity_identityproviderform_preview_mapping()}
			</p>
			<div class="flex items-end gap-2">
				<Input
					label={m.identity_identityproviderform_test_groups_comma_separated()}
					bind:value={previewGroups}
				/>
				<Button size="sm" loading={previewing} onclick={runPreview}>
					{m.identity_identityproviderform_preview()}
				</Button>
			</div>
			{#if previewError}
				<p class="mt-2 text-[11px] text-danger">{previewError}</p>
			{/if}
			{#if preview}
				<p class="mt-2 text-[12px]">
					{m.identity_identityproviderform_role()} <strong>{preview.role}</strong>
					{#if preview.teams.length > 0}
						{m.identity_identityproviderform_teams()}
						{preview.teams
							.map((t) => `${previewNames[t.team_id] ?? t.team_id} (${t.team_role})`)
							.join(', ')}
					{/if}
					{#if preview.workspaces.length > 0}
						{m.identity_identityproviderform_workspaces()}
						{preview.workspaces
							.map(
								(w) =>
									`${previewNames[w.workspace_id] ?? w.workspace_id} (${workspaceRoleOptions.find((o) => o.value === w.role)?.label ?? w.role})`
							)
							.join(', ')}
					{/if}
				</p>
			{/if}
		</div>
	</div>

	{#snippet footer({ requestClose })}
		<div class="flex justify-end gap-2">
			<Button onclick={requestClose}>{m.common_cancel()}</Button>
			<Button variant="primary" loading={busy} onclick={submit}>
				{provider
					? m.retrievers_retrieverform_save_changes()
					: m.identity_identityproviderform_create_provider()}
			</Button>
		</div>
	{/snippet}
</Modal>
