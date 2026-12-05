<script lang="ts">
	import { onMount } from 'svelte';
	import { MergeView } from '@codemirror/merge';
	import { Compartment, EditorState } from '@codemirror/state';
	import { EditorView } from '@codemirror/view';
	import { sql } from '@maltzsama/lang-sql';
	import { json } from '@codemirror/lang-json';
	import { codemirrorDialect } from '#lib/engines/client.js';
	import { editorTheme } from '#lib/workbench/editorTheme.svelte.js';

	let {
		before,
		after,
		language = 'text',
		dialect,
		label
	}: {
		before: string;
		after: string;
		language?: 'sql' | 'json' | 'text';
		/** The engine's CodeMirror base (`codemirror_base`), for SQL highlighting. */
		dialect?: string | null;
		/** Accessible name of the compared region; defaults to the language. */
		label?: string;
	} = $props();

	let host: HTMLDivElement;
	let merge: MergeView | undefined;
	const theme = new Compartment();

	const languageExtension = () => {
		if (language === 'sql') {
			return sql({ dialect: codemirrorDialect(dialect), upperCaseKeywords: true });
		}
		if (language === 'json') return json();
		return [];
	};

	// The same styling as CodeBlock (#1332): read-only, gutter-free, the SQL
	// dialect, the editor's syntax theme and a named, focusable region.
	const extensions = () => [
		EditorState.readOnly.of(true),
		EditorView.editable.of(false),
		theme.of(editorTheme.codeExtension),
		languageExtension(),
		EditorView.contentAttributes.of({ 'aria-label': label ?? language, tabindex: '0' })
	];

	onMount(() => {
		merge = new MergeView({
			parent: host,
			a: { doc: before, extensions: extensions() },
			b: { doc: after, extensions: extensions() },
			collapseUnchanged: { margin: 3, minSize: 4 }
		});
		return () => merge?.destroy();
	});

	$effect(() => {
		const extension = editorTheme.codeExtension;
		merge?.a.dispatch({ effects: theme.reconfigure(extension) });
		merge?.b.dispatch({ effects: theme.reconfigure(extension) });
	});
</script>

<div bind:this={host} class="overflow-auto rounded-lg border border-border"></div>
