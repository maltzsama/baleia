<script lang="ts">
	import { untrack } from 'svelte';
	import TriangleAlertIcon from '@lucide/svelte/icons/triangle-alert';
	import XIcon from '@lucide/svelte/icons/x';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import Button from '#lib/ui/Button.svelte';
	import Checkbox from '#lib/ui/Checkbox.svelte';
	import Drawer from '#lib/ui/Drawer.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import SuggestInput from '#lib/ui/patterns/SuggestInput.svelte';
	import SqlSourceEditor from '#lib/semantic/SqlSourceEditor.svelte';
	import type { EditorCompletion } from '#lib/semantic/editorCompletion.js';
	import { codemirrorDialect } from '#lib/engines/client.js';
	import { identifier } from '#lib/workbench/sqlCompletion.js';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { createLatest } from '#lib/util/latest.js';
	import {
		createPolicy,
		updatePolicy,
		DataPolicyError,
		type CreateDataPolicyRequest,
		type DataPolicy,
		type DataPolicyKind,
		type DataPolicyMode,
		type DataPolicySubject,
		type DataPolicyTemplate
	} from './api';
	import { subjectLabel, type Directory } from './directory';
	import { maskExpression, matchMaskTemplate, subjectKey } from './policies';
	import {
		findMetadataWorkspace,
		loadColumns,
		loadSchemaNames,
		loadTableNames,
		type SuggestedColumn,
		type SuggestedTable
	} from './policyMetadata';
	import SubjectPicker from './SubjectPicker.svelte';
	import { focusFirstInvalid } from '#lib/util/focusInvalid.js';
	import { trackChanges } from '#lib/util/changes.svelte.js';

	let {
		open = $bindable(false),
		catalogId,
		policy = null,
		table = null,
		directory,
		dialect = null,
		onsaved
	}: {
		open?: boolean;
		catalogId: string;
		/** The policy to edit; null adds one. */
		policy?: DataPolicy | null;
		/** Prefills schema and table when a policy is added to a known table. */
		table?: { schema: string; table: string } | null;
		directory: Directory;
		/** The CodeMirror base of the engine that enforces the policies. */
		dialect?: string | null;
		onsaved: (policy: DataPolicy) => void;
	} = $props();

	// The page re-creates the editor on every opening, so the form starts
	// from the policy or table it was opened for.
	const initial = untrack(() => ({ policy, table }));
	const from = initial.policy;
	let name = $state(from?.name ?? '');
	let description = $state(from?.description ?? '');
	let kind = $state<DataPolicyKind>(from?.kind ?? 'row_filter');
	let schema = $state(from?.schema ?? initial.table?.schema ?? '');
	let tableName = $state(from?.table ?? initial.table?.table ?? '');
	let column = $state(from?.column ?? '');
	let mode = $state<DataPolicyMode>(from?.mode ?? 'permissive');
	let priority = $state(String(from?.priority ?? 0));
	let subjects = $state<DataPolicySubject[]>(
		(from?.subjects ?? []).map((s) => ({ ...s, except: s.except?.slice() }))
	);
	let expression = $state(from?.expression ?? '');
	let template = $state<DataPolicyTemplate>(from?.template ?? 'custom');
	let enabled = $state((from?.state ?? 'enabled') === 'enabled');
	// Template inputs: they generate the expression while it follows them.
	const saved =
		from && from.template && from.template !== 'custom' && from.column
			? matchMaskTemplate(from.template, from.column, from.expression)
			: null;
	let nullType = $state(saved?.type ?? 'varchar');
	let constant = $state(saved?.value ?? '***');
	let keep = $state(String(saved?.keep ?? 4));
	let keepFrom = $state<'start' | 'end'>(saved?.from ?? 'end');
	// The expression follows the template while nobody wrote it by hand: a new
	// mask does, and a saved one does only when it is what the template makes.
	let following = $state(from ? saved !== null : true);
	let busy = $state(false);
	let error = $state('');

	// Suggestions from the stored metadata, through a workspace the caller
	// belongs to (#1262). Anything typed that they do not list stays allowed.
	type MetaState = 'loading' | 'ready' | 'none' | 'error';
	let metaState = $state<MetaState>('loading');
	let metaWorkspace = $state('');
	let schemaNames = $state.raw<string[]>([]);
	let tables = $state.raw<SuggestedTable[] | null>(null);
	let columns = $state.raw<SuggestedColumn[] | null>(null);
	// More tables than the suggestions list: an unlisted name is not known absent.
	let tablesComplete = $state(true);
	// A table or column read failed after the schemas loaded.
	let detailFailed = $state(false);
	const tablesRun = createLatest();
	const columnsRun = createLatest();

	$effect(() => {
		let live = true;
		void (async () => {
			try {
				await workspaceStore.load();
				const found = await findMetadataWorkspace(
					catalogId,
					workspaceStore.workspaces.map((w) => w.id)
				);
				if (!live) return;
				if (!found) {
					metaState = 'none';
					return;
				}
				const names = await loadSchemaNames(found, catalogId);
				if (!live) return;
				metaWorkspace = found;
				schemaNames = names;
				metaState = 'ready';
			} catch {
				if (live) metaState = 'error';
			}
		})();
		return () => {
			live = false;
		};
	});

	// The tables of the typed schema, when the metadata knows that schema.
	$effect(() => {
		const name = schema.trim();
		const known = metaState === 'ready' && schemaNames.includes(name);
		const current = tablesRun.begin();
		tables = null;
		tablesComplete = true;
		detailFailed = false;
		if (!known) return;
		void loadTableNames(metaWorkspace, catalogId, name)
			.then((list) => {
				if (!current()) return;
				tables = list.tables;
				tablesComplete = list.complete;
			})
			.catch(() => {
				if (!current()) return;
				tables = null;
				detailFailed = true;
			});
	});

	// The columns of the typed table, when the metadata knows that table.
	$effect(() => {
		const name = tableName.trim();
		const match = tables?.find((t) => t.name === name);
		const current = columnsRun.begin();
		columns = null;
		if (!match) return;
		void loadColumns(metaWorkspace, match.id)
			.then((list) => {
				if (current()) columns = list;
			})
			.catch(() => {
				if (!current()) return;
				columns = null;
				detailFailed = true;
			});
	});

	const notInMetadata = m.governance_not_in_metadata;
	const schemaWarning = $derived(
		metaState === 'ready' && schema.trim() && !schemaNames.includes(schema.trim())
			? notInMetadata()
			: undefined
	);
	const tableWarning = $derived(
		tables && tablesComplete && tableName.trim() && !tables.some((t) => t.name === tableName.trim())
			? notInMetadata()
			: undefined
	);
	const columnWarning = $derived(
		columns && column.trim() && !columns.some((c) => c.name === column.trim())
			? notInMetadata()
			: undefined
	);
	const metaNote = $derived(
		metaState === 'loading'
			? m.governance_metadata_loading()
			: metaState === 'none'
				? m.governance_metadata_unavailable()
				: metaState === 'error' || detailFailed
					? m.governance_metadata_failed()
					: ''
	);
	const completions = $derived.by((): EditorCompletion[] => {
		const grammar = codemirrorDialect(dialect);
		return (columns ?? []).map((c) => ({
			label: c.name,
			detail: c.type,
			apply: identifier(c.name, grammar)
		}));
	});

	// A column picked from the metadata brings its type to the null template,
	// unless the type was typed.
	let nullTypeTyped = $state(saved?.type !== undefined);
	$effect(() => {
		const found = columns?.find((c) => c.name === column.trim());
		if (found && !nullTypeTyped) untrack(() => (nullType = found.type));
	});

	const isMask = $derived(kind === 'column_mask');
	const everyone = $derived(subjects.find((s) => s.everyone));
	// Closing the drawer with Esc, the backdrop or Cancel asks while the form
	// differs from what it opened with (#1236).
	const changes = trackChanges(() => ({
		name,
		description,
		kind,
		schema,
		tableName,
		column,
		mode,
		priority,
		subjects,
		expression,
		template,
		enabled,
		nullType,
		constant,
		keep,
		keepFrom
	}));

	const generated = $derived(
		isMask && template !== 'custom' && column.trim()
			? maskExpression(template, column.trim(), {
					type: nullType,
					value: constant,
					keep: Number(keep) || 1,
					from: keepFrom
				})
			: null
	);
	// The template and the expression disagree: the SQL was written before the
	// template was chosen, or does not match what the template makes.
	const differs = $derived(generated !== null && expression.trim() !== generated);
	// A mask whose expression follows the template is rewritten when the
	// template, its inputs or the column change; a hand-written one never is.
	$effect(() => {
		const next = generated;
		untrack(() => {
			if (next === null) return;
			if (following || expression.trim() === '') {
				expression = next;
				following = true;
			}
		});
	});

	// A person's edit of the SQL makes the mask custom, so what is saved says
	// what the expression is.
	function editedExpression() {
		following = false;
		if (template !== 'custom') template = 'custom';
	}

	const NAME_FORMAT = /^[a-z0-9][a-z0-9_-]{0,63}$/;
	// What a field still needs. Nothing is flagged before a save was attempted;
	// after that the marks follow what is typed (#1229).
	let attempted = $state(false);
	const fieldErrors = $derived.by(() => {
		if (!attempted) return {};
		const required = m.field_required();
		return {
			name:
				name === ''
					? required
					: NAME_FORMAT.test(name)
						? undefined
						: m.governance_policy_name_format(),
			schema: schema.trim() ? undefined : required,
			table: tableName.trim() ? undefined : required,
			column: !isMask || column.trim() ? undefined : required,
			subjects: subjects.length > 0 ? undefined : m.governance_subjects_required(),
			expression: expression.trim() ? undefined : required
		};
	});

	function checkFields(): boolean {
		attempted = true;
		return (
			NAME_FORMAT.test(name) &&
			schema.trim() !== '' &&
			tableName.trim() !== '' &&
			(!isMask || column.trim() !== '') &&
			subjects.length > 0 &&
			expression.trim() !== ''
		);
	}

	function addSubject(subject: DataPolicySubject) {
		const key = subjectKey(subject);
		if (subjects.some((s) => subjectKey(s) === key)) return;
		subjects = [...subjects, subject];
	}

	function removeSubject(key: string) {
		subjects = subjects.filter((s) => subjectKey(s) !== key);
	}

	function addException(subject: DataPolicySubject) {
		subjects = subjects.map((s) => {
			if (!s.everyone) return s;
			const except = s.except ?? [];
			if (except.some((e) => subjectKey(e) === subjectKey(subject))) return s;
			return { ...s, except: [...except, subject] };
		});
	}

	function removeException(key: string) {
		subjects = subjects.map((s) =>
			s.everyone ? { ...s, except: (s.except ?? []).filter((e) => subjectKey(e) !== key) } : s
		);
	}

	function useTemplateSql() {
		if (generated === null) return;
		expression = generated;
		following = true;
	}

	function body(): CreateDataPolicyRequest {
		const out: CreateDataPolicyRequest = {
			name,
			description,
			kind,
			schema: schema.trim(),
			table: tableName.trim(),
			subjects,
			expression: expression.trim(),
			state: enabled ? 'enabled' : 'disabled'
		};
		if (isMask) {
			out.column = column.trim();
			out.priority = Math.max(0, Math.floor(Number(priority) || 0));
			out.template = template;
		} else {
			out.mode = mode;
		}
		return out;
	}

	async function save() {
		if (busy) return;
		if (!checkFields()) {
			void focusFirstInvalid();
			return;
		}
		busy = true;
		error = '';
		try {
			const saved = policy
				? await updatePolicy(policy.id, { ...body(), version: policy.version })
				: await createPolicy(catalogId, body());
			open = false;
			onsaved(saved);
		} catch (e) {
			error = apiErrorMessage(e instanceof DataPolicyError ? e.body : e);
		} finally {
			busy = false;
		}
	}
</script>

<Drawer
	bind:open
	size="lg"
	title={policy ? m.governance_edit_policy({ name: policy.name }) : m.governance_new_policy()}
	dirty={changes.dirty}
>
	{#snippet children({ requestClose })}
		<form
			class="flex flex-col gap-4"
			novalidate
			onsubmit={(event) => {
				event.preventDefault();
				void save();
			}}
		>
			<div class="grid gap-3 sm:grid-cols-2">
				<Input
					label={m.common_name()}
					bind:value={name}
					required
					placeholder="eu-only"
					hint={m.governance_policy_name_format()}
					error={fieldErrors.name}
				/>
				<Select
					label={m.common_kind()}
					bind:value={kind}
					options={[
						{ value: 'row_filter', label: m.governance_kind_row_filter() },
						{ value: 'column_mask', label: m.governance_kind_column_mask() }
					]}
				/>
				<SuggestInput
					label={m.governance_schema()}
					bind:value={schema}
					suggestions={schemaNames.map((value) => ({ value }))}
					required
					error={fieldErrors.schema}
					warning={schemaWarning}
				/>
				<SuggestInput
					label={m.governance_table()}
					bind:value={tableName}
					suggestions={(tables ?? []).map((t) => ({ value: t.name }))}
					required
					error={fieldErrors.table}
					warning={tableWarning}
				/>
				{#if isMask}
					<SuggestInput
						label={m.common_column()}
						bind:value={column}
						suggestions={(columns ?? []).map((c) => ({ value: c.name, detail: c.type }))}
						required
						error={fieldErrors.column}
						warning={columnWarning}
					/>
					<Input label={m.governance_priority()} type="number" bind:value={priority} />
				{:else}
					<Select
						label={m.governance_mode()}
						bind:value={mode}
						options={[
							{ value: 'permissive', label: m.governance_mode_permissive() },
							{ value: 'restrictive', label: m.governance_mode_restrictive() }
						]}
					/>
				{/if}
			</div>
			{#if metaNote}
				<p class="text-[12px] text-text-muted" role="status">{metaNote}</p>
			{/if}
			<p class="text-[12px] text-text-muted">
				{isMask ? m.governance_mask_help() : m.governance_filter_help()}
			</p>
			<Input label={m.common_description()} bind:value={description} />

			<section aria-labelledby="policy-subjects" class="flex flex-col gap-2">
				<h3
					id="policy-subjects"
					class="text-[13px] font-semibold"
					tabindex="-1"
					data-invalid={fieldErrors.subjects ? 'true' : undefined}
				>
					{m.governance_subjects()}
				</h3>
				{#if fieldErrors.subjects}
					<p class="text-[11px] text-danger" role="alert">{fieldErrors.subjects}</p>
				{/if}
				{#if subjects.length === 0}
					<p class="text-[12px] text-text-muted">{m.governance_no_subjects_yet()}</p>
				{:else}
					<ul class="flex flex-wrap gap-1.5">
						{#each subjects as subject (subjectKey(subject))}
							{@const label = subjectLabel(subject, directory)}
							<li
								class="inline-flex items-center gap-1 rounded-full border border-border px-2 py-0.5 text-[12px]"
							>
								{label}
								<button
									type="button"
									class="rounded p-0.5 text-text-muted hover:text-text-main"
									aria-label={m.governance_remove_subject({ name: label })}
									onclick={() => removeSubject(subjectKey(subject))}
								>
									<XIcon class="h-3 w-3" aria-hidden="true" />
								</button>
							</li>
						{/each}
					</ul>
				{/if}
				<SubjectPicker
					{directory}
					allowEveryone={!everyone}
					legend={m.governance_add_subject()}
					addLabel={m.governance_add_subject()}
					onadd={addSubject}
				/>
				{#if everyone}
					<div class="flex flex-col gap-2 rounded-md border border-border p-3">
						<h4 class="text-[12px] font-semibold">{m.governance_exceptions()}</h4>
						{#if (everyone.except ?? []).length > 0}
							<ul class="flex flex-wrap gap-1.5">
								{#each everyone.except ?? [] as except (subjectKey(except))}
									{@const label = subjectLabel(except, directory)}
									<li
										class="inline-flex items-center gap-1 rounded-full border border-border px-2 py-0.5 text-[12px]"
									>
										{label}
										<button
											type="button"
											class="rounded p-0.5 text-text-muted hover:text-text-main"
											aria-label={m.governance_remove_exception({ name: label })}
											onclick={() => removeException(subjectKey(except))}
										>
											<XIcon class="h-3 w-3" aria-hidden="true" />
										</button>
									</li>
								{/each}
							</ul>
						{/if}
						<SubjectPicker
							{directory}
							allowEveryone={false}
							legend={m.governance_add_exception()}
							addLabel={m.governance_add_exception()}
							onadd={addException}
						/>
					</div>
				{/if}
			</section>

			{#if isMask}
				<section aria-labelledby="policy-template" class="flex flex-col gap-2">
					<h3 id="policy-template" class="text-[13px] font-semibold">{m.governance_template()}</h3>
					<div class="flex flex-wrap items-end gap-2">
						<Select
							label={m.governance_template()}
							bind:value={template}
							options={[
								{ value: 'custom', label: m.governance_template_custom() },
								{ value: 'null_value', label: m.governance_template_null() },
								{ value: 'constant', label: m.governance_template_constant() },
								{ value: 'partial', label: m.governance_template_partial() },
								{ value: 'sha256', label: m.governance_template_sha256() }
							]}
						/>
						{#if template === 'null_value'}
							<Input
								label={m.governance_column_type()}
								bind:value={nullType}
								oninput={() => (nullTypeTyped = true)}
							/>
						{:else if template === 'constant'}
							<Input label={m.governance_constant_value()} bind:value={constant} />
						{:else if template === 'partial'}
							<Input label={m.governance_keep_characters()} type="number" bind:value={keep} />
							<Select
								label={m.governance_keep_from()}
								bind:value={keepFrom}
								options={[
									{ value: 'end', label: m.governance_keep_last() },
									{ value: 'start', label: m.governance_keep_first() }
								]}
							/>
						{/if}
						{#if differs}
							<Button size="sm" onclick={useTemplateSql}>
								{m.governance_replace_with_template()}
							</Button>
						{/if}
					</div>
					<p class="text-[12px] text-text-muted">{m.governance_template_help()}</p>
					{#if template === 'sha256'}
						<p
							role="note"
							class="flex items-start gap-2 rounded-md border border-amber-300 bg-amber-50 p-2 text-[12px] text-amber-900 dark:border-amber-700 dark:bg-amber-950 dark:text-amber-100"
						>
							<TriangleAlertIcon class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
							{m.governance_sha256_warning()}
						</p>
					{/if}
				</section>
			{/if}

			<SqlSourceEditor
				bind:value={expression}
				label={m.governance_expression()}
				{dialect}
				{completions}
				error={fieldErrors.expression}
				oninput={editedExpression}
			/>
			{#if isMask && template !== 'custom'}
				<p class="text-[12px] {differs ? 'text-warning' : 'text-text-muted'}" role="status">
					{differs ? m.governance_expression_differs() : m.governance_expression_generated()}
				</p>
			{/if}
			<p class="text-[12px] text-text-muted">{m.governance_expression_help()}</p>
			<Checkbox label={m.governance_policy_enabled()} bind:checked={enabled} />

			{#if error}
				<p role="alert" class="text-[12px] text-danger">{error}</p>
			{/if}
			<p class="text-[12px] text-text-muted">{m.governance_saved_as_draft()}</p>
			<div class="flex justify-end gap-2">
				<Button onclick={requestClose}>{m.common_cancel()}</Button>
				<Button type="submit" variant="primary" loading={busy}>
					{m.common_save()}
				</Button>
			</div>
		</form>
	{/snippet}
</Drawer>
