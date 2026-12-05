import { afterAll, afterEach, beforeAll } from 'vitest';
import { server } from './server';

// jsdom has no ResizeObserver; Svelte's bind:clientWidth needs one. The stub is
// inert, so bound sizes stay at 0 — enough for the virtualized grid's tests.
if (typeof globalThis.ResizeObserver === 'undefined') {
	globalThis.ResizeObserver = class {
		observe() {}
		unobserve() {}
		disconnect() {}
	} as unknown as typeof ResizeObserver;
}

// jsdom has no Range#getClientRects, which CodeMirror's measuring pass calls to
// size a sample line. An empty list lets it fall back to a default width.
if (typeof Range !== 'undefined' && typeof Range.prototype.getClientRects !== 'function') {
	Range.prototype.getClientRects = function () {
		return [] as unknown as DOMRectList;
	};
}

// jsdom ships <dialog> semantics but not the modal methods. The Modal primitive
// relies on showModal()/close(); mirror the open attribute and fire `close`.
if (typeof HTMLDialogElement !== 'undefined' && !HTMLDialogElement.prototype.showModal) {
	HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
		this.setAttribute('open', '');
	};
	HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
		this.removeAttribute('open');
		this.dispatchEvent(new Event('close'));
	};
}

beforeAll(() => server.listen({ onUnhandledFrame: 'error' }));
afterEach(() => server.resetHandlers());
afterAll(() => server.close());
