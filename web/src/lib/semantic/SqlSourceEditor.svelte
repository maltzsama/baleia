<script lang="ts">
	import { onMount } from 'svelte';
	import { basicSetup } from 'codemirror';
	import { EditorView } from '@codemirror/view';
	import { Compartment, EditorState, Transaction } from '@codemirror/state';
	import type { CompletionContext } from '@codemirror/autocomplete';
	import { sql } from '@maltzsama/lang-sql';
	import { codemirrorDialect } from '#lib/engines/client.js';
	import type { EditorCompletion } from './editorCompletion';
	import { editorTheme } from '#lib/workbench/editorTheme.svelte.js';

	// The SQL source of a model (#121), highlighted in the dialect of the
	// model's engine. It edits text only; the API validates the model.
	// A policy expression (#1262) also gets the table's columns offered, and
	// tells the caller which edits a person made (`oninput`), apart from the
	// ones it made itself by setting `value`.
	let {
		value = $bindable(''),
		label,
		dialect,
		completions = [],
		error,
		readOnly = false,
		oninput
	}: {
		value?: string;
		label: string;
		dialect?: string | null;
		completions?: EditorCompletion[];
		error?: string;
		/** Shows the text and lets it be selected and copied, but not edited. */
		readOnly?: boolean;
		oninput?: (value: string) => void;
	} = $props();

	const uid = $props.id();
	const grammar = new Compartment();
	const names = new Compartment();
	const marks = new Compartment();
	const editable = new Compartment();
	const theme = new Compartment();
	let host: HTMLDivElement;
	let view: EditorView | undefined;

	const language = (base: string | null | undefined) =>
		sql({ dialect: codemirrorDialect(base), upperCaseKeywords: true });

	const nameSource = (items: EditorCompletion[]) => (context: CompletionContext) => {
		const word = context.matchBefore(/"?[\w]*/);
		if (!word || (word.from === word.to && !context.explicit) || items.length === 0) return null;
		return {
			from: word.from,
			options: items.map((item) => ({
				label: item.label,
				detail: item.detail,
				apply: item.apply,
				type: 'property'
			}))
		};
	};
	const namesOf = (items: EditorCompletion[]) =>
		EditorState.languageData.of(() => [{ autocomplete: nameSource(items) }]);
	const lockOf = (locked: boolean) => [
		EditorState.readOnly.of(locked),
		EditorView.editable.of(!locked)
	];
	const marksOf = (message: string | undefined) =>
		EditorView.contentAttributes.of(
			message ? { 'aria-invalid': 'true', 'aria-describedby': `${uid}-error` } : {}
		);

	onMount(() => {
		view = new EditorView({
			state: EditorState.create({
				doc: value,
				extensions: [
					basicSetup,
					grammar.of(language(dialect)),
					names.of(namesOf(completions)),
					marks.of(marksOf(error)),
					editable.of(lockOf(readOnly)),
					theme.of(editorTheme.codeExtension),
					EditorView.contentAttributes.of({ 'aria-labelledby': `${uid}-label` }),
					EditorView.updateListener.of((update) => {
						if (!update.docChanged) return;
						value = update.state.doc.toString();
						// Only a person's edits carry a user event; setting `value` does not.
						if (update.transactions.some((tr) => tr.annotation(Transaction.userEvent))) {
							oninput?.(value);
						}
					})
				]
			}),
			parent: host
		});
		return () => view?.destroy();
	});

	$effect(() => {
		const base = dialect;
		view?.dispatch({ effects: grammar.reconfigure(language(base)) });
	});

	$effect(() => {
		const items = completions;
		view?.dispatch({ effects: names.reconfigure(namesOf(items)) });
	});

	$effect(() => {
		const message = error;
		view?.dispatch({ effects: marks.reconfigure(marksOf(message)) });
	});

	$effect(() => {
		const locked = readOnly;
		view?.dispatch({ effects: editable.reconfigure(lockOf(locked)) });
	});

	$effect(() => {
		const extension = editorTheme.codeExtension;
		view?.dispatch({ effects: theme.reconfigure(extension) });
	});

	$effect(() => {
		if (view && view.state.doc.toString() !== value) {
			view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: value } });
		}
	});
</script>

<div class="flex flex-col gap-1">
	<span id={`${uid}-label`} class="text-[11px] font-semibold text-text-muted">{label}</span>
	<div
		bind:this={host}
		class="min-h-32 overflow-auto rounded-md border bg-bg-panel font-mono text-[12px] {error
			? 'border-danger'
			: 'border-border'}"
	></div>
	{#if error}<p id={`${uid}-error`} class="text-[11px] text-danger" role="alert">{error}</p>{/if}
</div>
