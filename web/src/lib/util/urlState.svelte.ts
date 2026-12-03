// A page's view (tab, filters, search) in the URL (#1265): opening, reloading
// or sharing the link restores it, and Back and Forward walk through it. The
// URL holds what the page has applied; the other parameters (the workspace) and
// the hash are kept. A value that is missing or invalid reads as its default,
// and a default is never written, so a bare URL stays bare.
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

/** The page's state as the URL says it, with defaults for what it does not. */
export function readUrlState<S extends UrlSpec>(url: URL, spec: S): UrlState<S> {
	const out: Record<string, string> = {};
	for (const [name, key] of Object.entries(spec)) {
		const fallback = key.fallback ?? '';
		const raw = url.searchParams.get(key.param);
		const valid =
			raw !== null &&
			raw.length <= (key.max ?? DEFAULT_MAX) &&
			(!key.allowed || key.allowed.includes(raw));
		out[name] = valid ? raw : fallback;
	}
	return out as UrlState<S>;
}

/**
 * The URL with `state` written into it: defaults leave the URL, and every
 * parameter the spec does not name is kept.
 */
export function urlStateHref<S extends UrlSpec>(
	url: URL,
	spec: S,
	state: Partial<UrlState<S>>
): string {
	const patch: Record<string, string | null> = {};
	for (const [name, value] of Object.entries(state)) {
		const key = spec[name];
		if (!key || value === undefined) continue;
		patch[key.param] = value === (key.fallback ?? '') ? null : (value as string);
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
	// Leaving the page must not let a late write navigate away from where it went.
	onDestroy(cancel);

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
		const next = { ...applied, ...patch } as UrlState<S>;
		const nextSignature = signature(next);
		if (nextSignature === appliedSignature) return;
		applied = next;
		appliedSignature = nextSignature;
		const href = urlStateHref(
			untrack(() => page.url),
			spec,
			next
		);
		// The path is the current one plus parameters, so resolve() cannot type it.
		// eslint-disable-next-line svelte/no-navigation-without-resolve
		void goto(href, { replaceState: !push, keepFocus: true, noScroll: true });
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
