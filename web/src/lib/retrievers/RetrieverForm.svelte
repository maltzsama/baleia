<script lang="ts">
	import { focusFirstInvalid } from '#lib/util/focusInvalid.js';
	import { apiErrorMessage, fieldErrorMessage } from '#lib/api/errors.js';
	import { resolve } from '$app/paths';
	import { goto } from '$app/navigation';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount, untrack } from 'svelte';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { loadDialect } from '#lib/engines/client.js';
	import { loadSchemaNames, loadTableNames } from '#lib/governance/policyMetadata.js';
	import SqlSourceEditor from '#lib/semantic/SqlSourceEditor.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Checkbox from '#lib/ui/Checkbox.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import UnsavedChanges from '#lib/ui/patterns/UnsavedChanges.svelte';
	import { trackChanges } from '#lib/util/changes.svelte.js';
	import { createLatest } from '#lib/util/latest.js';
	import type { RetrieverDraft } from './draft.svelte';
	import { formatInZone, viewerZone } from './zones';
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
		draft = null,
		ondone
	}: {
		retriever?: Retriever | null;
		/** The caller may look but not change (#1230): the fields are inert and nothing saves. */
		readOnly?: boolean;
		/** A query to start from (#1269): copied in, and compared with where it will run. */
		draft?: RetrieverDraft | null;
		ondone?: (saved: Retriever) => void;
	} = $props();

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const presets = [
		{ label: m.retrievers_retrieverform_every_hour(), expression: '0 * * * *' },
		{ label: m.retrievers_retrieverform_every_6_hours(), expression: '0 */6 * * *' },
		{ label: m.retrievers_retrieverform_every_day_at_03_00(), expression: '0 3 * * *' },
		{ label: m.retrievers_retrieverform_every_monday_at_03_00(), expression: '0 3 * * 1' }
	];
	// The shape the server accepts for a namespace or a table; the server decides again.
	const IDENTIFIER = /^[a-zA-Z_][a-zA-Z0-9_]*$/;
	const NEW_NAMESPACE = '\u0000new';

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

	// What the destination catalog already has (#1269). It comes from the stored
	// metadata, so a failed read only means the names are typed by hand.
	let schemas = $state<string[]>([]);
	let schemasState = $state<'idle' | 'loading' | 'ready' | 'unavailable'>('idle');
	let creatingNamespace = $state(false);
	let tableNames = $state<string[]>([]);
	let tablesState = $state<'idle' | 'loading' | 'ready' | 'unavailable'>('idle');
	const schemaRun = createLatest();
	const tableRun = createLatest();
	// The first refresh replaces a table that exists, and the person says so.
	let confirmReplace = $state(false);
	// A save the server refused because the table is listed: the destination it was
	// for, so the warning stands only while that destination is on the form.
	let serverSaysExists = $state('');
	// The server's word on a field, kept while the field still holds what it refused.
	let rejected = $state<
		{ field: string; value: string; binding: string; message: string; detail?: string }[]
	>([]);
	let codemirrorBase = $state<string | null>(null);

	// A failed read is an error with a retry, never the empty state: an empty list
	// is only what a successful answer said (#1250).
	let destinationsError = $state('');

	const destination = $derived(destinations.find((item) => item.binding_id === bindingId));
	const catalogId = $derived(destination?.catalog.id ?? '');

	async function loadDestinations() {
		destinationsError = '';
		try {
			destinations = await listDestinations(workspaceId);
			if (!retriever && !bindingId && destinations.length > 0) {
				// A copied query goes where it was written when that place can be written to.
				const origin = draft?.origin;
				bindingId = (
					destinations.find(
						(item) =>
							origin &&
							item.engine_catalog_name === origin.catalog &&
							item.engine.name === origin.engine
					) ??
					destinations.find((item) => origin && item.engine_catalog_name === origin.catalog) ??
					destinations[0]
				).binding_id;
			}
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
		if (draft && !retriever) {
			definition = draft.sql;
			name = draft.name;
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

	// The editor's grammar is the destination engine's. The kind is what the API
	// accepts as a dialect name; a dialect that cannot be read leaves plain SQL.
	$effect(() => {
		const kind = destination?.engine.kind;
		if (!kind) {
			codemirrorBase = null;
			return;
		}
		let cancelled = false;
		loadDialect(kind)
			.then((dialect) => {
				if (!cancelled) codemirrorBase = dialect.codemirror_base;
			})
			.catch(() => {
				if (!cancelled) codemirrorBase = null;
			});
		return () => {
			cancelled = true;
		};
	});

	// The namespaces of the destination catalog.
	$effect(() => {
		const catalog = catalogId;
		const ws = workspaceId;
		const current = schemaRun.begin();
		if (!catalog || !ws) {
			schemas = [];
			schemasState = 'idle';
			return;
		}
		untrack(() => (schemasState = 'loading'));
		loadSchemaNames(ws, catalog)
			.then((list) => {
				if (!current()) return;
				schemas = list;
				schemasState = 'ready';
			})
			.catch(() => {
				if (!current()) return;
				schemas = [];
				schemasState = 'unavailable';
			});
		return () => schemaRun.cancel();
	});

	// A saved namespace the catalog does not list (or one being typed) is a new one.
	$effect(() => {
		if (schemasState !== 'ready') return;
		const current = untrack(() => namespace);
		if (current && !schemas.includes(current)) creatingNamespace = true;
	});

	// The tables of the chosen namespace, to say whether the table name is taken.
	$effect(() => {
		const catalog = catalogId;
		const ws = workspaceId;
		const schema = namespace.trim();
		const known = schemasState === 'ready' && schemas.includes(schema);
		const current = tableRun.begin();
		if (!catalog || !ws || !schema) {
			tableNames = [];
			tablesState = 'idle';
			return;
		}
		if (schemasState === 'ready' && !known) {
			// A namespace the catalog does not have has no tables yet.
			tableNames = [];
			tablesState = 'ready';
			return;
		}
		if (schemasState !== 'ready') {
			tableNames = [];
			tablesState = 'unavailable';
			return;
		}
		untrack(() => (tablesState = 'loading'));
		loadTableNames(ws, catalog, schema)
			.then((result) => {
				if (!current()) return;
				tableNames = result.tables.map((item) => item.name);
				tablesState = result.complete ? 'ready' : 'unavailable';
			})
			.catch(() => {
				if (!current()) return;
				tableNames = [];
				tablesState = 'unavailable';
			});
		return () => tableRun.cancel();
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

	const destinationKey = $derived(JSON.stringify([bindingId, namespace.trim(), table.trim()]));
	// The retriever's own table, written by its earlier refreshes, is expected there.
	const isOwnDestination = $derived(
		!!retriever &&
			bindingId === (retriever.destination?.binding_id ?? retriever.dest_binding_id ?? '') &&
			namespace.trim() === retriever.dest_namespace &&
			table.trim() === retriever.dest_table
	);
	const tableListed = $derived(
		tablesState === 'ready' &&
			tableNames.some((listed) => listed.toLowerCase() === table.trim().toLowerCase())
	);
	const needsConfirm = $derived(
		!isOwnDestination && (tableListed || serverSaysExists === destinationKey)
	);
	// The table is not there yet: the first refresh creates it.
	const tableIsNew = $derived(
		!isOwnDestination &&
			!!table.trim() &&
			IDENTIFIER.test(table.trim()) &&
			tablesState === 'ready' &&
			!tableListed &&
			serverSaysExists !== destinationKey
	);
	$effect(() => {
		// The confirmation belongs to one destination: moving to another asks again.
		void destinationKey;
		untrack(() => (confirmReplace = false));
	});

	// What differs between where the copied query was written and where it will run.
	const originNotes = $derived.by(() => {
		const origin = draft?.origin;
		if (!origin || !destination || retriever) return [];
		const notes: string[] = [];
		if (origin.engine && origin.engine !== destination.engine.name) {
			notes.push(m.retrievers_origin_engine({ from: origin.engine, to: destination.engine.name }));
		}
		if (origin.catalog && origin.catalog !== destination.engine_catalog_name) {
			notes.push(
				m.retrievers_origin_catalog({ from: origin.catalog, to: destination.engine_catalog_name })
			);
		}
		if (origin.schema && origin.schema !== namespace.trim()) {
			notes.push(m.retrievers_origin_schema({ from: origin.schema, to: namespace.trim() || '—' }));
		}
		return notes;
	});

	// Anything that is not an API answer (the network, a bug) still has a message.
	function requestError(e: unknown): RetrieverRequestError {
		return e instanceof RetrieverRequestError ? e : new RetrieverRequestError(apiErrorMessage(e));
	}

	const FIELD_VALUE: Record<string, () => string> = {
		definition_sql: () => definition,
		dest_namespace: () => namespace.trim(),
		dest_table: () => table.trim(),
		cron_schedule: () => cron.trim()
	};

	/** What a request carries, taken before it is sent: the answer is about these values. */
	type Sent = { values: Record<string, string>; binding: string };
	function sentNow(): Sent {
		return {
			values: Object.fromEntries(
				Object.entries(FIELD_VALUE).map(([field, read]) => [field, read()])
			),
			binding: bindingId
		};
	}

	// A refusal that names fields marks them; one that does not stays a panel. It is
	// about what was sent, so it shows only while the field and the destination still
	// hold that (an edit made while the request ran does not inherit it).
	function takeRefusal(e: RetrieverRequestError, sent: Sent): RetrieverRequestError | null {
		const marked = e.fields.filter((item) => item.field in FIELD_VALUE);
		if (marked.length === 0) return e;
		rejected = [
			...rejected.filter((item) => !marked.some((hit) => hit.field === item.field)),
			...marked.map((item) => ({
				field: item.field,
				value: sent.values[item.field],
				binding: sent.binding,
				// The headline is the localized field code; the server's words follow it.
				message: fieldErrorMessage(item) ?? e.message,
				detail: e.detail
			}))
		];
		return null;
	}

	function rejectedFor(field: string): string | undefined {
		const hit = rejected.find((item) => item.field === field);
		return hit && FIELD_VALUE[field]() === hit.value && bindingId === hit.binding
			? hit.message
			: undefined;
	}

	/** What the server said about the SQL, under the editor, while the text is the one it refused. */
	const definitionDetail = $derived.by(() => {
		const hit = rejected.find((item) => item.field === 'definition_sql');
		return hit && definition === hit.value && bindingId === hit.binding ? hit.detail : undefined;
	});

	async function validate() {
		if (!workspaceId || !bindingId) return;
		testing = true;
		error = null;
		errorFromValidation = false;
		validatedKey = validationKey;
		const sent = sentNow();
		rejected = rejected.filter((item) => item.field !== 'definition_sql');
		try {
			await validateRetriever(workspaceId, bindingId, definition);
			validation = 'valid';
		} catch (e) {
			validation = 'invalid';
			error = takeRefusal(requestError(e), sent);
			errorFromValidation = true;
		} finally {
			testing = false;
		}
	}

	// What a field still needs. Nothing is flagged before a save was attempted;
	// after that the marks follow what is typed (#1229).
	let attempted = $state(false);
	const fieldErrors = $derived.by(() => {
		const required = m.field_required();
		const typedTable = table.trim();
		const typedNamespace = namespace.trim();
		return {
			name: attempted && !name.trim() ? required : undefined,
			binding: attempted && !bindingId ? m.field_choose_one() : undefined,
			namespace:
				attempted && !typedNamespace
					? required
					: typedNamespace && !IDENTIFIER.test(typedNamespace)
						? m.retrievers_identifier_invalid()
						: rejectedFor('dest_namespace'),
			table:
				attempted && !typedTable
					? required
					: typedTable && !IDENTIFIER.test(typedTable)
						? m.retrievers_identifier_invalid()
						: rejectedFor('dest_table'),
			definition: attempted && !definition.trim() ? required : rejectedFor('definition_sql'),
			cron: attempted && !cron.trim() ? required : rejectedFor('cron_schedule'),
			confirm:
				attempted && needsConfirm && !confirmReplace ? m.retrievers_replace_required() : undefined
		};
	});

	function checkFields(): boolean {
		attempted = true;
		return !!(
			name.trim() &&
			bindingId &&
			namespace.trim() &&
			IDENTIFIER.test(namespace.trim()) &&
			table.trim() &&
			IDENTIFIER.test(table.trim()) &&
			definition.trim() &&
			cron.trim() &&
			(!needsConfirm || confirmReplace)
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
		const key = destinationKey;
		const sent = sentNow();
		try {
			const body = {
				name: name.trim(),
				definition_sql: definition,
				dest_binding_id: bindingId,
				dest_namespace: namespace.trim(),
				dest_table: table.trim(),
				cron_schedule: cron.trim(),
				refresh_type: 'full' as const,
				confirm_replace: needsConfirm && confirmReplace
			};
			const saved = retriever
				? await updateRetriever(workspaceId, retriever.id, body)
				: await createRetriever(workspaceId, body);
			changes.markClean();
			ondone?.(saved);
			if (!ondone) void goto(resolve(`retrievers/${saved.id}`));
		} catch (e) {
			const failure = requestError(e);
			// The metadata can be older than the catalog: the server knows the table is there.
			if (failure.code === 'destination_table_exists') {
				serverSaysExists = key;
				void focusFirstInvalid();
			} else {
				error = takeRefusal(failure, sent);
				if (!error) void focusFirstInvalid();
			}
		} finally {
			saving = false;
		}
	}

	const zoneOfSchedule = $derived(preview?.valid ? preview.time_zone : '');
	const yourZone = viewerZone();
	const namespaceOptions = $derived([
		...schemas.map((schema) => ({ value: schema, label: schema })),
		{ value: NEW_NAMESPACE, label: m.retrievers_namespace_new() }
	]);

	function chooseNamespace(event: Event) {
		const value = (event.currentTarget as HTMLSelectElement).value;
		if (value === NEW_NAMESPACE) {
			creatingNamespace = true;
			namespace = '';
		} else {
			creatingNamespace = false;
			namespace = value;
		}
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
				options={destinations.map((item) => ({
					value: item.binding_id,
					label: `${item.engine.name} · ${item.catalog.name} (${item.engine_catalog_name})`
				}))}
			/>
			{#if (schemasState === 'ready' || schemasState === 'loading') && !creatingNamespace}
				<Select
					label={m.retrievers_retrieverform_namespace()}
					value={namespace}
					placeholder={m.retrievers_namespace_pick()}
					disabled={schemasState === 'loading'}
					error={fieldErrors.namespace}
					options={namespaceOptions}
					onchange={chooseNamespace}
				/>
			{:else if schemasState === 'ready'}
				<div class="flex flex-col gap-1">
					<Input
						label={m.retrievers_retrieverform_namespace()}
						bind:value={namespace}
						placeholder="sales"
						class="font-mono"
						error={fieldErrors.namespace}
						hint={m.retrievers_namespace_new_hint()}
					/>
					<button
						type="button"
						class="self-start text-[11px] text-primary hover:underline"
						onclick={() => {
							creatingNamespace = false;
							namespace = '';
						}}
					>
						{m.retrievers_namespace_pick_existing()}
					</button>
				</div>
			{:else}
				<Input
					label={m.retrievers_retrieverform_namespace()}
					bind:value={namespace}
					placeholder="sales"
					class="font-mono"
					error={fieldErrors.namespace}
					hint={schemasState === 'unavailable' ? m.retrievers_namespace_unavailable() : undefined}
				/>
			{/if}
			<Input
				label={m.retrievers_retrieverform_table()}
				bind:value={table}
				placeholder="daily_orders"
				class="font-mono"
				error={fieldErrors.table}
				hint={tableIsNew ? m.retrievers_table_new({ table: table.trim() }) : undefined}
			/>
		</div>

		{#if needsConfirm}
			<div
				class="rounded-lg border border-warning/50 bg-bg-panel p-4 text-[12px]"
				role="group"
				aria-label={m.retrievers_replace_title({ table: table.trim() })}
			>
				<p class="font-semibold text-warning">
					{m.retrievers_replace_title({ table: table.trim() })}
				</p>
				<p class="mt-1 text-slate-600 dark:text-slate-300">{m.retrievers_replace_body()}</p>
				<div class="mt-2">
					<Checkbox label={m.retrievers_replace_confirm()} bind:checked={confirmReplace} />
				</div>
				{#if fieldErrors.confirm}
					<p class="mt-1 text-[11px] text-danger" role="alert">{fieldErrors.confirm}</p>
				{/if}
			</div>
		{/if}

		{#if draft && !retriever}
			<div
				class="rounded-lg border border-border bg-bg-panel p-4 text-[12px]"
				role="note"
				aria-label={m.retrievers_origin_title()}
			>
				<p class="font-semibold">{m.retrievers_origin_title()}</p>
				<p class="mt-1 text-slate-600 dark:text-slate-300">{m.retrievers_origin_copy()}</p>
				{#if originNotes.length > 0}
					<ul class="mt-2 list-inside list-disc text-warning">
						{#each originNotes as note (note)}
							<li>{note}</li>
						{/each}
					</ul>
				{/if}
			</div>
		{/if}

		<div class="rounded-lg border border-border bg-bg-panel p-4">
			<SqlSourceEditor
				bind:value={definition}
				label={m.retrievers_retrieverform_definition_one_select()}
				dialect={codemirrorBase}
				{readOnly}
				error={fieldErrors.definition}
			/>
			{#if definitionDetail}
				<p class="mt-1 font-mono text-[11px] text-text-muted">{definitionDetail}</p>
			{/if}
			<div class="mt-2 flex flex-wrap items-center gap-2">
				<Button size="sm" loading={testing} disabled={testing} onclick={validate}>
					{m.retrievers_retrieverform_validate_on_the_destination()}
				</Button>
				{#if shownValidation === 'valid'}
					<span class="text-[11px] font-semibold text-success">
						{m.retrievers_retrieverform_valid_on_the_destination()}
					</span>
				{:else if shownValidation === 'invalid'}
					<span class="text-[11px] font-semibold text-danger">
						{m.retrievers_retrieverform_validation_failed()}
					</span>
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
					<p class="mt-2 text-[12px] font-semibold" role="status">
						{m.retrievers_schedule_zone({ zone: zoneOfSchedule })}
					</p>
					<p class="mt-0.5 text-[11px] text-text-muted">{m.retrievers_schedule_zone_hint()}</p>
					{#if !preview.min_interval_ok}
						<p class="mt-2 text-[11px] text-danger" role="alert">
							{m.retrievers_retrieverform_the_minimum_interval_is_5_minutes()}
						</p>
					{/if}
					<table class="mt-2 w-full text-left text-[11px] text-slate-600 dark:text-slate-300">
						<caption class="sr-only">{m.retrievers_schedule_next_runs()}</caption>
						<thead>
							<tr>
								<th class="pb-1 pr-4 font-semibold">{zoneOfSchedule}</th>
								<th class="pb-1 font-semibold">
									{m.retrievers_schedule_your_time({ zone: yourZone })}
								</th>
							</tr>
						</thead>
						<tbody>
							{#each preview.next as next (next)}
								<tr>
									<td class="pr-4">{formatInZone(next, zoneOfSchedule)}</td>
									<td>{formatInZone(next, yourZone)}</td>
								</tr>
							{/each}
						</tbody>
					</table>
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
