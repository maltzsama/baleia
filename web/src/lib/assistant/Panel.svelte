<script lang="ts">
	import CheckIcon from '@lucide/svelte/icons/check';
	import PencilIcon from '@lucide/svelte/icons/pencil';
	import Trash2Icon from '@lucide/svelte/icons/trash-2';
	import XIcon from '@lucide/svelte/icons/x';
	import { m } from '#lib/paraglide/messages.js';
	import { onMount } from 'svelte';
	import { workspaceStore } from '#lib/stores/workspace.svelte.js';
	import Badge from '#lib/ui/Badge.svelte';
	import Button from '#lib/ui/Button.svelte';
	import EmptyState from '#lib/ui/EmptyState.svelte';
	import ErrorState from '#lib/ui/ErrorState.svelte';
	import Skeleton from '#lib/ui/Skeleton.svelte';
	import ConfirmDialog from '#lib/ui/patterns/ConfirmDialog.svelte';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import AssistantMessage from './AssistantMessage.svelte';
	import ChooseTargetDialog from './ChooseTargetDialog.svelte';
	import MarkdownView from '#lib/ui/patterns/MarkdownView.svelte';
	import { clearTarget, loadSqlTargets, openInWorkbench, type SqlTarget } from './openSql';
	import { assistantStore, type ChosenContext } from './store.svelte';
	import { assistantUi } from './ui.svelte';

	let input = $state('');
	// Deleting a conversation cannot be undone, so it asks first (#1221).
	let removeOpen = $state(false);
	let removeTarget = $state<{ id: string; title: string } | null>(null);

	// Renaming the open conversation: Enter saves, Esc leaves it as it was.
	let renaming = $state(false);
	let renameValue = $state('');
	// The title is for the conversation it was started on, whatever is open later.
	let renamingId = '';
	function startRename() {
		const active = assistantStore.active;
		if (!active) return;
		renameValue = active.title;
		renamingId = active.id;
		renaming = true;
	}
	async function saveRename() {
		if (!renamingId || !renameValue.trim()) return;
		if (await assistantStore.rename(renamingId, renameValue)) renaming = false;
	}
	// Opening or starting another conversation ends a rename.
	$effect(() => {
		if (assistantStore.active?.id !== renamingId) renaming = false;
	});
	function focusAndSelect(el: HTMLInputElement) {
		el.focus();
		el.select();
	}

	// The message list follows new content until the person scrolls up (#1271);
	// then a button brings them back instead of pulling the view away.
	let scroller = $state<HTMLElement>();
	let following = $state(true);
	let unseen = $state(false);
	function onScroll() {
		if (!scroller) return;
		const gap = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight;
		following = gap < 24;
		if (following) unseen = false;
	}
	function jumpToLatest() {
		if (!scroller) return;
		scroller.scrollTop = scroller.scrollHeight;
		following = true;
		unseen = false;
	}
	let seenSize = 0;
	let seenConversation = '';
	$effect(() => {
		const conversation = assistantStore.active?.id ?? '';
		const size = assistantStore.messages.length * 1_000_000 + assistantStore.streamingText.length;
		// Another conversation starts at its latest message, even with as many messages.
		if (conversation !== seenConversation) {
			seenConversation = conversation;
			seenSize = size;
			following = true;
			unseen = false;
			if (scroller) scroller.scrollTop = scroller.scrollHeight;
			return;
		}
		if (size === seenSize) return;
		seenSize = size;
		if (following) {
			if (scroller) scroller.scrollTop = scroller.scrollHeight;
		} else {
			unseen = true;
		}
	});

	// Context the person chooses; nothing is added from the page by itself.
	const chosenKeys = $derived(new Set(assistantStore.context.map((c) => `${c.kind}:${c.id}`)));
	const available = $derived(
		assistantUi.offers.filter((o) => !chosenKeys.has(`${o.kind}:${o.id}`))
	);
	const atLimit = $derived(assistantStore.context.length >= 5);
	function kindLabel(kind: ChosenContext['kind']): string {
		return {
			table: m.assistant_context_kind_table(),
			query: m.assistant_context_kind_query(),
			model: m.assistant_context_kind_model(),
			execution: m.assistant_context_kind_execution()
		}[kind];
	}

	// Opening SQL: a new tab on the target that needs no question, else the one
	// the person picks. It is never run from here.
	let chooserOpen = $state(false);
	let chooserTargets = $state<SqlTarget[]>([]);
	let pendingSql = '';
	function finishOpen(sql: string, target: SqlTarget | null) {
		openInWorkbench(
			sql,
			m.assistant_sql_tab_name(),
			target,
			workspaceStore.current?.default_schema ?? ''
		);
		assistantUi.drawerOpen = false;
	}
	async function openSql(sql: string) {
		const ws = workspaceStore.current;
		if (!ws) return;
		try {
			const targets = await loadSqlTargets(ws.id);
			if (workspaceStore.current?.id !== ws.id) return;
			const target = clearTarget(targets, ws.default_binding_id);
			if (target || targets.length === 0) {
				finishOpen(sql, target);
				return;
			}
			pendingSql = sql;
			chooserTargets = targets;
			chooserOpen = true;
		} catch {
			assistantStore.error = m.assistant_panel_open_failed();
		}
	}

	function askRemove() {
		const active = assistantStore.active;
		if (!active) return;
		removeTarget = { id: active.id, title: active.title || m.assistant_panel_new_conversation() };
		removeOpen = true;
	}
	// The panel mounts when the user opens the assistant tab, so moving focus to
	// the composer answers that action instead of surprising a page load (#637).
	let composer = $state<HTMLTextAreaElement>();
	// Also when the assistant is already open: the header button and Mod-I ask again.
	// Deferred, so a drawer that is opening does not take the focus back.
	$effect(() => {
		void assistantUi.focusRequest;
		const timer = setTimeout(() => composer?.focus(), 0);
		return () => clearTimeout(timer);
	});
	let lastWorkspace = '';
	const workspaceId = $derived(workspaceStore.current?.id ?? '');

	onMount(async () => {
		await assistantStore.loadStatus();
		if (workspaceId) await assistantStore.load(workspaceId);
	});

	$effect(() => {
		const id = workspaceId;
		if (!id || id === lastWorkspace) return;
		lastWorkspace = id;
		if (assistantStore.enabled) void assistantStore.load(id);
	});

	function text(content: unknown): string {
		if (content && typeof content === 'object' && 'text' in content) {
			return String((content as { text?: unknown }).text ?? '');
		}
		return typeof content === 'string' ? content : '';
	}

	function field(content: unknown, key: string): unknown {
		if (content && typeof content === 'object' && key in content) {
			return (content as Record<string, unknown>)[key];
		}
		return undefined;
	}

	function sharedOf(content: unknown): { kind: string; id: string; label: string }[] {
		const raw = field(content, 'context');
		if (!Array.isArray(raw)) return [];
		return raw
			.filter((item): item is Record<string, unknown> => !!item && typeof item === 'object')
			.map((item) => ({
				kind: String(item.kind ?? ''),
				id: String(item.id ?? ''),
				label: String(item.label ?? '')
			}));
	}

	function pretty(value: unknown): string {
		try {
			return JSON.stringify(value, null, 2) ?? '';
		} catch {
			return String(value);
		}
	}

	function outcome(content: unknown): string {
		return String(field(content, 'outcome') ?? 'unknown');
	}

	async function send() {
		const value = input.trim();
		if (!value || assistantStore.state === 'running') return;
		input = '';
		if (!(await assistantStore.send(value))) input = value;
	}

	function onKeydown(event: KeyboardEvent) {
		if (event.key === 'Enter' && !event.shiftKey) {
			event.preventDefault();
			void send();
		}
	}
</script>

<div class="flex h-full min-h-0 flex-col">
	<div class="flex items-center gap-1.5 border-b border-border bg-bg-toolbar px-2 py-1.5">
		{#if renaming}
			<input
				class="min-w-0 flex-1 rounded border border-primary bg-bg-panel px-1.5 py-1 text-[11px] outline-none"
				aria-label={m.assistant_panel_rename_label()}
				maxlength="120"
				bind:value={renameValue}
				{@attach focusAndSelect}
				onkeydown={(event) => {
					if (event.key === 'Enter') {
						event.preventDefault();
						void saveRename();
					} else if (event.key === 'Escape') {
						event.stopPropagation();
						renaming = false;
					}
				}}
			/>
			<Button
				size="sm"
				variant="ghost"
				ariaLabel={m.assistant_panel_rename_save()}
				disabled={!renameValue.trim()}
				onclick={saveRename}
			>
				<CheckIcon class="h-3.5 w-3.5" />
			</Button>
			<Button
				size="sm"
				variant="ghost"
				ariaLabel={m.common_cancel()}
				onclick={() => (renaming = false)}
			>
				<XIcon class="h-3.5 w-3.5" />
			</Button>
		{:else}
			<select
				class="min-w-0 flex-1 rounded border border-border bg-bg-panel px-1.5 py-1 text-[11px]"
				aria-label={m.assistant_panel_conversation()}
				value={assistantStore.active?.id ?? ''}
				onchange={(event) => assistantStore.open((event.currentTarget as HTMLSelectElement).value)}
			>
				{#if assistantStore.conversations.length === 0}
					<option value="">{m.assistant_panel_no_conversations()}</option>
				{/if}
				{#each assistantStore.conversations as conversation (conversation.id)}
					<option value={conversation.id}>
						{conversation.title || m.assistant_panel_new_conversation()}
					</option>
				{/each}
			</select>
			<Button
				size="sm"
				variant="ghost"
				disabled={!assistantStore.active}
				ariaLabel={m.assistant_panel_rename()}
				onclick={startRename}
			>
				<PencilIcon class="h-3.5 w-3.5" />
			</Button>
		{/if}
		<Button
			size="sm"
			variant="ghost"
			ariaLabel={m.assistant_panel_new_conversation()}
			onclick={() => assistantStore.create()}
		>
			+
		</Button>
		<Button
			size="sm"
			variant="ghost"
			disabled={!assistantStore.active}
			ariaLabel={m.assistant_panel_delete_conversation()}
			onclick={askRemove}
		>
			<Trash2Icon class="h-3.5 w-3.5" />
		</Button>
	</div>
	{#if !assistantStore.enabled}
		<div class="p-3">
			<EmptyState
				title={m.assistant_panel_assistant_is_off()}
				description={m.assistant_panel_an_administrator_can_enable_the_assistant()}
			/>
		</div>
	{:else if assistantStore.loading}
		<div class="flex flex-col gap-2 p-3">
			<Skeleton height="3rem" />
			<Skeleton height="3rem" />
		</div>
	{:else if assistantStore.loadError}
		<div class="p-3">
			<ErrorState
				title={m.assistant_panel_assistant_unavailable()}
				message={assistantStore.loadError}
				onretry={() => workspaceId && assistantStore.load(workspaceId)}
			/>
		</div>
	{:else}
		<p class="border-b border-border px-2.5 py-1 text-[10px] text-text-muted">
			{assistantStore.dataSharing === 'metadata_and_samples'
				? m.assistant_panel_model_sees_metadata_samples()
				: m.assistant_panel_model_sees_metadata_only()}
		</p>
		<div class="relative flex min-h-0 flex-1 flex-col">
			<!-- A scrollable region must take focus, so keyboard users can read back. -->
			<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
			<div
				bind:this={scroller}
				onscroll={onScroll}
				class="flex-1 overflow-y-auto p-2.5"
				role="log"
				aria-label={m.assistant_panel_messages()}
				aria-live="polite"
				aria-relevant="additions"
				aria-busy={assistantStore.state === 'running'}
				tabindex="0"
			>
				{#if !assistantStore.active || assistantStore.messages.length === 0}
					<EmptyState
						title={m.assistant_panel_ask_a_data_question()}
						description={m.assistant_panel_the_assistant_explores_metadata_and_runs()}
					>
						<Button size="sm" variant="primary" onclick={() => assistantStore.create()}>
							{m.assistant_panel_new_conversation()}
						</Button>
					</EmptyState>
				{/if}
				{#each assistantStore.messages as message (message.seq)}
					{#if message.role === 'user'}
						<div class="mb-2 ml-6 rounded-lg bg-bg-toolbar px-2.5 py-1.5 text-[12px]">
							{text(message.content)}
							{#each sharedOf(message.content) as item (`${item.kind}:${item.id}`)}
								<span
									class="mt-1 mr-1 inline-block rounded border border-border bg-bg-panel px-1.5 py-0.5 text-[10px] text-text-muted"
								>
									{m.assistant_context_shared({ label: item.label })}
								</span>
							{/each}
						</div>
					{:else if message.role === 'assistant'}
						<div class="mb-2 mr-2">
							<AssistantMessage source={text(message.content)} onopensql={openSql} />
						</div>
					{:else if message.role === 'notice'}
						<div
							class="mb-2 rounded-md border border-warning/40 bg-warning/5 px-2 py-1.5 text-[11px] text-text-muted"
						>
							{String(
								field(message.content, 'detail') ?? m.assistant_panel_the_turn_was_interrupted()
							)}
						</div>
					{:else if message.role === 'tool_call'}
						<details class="mb-1 rounded-md border border-border bg-bg-panel px-2 py-1 text-[11px]">
							<summary class="cursor-pointer text-text-muted">
								{m.assistant_panel_tool_call()}
								<span class="font-mono">{String(field(message.content, 'tool') ?? 'tool')}</span>
							</summary>
							<div class="mt-1">
								<CodeBlock code={pretty(field(message.content, 'arguments'))} language="json" />
							</div>
						</details>
					{:else if message.role === 'tool_result'}
						<details class="mb-2 rounded-md border border-border bg-bg-panel px-2 py-1 text-[11px]">
							<summary class="cursor-pointer text-text-muted">
								{m.assistant_panel_result()}
								<Badge
									tone={outcome(message.content) === 'ok'
										? 'success'
										: outcome(message.content) === 'error'
											? 'danger'
											: 'warning'}
								>
									{outcome(message.content)}
								</Badge>
							</summary>
							<div class="mt-1">
								<CodeBlock code={pretty(field(message.content, 'model_view'))} language="json" />
							</div>
						</details>
					{/if}
				{/each}
				{#if assistantStore.streamingText}
					<!-- Partial text is not announced; the finished message is, as a new entry. -->
					<div class="mb-2 mr-2 opacity-80" aria-hidden="true">
						<MarkdownView source={assistantStore.streamingText} />
					</div>
				{/if}
			</div>
			{#if assistantStore.state === 'running'}
				<p class="sr-only" role="status">{m.assistant_panel_replying()}</p>
			{/if}
			{#if unseen && !following}
				<div class="pointer-events-none absolute right-0 bottom-2 left-0 flex justify-center">
					<Button size="sm" class="pointer-events-auto shadow" onclick={jumpToLatest}>
						{m.assistant_panel_jump_to_latest()}
					</Button>
				</div>
			{/if}
		</div>

		<div class="border-t border-border p-2">
			<div class="mb-1.5 flex flex-col gap-1" aria-label={m.assistant_context_title()} role="group">
				{#if assistantStore.context.length > 0}
					<ul class="flex flex-wrap gap-1">
						{#each assistantStore.context as item (`${item.kind}:${item.id}`)}
							<li
								class="inline-flex items-center gap-1 rounded border border-border bg-bg-toolbar py-0.5 pr-0.5 pl-1.5 text-[10px]"
							>
								<span class="text-text-muted">{kindLabel(item.kind)}</span>
								<span class="max-w-[160px] truncate font-medium" title={item.label}>
									{item.label}
								</span>
								<button
									type="button"
									class="rounded p-0.5 text-text-muted hover:text-text-main"
									aria-label={m.assistant_context_remove({ label: item.label })}
									onclick={() => assistantStore.removeContext(item.kind, item.id)}
								>
									<XIcon class="h-3 w-3" aria-hidden="true" />
								</button>
							</li>
						{/each}
					</ul>
					<details class="text-[10px]">
						<summary class="cursor-pointer text-text-muted">
							{m.assistant_context_summary()}
						</summary>
						{#if assistantStore.preview.state === 'loading'}
							<p class="mt-1 text-text-muted" role="status">{m.assistant_context_loading()}</p>
						{:else if assistantStore.preview.state === 'error'}
							<p class="mt-1 text-danger" role="alert">{assistantStore.preview.error}</p>
						{:else}
							<p class="mt-1 text-text-muted">{m.assistant_context_notice()}</p>
							{#each assistantStore.preview.items as item (`${item.kind}:${item.id}`)}
								<p class="mt-1 font-semibold">
									{item.label}
									{#if item.truncated}<span class="font-normal text-text-muted">
											({m.assistant_context_truncated()})
										</span>{/if}
								</p>
								<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
								<pre
									class="max-h-28 overflow-auto rounded border border-border bg-bg-toolbar p-1 whitespace-pre-wrap"
									tabindex="0">{item.text}</pre>
							{/each}
						{/if}
					</details>
				{/if}
				{#if available.length > 0 && !atLimit}
					<details class="text-[10px]">
						<summary class="cursor-pointer text-primary">{m.assistant_context_add()}</summary>
						<ul class="mt-1 flex flex-col gap-0.5">
							{#each available as offer (`${offer.kind}:${offer.id}`)}
								<li>
									<button
										type="button"
										class="w-full rounded px-1.5 py-1 text-left hover:bg-bg-toolbar"
										onclick={() => assistantStore.addContext(offer)}
									>
										<span class="text-text-muted">{kindLabel(offer.kind)}</span>
										{offer.label}
									</button>
								</li>
							{/each}
						</ul>
					</details>
				{/if}
			</div>
			<textarea
				bind:value={input}
				onkeydown={onKeydown}
				rows="2"
				placeholder={m.assistant_panel_ask_about_your_data()}
				aria-label={m.assistant_panel_message_the_assistant()}
				bind:this={composer}
				class="w-full resize-none rounded-md border border-border bg-bg-toolbar px-2 py-1.5 text-[12px] text-text-main outline-none focus:border-primary"
			></textarea>
			{#if assistantStore.error}
				<p class="mt-1 text-[11px] text-danger" role="alert">{assistantStore.error}</p>
			{/if}
			<div class="mt-1.5 flex justify-end gap-1.5">
				{#if assistantStore.state === 'running'}
					<Button size="sm" onclick={() => assistantStore.cancel()}>
						{m.assistant_panel_stop()}
					</Button>
				{/if}
				<Button
					size="sm"
					variant="primary"
					disabled={!input.trim() || assistantStore.state === 'running'}
					onclick={send}
				>
					{m.assistant_panel_send()}
				</Button>
			</div>
		</div>
	{/if}
</div>

<ChooseTargetDialog
	bind:open={chooserOpen}
	targets={chooserTargets}
	onchoose={(target) => finishOpen(pendingSql, target)}
/>
<ConfirmDialog
	bind:open={removeOpen}
	title={m.assistant_panel_delete_conversation()}
	resourceName={removeTarget?.title ?? ''}
	consequences={[
		m.assistant_panel_delete_consequence_messages(),
		m.assistant_panel_delete_consequence_running()
	]}
	confirmLabel={m.common_delete()}
	onconfirm={async () => {
		if (removeTarget) await assistantStore.remove(removeTarget.id);
	}}
/>
