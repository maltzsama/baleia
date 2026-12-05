import { m } from '#lib/paraglide/messages.js';
import type { components } from '#lib/api/schema.js';
import { apiErrorMessage, client } from '#lib/api/client.js';
import { describeError } from '#lib/errors/catalog.js';
import { streamEvents, type SseFrame } from './sse';

type Conversation = components['schemas']['AssistantConversation'];
type Message = components['schemas']['AssistantMessage'];
type ContextRef = components['schemas']['AssistantContextRef'];
type ContextItem = components['schemas']['AssistantContextItem'];

/** A chosen item: what the person sees on the chip, and what is sent. */
export type ChosenContext = ContextRef & { label: string };

/** What the model would receive for the chosen items. */
export type ContextPreview = {
	state: 'idle' | 'loading' | 'ready' | 'error';
	items: ContextItem[];
	error: string;
};

/** How many items one message may carry (the server's limit). */
const MAX_CONTEXT = 5;

export class AssistantStore {
	enabled = $state(false);
	dataSharing = $state<'metadata_only' | 'metadata_and_samples'>('metadata_only');
	conversations = $state<Conversation[]>([]);
	active = $state<Conversation | null>(null);
	messages = $state<Message[]>([]);
	streamingText = $state('');
	state = $state<'idle' | 'running' | 'interrupted'>('idle');
	loading = $state(false);
	error = $state('');
	loadError = $state('');
	/** Items the person chose for the next message, never added by the app. */
	context = $state<ChosenContext[]>([]);
	preview = $state<ContextPreview>({ state: 'idle', items: [], error: '' });

	private abort: AbortController | null = null;
	private workspaceId = '';
	private loadRun = 0;
	private previewRun = 0;
	private openRun = 0;
	private streamConnected = false;
	private streamReady: Promise<boolean> | null = null;
	private resolveStreamReady: ((connected: boolean) => void) | null = null;

	async loadStatus() {
		try {
			const { data } = await client.GET('/assistant/status');
			if (data) {
				this.enabled = data.enabled;
				this.dataSharing = data.data_sharing;
			}
		} catch {
			this.enabled = false;
		}
	}

	async load(workspaceId: string) {
		const workspaceChanged = this.workspaceId !== workspaceId;
		this.workspaceId = workspaceId;
		const run = ++this.loadRun;
		if (workspaceChanged) {
			this.openRun += 1;
			this.stop();
			// Nothing of the old workspace stays: its conversations, and the items
			// chosen from its data.
			this.conversations = [];
			this.clearContext();
			this.active = null;
			this.messages = [];
			this.streamingText = '';
			this.state = 'idle';
			this.error = '';
		}
		if (!this.enabled || !workspaceId) return;
		this.loading = true;
		this.loadError = '';
		try {
			const { data, error } = await client.GET('/assistant/conversations', {
				params: { query: { workspace_id: workspaceId } }
			});
			if (run !== this.loadRun) return;
			if (error || !data) {
				this.loadError = apiErrorMessage(
					error,
					m.assistant_storesvelte_could_not_load_conversations()
				);
				return;
			}
			this.conversations = data;
			if (this.active && !data.some((c) => c.id === this.active?.id)) {
				this.active = null;
				this.messages = [];
			}
			if (!this.active && data.length > 0 && run === this.loadRun) await this.open(data[0].id);
		} catch (error) {
			if (run === this.loadRun) {
				this.loadError = apiErrorMessage(
					error,
					m.assistant_storesvelte_could_not_load_conversations()
				);
			}
		} finally {
			if (run === this.loadRun) this.loading = false;
		}
	}

	async open(id: string) {
		const workspaceId = this.workspaceId;
		const run = ++this.openRun;
		const { data, error } = await client.GET('/assistant/conversations/{id}', {
			params: { path: { id } }
		});
		if (run !== this.openRun || workspaceId !== this.workspaceId) return;
		if (error || !data) {
			this.error = apiErrorMessage(
				error,
				m.assistant_storesvelte_could_not_open_the_conversation()
			);
			return;
		}
		this.stop();
		this.active = {
			id: data.id,
			workspace_id: data.workspace_id,
			title: data.title,
			state: data.state as Conversation['state'],
			last_seq: data.last_seq,
			created_at: data.created_at,
			updated_at: data.updated_at
		};
		this.messages = data.messages;
		this.state = data.state as Conversation['state'];
		this.streamingText = '';
		this.connect();
	}

	async create() {
		if (!this.workspaceId) return;
		const { data, error } = await client.POST('/assistant/conversations', {
			body: { workspace_id: this.workspaceId }
		});
		if (error || !data) {
			this.error = apiErrorMessage(error, m.assistant_storesvelte_could_not_start_a_conversation());
			return;
		}
		this.conversations = [data, ...this.conversations];
		await this.open(data.id);
	}

	async send(text: string): Promise<boolean> {
		this.state = 'running';
		this.streamingText = '';
		this.error = '';
		const workspaceId = this.workspaceId;
		let conversationId: string | null = null;
		let openRun = this.openRun;
		try {
			if (!this.active) await this.create();
			conversationId = this.active?.id ?? null;
			openRun = this.openRun;
			if (!conversationId || !(await this.ensureConnected())) return false;
			if (this.active?.id !== conversationId || this.openRun !== openRun) return false;
			const shared = this.context.map(({ kind, id }) => ({ kind, id }));
			const { error } = await client.POST('/assistant/conversations/{id}/messages', {
				params: { path: { id: conversationId } },
				body: shared.length > 0 ? { text, context: shared } : { text }
			});
			if (error) {
				if (this.active?.id === conversationId && this.openRun === openRun) {
					this.state = 'idle';
					this.error = apiErrorMessage(error, m.assistant_storesvelte_could_not_send_the_message());
				}
				return false;
			}
			// The message carries them now: the next one starts without. Anything added
			// while it was going out is the next message's.
			if (this.workspaceId === workspaceId) {
				this.context = this.context.filter(
					(item) => !shared.some((sent) => sent.kind === item.kind && sent.id === item.id)
				);
				void this.refreshPreview();
			}
			return true;
		} catch (error) {
			if (this.active?.id === conversationId && this.openRun === openRun) {
				this.state = 'idle';
				this.streamingText = '';
				this.error = apiErrorMessage(error, m.assistant_storesvelte_could_not_send_the_message());
			}
			return false;
		}
	}

	/** Names a conversation; the list and the open one follow the answer. */
	async rename(id: string, title: string): Promise<boolean> {
		const next = title.trim();
		if (!next) return false;
		let result;
		try {
			result = await client.PATCH('/assistant/conversations/{id}', {
				params: { path: { id } },
				body: { title: next }
			});
		} catch (e) {
			this.error = apiErrorMessage(e, m.assistant_storesvelte_could_not_rename_the_conversation());
			return false;
		}
		const { data, error } = result;
		if (error || !data) {
			this.error = apiErrorMessage(
				error,
				m.assistant_storesvelte_could_not_rename_the_conversation()
			);
			return false;
		}
		this.conversations = this.conversations.map((c) => (c.id === id ? data : c));
		if (this.active?.id === id) this.active = { ...this.active, title: data.title };
		return true;
	}

	/** Adds an item the person chose; the same object is added once. */
	addContext(item: ChosenContext) {
		if (this.context.some((c) => c.kind === item.kind && c.id === item.id)) return;
		if (this.context.length >= MAX_CONTEXT) return;
		this.context = [...this.context, item];
		void this.refreshPreview();
	}

	removeContext(kind: ChosenContext['kind'], id: string) {
		this.context = this.context.filter((c) => !(c.kind === kind && c.id === id));
		void this.refreshPreview();
	}

	clearContext() {
		this.previewRun += 1;
		this.context = [];
		this.preview = { state: 'idle', items: [], error: '' };
	}

	/** Asks the server what the chosen items would send. */
	async refreshPreview() {
		const run = ++this.previewRun;
		const workspaceId = this.workspaceId;
		if (this.context.length === 0 || !workspaceId) {
			this.preview = { state: 'idle', items: [], error: '' };
			return;
		}
		this.preview = { state: 'loading', items: [], error: '' };
		try {
			const { data, error } = await client.POST('/assistant/context/preview', {
				body: {
					workspace_id: workspaceId,
					items: this.context.map(({ kind, id }) => ({ kind, id }))
				}
			});
			if (run !== this.previewRun || workspaceId !== this.workspaceId) return;
			if (error || !data) {
				this.preview = {
					state: 'error',
					items: [],
					error: apiErrorMessage(error, m.assistant_storesvelte_could_not_read_the_context())
				};
				return;
			}
			this.dataSharing = data.data_sharing;
			this.preview = { state: 'ready', items: data.items, error: '' };
		} catch (error) {
			if (run !== this.previewRun) return;
			this.preview = {
				state: 'error',
				items: [],
				error: apiErrorMessage(error, m.assistant_storesvelte_could_not_read_the_context())
			};
		}
	}

	async cancel() {
		if (!this.active) return;
		this.state = 'idle';
		this.streamingText = '';
		const { error } = await client.POST('/assistant/conversations/{id}/cancel', {
			params: { path: { id: this.active.id } }
		});
		if (error)
			this.error = apiErrorMessage(
				error,
				m.assistant_storesvelte_the_assistant_stream_disconnected()
			);
	}

	async remove(id: string) {
		const removingActive = this.active?.id === id;
		const { error } = await client.DELETE('/assistant/conversations/{id}', {
			params: { path: { id } }
		});
		// The delete dialog shows a failure and stays open, so it is thrown, not
		// stored (#1221).
		if (error) throw new Error(apiErrorMessage(error, m.confirmdialog_the_action_failed()));
		if (removingActive && this.active?.id !== id) return;
		if (removingActive) this.stop();
		this.conversations = this.conversations.filter((c) => c.id !== id);
		if (removingActive) {
			this.active = null;
			this.messages = [];
			this.streamingText = '';
			this.state = 'idle';
		}
	}

	stop() {
		this.abort?.abort();
		this.abort = null;
		this.streamConnected = false;
		this.resolveStreamReady?.(false);
		this.resolveStreamReady = null;
		this.streamReady = null;
	}

	private connect(): Promise<boolean> | null {
		if (!this.active) return null;
		this.stop();
		const controller = new AbortController();
		this.abort = controller;
		const ready = new Promise<boolean>((resolve) => {
			this.resolveStreamReady = resolve;
		});
		this.streamReady = ready;
		const last = this.messages.reduce((max, msg) => Math.max(max, msg.seq), 0);
		const stream = streamEvents(
			`/assistant/conversations/${this.active.id}/events?after_seq=${last}`,
			{
				signal: controller.signal,
				onOpen: () => {
					if (this.abort !== controller) return;
					this.streamConnected = true;
					this.resolveStreamReady?.(true);
				},
				onEvent: (frame) => this.onFrame(frame)
			}
		);
		void stream.then(
			() => {
				if (this.abort !== controller) return;
				this.abort = null;
				this.streamConnected = false;
				this.resolveStreamReady?.(false);
				this.resolveStreamReady = null;
				this.streamReady = null;
				this.state = 'idle';
				this.streamingText = '';
				this.error = m.assistant_storesvelte_the_assistant_stream_disconnected();
			},
			(error) => {
				if (this.abort !== controller) return;
				this.abort = null;
				this.streamConnected = false;
				this.resolveStreamReady?.(false);
				this.resolveStreamReady = null;
				this.streamReady = null;
				if (!controller.signal.aborted) {
					this.state = 'idle';
					this.streamingText = '';
					this.error = describeError(error).title;
				}
			}
		);
		return ready;
	}

	private async ensureConnected(): Promise<boolean> {
		if (this.streamConnected) return true;
		const ready = this.streamReady ?? this.connect();
		if (!ready) return false;
		const connected = await ready;
		if (connected) this.error = '';
		return connected;
	}

	private onFrame(frame: SseFrame) {
		if (frame.event === 'state') {
			try {
				const payload = JSON.parse(frame.data) as { state?: Conversation['state'] };
				if (
					payload.state === 'idle' ||
					payload.state === 'running' ||
					payload.state === 'interrupted'
				) {
					this.state = payload.state;
				}
			} catch {
				// Persisted messages remain authoritative when a snapshot is malformed.
			}
			return;
		}
		if (frame.event === 'delta') {
			try {
				const payload = JSON.parse(frame.data) as { text?: string };
				this.streamingText += payload.text ?? '';
			} catch {
				// A malformed delta is not worth failing the turn.
			}
			return;
		}
		if (frame.event !== 'message') return;
		try {
			const message = JSON.parse(frame.data) as Message;
			if (this.messages.some((msg) => msg.seq === message.seq)) return;
			this.messages = [...this.messages, message];
			if (message.role === 'assistant' || message.role === 'notice') {
				this.streamingText = '';
				this.state = message.role === 'notice' ? 'interrupted' : 'idle';
			}
		} catch {
			// Ignore a frame the server did not finish writing.
		}
	}
}

export const assistantStore = new AssistantStore();
