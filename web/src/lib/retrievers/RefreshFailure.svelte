<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { describeError, errorCatalog } from '#lib/errors/catalog.js';
	import Button from '#lib/ui/Button.svelte';
	import type { RetrieverHistory } from './client';

	// Why a refresh failed and what to do next (#1269): the catalog's words for the
	// engine code the worker stored, the engine's own message as a detail, and the
	// actions this person may take. Waiting suits some failures better than editing.
	let {
		run,
		canEdit = false,
		canRefresh = false,
		refreshing = false,
		onedit,
		onrefresh
	}: {
		run: RetrieverHistory;
		canEdit?: boolean;
		canRefresh?: boolean;
		refreshing?: boolean;
		onedit?: () => void;
		onrefresh?: () => void;
	} = $props();

	// Codes that say the engine, not the query, was the problem: refresh first.
	const TRANSIENT = [
		'timeout',
		'resource_exhausted',
		'engine_unavailable',
		'storage_error',
		'cancelled',
		'conflict',
		'internal'
	];

	const code = $derived.by(() => {
		const stored = run.error_code ?? '';
		return stored && (errorCatalog[`retriever.${stored}`] || errorCatalog[stored])
			? stored
			: 'refresh_failed';
	});
	const described = $derived(
		describeError({ code, message: run.error_message ?? undefined }, 'retriever')
	);
	// The stored code decides the order, not the wording shown for it.
	const refreshFirst = $derived(TRANSIENT.includes(run.error_code ?? ''));
</script>

{#snippet refreshAction()}
	{#if canRefresh}
		<Button size="sm" loading={refreshing} disabled={refreshing} onclick={() => onrefresh?.()}>
			{m.retrievers_failure_refresh_again()}
		</Button>
	{/if}
{/snippet}
{#snippet editAction()}
	{#if canEdit}
		<Button size="sm" onclick={() => onedit?.()}>{m.retrievers_failure_edit()}</Button>
	{/if}
{/snippet}

<div
	class="rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-[12px] text-red-800 dark:border-[#4d1111] dark:bg-[#1f0f0f] dark:text-red-300"
	role="group"
	aria-label={m.retrievers_failure_title()}
>
	<p class="text-[13px] font-semibold">{described.title}</p>
	<p class="mt-1 leading-[1.5]">{described.explanation}</p>
	{#if described.remediation}
		<p class="mt-1 leading-[1.5]">{described.remediation}</p>
	{/if}
	{#if run.error_message}
		<details class="mt-2">
			<summary class="cursor-pointer text-[11px] font-semibold">
				{m.retrievers_failure_engine_message()}
			</summary>
			<pre
				class="mt-1 max-h-40 overflow-auto whitespace-pre-wrap font-mono text-[11px]">{run.error_message}</pre>
		</details>
	{/if}
	{#if canEdit || canRefresh}
		<div class="mt-3 flex flex-wrap gap-2">
			{#if refreshFirst}
				{@render refreshAction()}
				{@render editAction()}
			{:else}
				{@render editAction()}
				{@render refreshAction()}
			{/if}
		</div>
	{/if}
</div>
