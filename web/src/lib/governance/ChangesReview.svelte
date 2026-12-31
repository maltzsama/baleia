<script lang="ts">
	// Loads and shows the changes a person is about to confirm (#1263). The
	// parent keeps `changes` and confirms only while it is set: the review
	// named in it is what the server checks.
	import { untrack } from 'svelte';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { createLatest } from '#lib/util/latest.js';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import { DataPolicyError, type DataPolicyChanges } from './api';
	import PolicyChanges from './PolicyChanges.svelte';
	import SharedWarehouseNotice from './SharedWarehouseNotice.svelte';
	import type { Directory } from './directory';

	let {
		load,
		directory,
		dialect = null,
		changes = $bindable(null),
		note = ''
	}: {
		/** Reads the changes; called once per mount, and again on retry. */
		load: () => Promise<DataPolicyChanges>;
		directory: Directory;
		dialect?: string | null;
		/** The changes on screen, or null while they load or failed. */
		changes?: DataPolicyChanges | null;
		/** Said above the changes, such as that they were refreshed. */
		note?: string;
	} = $props();

	const latest = createLatest();
	let loading = $state(true);
	let error = $state('');

	async function run() {
		const current = latest.begin();
		loading = true;
		error = '';
		changes = null;
		try {
			const next = await load();
			if (!current()) return;
			changes = next;
		} catch (e) {
			if (!current()) return;
			error = apiErrorMessage(
				e instanceof DataPolicyError ? e.body : e,
				m.governance_changes_failed()
			);
		} finally {
			if (current()) loading = false;
		}
	}

	$effect(() => {
		untrack(() => void run());
		return () => latest.cancel();
	});
</script>

<div class="flex flex-col gap-2">
	{#if note}
		<p
			class="rounded-md border border-amber-200 bg-amber-50 px-3 py-2 text-[12px] text-amber-800 dark:border-[#4d3600] dark:bg-[#241a06] dark:text-amber-300"
			role="status"
		>
			{note}
		</p>
	{/if}
	{#if loading}
		<div role="status" aria-label={m.governance_changes_loading()} class="flex flex-col gap-2">
			<Skeleton class="h-10 w-full" />
			<Skeleton class="h-10 w-full" />
		</div>
	{:else if error}
		<ErrorState title={m.governance_changes_failed()} message={error} onretry={() => void run()} />
	{:else if changes}
		<SharedWarehouseNotice pairs={changes.shared_warehouses} />
		<PolicyChanges {changes} {directory} {dialect} />
	{/if}
</div>
