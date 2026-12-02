import { tick } from 'svelte';

/**
 * Moves focus to the first field marked invalid, after the DOM has the marks.
 * Inside an open dialog or drawer the search stays in it (#1229).
 */
export async function focusFirstInvalid(): Promise<void> {
	await tick();
	const root = document.querySelector('dialog[open]') ?? document;
	root.querySelector<HTMLElement>('[aria-invalid="true"], [data-invalid="true"]')?.focus();
}
