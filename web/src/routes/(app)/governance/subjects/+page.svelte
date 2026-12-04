<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { SvelteURLSearchParams } from 'svelte/reactivity';
	import { apiErrorMessage } from '$lib/api/errors';
	import AttributeFreshness from '$lib/governance/AttributeFreshness.svelte';
	import GuaranteeNotice from '$lib/governance/GuaranteeNotice.svelte';
	import PreviewEffect from '$lib/governance/PreviewEffect.svelte';
	import SubjectPicker from '$lib/governance/SubjectPicker.svelte';
	import {
		DataPolicyError,
		listCatalogPolicies,
		listManageableCatalogs,
		policyDialect,
		previewPolicies,
		type DataPolicyPreview,
		type DataPolicySubject
	} from '$lib/governance/api';
	import {
		emptyDirectory,
		loadDirectory,
		subjectLabel,
		type Directory
	} from '$lib/governance/directory';
	import { subjectFromKey, subjectKey } from '$lib/governance/policies';
	import { m } from '$lib/paraglide/messages';
	import Badge from '$lib/ui/Badge.svelte';
	import EmptyState from '$lib/ui/EmptyState.svelte';
	import ErrorState from '$lib/ui/ErrorState.svelte';
	import Skeleton from '$lib/ui/Skeleton.svelte';
	import Checkbox from '$lib/ui/Checkbox.svelte';

	type ManagedCatalog = {
		id: string;
		name: string;
		/** The enforcing engine's CodeMirror base, for the policy SQL. */
		dialect: string | null;
	};
	type CatalogPreview = { catalog: ManagedCatalog; preview: DataPolicyPreview };

	let directory = $state.raw<Directory>(emptyDirectory);
	let catalogs = $state.raw<ManagedCatalog[]>([]);
	let enabled = $state(true);
	let subject = $state.raw<DataPolicySubject | null>(
		subjectFromKey(page.url.searchParams.get('subject') ?? '')
	);
	// Identity-provider groups are not read for a person: the manager chooses which
	// of the groups the policies name to treat the subject as a member of (ADR 0031).
	let assumed = $state.raw<string[]>([]);
	let previews = $state.raw<CatalogPreview[]>([]);
	let previewing = $state(false);
	let previewError = $state('');
	let loading = $state(true);
	let error = $state('');
	// Each preview takes a number: one for an earlier subject, finishing late,
	// does not replace the current one.
	let previewRequest = 0;

	// The groups to offer, kept from the last preview of this subject so the
	// controls stay (with their focus) while it refreshes or after it fails.
	let groupChoices = $state.raw<string[]>([]);
	const teamsHidden = $derived(previews.some((p) => p.preview.identity.missing.includes('teams')));
	const nothingApplies = $derived(
		previews.every(
			(p) =>
				p.preview.draft.tables.length === 0 &&
				p.preview.draft.excluded.length === 0 &&
				(p.preview.published?.tables.length ?? 0) === 0
		)
	);

	async function load() {
		loading = true;
		error = '';
		try {
			const [managed, dir] = await Promise.all([listManageableCatalogs(), loadDirectory()]);
			directory = dir;
			const lists = await Promise.all(
				managed.map((c) => Promise.all([listCatalogPolicies(c.id ?? ''), policyDialect(c)]))
			);
			enabled = lists.every(([l]) => l.enabled);
			catalogs = managed.map((c, i) => ({
				id: c.id ?? '',
				name: c.name ?? c.id ?? '',
				dialect: lists[i][1]
			}));
		} catch (e) {
			error = apiErrorMessage(e instanceof DataPolicyError ? e.body : e);
		} finally {
			loading = false;
		}
		if (!error) await preview();
	}

	// What each managed catalog's policies do for the subject, draft and published,
	// computed on the server from the policies alone: no data is read.
	async function preview() {
		const request = ++previewRequest;
		previews = [];
		previewError = '';
		previewing = false;
		const chosen = subject;
		if (!chosen || !enabled) return;
		previewing = true;
		try {
			const found = await Promise.all(
				catalogs.map(async (catalog) => ({
					catalog,
					preview: await previewPolicies(catalog.id, chosen, assumed)
				}))
			);
			if (request !== previewRequest) return;
			previews = found;
			groupChoices =
				chosen.group === undefined
					? [...new Set(found.flatMap((p) => p.preview.referenced_groups))].sort()
					: [];
		} catch (e) {
			if (request !== previewRequest) return;
			previewError = apiErrorMessage(e instanceof DataPolicyError ? e.body : e);
		} finally {
			if (request === previewRequest) previewing = false;
		}
	}

	function choose(next: DataPolicySubject) {
		subject = next;
		assumed = [];
		groupChoices = [];
		const params = new SvelteURLSearchParams(page.url.searchParams);
		params.set('subject', subjectKey(next));
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(`${page.url.pathname}?${params}`, {
			replaceState: true,
			keepFocus: true,
			noScroll: true
		});
		void preview();
	}

	function toggleGroup(group: string, on: boolean) {
		assumed = on ? [...assumed, group].sort() : assumed.filter((g) => g !== group);
		void preview();
	}

	function sameEffect(entry: DataPolicyPreview): boolean {
		return JSON.stringify(entry.draft.tables) === JSON.stringify(entry.published?.tables ?? []);
	}

	onMount(load);
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="mb-4">
		<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.governance_by_subject_title()}</h1>
		<p class="mt-1 text-[13px] text-slate-600 dark:text-slate-300">
			{m.governance_by_subject_description()}
		</p>
	</div>

	<div class="mb-4"><GuaranteeNotice /></div>

	{#if loading}
		<div class="flex flex-col gap-2" role="status" aria-label={m.governance_loading()}>
			{#each [0, 1, 2] as item (item)}
				<Skeleton class="h-12 w-full" />
			{/each}
		</div>
	{:else if error}
		<ErrorState title={m.governance_could_not_load_policies()} message={error} onretry={load} />
	{:else if !enabled}
		<EmptyState
			title={m.governance_disabled_title()}
			description={m.governance_disabled_description()}
		/>
	{:else if catalogs.length === 0}
		<EmptyState
			title={m.governance_no_catalogs_title()}
			description={m.governance_no_catalogs_description()}
		/>
	{:else}
		<div class="mb-4 rounded-lg border border-border bg-bg-panel p-3">
			<SubjectPicker
				{directory}
				legend={m.governance_choose_subject()}
				addLabel={m.governance_show_subject()}
				onadd={choose}
			/>
			{#if subject?.group !== undefined}
				<p class="mt-2 text-[12px] text-text-muted">{m.governance_group_note()}</p>
			{:else if subject?.user}
				<p class="mt-2 text-[12px] text-text-muted">{m.governance_user_note()}</p>
			{/if}
			{#if groupChoices.length > 0}
				<fieldset class="mt-3">
					<legend class="text-[12px] font-medium">{m.governance_preview_groups_legend()}</legend>
					<p class="mb-1 text-[12px] text-text-muted">{m.governance_preview_groups_note()}</p>
					<div class="flex flex-wrap gap-x-4 gap-y-1">
						{#each groupChoices as group (group)}
							<Checkbox
								label={group}
								checked={assumed.includes(group)}
								onchange={(event) =>
									toggleGroup(group, (event.currentTarget as HTMLInputElement).checked)}
							/>
						{/each}
					</div>
				</fieldset>
			{/if}
		</div>

		{#if !subject}
			<EmptyState
				title={m.governance_choose_subject()}
				description={m.governance_choose_subject_description()}
			/>
		{:else}
			<h2 class="mb-2 text-[15px] font-semibold">
				{m.governance_effects_for({ name: subjectLabel(subject, directory) })}
			</h2>
			<p class="mb-3 text-[12px] text-text-muted">{m.governance_effects_draft_note()}</p>
			{#if teamsHidden}
				<p class="mb-3 text-[12px] text-text-muted" role="status">
					{m.governance_preview_teams_hidden()}
				</p>
			{/if}
			{#if previewing}
				<div class="flex flex-col gap-2" role="status" aria-label={m.governance_loading()}>
					{#each [0, 1] as item (item)}
						<Skeleton class="h-12 w-full" />
					{/each}
				</div>
			{:else if previewError}
				<ErrorState
					title={m.governance_preview_failed()}
					message={previewError}
					onretry={preview}
				/>
			{:else if nothingApplies}
				<EmptyState
					title={m.governance_nothing_applies_title()}
					description={m.governance_nothing_applies_description()}
				/>
			{:else}
				<div class="flex flex-col gap-4">
					{#each previews as entry (entry.catalog.id)}
						{#if entry.preview.draft.tables.length > 0 || (entry.preview.published?.tables.length ?? 0) > 0 || entry.preview.draft.excluded.length > 0}
							<section
								aria-label={entry.catalog.name}
								class="rounded-lg border border-border bg-bg-panel"
							>
								<h3
									class="flex items-center gap-2 border-b border-border px-3 py-2 text-[13px] font-semibold"
								>
									{entry.catalog.name}
									{#if entry.preview.published}
										<Badge tone={sameEffect(entry.preview) ? 'neutral' : 'warning'}>
											{sameEffect(entry.preview)
												? m.governance_preview_matches()
												: m.governance_preview_differs()}
										</Badge>
									{/if}
								</h3>
								<section
									aria-label={m.governance_preview_draft_of({ catalog: entry.catalog.name })}
								>
									<h4 class="px-3 pt-2 text-[12px] font-semibold">
										{m.governance_preview_draft()}
									</h4>
									{#if entry.preview.draft.excluded.length > 0}
										<p class="px-3 pt-1 text-[12px] text-text-muted" role="status">
											{m.governance_preview_excluded({
												names: entry.preview.draft.excluded.join(', ')
											})}
										</p>
									{/if}
									<PreviewEffect effect={entry.preview.draft} dialect={entry.catalog.dialect} />
								</section>
								<section
									aria-label={m.governance_preview_published_of({ catalog: entry.catalog.name })}
									class="border-t border-border"
								>
									<h4 class="px-3 pt-2 text-[12px] font-semibold">
										{m.governance_preview_published()}
									</h4>
									{#if entry.preview.published}
										<PreviewEffect
											effect={entry.preview.published}
											dialect={entry.catalog.dialect}
										/>
									{:else}
										<p class="px-3 py-2 text-[12px] text-text-muted">
											{m.governance_preview_published_none()}
										</p>
									{/if}
								</section>
							</section>
						{/if}
					{/each}
				</div>
			{/if}
		{/if}

		<div class="mt-4"><AttributeFreshness /></div>
	{/if}
</div>
