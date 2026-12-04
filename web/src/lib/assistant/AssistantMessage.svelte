<script lang="ts">
	import { Lexer } from 'marked';
	import { m } from '$lib/paraglide/messages';
	import Button from '$lib/ui/Button.svelte';
	import CodeBlock from '$lib/ui/patterns/CodeBlock.svelte';
	import CopyButton from '$lib/ui/patterns/CopyButton.svelte';
	import MarkdownView from '$lib/ui/patterns/MarkdownView.svelte';
	import { looksLikeSql } from './openSql';

	// An answer of the assistant (#1271): the markdown as written, except that a
	// fenced code block becomes a named code region with Copy and, for SQL, Open
	// in workbench. Nothing here runs SQL.
	// The language name of a code fence, not copy.
	const SQL = 'sql';

	let {
		source,
		onopensql
	}: {
		source: string;
		/** Opens the SQL in the workbench; the caller picks the target. */
		onopensql?: (sql: string) => void;
	} = $props();

	type Part = { kind: 'markdown'; text: string } | { kind: 'code'; text: string; lang: string };

	// Consecutive tokens that are not code stay one markdown document, so lists
	// and paragraphs render as they did.
	const parts = $derived.by(() => {
		const out: Part[] = [];
		for (const token of new Lexer({ gfm: true }).lex(source)) {
			if (token.type === 'code') {
				out.push({ kind: 'code', text: token.text, lang: token.lang ?? '' });
				continue;
			}
			const last = out[out.length - 1];
			if (last?.kind === 'markdown') last.text += token.raw;
			else out.push({ kind: 'markdown', text: token.raw });
		}
		return out;
	});
</script>

{#each parts as part, index (index)}
	{#if part.kind === 'markdown'}
		<MarkdownView source={part.text} />
	{:else}
		{@const isSql = looksLikeSql(part.lang, part.text)}
		<div class="my-2 overflow-hidden rounded-md border border-border">
			<div
				class="flex items-center justify-between gap-2 border-b border-border bg-bg-toolbar px-2 py-0.5 text-[10px] text-text-muted"
			>
				<span>{part.lang || (isSql ? SQL : m.assistant_message_code())}</span>
				<span class="flex items-center gap-1">
					<CopyButton value={part.text} label={m.assistant_message_code_label()} />
					{#if isSql && onopensql}
						<Button size="sm" variant="ghost" onclick={() => onopensql?.(part.text)}>
							{m.assistant_message_open_in_workbench()}
						</Button>
					{/if}
				</span>
			</div>
			<CodeBlock
				code={part.text}
				language={isSql ? SQL : 'text'}
				label={m.assistant_message_code_block()}
				maxHeight="240px"
			/>
		</div>
	{/if}
{/each}
