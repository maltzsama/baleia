<script lang="ts">
	import { Lexer, type Token } from 'marked';
	import { m } from '#lib/paraglide/messages.js';
	import Button from '#lib/ui/Button.svelte';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import CopyButton from '#lib/ui/patterns/CopyButton.svelte';
	import MarkdownView from '#lib/ui/patterns/MarkdownView.svelte';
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

	type Code = { kind: 'code'; text: string; lang: string };
	type Node =
		| { kind: 'markdown'; text: string }
		| Code
		| { kind: 'quote'; children: Node[] }
		| { kind: 'list'; ordered: boolean; start: number | undefined; items: Node[][] };

	type Container = Token & { tokens?: Token[]; items?: Token[] };

	function hasCode(token: Container): boolean {
		if (token.type === 'code') return true;
		return !!(token.tokens?.some(hasCode) || token.items?.some(hasCode));
	}

	// Consecutive tokens that are not code stay one markdown document, so lists
	// and paragraphs render as they did. A quote or a list that holds a code block
	// keeps its shape and gives that block the same actions.
	function build(tokens: Token[]): Node[] {
		const out: Node[] = [];
		for (const token of tokens as Container[]) {
			if (token.type === 'code') {
				out.push({ kind: 'code', text: token.text, lang: token.lang ?? '' });
			} else if (token.type === 'blockquote' && hasCode(token)) {
				out.push({ kind: 'quote', children: build(token.tokens ?? []) });
			} else if (token.type === 'list' && hasCode(token)) {
				out.push({
					kind: 'list',
					ordered: token.ordered,
					start: typeof token.start === 'number' ? token.start : undefined,
					items: (token.items as Container[]).map((item) => build(item.tokens ?? []))
				});
			} else {
				const last = out[out.length - 1];
				if (last?.kind === 'markdown') last.text += token.raw;
				else out.push({ kind: 'markdown', text: token.raw });
			}
		}
		return out;
	}

	const nodes = $derived(build(new Lexer({ gfm: true }).lex(source)));
</script>

{#snippet render(list: Node[])}
	{#each list as node, index (index)}
		{#if node.kind === 'markdown'}
			<MarkdownView source={node.text} />
		{:else if node.kind === 'quote'}
			<blockquote class="my-2 border-l-2 border-border pl-3">
				{@render render(node.children)}
			</blockquote>
		{:else if node.kind === 'list'}
			{#if node.ordered}
				<ol class="my-2 list-decimal pl-5" start={node.start}>
					{#each node.items as item, at (at)}
						<li>{@render render(item)}</li>
					{/each}
				</ol>
			{:else}
				<ul class="my-2 list-disc pl-5">
					{#each node.items as item, at (at)}
						<li>{@render render(item)}</li>
					{/each}
				</ul>
			{/if}
		{:else}
			{@const isSql = looksLikeSql(node.lang, node.text)}
			<div class="my-2 overflow-hidden rounded-md border border-border">
				<div
					class="flex items-center justify-between gap-2 border-b border-border bg-bg-toolbar px-2 py-0.5 text-[10px] text-text-muted"
				>
					<span>{node.lang || (isSql ? SQL : m.assistant_message_code())}</span>
					<span class="flex items-center gap-1">
						<CopyButton value={node.text} label={m.assistant_message_code_label()} />
						{#if isSql && onopensql}
							<Button size="sm" variant="ghost" onclick={() => onopensql?.(node.text)}>
								{m.assistant_message_open_in_workbench()}
							</Button>
						{/if}
					</span>
				</div>
				<CodeBlock
					code={node.text}
					language={isSql ? SQL : 'text'}
					label={m.assistant_message_code_block()}
					maxHeight="240px"
				/>
			</div>
		{/if}
	{/each}
{/snippet}

{@render render(nodes)}
