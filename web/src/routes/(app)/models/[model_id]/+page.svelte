<script lang="ts">
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import { assistantUi } from '#lib/assistant/ui.svelte.js';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import { createLatest } from '#lib/util/latest.js';
	import { savedQueries } from '#lib/stores/savedQueries.svelte.js';
	import HistoryDrawer from '#lib/content/HistoryDrawer.svelte';
	import ModelEditor from '#lib/semantic/ModelEditor.svelte';
	import LineageGraph from '#lib/components/LineageGraph.svelte';
	import {
		deleteModel,
		encodeShare,
		getModel,
		definitionOf,
		type SemanticModel
	} from '#lib/semantic/explore.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';

	const workspaceId = $derived(workspaceStore.current?.id ?? '');
	const modelId = $derived(page.params.model_id ?? '');

	let model = $state<SemanticModel | null>(null);
	// The open model can be shared with the assistant, if the person chooses (#1271).
	$effect(() => {
		const current = model;
		return assistantUi.provide(
			'model',
			current ? [{ kind: 'model', id: current.id, label: current.label }] : []
		);
	});
	let loading = $state(true);
	let error = $state('');
	let historyOpen = $state(false);
	let deleteOpen = $state(false);
	// Bumped after a save or a restore so the editor remounts on the new version.
	let editorKey = $state(0);

	const canEdit = $derived(!!model?.allowed_actions?.includes('update'));
	const exploreHref = $derived.by(() => {
		if (!model) return resolve('explore');
		const def = definitionOf(model);
		const dimension = def.dimensions?.find((d) => !d.hidden)?.name;
		const metric = def.metrics?.[0]?.name;
		return `${resolve('explore')}?q=${encodeShare({
			model: model.slug,
			dimensions: dimension ? [dimension] : undefined,
			metrics: metric ? [metric] : undefined
		})}`;
	});

	// Reload the spaces once per workspace; a save or a model switch only needs
	// the model itself (#735).
	let contentLoadedFor = '';

	// Only the latest load may set the model, so a slow answer for the model the
	// user already left cannot lend its permissions to the one on screen.
	const loads = createLatest();

	async function load() {
		if (!workspaceId || !modelId) return;
		const current = loads.begin();
		loading = true;
		error = '';
		try {
			const ws = workspaceId;
			if (contentLoadedFor !== ws) {
				await savedQueries.reload(ws);
				if (!current()) return;
				contentLoadedFor = ws;
			}
			const loaded = await getModel(workspaceId, modelId);
			if (!current()) return;
			model = loaded;
			editorKey++;
		} catch (e) {
			if (current()) error = apiErrorMessage(e);
		} finally {
			if (current()) loading = false;
		}
	}

	async function remove() {
		if (!model) return;
		await deleteModel(workspaceId, model.id);
		await goto(resolve('models'));
	}

	onMount(() => {
		void workspaceStore.load();
	});

	// Reload when the URL id changes: SPA navigation between two models of the
	// same route reuses this component, so onMount alone would keep stale data
	// under the new URL (#728). Reset first so the old model is not shown while
	// the next one loads; a save calls load() directly and keeps it on screen.
	$effect(() => {
		const id = modelId;
		if (!workspaceId || !id) return;
		model = null;
		void load();
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	{#if loading && !model}
		<Skeleton class="h-32 w-full" />
	{:else if error && !model}
		<ErrorState title={m.models_load_one_failed()} message={error} onretry={load} />
	{:else if model}
		<div class="mb-4 flex flex-wrap items-start justify-between gap-3">
			<div>
				<div class="flex flex-wrap items-center gap-2">
					<h1 class="text-xl font-semibold tracking-[-0.3px]">{model.label}</h1>
					{#if model.certified}<Badge tone="success">{m.models_certified()}</Badge>{/if}
					{#if !canEdit}<Badge tone="neutral">{m.models_read_only()}</Badge>{/if}
				</div>
				<p class="mt-1 flex items-center gap-1 font-mono text-[11px] text-text-muted">
					{model.slug}<CopyButton value={model.slug} label={m.common_slug()} />
					{m.models_detail_v({
						value: savedQueries.spaces.find((space) => space.id === model?.space_id)?.name ?? '—',
						version: model.version
					})}
					<RelativeTime at={model.updated_at} />
				</p>
			</div>
			<div class="flex flex-wrap gap-2">
				<!-- eslint-disable-next-line svelte/no-navigation-without-resolve -- exploreHref is resolve('explore') plus the query -->
				<Button onclick={() => goto(exploreHref)}>{m.models_explore()}</Button>
				<Button onclick={() => (historyOpen = true)}>{m.models_history()}</Button>
				{#if canEdit}
					<Button variant="danger" onclick={() => (deleteOpen = true)}>{m.common_delete()}</Button>
				{/if}
			</div>
		</div>

		<div class="mb-6 rounded-[var(--radius)] border border-border bg-bg-panel p-4">
			{#key model.version}
				<LineageGraph {workspaceId} node={`model:${model.id}`} direction="down" />
			{/key}
		</div>

		{#if canEdit}
			{#key editorKey}
				<ModelEditor {model} onsaved={load} />
			{/key}
		{:else}
			<CodeBlock
				code={JSON.stringify(model.definition, null, 2)}
				language="json"
				label={m.models_definition()}
				maxHeight="640px"
			/>
		{/if}
	{/if}
</div>

<HistoryDrawer
	bind:open={historyOpen}
	kind="semantic_model"
	entityId={modelId}
	{workspaceId}
	canRestore={canEdit && model?.id === modelId}
	onrestored={load}
/>

<ConfirmDialog
	bind:open={deleteOpen}
	title={m.models_delete_title()}
	resourceName={model?.label ?? ''}
	confirmLabel={m.models_delete_confirm()}
	consequences={[m.models_delete_consequence_explores(), m.models_delete_consequence_trash()]}
	onconfirm={remove}
/>
