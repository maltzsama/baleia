<script lang="ts">
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import type { components } from '#lib/api/schema.js';
	import { apiErrorMessage, client } from '#lib/api/client.js';
	import { fieldErrorMessage, type ApiErrorBody } from '#lib/api/errors.js';
	import Button from '#lib/ui/Button.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import { toasts } from '#lib/ui/toasts.svelte.js';

	type Settings = components['schemas']['MonitoringSettings'];

	let settings = $state<Settings | null>(null);
	let cluster = $state('');
	let query = $state('');
	let loading = $state(true);
	let saving = $state(false);
	let error = $state('');
	let saveError = $state('');
	// What the server refused on each field; cleared as soon as the value changes.
	let serverErrors = $state<Record<string, string>>({});

	function adopt(next: Settings) {
		settings = next;
		cluster = String(next.cluster_poll_seconds);
		query = String(next.query_poll_seconds);
		serverErrors = {};
	}

	async function load() {
		loading = true;
		error = '';
		try {
			const { data, error: err } = await client.GET('/admin/monitoring-settings');
			if (err || !data) {
				error = apiErrorMessage(err, m.settings_monitoring_load_failed());
				return;
			}
			adopt(data);
		} catch {
			error = m.settings_monitoring_load_failed();
		} finally {
			loading = false;
		}
	}

	onMount(load);

	// The bounds come from the server, so the page never carries its own copy. A
	// number input binds a number (null when cleared), whatever the state was
	// seeded with, so the value is read as text first.
	function rangeError(value: unknown): string {
		if (!settings) return '';
		const text = String(value ?? '').trim();
		const n = Number(text);
		if (
			text !== '' &&
			Number.isInteger(n) &&
			n >= settings.min_seconds &&
			n <= settings.max_seconds
		)
			return '';
		return m.settings_monitoring_range_error({
			min: settings.min_seconds,
			max: settings.max_seconds
		});
	}

	const clusterError = $derived(serverErrors['cluster_poll_seconds'] ?? rangeError(cluster));
	const queryError = $derived(serverErrors['query_poll_seconds'] ?? rangeError(query));
	const dirty = $derived(
		!!settings &&
			(Number(cluster) !== settings.cluster_poll_seconds ||
				Number(query) !== settings.query_poll_seconds)
	);
	const range = $derived(
		settings
			? m.settings_monitoring_range({
					min: settings.min_seconds,
					max: settings.max_seconds,
					default: settings.default_seconds
				})
			: ''
	);

	async function save() {
		if (clusterError || queryError) return;
		saving = true;
		saveError = '';
		try {
			const { data, error: err } = await client.PUT('/admin/monitoring-settings', {
				body: { cluster_poll_seconds: Number(cluster), query_poll_seconds: Number(query) }
			});
			if (err || !data) {
				const fields = (err as ApiErrorBody | undefined)?.fields ?? [];
				const byField: Record<string, string> = {};
				for (const f of fields) {
					const text = fieldErrorMessage(f);
					if (text) byField[f.field] = text;
				}
				serverErrors = byField;
				if (Object.keys(byField).length === 0) {
					saveError = apiErrorMessage(err, m.settings_monitoring_save_failed());
				}
				return;
			}
			adopt(data);
			toasts.success(m.settings_monitoring_saved_toast());
		} catch (e) {
			saveError = apiErrorMessage(e, m.settings_monitoring_save_failed());
		} finally {
			saving = false;
		}
	}
</script>

<div class="flex-1 overflow-y-auto p-7">
	<div class="max-w-3xl">
		<h1 class="text-xl font-semibold tracking-[-0.3px]">{m.settings_monitoring_title()}</h1>
		<p class="mt-1 text-[13px] text-text-muted">{m.settings_monitoring_description()}</p>

		{#if loading && !settings}
			<div class="mt-6 flex flex-col gap-3">
				<Skeleton height="6rem" />
				<Skeleton height="6rem" />
			</div>
		{:else if error}
			<div class="mt-6">
				<ErrorState title={m.settings_monitoring_load_failed()} message={error} onretry={load} />
			</div>
		{:else if settings}
			<form
				class="mt-5 flex flex-col gap-4"
				onsubmit={(event) => {
					event.preventDefault();
					void save();
				}}
			>
				<section class="rounded-lg border border-border bg-bg-panel p-4">
					<div class="grid gap-4 sm:grid-cols-2">
						<div>
							<Input
								label={m.settings_monitoring_cluster_label()}
								type="number"
								bind:value={cluster}
								disabled={saving}
								error={clusterError}
								hint={range}
								oninput={() => delete serverErrors['cluster_poll_seconds']}
							/>
							<p class="mt-1.5 text-[12px] leading-[1.55] text-text-muted">
								{m.settings_monitoring_cluster_hint()}
							</p>
						</div>
						<div>
							<Input
								label={m.settings_monitoring_query_label()}
								type="number"
								bind:value={query}
								disabled={saving}
								error={queryError}
								hint={range}
								oninput={() => delete serverErrors['query_poll_seconds']}
							/>
							<p class="mt-1.5 text-[12px] leading-[1.55] text-text-muted">
								{m.settings_monitoring_query_hint()}
							</p>
						</div>
					</div>
				</section>

				{#if saveError}
					<p
						class="rounded-md border border-danger/40 bg-danger/5 px-3 py-2 text-[12px] text-danger"
						role="alert"
					>
						{saveError}
					</p>
				{/if}

				<div class="flex flex-wrap items-center gap-3">
					<Button
						variant="primary"
						type="submit"
						loading={saving}
						disabled={!dirty || !!clusterError || !!queryError}
					>
						{m.settings_monitoring_save()}
					</Button>
					<span class="text-[12px] text-text-muted">
						{#if settings.updated_at}
							{m.settings_monitoring_last_saved()}: <RelativeTime at={settings.updated_at} />
						{:else}
							{m.settings_monitoring_never_saved()}
						{/if}
					</span>
				</div>
			</form>
		{/if}
	</div>
</div>
