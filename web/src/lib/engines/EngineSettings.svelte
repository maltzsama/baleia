<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { apiErrorMessage } from '#lib/api/errors.js';
	import { can, canGlobal } from '#lib/authz/can.js';
	import { updateEngine, EngineAdminError, type Engine } from '#lib/engines/admin.js';
	import {
		parseThreshold,
		splitBytes,
		THRESHOLD_UNITS,
		type ThresholdUnit
	} from '#lib/engines/costThreshold.js';
	import { getStatus, type DataPolicyStatus } from '#lib/governance/api.js';
	import { healthReasonLabel } from '#lib/governance/labels.js';
	import { m } from '#lib/paraglide/messages.js';
	import { authStore } from '#lib/stores/auth.svelte.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import Checkbox from '#lib/ui/Checkbox.svelte';
	import Input from '#lib/ui/Input.svelte';
	import Select from '#lib/ui/Select.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import RelativeTime from '#lib/ui/patterns/RelativeTime.svelte';
	import { toasts } from '#lib/ui/toasts.svelte.js';
	import { createLatest } from '#lib/util/latest.js';

	// The engine's own settings (#1258): whether it enforces data policies, and
	// cost routing. Both follow the engine's allowed actions: without `update` the
	// values are shown and cannot be changed.
	let { engine, onupdated }: { engine: Engine; onupdated: (engine: Engine) => void } = $props();

	const mayUpdate = $derived(can(engine, 'update'));
	const unitOptions = THRESHOLD_UNITS.map((u) => ({ value: u.id, label: u.id }));

	// --- Data policies -------------------------------------------------------
	let confirmOpen = $state(false);
	// What the confirmation will set, fixed when it opens so the dialog does not
	// flip if the engine is refreshed under it.
	let turningOn = $state(true);

	// The engine's reported state is the governance status, read by whoever may
	// manage data policies; for anyone else the state is not shown, not guessed.
	const mayReadStatus = $derived(canGlobal(authStore.user, 'manage_data_policies'));
	let status = $state<DataPolicyStatus | null>(null);
	let statusFailed = $state(false);
	const statusLatest = createLatest();
	const reported = $derived(status?.engines.find((e) => e.engine_id === engine.id) ?? null);

	$effect(() => {
		// Read again when the engine changes (another engine, or its flag).
		void engine.id;
		void engine.data_policies;
		if (!mayReadStatus) return;
		untrack(() => void loadStatus());
	});
	onDestroy(() => statusLatest.cancel());

	async function loadStatus() {
		const current = statusLatest.begin();
		statusFailed = false;
		try {
			const next = await getStatus();
			if (current()) status = next;
		} catch {
			if (!current()) return;
			status = null;
			statusFailed = true;
		}
	}

	function askDataPolicies() {
		turningOn = !engine.data_policies;
		confirmOpen = true;
	}

	async function applyDataPolicies() {
		try {
			const updated = await updateEngine(engine.id, { data_policies: turningOn });
			onupdated(updated);
			toasts.success(m.engine_settings_dp_saved());
		} catch (e) {
			// The refusal is explained for this engine, not with the catalog wording.
			if (e instanceof EngineAdminError && e.code === 'data_policies_unenforced') {
				throw new Error(m.engine_settings_dp_unenforced_refused(), { cause: e });
			}
			throw e;
		}
	}

	// --- Cost routing ----------------------------------------------------------
	const initial = (e: Engine) =>
		e.cost_threshold_bytes == null
			? { value: '', unit: 'GiB' as ThresholdUnit }
			: splitBytes(e.cost_threshold_bytes);

	let costEnabled = $state(untrack(() => engine.cost_routing_enabled ?? false));
	let thresholdText = $state(untrack(() => initial(engine).value));
	let unit = $state<ThresholdUnit>(untrack(() => initial(engine).unit));
	let thresholdError = $state('');
	let saving = $state(false);
	let saveError = $state('');

	// The form follows the engine it was given: another engine, or the saved one
	// after a save. Typing alone does not reset it.
	let formFor = untrack(
		() => `${engine.id}:${engine.cost_routing_enabled}:${engine.cost_threshold_bytes}`
	);
	$effect(() => {
		const key = `${engine.id}:${engine.cost_routing_enabled}:${engine.cost_threshold_bytes}`;
		if (key === formFor) return;
		formFor = key;
		untrack(() => {
			const next = initial(engine);
			costEnabled = engine.cost_routing_enabled ?? false;
			thresholdText = next.value;
			unit = next.unit;
			thresholdError = '';
			saveError = '';
		});
	});

	const noThreshold = $derived(thresholdText.trim() === '');
	const dirty = $derived.by(() => {
		if (costEnabled !== (engine.cost_routing_enabled ?? false)) return true;
		const stored = engine.cost_threshold_bytes ?? null;
		if (noThreshold) return stored !== null;
		const parsed = parseThreshold(thresholdText, unit);
		// An entry that is not valid yet counts as a change: Save then says why not.
		return !parsed.ok || parsed.bytes !== stored;
	});

	const reasonMessages = {
		invalid: () => m.engine_settings_cost_error_invalid(),
		fraction: () => m.engine_settings_cost_error_fraction(),
		too_large: () => m.engine_settings_cost_error_too_large()
	};

	async function saveCost() {
		if (saving || !mayUpdate) return;
		thresholdError = '';
		saveError = '';
		const body: Parameters<typeof updateEngine>[1] = { cost_routing_enabled: costEnabled };
		if (noThreshold) {
			// Clearing is its own field: null is not how the API says "no threshold".
			if (engine.cost_threshold_bytes != null) body.clear_cost_threshold = true;
		} else {
			const parsed = parseThreshold(thresholdText, unit);
			if (!parsed.ok) {
				thresholdError = reasonMessages[parsed.reason]();
				return;
			}
			body.cost_threshold_bytes = parsed.bytes;
		}
		const forEngine = engine.id;
		saving = true;
		try {
			const updated = await updateEngine(forEngine, body);
			// An answer for an engine that is no longer on screen is dropped.
			if (forEngine !== engine.id) return;
			onupdated(updated);
			toasts.success(m.engine_settings_cost_saved());
		} catch (e) {
			if (forEngine === engine.id) saveError = apiErrorMessage(e);
		} finally {
			saving = false;
		}
	}
</script>

<div class="flex flex-col gap-4">
	{#if !mayUpdate}
		<p class="text-[12px] text-text-muted" role="status">{m.engine_settings_view_only()}</p>
	{/if}

	<section class="rounded-md border border-border p-4" aria-labelledby="engine-dp-title">
		<h3 id="engine-dp-title" class="mb-2 text-sm font-semibold">{m.engine_settings_dp_title()}</h3>
		<p class="mb-2 text-[13px]">
			<Badge tone={engine.data_policies ? 'success' : 'neutral'}>
				{engine.data_policies ? m.engine_settings_dp_on() : m.engine_settings_dp_off()}
			</Badge>
		</p>
		<p class="text-[12px] text-text-muted">{m.engine_settings_dp_only_states()}</p>
		<p class="mt-1 text-[12px] text-text-muted">{m.engine_settings_dp_requirements()}</p>

		{#if mayReadStatus}
			<div class="mt-3 text-[12px]">
				<span class="font-semibold">{m.engine_settings_dp_reported()}:</span>
				{#if statusFailed}
					<span class="text-danger" role="alert">{m.engine_settings_dp_status_failed()}</span>
				{:else if reported}
					<Badge
						tone={reported.health === 'healthy'
							? 'success'
							: reported.health === 'unhealthy'
								? 'danger'
								: 'neutral'}
					>
						{reported.health === 'healthy'
							? m.governance_health_healthy()
							: reported.health === 'unhealthy'
								? m.governance_health_unhealthy()
								: m.governance_health_disabled()}
					</Badge>
					{#if reported.health === 'unhealthy'}
						<span class="text-text-muted">{healthReasonLabel(reported.reason)}</span>
					{/if}
					{#if reported.active_revision}
						<span class="text-text-muted">
							{m.governance_active_revision()}:
							<span class="font-mono">{reported.active_revision}</span>
						</span>
					{/if}
					{#if reported.reported_at}
						<span class="text-text-muted">
							{m.governance_last_report()}: <RelativeTime at={reported.reported_at} />
						</span>
					{/if}
				{/if}
			</div>
		{/if}

		{#if mayUpdate}
			<div class="mt-3">
				<Button onclick={askDataPolicies}>
					{engine.data_policies ? m.engine_settings_dp_turn_off() : m.engine_settings_dp_turn_on()}
				</Button>
			</div>
		{/if}
	</section>

	<section class="rounded-md border border-border p-4" aria-labelledby="engine-cost-title">
		<h3 id="engine-cost-title" class="mb-2 text-sm font-semibold">
			{m.engine_settings_cost_title()}
		</h3>
		<p class="mb-3 text-[12px] text-text-muted">{m.engine_settings_cost_help()}</p>
		<div class="flex flex-col gap-3">
			<Checkbox
				bind:checked={costEnabled}
				disabled={!mayUpdate}
				label={m.engine_settings_cost_enabled()}
			/>
			<div class="grid max-w-md grid-cols-[1fr_110px] items-start gap-2">
				<Input
					label={m.engine_settings_cost_threshold()}
					bind:value={thresholdText}
					disabled={!mayUpdate}
					error={thresholdError}
					hint={m.engine_settings_cost_threshold_hint()}
					oninput={() => (thresholdError = '')}
				/>
				<Select
					label={m.engine_settings_cost_unit()}
					bind:value={unit}
					options={unitOptions}
					disabled={!mayUpdate}
				/>
			</div>
			{#if costEnabled && noThreshold}
				<p class="text-[12px] text-warning" role="status">
					{m.engine_settings_cost_needs_threshold()}
				</p>
			{/if}
			{#if saveError}
				<p class="text-[12px] text-danger" role="alert">{saveError}</p>
			{/if}
			{#if mayUpdate}
				<div>
					<Button variant="primary" loading={saving} disabled={!dirty} onclick={saveCost}>
						{m.common_save()}
					</Button>
				</div>
			{/if}
		</div>
	</section>
</div>

<ConfirmDialog
	bind:open={confirmOpen}
	title={turningOn ? m.engine_settings_dp_confirm_on() : m.engine_settings_dp_confirm_off()}
	resourceName={engine.name}
	confirmLabel={turningOn ? m.engine_settings_dp_turn_on() : m.engine_settings_dp_turn_off()}
	danger={!turningOn}
	consequences={turningOn
		? [m.engine_settings_dp_on_effect_catalogs(), m.engine_settings_dp_on_effect_trust()]
		: [m.engine_settings_dp_off_effect_catalogs(), m.engine_settings_dp_off_effect_refused()]}
	onconfirm={applyDataPolicies}
/>
