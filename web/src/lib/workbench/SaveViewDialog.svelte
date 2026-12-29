<script lang="ts">
	import { onDestroy } from 'svelte';
	import { resolve } from '$app/paths';
	import { m } from '#lib/paraglide/messages.js';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { executionPath } from '#lib/history/link.js';
	import {
		cancelRun,
		readStatement,
		runFailure,
		runStatus,
		TERMINAL
	} from '#lib/metrics/previewRun.js';
	import type { ExecutionStatus } from '#lib/metrics/previewRun.js';
	import { createLatest } from '#lib/util/latest.js';
	import { poll, type PollController } from '#lib/util/poll.js';
	import Button from '#lib/ui/Button.svelte';
	import Checkbox from '#lib/ui/Checkbox.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Modal from '#lib/ui/Modal.svelte';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import ErrorPanel from '#lib/ui/patterns/ErrorPanel.svelte';
	import { generateView, startViewRun, type GeneratedView } from './saveView';

	// The destination and the statement are the person's to read before anything runs
	// (#1214). Replacing an object has its own confirmation, with what it costs.
	let {
		open = $bindable(false),
		workspaceId,
		bindingId,
		dialect,
		codemirrorBase = null,
		engineCatalog = '',
		defaultSchema = '',
		sql
	}: {
		open?: boolean;
		workspaceId: string;
		/** Where the query was written: the run starts there too, so its names resolve alike. */
		bindingId: string;
		dialect: string;
		codemirrorBase?: string | null;
		engineCatalog?: string;
		defaultSchema?: string;
		/** The query, as it was when the dialog opened. */
		sql: string;
	} = $props();

	type Step = 'form' | 'review' | 'run';
	type Phase = 'queued' | 'running' | 'finished' | 'failed' | 'cancelled' | 'timeout' | 'unread';

	let step = $state<Step>('form');
	let schema = $state('');
	let name = $state('');
	let replace = $state(false);
	let nameError = $state('');
	let error = $state('');
	let busy = $state(false);
	let generated = $state<GeneratedView | null>(null);
	let confirmReplace = $state(false);
	let phase = $state<Phase>('queued');
	let executionId = $state('');
	let failure = $state<{ code: string; error_native?: string } | null>(null);
	let createdName = $state('');
	let wasOpen = false;

	const latest = createLatest();
	let poller: PollController<ExecutionStatus> | undefined;

	$effect(() => {
		// Start over only when the dialog opens: a late change of the tab's target
		// must not rewrite a statement the person is reading.
		if (open && !wasOpen) {
			step = 'form';
			schema = defaultSchema;
			name = '';
			replace = false;
			nameError = '';
			error = '';
			// A request the last close made stale never clears it.
			busy = false;
			generated = null;
			failure = null;
			executionId = '';
		}
		if (!open && wasOpen) {
			// Closing hands the run over to History; it is not stopped.
			latest.cancel();
			poller?.stop();
		}
		wasOpen = open;
	});

	onDestroy(() => {
		latest.cancel();
		poller?.stop();
	});

	/** Asks the dialect for the statement; true when it is the one now shown. */
	async function review(withReplace: boolean): Promise<boolean> {
		if (!name.trim()) {
			nameError = m.saveview_name_required();
			return false;
		}
		nameError = '';
		error = '';
		const current = latest.begin();
		busy = true;
		try {
			const result = await generateView(dialect, sql, {
				catalog: engineCatalog,
				schema,
				name,
				replace: withReplace
			});
			if (!current()) return false;
			if (!result.supported && result.reason === 'replace_unsupported') {
				// Keep the plain statement the person was reading, and say why not.
				error = m.saveview_replace_unsupported();
				return false;
			}
			generated = result;
			replace = withReplace;
			step = 'review';
			return true;
		} catch (e) {
			if (current()) error = apiErrorMessage(e, m.saveview_generate_failed());
			return false;
		} finally {
			if (current()) busy = false;
		}
	}

	async function toggleReplace(next: boolean) {
		// The box shows the choice at once and goes back if the statement cannot follow it.
		replace = next;
		if (!(await review(next))) replace = !next;
	}

	async function run() {
		if (generated?.supported !== true) return;
		const statement = generated.sql;
		const ws = workspaceId;
		const current = latest.begin();
		step = 'run';
		phase = 'queued';
		failure = null;
		error = '';
		// A retry starts with no run: Cancel waits for this one's id.
		executionId = '';
		createdName = generated.object;
		try {
			const id = await startViewRun(ws, bindingId, defaultSchema, statement);
			if (!current()) {
				// Closed while it was starting: the run exists now, so let it be seen in History.
				return;
			}
			executionId = id;
			poller = poll(() => runStatus(ws, id), {
				until: (status) => TERMINAL.has(status),
				onValue: (status) => {
					if (current() && !TERMINAL.has(status))
						phase = status === 'queued' ? 'queued' : 'running';
				}
			});
			const final = (await poller.done) as ExecutionStatus | 'timeout' | 'stopped';
			if (!current() || final === 'stopped') return;
			if (final === 'timeout') {
				phase = 'timeout';
				return;
			}
			if (final === 'cancelled') {
				phase = 'cancelled';
				return;
			}
			const result = await readStatement(ws, id);
			if (!current()) return;
			if (result?.failure) {
				failure = result.failure;
				phase = 'failed';
			} else if (final === 'failed') {
				// Refused before it had a statement: a full queue, a wait that ran out.
				const why = await runFailure(ws, id);
				if (!current()) return;
				failure = why;
				phase = 'failed';
			} else {
				phase = 'finished';
			}
		} catch (e) {
			if (!current()) return;
			if (executionId) {
				// The run exists and ended, but what happened to it could not be read: that is
				// not the run failing, and running it again could do it twice.
				phase = 'unread';
				return;
			}
			failure = {
				code: (e as { code?: string }).code ?? 'internal',
				error_native: apiErrorMessage(e)
			};
			phase = 'failed';
		}
	}

	async function cancel() {
		if (!executionId) return;
		try {
			await cancelRun(workspaceId, executionId);
		} catch {
			toasts.error(m.saveview_cancel_failed());
		}
	}

	const active = $derived(step === 'run' && (phase === 'queued' || phase === 'running'));
	const replaceNames = $derived({ name: generated?.supported ? generated.object : name });
</script>

<Modal bind:open title={m.saveview_title()}>
	{#if step === 'form'}
		<div class="flex flex-col gap-3">
			<p class="text-[12px] text-text-muted">{m.saveview_intro()}</p>
			<CodeBlock
				code={sql}
				language="sql"
				dialect={codemirrorBase}
				label={m.saveview_query_label()}
				maxHeight="140px"
			/>
			<div class="grid gap-2 sm:grid-cols-2">
				<Input label={m.saveview_schema()} bind:value={schema} class="font-mono" />
				<Input
					label={m.saveview_name()}
					bind:value={name}
					error={nameError}
					required
					class="font-mono"
				/>
			</div>
			{#if error}
				<p class="text-[12px] text-danger" role="alert">{error}</p>
			{/if}
		</div>
	{:else if step === 'review'}
		<div class="flex flex-col gap-3">
			{#if generated?.supported === false}
				<p class="text-[13px]" role="status">{m.saveview_unsupported()}</p>
			{:else if generated}
				<CodeBlock
					code={generated.sql}
					language="sql"
					dialect={codemirrorBase}
					label={m.saveview_statement_label()}
					maxHeight="260px"
				/>
				<div class="flex flex-col gap-1">
					<Checkbox
						label={m.saveview_replace_option()}
						checked={replace}
						disabled={busy}
						onchange={(e) => void toggleReplace((e.currentTarget as HTMLInputElement).checked)}
					/>
					<p class="text-[11px] text-text-muted">{m.saveview_replace_note()}</p>
				</div>
			{/if}
			{#if error}
				<p class="text-[12px] text-danger" role="alert">{error}</p>
			{/if}
		</div>
	{:else}
		<div class="flex flex-col gap-3" aria-live="polite">
			{#if phase === 'queued' || phase === 'running'}
				<p class="text-[13px]" role="status">
					{phase === 'queued' ? m.saveview_queued() : m.saveview_running()}
				</p>
			{:else if phase === 'finished'}
				<p class="text-[13px] font-medium" role="status">
					{m.saveview_created({ name: createdName })}
				</p>
				<p class="text-[12px] text-text-muted">{m.saveview_metadata_notice()}</p>
			{:else if phase === 'cancelled'}
				<p class="text-[13px]" role="status">{m.saveview_cancelled()}</p>
			{:else if phase === 'timeout'}
				<p class="text-[13px]" role="status">{m.saveview_timeout()}</p>
			{:else if phase === 'unread'}
				<p class="text-[13px]" role="status">{m.saveview_unread()}</p>
			{:else if failure}
				<ErrorPanel error={failure} scope="statement" open />
			{/if}
			{#if executionId}
				<a
					class="text-[12px] text-primary hover:underline"
					href={resolve(executionPath(workspaceId, executionId).slice(1) as 'history')}
				>
					{m.saveview_open_history()}
				</a>
			{/if}
		</div>
	{/if}
	{#snippet footer()}
		<div class="flex justify-end gap-2">
			{#if step === 'form'}
				<Button onclick={() => (open = false)}>{m.common_cancel()}</Button>
				<Button variant="primary" loading={busy} disabled={busy} onclick={() => void review(false)}>
					{m.saveview_review()}
				</Button>
			{:else if step === 'review'}
				<Button onclick={() => (step = 'form')} disabled={busy}>{m.saveview_back()}</Button>
				{#if generated?.supported}
					{#if replace}
						<Button variant="danger" disabled={busy} onclick={() => (confirmReplace = true)}>
							{m.saveview_replace()}
						</Button>
					{:else}
						<Button variant="primary" disabled={busy} onclick={() => void run()}>
							{m.saveview_create()}
						</Button>
					{/if}
				{/if}
			{:else if active}
				<Button disabled={!executionId} onclick={() => void cancel()}>
					{m.saveview_cancel_run()}
				</Button>
			{:else}
				{#if phase === 'failed' || phase === 'cancelled'}
					<Button onclick={() => (step = 'review')}>{m.saveview_try_again()}</Button>
				{/if}
				<Button variant="primary" onclick={() => (open = false)}>{m.common_close()}</Button>
			{/if}
		</div>
	{/snippet}
</Modal>

<ConfirmDialog
	bind:open={confirmReplace}
	title={m.saveview_replace_title()}
	resourceName={replaceNames.name}
	confirmLabel={m.saveview_replace()}
	consequences={[
		m.saveview_replace_consequence_definition(replaceNames),
		m.saveview_replace_consequence_readers(replaceNames),
		m.saveview_replace_consequence_undo()
	]}
	onconfirm={async () => {
		confirmReplace = false;
		void run();
	}}
/>
