<script lang="ts">
	// A published revision (#1263): who made it, what it holds, and what it
	// changes against another revision. Read only.
	import { untrack } from 'svelte';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { createLatest } from '#lib/util/latest.js';
	import Badge from '#lib/ui/Badge.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Select from '#lib/ui/Select.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import {
		compareRevisions,
		DataPolicyError,
		getRevision,
		type DataPolicyChanges,
		type DataPolicyRevision,
		type DataPolicyRevisionDetail
	} from './api';
	import type { Directory } from './directory';
	import { revisionReasonLabel } from './labels';
	import PolicyChanges from './PolicyChanges.svelte';
	import PolicySummary from './PolicySummary.svelte';
	import { policyTitle } from './publishedLabels';

	let {
		revision,
		revisions,
		directory,
		dialect = null,
		author
	}: {
		revision: DataPolicyRevision;
		/** The revisions the list holds, to compare with. */
		revisions: DataPolicyRevision[];
		directory: Directory;
		dialect?: string | null;
		/** Who made it, already worded (a name, or that it is unavailable). */
		author: string;
	} = $props();

	// The published revision is the default base; it is not offered against itself.
	const published = 'published';
	let against = $state('');
	const options = $derived([
		...(revision.published
			? []
			: [{ value: published, label: m.governance_revision_compare_published() }]),
		...revisions
			.filter((r) => r.id !== revision.id && !r.published)
			.map((r) => ({
				value: r.id,
				label: m.governance_revision_compare_revision({ number: String(r.number) })
			}))
	]);

	const detailRun = createLatest();
	let detail = $state.raw<DataPolicyRevisionDetail | null>(null);
	let detailLoading = $state(true);
	let detailError = $state('');

	async function loadDetail() {
		const current = detailRun.begin();
		detailLoading = true;
		detailError = '';
		detail = null;
		try {
			const next = await getRevision(revision.id);
			if (current()) detail = next;
		} catch (e) {
			if (current()) {
				detailError = apiErrorMessage(e instanceof DataPolicyError ? e.body : e);
			}
		} finally {
			if (current()) detailLoading = false;
		}
	}

	const compareRun = createLatest();
	let changes = $state.raw<DataPolicyChanges | null>(null);
	let compareLoading = $state(false);
	let compareError = $state('');

	async function loadCompare(base: string) {
		const current = compareRun.begin();
		changes = null;
		compareError = '';
		if (!base) {
			compareLoading = false;
			return;
		}
		compareLoading = true;
		try {
			const next = await compareRevisions(revision.id, base === published ? undefined : base);
			if (current()) changes = next;
		} catch (e) {
			if (current()) {
				compareError = apiErrorMessage(e instanceof DataPolicyError ? e.body : e);
			}
		} finally {
			if (current()) compareLoading = false;
		}
	}

	$effect(() => {
		void revision.id;
		untrack(() => void loadDetail());
		return () => detailRun.cancel();
	});

	$effect(() => {
		const base = against;
		const id = revision.id;
		untrack(() => void loadCompare(id ? base : ''));
		return () => compareRun.cancel();
	});
</script>

<div class="flex flex-col gap-5 text-[13px]">
	<dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-[12px]">
		<dt class="text-text-muted">{m.common_reason()}</dt>
		<dd class="flex items-center gap-2">
			{revisionReasonLabel(revision.reason)}
			{#if revision.published}<Badge tone="success">{m.governance_published_badge()}</Badge>{/if}
		</dd>
		<dt class="text-text-muted">{m.governance_revision_author()}</dt>
		<dd>{author}</dd>
		<dt class="text-text-muted">{m.governance_created()}</dt>
		<dd><RelativeTime at={revision.created_at} /></dd>
		<dt class="text-text-muted">{m.governance_lease()}</dt>
		<dd><RelativeTime at={revision.not_after} /></dd>
		<dt class="text-text-muted">{m.governance_digest()}</dt>
		<dd><code class="font-mono text-[11px]">{revision.digest.slice(0, 12)}</code></dd>
	</dl>

	<section aria-labelledby="revision-contents" class="flex flex-col gap-3">
		<h3 id="revision-contents" class="text-[13px] font-semibold">
			{m.governance_revision_contents()}
		</h3>
		{#if detailLoading}
			<div role="status" aria-label={m.governance_loading()} class="flex flex-col gap-2">
				<Skeleton class="h-12 w-full" />
				<Skeleton class="h-12 w-full" />
			</div>
		{:else if detailError}
			<ErrorState
				title={m.governance_could_not_load_revision()}
				message={detailError}
				onretry={() => void loadDetail()}
			/>
		{:else if detail}
			{#each detail.catalogs as catalog (catalog.catalog_id)}
				<div class="rounded-lg border border-border bg-bg-panel p-3">
					<h4 class="text-[12px] font-semibold">
						{catalog.catalog_name ?? m.governance_change_catalog_deleted()}
					</h4>
					{#if catalog.names.length > 0}
						<p class="mt-0.5 text-[11px] text-text-muted">{catalog.names.join(', ')}</p>
					{/if}
					<ul class="mt-2 flex flex-col gap-3">
						{#each catalog.policies as policy, index (`${policy.schema}.${policy.table}.${policy.kind}.${policy.column}.${policy.name}.${index}`)}
							<li>
								<p class="mb-1 text-[12px] font-medium">
									{policyTitle(policy)}
									{#if policy.column}
										<span class="font-normal text-text-muted">
											{m.governance_change_column({ column: policy.column })}
										</span>
									{/if}
								</p>
								<PolicySummary {policy} {directory} {dialect} />
							</li>
						{/each}
					</ul>
				</div>
			{:else}
				<p class="text-[12px] text-text-muted">{m.governance_revision_empty_catalog()}</p>
			{/each}
		{/if}
	</section>

	{#if options.length > 0}
		<section aria-labelledby="revision-compare" class="flex flex-col gap-3">
			<h3 id="revision-compare" class="text-[13px] font-semibold">
				{m.governance_revision_changes_title()}
			</h3>
			<Select
				label={m.governance_revision_compare_with()}
				bind:value={against}
				{options}
				placeholder={m.governance_revision_compare_with()}
			/>
			{#if compareLoading}
				<div role="status" aria-label={m.governance_changes_loading()}>
					<Skeleton class="h-12 w-full" />
				</div>
			{:else if compareError}
				<ErrorState
					title={m.governance_changes_failed()}
					message={compareError}
					onretry={() => void loadCompare(against)}
				/>
			{:else if changes}
				<PolicyChanges {changes} {directory} {dialect} />
			{/if}
		</section>
	{/if}
</div>
