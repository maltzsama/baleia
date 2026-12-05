// A page's view (tab, filters, search) in the URL (#1265): opening, reloading
// or sharing the link restores it, and Back and Forward walk through it. The
// URL holds what the page has applied; the other parameters (the workspace) and
// the hash are kept. A value that is missing or invalid reads as its default,
// and a default is never written, so a bare URL stays bare.
import type { ReadonlyURL } from '$app/state';
import { onDestroy, untrack } from 'svelte';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { withParams } from './urlParams';

/** How one value of a page's state is named and checked in the URL. */
export type UrlKey = {
	/** The query parameter. */
	param: string;
	/** What the page uses when the URL has no (valid) value; never written. */
	fallback?: string;
	/** Accepted values; anything else reads as the fallback. */
	allowed?: readonly string[];
	/** Longest accepted value, so a link cannot carry a novel. */
	max?: number;
};

export type UrlSpec = Record<string, UrlKey>;
export type UrlState<S extends UrlSpec> = { [K in keyof S]: string };

const DEFAULT_MAX = 200;

/** Whether the URL can carry this value: the same rule reads and writes it. */
function carries(key: UrlKey, value: string | null): value is string {
	return (
		value !== null &&
		value.length <= (key.max ?? DEFAULT_MAX) &&
		(!key.allowed || key.allowed.includes(value))
	);
}

/** The page's state as the URL says it, with defaults for what it does not. */
export function readUrlState<S extends UrlSpec>(url: ReadonlyURL, spec: S): UrlState<S> {
	const out: Record<string, string> = {};
	for (const [name, key] of Object.entries(spec)) {
		const fallback = key.fallback ?? '';
		const raw = url.searchParams.get(key.param);
		out[name] = carries(key, raw) ? raw : fallback;
	}
	return out as UrlState<S>;
}

/**
 * The URL with `state` written into it: defaults leave the URL, and every
 * parameter the spec does not name is kept.
 */
export function urlStateHref<S extends UrlSpec>(
	url: ReadonlyURL,
	spec: S,
	state: Partial<UrlState<S>>
): string {
	const patch: Record<string, string | null> = {};
	for (const [name, value] of Object.entries(state)) {
		const key = spec[name];
		if (!key || value === undefined) continue;
		// A default, or a value the URL could not carry back, leaves the URL.
		patch[key.param] =
			value === (key.fallback ?? '') || !carries(key, value as string) ? null : (value as string);
	}
	return withParams(url, patch);
}

/**
 * Binds a page to the URL. `current()` is what the URL says now; `commit`
 * writes the page's applied state to it (replacing the history entry, or adding
 * one with `push` so Back returns to the previous view; typing is written after
 * a `debounce`, never one entry per character); `onExternal` is called when the
 * URL changes by any other means (a link, Back, Forward), with the state to
 * show. Call it while the component initializes.
 */
export function useUrlState<S extends UrlSpec>(
	spec: S,
	onExternal: (state: UrlState<S>) => void
): {
	current: () => UrlState<S>;
	commit: (
		patch: Partial<UrlState<S>>,
		options?: {
			/** Add a history entry, so Back returns to the previous view. */
			push?: boolean;
			/** Wait this many ms for more typing before writing (replaces the entry). */
			debounce?: number;
		}
	) => void;
} {
	const signature = (state: UrlState<S>) => JSON.stringify(state);
	// What the page has applied: after a commit it is what was written, so the
	// URL echoing it back starts nothing.
	let applied = readUrlState(page.url, spec);
	let appliedSignature = signature(applied);

	let timer: ReturnType<typeof setTimeout> | undefined;
	let pending: Partial<UrlState<S>> = {};
	const cancel = () => {
		if (timer) clearTimeout(timer);
		timer = undefined;
		pending = {};
	};
	// Leaving the page must not let a late write (a timer, or an answer that
	// arrives after) put parameters on the URL of the page it went to.
	let destroyed = false;
	onDestroy(() => {
		destroyed = true;
		cancel();
	});

	$effect(() => {
		const next = readUrlState(page.url, spec);
		const nextSignature = signature(next);
		untrack(() => {
			if (nextSignature === appliedSignature) return;
			// The user moved to another view: what was still being typed is stale.
			cancel();
			applied = next;
			appliedSignature = nextSignature;
			onExternal(next);
		});
	});

	function write(patch: Partial<UrlState<S>>, push: boolean) {
		if (destroyed) return;
		// Nothing asked differs from what is applied: no URL is needed.
		if (signature({ ...applied, ...patch } as UrlState<S>) === appliedSignature) return;
		const current = untrack(() => page.url);
		const href = urlStateHref(current, spec, { ...applied, ...patch });
		// What the page has applied is what the URL will say, so a value it cannot
		// carry never makes the echo look like a change somebody else made.
		// A scratch URL read once, never state: it needs no reactivity.
		// eslint-disable-next-line svelte/prefer-svelte-reactivity
		const next = readUrlState(new URL(href, 'http://baleia.invalid'), spec);
		const nextSignature = signature(next);
		if (nextSignature === appliedSignature) return;
		applied = next;
		appliedSignature = nextSignature;
		// The path is the current one plus parameters, so resolve() cannot type it.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(href, { replace: !push, reset: false });
	}

	return {
		current: () => readUrlState(page.url, spec),
		commit(patch, options = {}) {
			// A write that is not delayed carries what a delayed one was holding.
			const held = pending;
			cancel();
			if (options.debounce) {
				pending = { ...held, ...patch };
				timer = setTimeout(() => {
					const due = pending;
					cancel();
					write(due, false);
				}, options.debounce);
				return;
			}
			write({ ...held, ...patch }, options.push ?? false);
		}
	};
}
