<script lang="ts">
	import { focusFirstInvalid } from '$lib/util/focusInvalid';
	import { apiErrorMessage } from '$lib/api/errors';
	import { resolve } from '$app/paths';
	import { goto } from '$app/navigation';
	import { m } from '$lib/paraglide/messages';
	import { onMount } from 'svelte';
	import { workspaceStore } from '$lib/stores/workspace.svelte';
	import Button from '$lib/ui/Button.svelte';
	import ErrorPanel from '$lib/ui/patterns/ErrorPanel.svelte';
	import ErrorState from '$lib/ui/ErrorState.svelte';
	import Input from '$lib/ui/Input.svelte';
	import Select from '$lib/ui/Select.svelte';
	import Textarea from '$lib/ui/Textarea.svelte';
	import UnsavedChanges from '$lib/ui/patterns/UnsavedChanges.svelte';
	import { trackChanges } from '$lib/util/changes.svelte';
	import {
		createRetriever,
		updateRetriever,
		listDestinations,
		previewCron,
		validateRetriever,
		RetrieverRequestError,
		type CronPreview,
		type Retriever,
		type RetrieverDestination
	} from './client';

	let {
		retriever = null,
		readOnly = false,
		ondone
	}: {
		retriever?: Retriever | null;
		/** The caller may look but not change (#1230): the fields are inert and nothing saves. */
		readOnly?: boolean;
		ondone?: (saved: Retriever) => void;
	} = $props();

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const presets = [
		{ label: m.retrievers_retrieverform_every_hour(), expression: '0 * * * *' },
		{ label: m.retrievers_retrieverform_every_6_hours(), expression: '0 */6 * * *' },
		{ label: m.retrievers_retrieverform_every_day_at_03_00(), expression: '0 3 * * *' },
		{ label: m.retrievers_retrieverform_every_monday_at_03_00(), expression: '0 3 * * 1' }
	];

	let destinations = $state<RetrieverDestination[]>([]);
	let name = $state('');
	let bindingId = $state('');
	let namespace = $state('');
	let table = $state('');
	let definition = $state('SELECT 1');
	let cron = $state('0 3 * * *');
	let preview = $state<CronPreview | null>(null);
	let previewError = $state('');
	let validation = $state<'idle' | 'valid' | 'invalid'>('idle');
	let error = $state<RetrieverRequestError | null>(null);
	// The destination and SQL a validation ran on (#462): the result, and
	// the error it raised, only stand while both are unchanged.
	let validatedKey = $state('');
	const validationKey = $derived(JSON.stringify([bindingId, definition]));
	const shownValidation = $derived(validatedKey === validationKey ? validation : 'idle');
	let errorFromValidation = $state(false);
	const shownError = $derived(errorFromValidation && validatedKey !== validationKey ? null : error);
	// Leaving the form with edits asks first (#1236).
	const changes = trackChanges(() => ({ name, bindingId, namespace, table, definition, cron }));
	let loading = $state(true);
	let saving = $state(false);
	let testing = $state(false);

	// A failed read is an error with a retry, never the empty state: an empty list
	// is only what a successful answer said (#1250).
	let destinationsError = $state('');

	async function loadDestinations() {
		destinationsError = '';
		try {
			destinations = await listDestinations(workspaceId);
			if (!retriever && !bindingId && destinations[0]) bindingId = destinations[0].binding_id;
		} catch (e) {
			destinationsError = apiErrorMessage(e);
		}
	}

	async function retryDestinations() {
		loading = true;
		await loadDestinations();
		loading = false;
	}

	onMount(async () => {
		await workspaceStore.load();
		if (!workspaceId) {
			loading = false;
			changes.markClean();
			return;
		}
		await loadDestinations();
		loading = false;
		if (retriever) {
			name = retriever.name;
			bindingId = retriever.destination?.binding_id ?? retriever.dest_binding_id ?? '';
			namespace = retriever.dest_namespace;
			table = retriever.dest_table;
			definition = retriever.definition_sql;
			cron = retriever.cron_schedule;
		}
		changes.markClean();
	});

	$effect(() => {
		if (!workspaceId) return;
		const expression = cron.trim();
		if (!expression) {
			preview = null;
			return;
		}
		let cancelled = false;
		const timer = setTimeout(async () => {
			try {
				const result = await previewCron(expression);
				if (!cancelled) {
					preview = result;
					previewError = '';
				}
			} catch (e) {
				if (!cancelled) {
					preview = null;
					previewError = apiErrorMessage(e);
				}
			}
		}, 400);
		return () => {
			cancelled = true;
			clearTimeout(timer);
		};
	});

	// Anything that is not an API answer (the network, a bug) still has a message.
	function requestError(e: unknown): RetrieverRequestError {
		return e instanceof RetrieverRequestError ? e : new RetrieverRequestError(apiErrorMessage(e));
	}

	async function validate() {
		if (!workspaceId || !bindingId) return;
		testing = true;
		error = null;
		errorFromValidation = false;
		validatedKey = validationKey;
		try {
			await validateRetriever(workspaceId, bindingId, definition);
			validation = 'valid';
		} catch (e) {
			validation = 'invalid';
			error = requestError(e);
			errorFromValidation = true;
		} finally {
			testing = false;
		}
	}

	// What a field still needs. Nothing is flagged before a save was attempted;
	// after that the marks follow what is typed (#1229).
	let attempted = $state(false);
	const fieldErrors = $derived.by(() => {
		if (!attempted) return {};
		const required = m.field_required();
		return {
			name: name.trim() ? undefined : required,
			binding: bindingId ? undefined : m.field_choose_one(),
			namespace: namespace.trim() ? undefined : required,
			table: table.trim() ? undefined : required,
			definition: definition.trim() ? undefined : required,
			cron: cron.trim() ? undefined : required
		};
	});

	function checkFields(): boolean {
		attempted = true;
		return !!(
			name.trim() &&
			bindingId &&
			namespace.trim() &&
			table.trim() &&
			definition.trim() &&
			cron.trim()
		);
	}

	async function save() {
		if (!workspaceId) return;
		if (!checkFields()) {
			void focusFirstInvalid();
			return;
		}
		saving = true;
		error = null;
		errorFromValidation = false;
		try {
			const body = {
				name: name.trim(),
				definition_sql: definition,
				dest_binding_id: bindingId,
				dest_namespace: namespace.trim(),
				dest_table: table.trim(),
				cron_schedule: cron.trim(),
				refresh_type: 'full' as const
			};
			const saved = retriever
				? await updateRetriever(workspaceId, retriever.id, body)
				: await createRetriever(workspaceId, body);
			changes.markClean();
			ondone?.(saved);
			if (!ondone) void goto(resolve(`/retrievers/${saved.id}`));
		} catch (e) {
			error = requestError(e);
		} finally {
			saving = false;
		}
	}

	function formatNext(value: string): string {
		return new Date(value).toLocaleString();
	}
</script>

<fieldset disabled={readOnly} class="m-0 flex min-w-0 flex-col gap-4 border-0 p-0">
	{#if loading}
		<p class="text-[12px] text-slate-600 dark:text-slate-300">
			{m.retrievers_retrieverform_loading_destinations()}
		</p>
	{:else if destinationsError}
		<ErrorState
			title={m.retrievers_retrieverform_could_not_load_destinations()}
			message={destinationsError}
			onretry={retryDestinations}
		/>
	{:else if destinations.length === 0}
		<div class="rounded-lg border border-border bg-bg-panel p-4 text-[13px]">
			<p class="font-semibold">{m.retrievers_retrieverform_no_writable_destination()}</p>
			<p class="mt-1 text-slate-600 dark:text-slate-300">
				{m.retrievers_retrieverform_a_retriever_needs_an_iceberg_catalog()}
				<code class="font-mono">write</code>
				{m.retrievers_retrieverform_on_a_catalog()}
			</p>
		</div>
	{:else}
		<div class="grid gap-3 rounded-lg border border-border bg-bg-panel p-4 sm:grid-cols-2">
			<Input
				label={m.retrievers_retrieverform_name()}
				bind:value={name}
				placeholder="daily-orders"
				error={fieldErrors.name}
			/>
			<Select
				label={m.retrievers_retrieverform_destination()}
				bind:value={bindingId}
				placeholder={m.retrievers_retrieverform_choose_destination()}
				error={fieldErrors.binding}
				options={destinations.map((destination) => ({
					value: destination.binding_id,
					label: `${destination.engine.name} · ${destination.catalog.name} (${destination.engine_catalog_name})`
				}))}
			/>
			<Input
				label={m.retrievers_retrieverform_namespace()}
				bind:value={namespace}
				placeholder="sales"
				class="font-mono"
				error={fieldErrors.namespace}
			/>
			<Input
				label={m.retrievers_retrieverform_table()}
				bind:value={table}
				placeholder="daily_orders"
				class="font-mono"
				error={fieldErrors.table}
			/>
		</div>

		<div class="rounded-lg border border-border bg-bg-panel p-4">
			<Textarea
				label={m.retrievers_retrieverform_definition_one_select()}
				bind:value={definition}
				class="min-h-[160px] font-mono"
				error={fieldErrors.definition}
			/>
			<div class="mt-2 flex flex-wrap items-center gap-2">
				<Button size="sm" loading={testing} disabled={testing} onclick={validate}>
					{m.retrievers_retrieverform_validate_on_the_destination()}
				</Button>
				{#if shownValidation === 'valid'}
					<span class="text-[11px] font-semibold text-success"
						>{m.retrievers_retrieverform_valid_on_the_destination()}</span
					>
				{:else if shownValidation === 'invalid'}
					<span class="text-[11px] font-semibold text-danger"
						>{m.retrievers_retrieverform_validation_failed()}</span
					>
				{/if}
			</div>
		</div>

		<div class="rounded-lg border border-border bg-bg-panel p-4">
			<p class="text-[13px] font-semibold">{m.retrievers_retrieverform_schedule()}</p>
			<div class="mt-2 flex flex-wrap gap-1.5">
				{#each presets as preset (preset.expression)}
					<Button size="sm" onclick={() => (cron = preset.expression)}>{preset.label}</Button>
				{/each}
			</div>
			<div class="mt-3">
				<Input
					label={m.retrievers_retrieverform_cron_expression()}
					bind:value={cron}
					class="font-mono"
					error={fieldErrors.cron}
				/>
			</div>
			{#if previewError}
				<p class="mt-2 text-[11px] text-danger" role="alert">{previewError}</p>
			{:else if preview}
				{#if !preview.valid}
					<p class="mt-2 text-[11px] text-danger" role="alert">
						{preview.error ?? m.retrievers_retrieverform_invalid_schedule()}
					</p>
				{:else}
					{#if !preview.min_interval_ok}
						<p class="mt-2 text-[11px] text-danger" role="alert">
							{m.retrievers_retrieverform_the_minimum_interval_is_5_minutes()}
						</p>
					{/if}
					<ul class="mt-2 grid gap-0.5 text-[11px] text-slate-600 dark:text-slate-300">
						{#each preview.next as next (next)}
							<li>{formatNext(next)}</li>
						{/each}
					</ul>
				{/if}
			{/if}
		</div>

		{#if shownError}
			<ErrorPanel error={shownError} />
		{/if}
		{#if !readOnly}
			<div class="flex justify-end gap-2">
				<Button variant="primary" loading={saving} disabled={saving} onclick={save}>
					{retriever
						? m.retrievers_retrieverform_save_changes()
						: m.retrievers_retrieverform_create_retriever()}
				</Button>
			</div>
		{/if}
	{/if}
</fieldset>

<UnsavedChanges dirty={changes.dirty} />
