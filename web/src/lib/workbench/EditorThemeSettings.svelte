<script lang="ts">
	import { onMount } from 'svelte';
	import { browser } from '$app/env';
	import { Compartment, EditorState } from '@codemirror/state';
	import { EditorView } from '@codemirror/view';
	import { sql as sqlLanguage } from '@maltzsama/lang-sql';
	import { codemirrorDialect } from '#lib/engines/client.js';
	import { m } from '#lib/paraglide/messages.js';
	import Select from '#lib/ui/Select.svelte';
	import { THEMES, resolveTheme, type ThemeId } from './theme';
	import { editorTheme } from './editorTheme.svelte.js';

	// The workbench editor's syntax theme is a personal preference, so it is set
	// here in the profile rather than in the workbench itself (#1188). It is
	// remembered per browser, like the results split (#395). The choice lives in
	// the shared store (#1332) so every code surface follows it.
	// "Follow the app" needs the app's current mode; the header toggles it on
	// the body, so mirror that like the workbench editor does.
	let dark = $state(browser && document.body.classList.contains('dark'));

	onMount(() => {
		const observer = new MutationObserver(() => {
			dark = document.body.classList.contains('dark');
		});
		observer.observe(document.body, { attributes: true, attributeFilter: ['class'] });
		return () => observer.disconnect();
	});

	const options = THEMES.map((theme) => ({
		value: theme.id,
		get label() {
			return theme.label;
		}
	}));

	// The preview is a real read-only editor, so it shows the installed theme
	// itself instead of a hand-painted swatch.
	const PREVIEW_SQL = 'SELECT id, name FROM sales.orders WHERE total > 100';
	const themeCompartment = new Compartment();
	let previewEl: HTMLDivElement | undefined = $state();
	let previewView: EditorView | undefined;

	onMount(() => {
		if (!previewEl) return;
		previewView = new EditorView({
			state: EditorState.create({
				doc: PREVIEW_SQL,
				extensions: [
					sqlLanguage({ dialect: codemirrorDialect(undefined), upperCaseKeywords: true }),
					themeCompartment.of(resolveTheme(editorTheme.themeId, dark)),
					EditorState.readOnly.of(true),
					EditorView.editable.of(false),
					EditorView.lineWrapping,
					// Decorative: the preview must stay out of the tab order and the
					// accessibility tree (it is inside an aria-hidden wrapper).
					EditorView.contentAttributes.of({ tabindex: '-1' })
				]
			}),
			parent: previewEl
		});
		return () => {
			previewView?.destroy();
			previewView = undefined;
		};
	});

	$effect(() => {
		const extension = resolveTheme(editorTheme.themeId, dark);
		previewView?.dispatch({ effects: themeCompartment.reconfigure(extension) });
	});

	function choose(event: Event) {
		editorTheme.set((event.currentTarget as HTMLSelectElement).value as ThemeId);
	}
</script>

<div class="mt-3 sm:max-w-xs">
	<Select
		label={m.settings_profile_syntax_theme()}
		{options}
		value={editorTheme.themeId}
		onchange={choose}
	/>
</div>
<p class="mt-1.5 text-[11px] text-text-muted">{m.settings_profile_syntax_theme_hint()}</p>
<div class="mt-3 flex flex-col gap-1">
	<span class="text-[11px] font-semibold text-text-muted">
		{m.settings_profile_theme_preview()}
	</span>
	<div
		bind:this={previewEl}
		data-testid="theme-preview"
		aria-hidden="true"
		class="overflow-hidden rounded-md border border-border text-[12px]"
	></div>
</div>
