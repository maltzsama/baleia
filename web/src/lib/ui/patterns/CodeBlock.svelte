<script lang="ts">
	import { onMount } from 'svelte';
	import { basicSetup } from 'codemirror';
	import { EditorView } from '@codemirror/view';
	import { Compartment, EditorState } from '@codemirror/state';
	import { sql } from '@maltzsama/lang-sql';
	import { json } from '@codemirror/lang-json';
	import { codemirrorDialect } from '#lib/engines/client.js';
	import { editorTheme } from '#lib/workbench/editorTheme.svelte.js';
	import CopyButton from './CopyButton.svelte';

	let {
		code,
		language = 'text',
		dialect,
		label,
		maxHeight = '360px',
		class: className = ''
	}: {
		code: string;
		language?: 'sql' | 'json' | 'text';
		/** Accessible name of the code region; defaults to the language. */
		label?: string;
		/** The engine's CodeMirror base (`codemirror_base`), for SQL highlighting. */
		dialect?: string | null;
		maxHeight?: string;
		/** Extra classes for the root, so the block can fill a panel (#745). */
		class?: string;
	} = $props();

	const grammar = new Compartment();
	const theme = new Compartment();
	const languageExtension = (base: string | null | undefined) => {
		if (language === 'sql')
			return sql({ dialect: codemirrorDialect(base), upperCaseKeywords: true });
		if (language === 'json') return json();
		return [];
	};

	let host: HTMLDivElement;
	let view: EditorView | undefined;

	onMount(() => {
		const extensions = [
			basicSetup,
			EditorView.editable.of(false),
			EditorState.readOnly.of(true),
			grammar.of(languageExtension(dialect)),
			theme.of(editorTheme.codeExtension),
			// The installed themes tint the active line, which lowers keyword
			// contrast below AA; the workbench editor drops the tint too (#1332).
			EditorView.theme({ '&.cm-editor .cm-activeLine': { backgroundColor: 'transparent' } }),
			// Read-only content is still a focusable, named region so keyboard
			// users can scroll it (axe: aria-input-field-name, scrollable-region-focusable).
			EditorView.contentAttributes.of({ 'aria-label': label ?? language, tabindex: '0' })
		];
		view = new EditorView({
			state: EditorState.create({ doc: code, extensions }),
			parent: host
		});
		return () => view?.destroy();
	});

	$effect(() => {
		const base = dialect;
		view?.dispatch({ effects: grammar.reconfigure(languageExtension(base)) });
	});

	// The syntax theme (#1332) reaches a read-only block in place, like the
	// editor: swapping the compartment keeps the document.
	$effect(() => {
		const extension = editorTheme.codeExtension;
		view?.dispatch({ effects: theme.reconfigure(extension) });
	});

	$effect(() => {
		if (view && view.state.doc.toString() !== code) {
			view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: code } });
		}
	});
</script>

<div class="overflow-hidden rounded-lg border border-border bg-bg-panel {className}">
	<div class="flex items-center justify-between border-b border-border bg-bg-toolbar px-3 py-1.5">
		<span class="text-[10px] font-bold uppercase tracking-wide text-text-muted">{language}</span>
		<CopyButton value={code} label={language} />
	</div>
	<div bind:this={host} class="overflow-auto" style="max-height: {maxHeight}"></div>
</div>
