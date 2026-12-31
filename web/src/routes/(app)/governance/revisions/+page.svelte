<script lang="ts">
	import EyeIcon from '@lucide/svelte/icons/eye';
	import RotateCcwIcon from '@lucide/svelte/icons/rotate-ccw';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { canGlobal } from '#lib/authz/can.js';
	import { resolveNames, noNames, type Names } from '#lib/audit/names.js';
	import ChangesReview from '#lib/governance/ChangesReview.svelte';
	import EngineStates from '#lib/governance/EngineStates.svelte';
	import RevisionDetail from '#lib/governance/RevisionDetail.svelte';
	import { emptyDirectory, loadDirectory, type Directory } from '#lib/governance/directory.js';
	import {
		DataPolicyError,
		getStatus,
		listRevisions,
		previewRollback,
		rollbackRevision,
		type DataPolicyChanges,
		type DataPolicyProblem,
		type DataPolicyRevision,
		type DataPolicyStatus
	} from '#lib/governance/api.js';
	import { problemLabel, revisionReasonLabel } from '#lib/governance/labels.js';
	import { m } from '#lib/paraglide/messages.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Drawer from '#lib/ui/Drawer.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import { toasts } from '#lib/ui/toasts.svelte.js';

	let status = $state.raw<DataPolicyStatus | null>(null);
	let revisions = $state.raw<DataPolicyRevision[]>([]);
	let loading = $state(true);
	let error = $state('');
	let target = $state.raw<DataPolicyRevision | null>(null);
	let rollbackOpen = $state(false);
	let problems = $state.raw<DataPolicyProblem[]>([]);
	// The people and teams policies name, and who made each revision.
	let directory = $state.raw<Directory>(emptyDirectory);
	let names = $state.raw<Names>(noNames());
	let viewing = $state.raw<DataPolicyRevision | null>(null);
	let viewOpen = $state(false);
	// The changes a rollback would make, which the rollback names (#1263).
	let rollbackChanges = $state.raw<DataPolicyChanges | null>(null);
	let rollbackKey = $state(0);
	let rollbackNote = $state('');

	// Revisions and engine state are a global admin's (FD9).
	const known = $derived(authStore.user !== null);
	const allowed = $derived(canGlobal(authStore.user, 'manage_data_policies'));

	async function load() {
		loading = true;
		error = '';
		try {
			[status, revisions] = await Promise.all([getStatus(), listRevisions()]);
			// Names are a courtesy: without them the ids are shown.
			const [dir, resolved] = await Promise.all([
				loadDirectory().catch(() => emptyDirectory),
				resolveNames({ users: revisions.map((r) => r.created_by) }).catch(() => noNames())
			]);
			directory = dir;
			names = resolved;
		} catch (e) {
			error = apiErrorMessage(e instanceof DataPolicyError ? e.body : e);
		} finally {
			loading = false;
		}
	}

	function askRollback(revision: DataPolicyRevision) {
		target = revision;
		problems = [];
		rollbackNote = '';
		rollbackChanges = null;
		rollbackOpen = true;
	}

	function view(revision: DataPolicyRevision) {
		viewing = revision;
		viewOpen = true;
	}

	// Who made a revision: a name, that it is unavailable, or Baleia itself
	// (re-issues and subject updates have no author).
	function authorOf(revision: DataPolicyRevision): string {
		if (!revision.created_by) return m.governance_revision_author_system();
		return (
			names.users[revision.created_by] ??
			directory.users.find((user) => user.id === revision.created_by)?.name ??
			m.governance_revision_author_unavailable()
		);
	}

	async function confirmRollback() {
		const review = rollbackChanges?.review;
		if (!target || review === undefined) return;
		try {
			const revision = await rollbackRevision(target.id, review);
			toasts.success(m.governance_rolled_back({ number: String(revision.number) }));
		} catch (e) {
			if (e instanceof DataPolicyError) {
				problems = e.problems;
				// What is published is not what was read: read it again first.
				if (e.code === 'concurrent_change') {
					rollbackNote = m.governance_changes_stale();
					rollbackKey++;
				}
				throw e.body;
			}
			throw e;
		}
		await load();
	}

	// /auth/me may arrive after the page mounts: load once the caller is
	// known to be allowed.
	let started = false;
	$effect(() => {
		if (allowed && !started) {
			started = true;
			void load();
		}
	});
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4">
		<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.governance_revisions_title()}</h1>
		<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
			{m.governance_revisions_description()}
		</p>
	</div>

	{#if !known || (allowed && loading)}
		<div class="flex flex-col gap-2" role="status" aria-label={m.governance_loading()}>
			{#each [0, 1, 2] as item (item)}
				<Skeleton class="h-12 w-full" />
			{/each}
		</div>
	{:else if !allowed}
		<EmptyState
			title={m.governance_revisions_admin_only_title()}
			description={m.governance_revisions_admin_only_description()}
		/>
	{:else if error}
		<ErrorState title={m.governance_could_not_load_revisions()} message={error} onretry={load} />
	{:else if status && !status.enabled}
		<EmptyState
			title={m.governance_disabled_title()}
			description={m.governance_disabled_description()}
		/>
	{:else}
		{#if status}
			<div class="mb-4 flex flex-col gap-3">
				<EngineStates {status} />
				{#if status.expected_policy_digest}
					<p class="text-[12px] text-text-muted">
						{m.governance_expected_digest()}
						<code class="font-mono text-[11px]">{status.expected_policy_digest}</code>
					</p>
				{/if}
			</div>
		{/if}

		{#if problems.length > 0}
			<section
				aria-labelledby="governance-rollback-problems"
				class="mb-4 rounded-lg border border-red-300 bg-red-50 p-3 text-[12px] text-red-800 dark:border-red-800 dark:bg-red-950 dark:text-red-200"
			>
				<h2 id="governance-rollback-problems" class="mb-1 text-[13px] font-semibold">
					{m.governance_rollback_refused()}
				</h2>
				<ul class="list-disc pl-5">
					{#each problems as problem, index (`${problem.code}-${problem.policy_id}-${problem.detail}-${index}`)}
						<li>{problemLabel(problem)}</li>
					{/each}
				</ul>
			</section>
		{/if}

		{#if revisions.length === 0}
			<EmptyState
				title={m.governance_no_revisions_title()}
				description={m.governance_no_revisions_description()}
			/>
		{:else}
			<div class="overflow-x-auto rounded-lg border border-border bg-bg-panel">
				<table class="w-full text-left text-[12px]">
					<caption class="sr-only">{m.governance_revisions_title()}</caption>
					<thead class="text-[10px] uppercase tracking-wide text-text-muted">
						<tr>
							<th class="px-3 py-2">{m.governance_revision()}</th>
							<th class="px-3 py-2">{m.common_reason()}</th>
							<th class="px-3 py-2">{m.governance_revision_author()}</th>
							<th class="px-3 py-2">{m.governance_created()}</th>
							<th class="px-3 py-2">{m.governance_lease()}</th>
							<th class="px-3 py-2">{m.governance_digest()}</th>
							<th class="px-3 py-2"><span class="sr-only">{m.common_action()}</span></th>
						</tr>
					</thead>
					<tbody>
						{#each revisions as revision (revision.id)}
							<tr class="border-t border-border/60">
								<td class="px-3 py-2">
									<span class="font-medium">#{revision.number}</span>
									{#if revision.published}
										<Badge tone="success">{m.governance_published_badge()}</Badge>
									{/if}
								</td>
								<td class="px-3 py-2">{revisionReasonLabel(revision.reason)}</td>
								<td class="px-3 py-2">{authorOf(revision)}</td>
								<td class="px-3 py-2"><RelativeTime at={revision.created_at} /></td>
								<td class="px-3 py-2"><RelativeTime at={revision.not_after} /></td>
								<td class="px-3 py-2">
									<code class="font-mono text-[11px]">{revision.digest.slice(0, 12)}</code>
								</td>
								<td class="px-3 py-2">
									<div class="flex justify-end gap-2">
										<Button
											size="sm"
											ariaLabel={m.governance_revision_view({ number: String(revision.number) })}
											onclick={() => view(revision)}
										>
											<EyeIcon class="h-3.5 w-3.5" aria-hidden="true" />
											{m.governance_revision_view_button()}
										</Button>
										{#if !revision.published && status?.mode !== 'external'}
											<Button
												size="sm"
												ariaLabel={m.governance_rollback_to({ number: String(revision.number) })}
												onclick={() => askRollback(revision)}
											>
												<RotateCcwIcon class="h-3.5 w-3.5" aria-hidden="true" />
												{m.governance_rollback()}
											</Button>
										{/if}
									</div>
								</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/if}
	{/if}
</div>

{#if target}
	<ConfirmDialog
		bind:open={rollbackOpen}
		title={m.governance_rollback_to({ number: String(target.number) })}
		titleNamesResource
		resourceName={`#${target.number}`}
		confirmLabel={m.governance_rollback()}
		size="lg"
		blocked={rollbackChanges === null}
		details={rollbackDetails}
		consequences={[
			m.governance_rollback_consequence_every_catalog(),
			m.governance_rollback_consequence_subjects(),
			m.governance_rollback_consequence_drafts()
		]}
		onconfirm={confirmRollback}
	/>
{/if}

{#snippet rollbackDetails()}
	{#if rollbackOpen && target}
		{@const revisionId = target.id}
		<section aria-labelledby="governance-rollback-changes" class="flex flex-col gap-2">
			<h3 id="governance-rollback-changes" class="text-[13px] font-semibold">
				{m.governance_rollback_review_title()}
			</h3>
			{#key `${revisionId}-${rollbackKey}`}
				<ChangesReview
					load={() => previewRollback(revisionId)}
					{directory}
					note={rollbackNote}
					bind:changes={rollbackChanges}
				/>
			{/key}
		</section>
	{/if}
{/snippet}

{#if viewing}
	<Drawer
		bind:open={viewOpen}
		size="lg"
		title={m.governance_revision_content_title({ number: String(viewing.number) })}
	>
		{#key viewing.id}
			<RevisionDetail revision={viewing} {revisions} {directory} author={authorOf(viewing)} />
		{/key}
	</Drawer>
{/if}
