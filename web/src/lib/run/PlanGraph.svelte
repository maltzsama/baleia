<script lang="ts">
	// The stages of one run as a tree: the output stage on the left, what feeds a
	// stage to its right. Each stage is a focusable node; the arrow keys move
	// along the tree and the table next to it lists the same stages. A stage called
	// out for cost, skew or spill says so in words on the node, not by color alone.
	import { stageStateLabel } from './stageState';
	import { m } from '#lib/paraglide/messages.js';
	import { formatDuration } from '#lib/util/time.js';
	import { cpuFraction, layout, moveTo, stageNumber, type Highlight, type PlanStage } from './plan';

	let {
		stages,
		selected,
		marks,
		onselect
	}: {
		stages: PlanStage[];
		selected: string;
		marks: Map<string, Highlight['kind'][]>;
		onselect: (id: string) => void;
	} = $props();

	const NODE_W = 188;
	const NODE_H = 40;
	const GAP_X = 36;
	const GAP_Y = 10;

	const placed = $derived(layout(stages));
	const byId = $derived(new Map(placed.map((p) => [p.stage.id, p])));
	const width = $derived(Math.max(0, ...placed.map((p) => p.depth + 1)) * (NODE_W + GAP_X));
	const height = $derived(placed.length * (NODE_H + GAP_Y));

	function x(depth: number): number {
		return depth * (NODE_W + GAP_X);
	}
	function y(row: number): number {
		return row * (NODE_H + GAP_Y);
	}

	function markLabel(kind: Highlight['kind']): string {
		switch (kind) {
			case 'expensive':
				return m.plan_mark_expensive();
			case 'skew':
				return m.plan_mark_skew();
			case 'spill':
				return m.plan_mark_spill();
		}
	}

	// The line under the stage: what it is called out for, else its state. The
	// accessible name repeats it word for word, so it always contains the text a
	// sighted user reads on the node (WCAG 2.5.3).
	function statusLine(stage: PlanStage): string {
		const kinds = marks.get(stage.id) ?? [];
		return kinds.length > 0 ? kinds.map(markLabel).join(', ') : stageStateLabel(stage.state);
	}

	function cpuText(stage: PlanStage): string {
		return stage.measured.cpu_ms == null
			? m.plan_cpu_unknown()
			: m.plan_cpu_value({ value: formatDuration(stage.measured.cpu_ms) });
	}

	// The name is the three lines of the node in the order they are drawn, so the
	// text a sighted user reads is contained in it, contiguously (WCAG 2.5.3).
	function nodeLabel(stage: PlanStage): string {
		return [m.plan_stage({ id: stageNumber(stage.id) }), cpuText(stage), statusLine(stage)].join(
			', '
		);
	}

	let svg = $state<SVGSVGElement>();

	function onkeydown(event: KeyboardEvent, index: number) {
		// Alt+Left is the browser's Back, Ctrl/Cmd+Home and End scroll the page.
		if (event.altKey || event.ctrlKey || event.metaKey) return;
		const next = moveTo(placed, index, event.key);
		if (event.key === 'Enter' || event.key === ' ') {
			event.preventDefault();
			onselect(placed[index].stage.id);
			return;
		}
		if (
			next === index &&
			!['ArrowDown', 'ArrowUp', 'ArrowLeft', 'ArrowRight'].includes(event.key)
		) {
			return;
		}
		event.preventDefault();
		const target = placed[next].stage.id;
		onselect(target);
		svg?.querySelector<SVGGElement>(`[data-stage="${CSS.escape(target)}"]`)?.focus();
	}
</script>

<div class="max-h-96 overflow-auto rounded-md border border-border bg-bg-panel p-2">
	<svg
		bind:this={svg}
		role="group"
		aria-label={m.plan_graph_label()}
		{width}
		{height}
		viewBox="0 0 {width} {height}"
		class="block"
	>
		{#each placed as p (p.stage.id)}
			{@const parent = p.stage.parent_id ? byId.get(p.stage.parent_id) : undefined}
			{#if parent}
				<path
					aria-hidden="true"
					class="fill-none stroke-border"
					d="M {x(parent.depth) + NODE_W} {y(parent.row) + NODE_H / 2} H {x(p.depth) -
						GAP_X / 2} V {y(p.row) + NODE_H / 2} H {x(p.depth)}"
				/>
			{/if}
		{/each}
		{#each placed as p, index (p.stage.id)}
			{@const kinds = marks.get(p.stage.id) ?? []}
			{@const active = p.stage.id === selected}
			<g
				data-stage={p.stage.id}
				role="button"
				tabindex={active ? 0 : -1}
				aria-pressed={active}
				aria-label={nodeLabel(p.stage)}
				transform="translate({x(p.depth)} {y(p.row)})"
				class="cursor-pointer outline-none focus-visible:[&>rect.frame]:stroke-primary focus-visible:[&>rect.frame]:stroke-[3]"
				onclick={() => onselect(p.stage.id)}
				onkeydown={(event) => onkeydown(event, index)}
			>
				<rect
					class="frame fill-bg-toolbar {active ? 'stroke-primary' : 'stroke-border'}"
					stroke-width={active || kinds.length > 0 ? 2 : 1}
					stroke-dasharray={kinds.length > 0 && !active ? '4 2' : undefined}
					width={NODE_W}
					height={NODE_H}
					rx="6"
				/>
				<rect
					aria-hidden="true"
					class="fill-primary"
					fill-opacity="0.25"
					x="1"
					y="1"
					width={Math.max(0, (NODE_W - 2) * cpuFraction(p.stage, stages))}
					height={NODE_H - 2}
					rx="5"
				/>
				<!-- A space ends the first two texts: a reader that joins the drawn text (axe) must
				     not fuse "Stage 0" and "CPU 1 ms" into one word. SVG drops it when drawing. -->
				<text aria-hidden="true" x="8" y="16" class="fill-text-main text-[11px] font-semibold">
					{`${m.plan_stage({ id: stageNumber(p.stage.id) })} `}
				</text>
				<text
					aria-hidden="true"
					x={NODE_W - 8}
					y="16"
					text-anchor="end"
					class="fill-text-muted font-mono text-[10px]"
				>
					{`${cpuText(p.stage)} `}
				</text>
				<text aria-hidden="true" x="8" y="31" class="fill-text-muted text-[10px]">
					{statusLine(p.stage)}
				</text>
			</g>
		{/each}
	</svg>
</div>
