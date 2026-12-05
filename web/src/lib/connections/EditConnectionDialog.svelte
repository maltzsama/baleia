<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import Button from '#lib/ui/Button.svelte';
	import Checkbox from '#lib/ui/Checkbox.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import { untrack } from 'svelte';
	import {
		ConnectionRequestError,
		testChanges,
		updateConnection,
		type CatalogConnection,
		type TestResult
	} from './api';
	import ConnectionTestResult from './ConnectionTestResult.svelte';
	import ProviderForm from './ProviderForm.svelte';
	import { missingFields, type ConnectionProvider } from './providers';

	let {
		open = $bindable(false),
		connection,
		providers,
		engines = [],
		support = {},
		onsaved
	}: {
		open?: boolean;
		connection: CatalogConnection;
		providers: ConnectionProvider[];
		engines?: { id: string }[];
		support?: Record<string, Record<string, unknown>>;
		onsaved: (connection: CatalogConnection) => void;
	} = $props();

	const provider = $derived(providers.find((item) => item.kind === connection.type) ?? null);
	const canBind = $derived(
		provider ? engines.some((engine) => Boolean(support[engine.id]?.[provider.kind])) : false
	);

	let name = $state('');
	let values = $state<Record<string, string>>({});
	let secrets = $state<Record<string, string>>({});
	let credentialsReadOnly = $state(false);
	let saving = $state(false);
	let testing = $state(false);
	let error = $state('');
	/** A refusal of the test: it describes the draft that was tested, not a save. */
	let testError = $state('');
	let testResult = $state<TestResult | null>(null);
	let testFieldErrors = $state<Record<string, string>>({});
	let askAgain = $state(false);
	let testRun = 0;

	$effect(() => {
		if (!open) {
			testRun++;
			testing = false;
			return;
		}
		testRun++;
		name = connection.name;
		const nextValues = { ...connection.config };
		for (const field of provider?.config_schema ?? []) {
			if (field.type === 'select' && field.default && nextValues[field.key] === undefined) {
				nextValues[field.key] = field.default;
			}
		}
		values = nextValues;
		secrets = {};
		credentialsReadOnly = connection.credentials_read_only;
		error = '';
		testResult = null;
	});

	// Editing anything the test used makes its result stale (#1259).
	$effect(() => {
		void [name, credentialsReadOnly, $state.snapshot(values), $state.snapshot(secrets)];
		untrack(() => {
			testRun++;
			testing = false;
			testResult = null;
			testFieldErrors = {};
			testError = '';
			askAgain = false;
		});
	});

	const missing = $derived(
		provider ? missingFields(provider, values, secrets, true, connection.has_credentials) : []
	);

	async function save() {
		if (!provider) return;
		saving = true;
		error = '';
		try {
			const updated = await updateConnection(connection.id, {
				name,
				config: values,
				credentials: secrets,
				credentials_read_only: credentialsReadOnly
			});
			open = false;
			onsaved(updated);
		} catch (e) {
			error = apiErrorMessage(e);
		} finally {
			saving = false;
		}
	}

	async function test() {
		const run = ++testRun;
		testing = true;
		testResult = null;
		testFieldErrors = {};
		askAgain = false;
		testError = '';
		try {
			const result = await testChanges(connection.id, {
				name,
				config: values,
				credentials: secrets,
				credentials_read_only: credentialsReadOnly
			});
			if (run !== testRun || !open) return;
			testResult = result;
		} catch (e) {
			if (run !== testRun || !open) return;
			if (e instanceof ConnectionRequestError && e.status === 422 && e.fields) {
				testFieldErrors = e.fields;
				// A new destination asks for the credentials again; any other
				// field error is the ordinary validation of the form.
				askAgain = Object.values(e.fieldCodes ?? {}).includes('required');
				if (!askAgain) testError = e.message;
			} else {
				testError = apiErrorMessage(e);
			}
		} finally {
			if (run === testRun) testing = false;
		}
	}
</script>

<Modal bind:open title={m.connections_editconnectiondialog_edit({ name: connection.name })}>
	<div class="flex flex-col gap-3">
		<Input label={m.connections_editconnectiondialog_connection_name()} bind:value={name} />
		{#if provider}
			<ProviderForm
				{provider}
				bind:values
				bind:secrets
				editing
				hasStoredSecrets={connection.has_credentials}
				allowReferences={canBind}
				errors={testFieldErrors}
			/>
		{:else}
			<p class="text-[12px] text-danger">
				{m.connections_editconnectiondialog_no_provider_is_registered_for({
					type: connection.type
				})}
			</p>
		{/if}
		<div class="rounded-md border border-border bg-bg-toolbar px-3 py-2.5">
			<Checkbox
				label={m.connections_editconnectiondialog_these_credentials_cannot_modify_data()}
				bind:checked={credentialsReadOnly}
			/>
			<p class="mt-1 text-[10px] text-text-muted">
				{m.connections_editconnectiondialog_required_for_read_grants_and_agents_on_eng()}
			</p>
		</div>
		{#if error}
			<ErrorPanel error={{ code: 'validation_error', message: error }} />
		{/if}
		{#if testError}
			<ErrorPanel error={{ code: 'validation_error', message: testError }} />
		{/if}
		{#if askAgain}
			<p class="text-[12px] text-warning" role="alert">{m.conntest_enter_again()}</p>
		{/if}
		{#if testResult}
			<ConnectionTestResult result={testResult} />
		{/if}
	</div>
	{#snippet footer()}
		<div class="flex items-center justify-between gap-2">
			<div class="flex items-center gap-2">
				<Button size="sm" loading={testing} disabled={testing || !provider} onclick={test}>
					{m.conntest_test_changes()}
				</Button>
				<span class="text-[11px] text-text-muted">{m.conntest_changes_hint()}</span>
			</div>
			<div class="flex gap-2">
				<Button onclick={() => (open = false)} disabled={saving}>{m.common_cancel()}</Button>
				<Button
					variant="primary"
					loading={saving}
					disabled={saving || missing.length > 0 || !name.trim()}
					onclick={save}
				>
					{m.common_save()}
				</Button>
			</div>
		</div>
	{/snippet}
</Modal>
