// Where the assistant is open and what the page on screen can offer it (#1271).
// The workbench shows it in its right sidebar; every other page in a drawer
// opened from the header, so the same panel and store serve both.
import { untrack } from 'svelte';
import type { components } from '#lib/api/schema.js';

export type ContextKind = components['schemas']['AssistantContextRef']['kind'];

/** Something on screen the person may choose to share. Never shared by itself. */
export type ContextOffer = { kind: ContextKind; id: string; label: string };

export class AssistantUi {
	/** The drawer of the pages that have no assistant tab. */
	drawerOpen = $state(false);
	/** Counts the requests to show the workbench's assistant tab. */
	focusRequest = $state(0);
	/** What each page on screen offers, by source. */
	private sources = $state<Record<string, ContextOffer[]>>({});

	/** Everything on screen that can be shared, one entry per object. */
	get offers(): ContextOffer[] {
		const out: ContextOffer[] = [];
		for (const items of Object.values(this.sources)) {
			for (const item of items) {
				if (!out.some((o) => o.kind === item.kind && o.id === item.id)) out.push(item);
			}
		}
		return out;
	}

	/** Opens the assistant where this page has it. */
	open(inWorkbench: boolean) {
		// Always asked, so an assistant that is already open takes the focus too.
		this.focusRequest += 1;
		if (!inWorkbench) this.drawerOpen = true;
	}

	/** Offers items while the caller is on screen; returns what takes them back. */
	provide(source: string, items: ContextOffer[]): () => void {
		// Called from an effect: reading the sources here must not make that effect
		// depend on what it writes.
		untrack(() => {
			this.sources = { ...this.sources, [source]: items };
		});
		return () => {
			untrack(() => {
				const { [source]: _gone, ...rest } = this.sources;
				void _gone;
				this.sources = rest;
			});
		};
	}
}

export const assistantUi = new AssistantUi();
