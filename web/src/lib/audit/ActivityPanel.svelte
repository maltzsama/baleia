<script lang="ts">
	import { outcomeLabel } from '#lib/i18n/enumLabel.js';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { m } from '#lib/paraglide/messages.js';
	import { resolve } from '$app/paths';
	import { createLatest } from '#lib/util/latest.js';
	import Badge from '#lib/ui/Badge.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import { listAuditEvents, resolveAudit, type AuditEvent } from './client';

	let {
		resourceType,
		resourceId,
		limit = 50,
		title = m.audit_activitypanel_activity()
	}: {
		resourceType: string;
		resourceId: string;
		limit?: number;
		title?: string;
	} = $props();

	let events = $state<AuditEvent[]>([]);
	let actors = $state<Record<string, string>>({});
	let loading = $state(true);
	let error = $state('');

	const viewAll = $derived(
		`${resolve('settings/audit')}?resource_type=${encodeURIComponent(resourceType)}&resource_id=${encodeURIComponent(resourceId)}`
	);

	// The same panel is reused when its resource changes: only the answer for
	// the resource on screen is kept.
	const latest = createLatest();

	async function load() {
		const current = latest.begin();
		loading = true;
		error = '';
		events = [];
		actors = {};
		try {
			const page = await listAuditEvents({ resourceType, resourceId, limit });
			if (!current()) return;
			events = page.items;
			void nameActors(page.items, current);
		} catch (e) {
			if (current()) error = apiErrorMessage(e);
		} finally {
			if (current()) loading = false;
		}
	}

	// Names are a convenience: where they cannot be resolved the id stays.
	async function nameActors(items: AuditEvent[], current: () => boolean) {
		const users = [
			...new Set(items.map((item) => item.actor_id).filter((id): id is string => !!id))
		];
		if (users.length === 0) return;
		try {
			const resolved = await resolveAudit({ users });
			if (!current()) return;
			actors = Object.fromEntries(
				Object.entries(resolved.users ?? {}).map(([id, user]) => [id, user.name])
			);
		} catch {
			// The ids are already shown.
		}
	}

	function actorOf(event: AuditEvent): string {
		return (event.actor_id && actors[event.actor_id]) || event.actor_id || event.actor_kind;
	}

	$effect(() => {
		void resourceType;
		void resourceId;
		void limit;
		void load();
	});
</script>

{#if loading}
	<div
		class="flex flex-col gap-2"
		role="status"
		aria-label={m.audit_activitypanel_loading({ title })}
	>
		<Skeleton class="h-5 w-2/3" />
		<Skeleton class="h-5 w-3/4" />
	</div>
{:else if error}
	<ErrorState
		title={m.audit_activitypanel_could_not_load({ title })}
		message={error}
		onretry={load}
	/>
{:else}
	<section class="rounded-lg border border-border bg-bg-panel p-4" aria-label={title}>
		<div class="flex items-center justify-between">
			<h2 class="text-[13px] font-semibold">{title}</h2>
			<!-- eslint-disable-next-line svelte/no-navigation-without-resolve -- the query string is built from the resource -->
			<a class="text-[11px] font-semibold text-primary hover:underline" href={viewAll}>
				{m.audit_activitypanel_view_all()}
			</a>
		</div>
		{#if events.length === 0}
			<p class="mt-2 text-[12px] text-text-muted">{m.audit_activitypanel_empty()}</p>
		{:else}
			<ul class="mt-2 flex flex-col gap-1.5 text-[11px]">
				{#each events as event (event.id)}
					<li class="flex flex-wrap items-center gap-1.5">
						<Badge
							tone={event.outcome === 'allowed'
								? 'success'
								: event.outcome === 'denied'
									? 'danger'
									: 'warning'}
						>
							{outcomeLabel(event.outcome)}
						</Badge>
						<span class="font-mono">{event.action}</span>
						<span class="text-slate-600 dark:text-slate-300">
							{m.audit_activitypanel_by({ actor: actorOf(event) })}
						</span>
						<span class="ml-auto text-slate-600 dark:text-slate-300">
							<RelativeTime at={event.occurred_at} />
						</span>
					</li>
				{/each}
			</ul>
		{/if}
	</section>
{/if}
