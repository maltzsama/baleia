import { fireEvent, render, screen } from '@testing-library/svelte';
import { tick } from 'svelte';
import { describe, expect, it, vi } from 'vitest';

import ConfirmDialog from './ConfirmDialog.svelte';
import DataTable from './DataTable.svelte';
import KeyValueEditor from './KeyValueEditor.svelte';
import MarkdownView from './MarkdownView.svelte';
import ApiKeyUsage from './ApiKeyUsage.svelte';
import OneTimeSecret from './OneTimeSecret.svelte';
import StatusBadge from './StatusBadge.svelte';

describe('StatusBadge', () => {
	it('renders a label for every mapped status', () => {
		render(StatusBadge, { props: { kind: 'statement', status: 'skipped' } });
		expect(screen.getByText('Skipped')).toBeTruthy();
	});

	it('renders the raw value for an unknown status', () => {
		render(StatusBadge, { props: { kind: 'binding', status: 'mystery' } });
		expect(screen.getByText('mystery')).toBeTruthy();
	});

	// #454: a catalog that never synced is not shown as a success.
	it.each([
		['never', 'Never synced', 'bg-bg-toolbar'],
		['running', 'Syncing', 'bg-blue-50'],
		['finished', 'Synced', 'bg-green-50'],
		['failed', 'Sync failed', 'bg-red-50'],
		['unexpected', 'unexpected', 'bg-bg-toolbar']
	])('maps metadata sync %s', (status, label, tone) => {
		render(StatusBadge, { props: { kind: 'metadataSync', status } });
		expect(screen.getByText(label).closest('span[class*="rounded-full"]')?.className).toContain(
			tone
		);
	});
});

describe('MarkdownView', () => {
	it('strips scripts and never renders images', () => {
		const source =
			'<script>alert(1)</script>\n\n[bad](javascript:alert(1))\n\n![alt](https://example.com/x.png)';
		const { container } = render(MarkdownView, { props: { source } });
		expect(container.querySelector('script')).toBeNull();
		expect(container.querySelector('img')).toBeNull();
		expect(container.querySelector('a[href^="javascript:"]')).toBeNull();
	});
});

describe('OneTimeSecret', () => {
	it('requires acknowledgement and removes the secret after closing', async () => {
		render(OneTimeSecret, { props: { open: true, secret: 's3cret-value' } });
		const done = screen.getByRole('button', { name: 'Done' }) as HTMLButtonElement;
		expect(done.disabled).toBe(true);

		const acknowledge = screen.getByLabelText('I have copied this value') as HTMLInputElement;
		await fireEvent.click(acknowledge);
		expect(done.disabled).toBe(false);

		await fireEvent.click(done);
		expect(screen.queryByText('s3cret-value')).toBeNull();
	});
});

describe('KeyValueEditor', () => {
	it('renders protected keys read-only', () => {
		render(KeyValueEditor, {
			props: { value: { region: 'eu-west-1' }, protectedKeys: ['region'] }
		});
		const key = screen.getByPlaceholderText('key') as HTMLInputElement;
		expect(key.readOnly).toBe(true);
	});

	it('flags duplicate keys', async () => {
		render(KeyValueEditor, { props: { value: { a: '1' } } });
		await fireEvent.click(screen.getByRole('button', { name: 'Add row' }));
		const keys = screen.getAllByPlaceholderText('key') as HTMLInputElement[];
		await fireEvent.input(keys[1], { target: { value: 'a' } });
		await fireEvent.blur(keys[1]);
		expect(screen.getByText('Duplicate key "a"')).toBeTruthy();
	});

	it('splits pasted key=value lines into rows', async () => {
		render(KeyValueEditor, { props: { value: {} } });
		const container = screen.getByRole('button', { name: 'Add row' }).parentElement?.parentElement;
		if (!container) throw new Error('container not found');
		await fireEvent.paste(container, {
			clipboardData: { getData: () => 'a=1\nb=2' }
		});
		expect(screen.getAllByPlaceholderText('key')).toHaveLength(2);
	});
});

describe('DataTable', () => {
	it('calls onLoadMore once and renders row links as anchors', async () => {
		const onloadmore = vi.fn();
		render(DataTable, {
			props: {
				caption: 'Orders',
				columns: [{ key: 'name', label: 'Name' }],
				rows: [{ id: '1', name: 'orders' }],
				rowKey: (row: Record<string, unknown>) => String(row.id),
				rowHref: (row: Record<string, unknown>) => `/orders/${row.id}`,
				hasMore: true,
				onloadmore
			}
		});
		expect(screen.getByRole('link', { name: 'orders' }).getAttribute('href')).toBe('/orders/1');
		await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
		expect(onloadmore).toHaveBeenCalledOnce();
	});
});

describe('ConfirmDialog', () => {
	it('gates the confirm button behind type-to-confirm and keeps errors inline', async () => {
		const onconfirm = vi.fn(async () => {
			throw new Error('Server rejected the delete');
		});
		render(ConfirmDialog, {
			props: {
				open: true,
				title: 'Delete table',
				resourceName: 'orders',
				confirmLabel: 'Delete',
				typeToConfirm: true,
				onconfirm
			}
		});

		const confirm = screen.getByRole('button', { name: 'Delete' }) as HTMLButtonElement;
		expect(confirm.disabled).toBe(true);

		await fireEvent.input(screen.getByLabelText('Type "orders" to confirm'), {
			target: { value: 'orders' }
		});
		expect(confirm.disabled).toBe(false);

		await fireEvent.click(confirm);
		expect(onconfirm).toHaveBeenCalledOnce();
		expect(await screen.findByText('Server rejected the delete')).toBeTruthy();
		expect(screen.getByLabelText('Type "orders" to confirm')).toBeTruthy();
	});

	// #1164: the dialog asks for the consequences when it opens and will not
	// confirm until they arrive; a failure keeps it locked with a retry.
	it('loads the consequences on open and gates confirmation until they arrive', async () => {
		let fail = true;
		const loadConsequences = vi.fn(async () => {
			if (fail) throw new Error('impact unavailable');
			return ['2 binding(s) will be deprovisioned.'];
		});
		render(ConfirmDialog, {
			props: {
				open: true,
				title: 'Delete catalog',
				resourceName: 'orders',
				confirmLabel: 'Delete',
				typeToConfirm: true,
				loadConsequences,
				onconfirm: async () => {}
			}
		});

		const confirm = screen.getByRole('button', { name: 'Delete' }) as HTMLButtonElement;
		await fireEvent.input(screen.getByLabelText('Type "orders" to confirm'), {
			target: { value: 'orders' }
		});

		expect(await screen.findByText('impact unavailable')).toBeTruthy();
		expect(confirm.disabled).toBe(true);

		fail = false;
		await fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
		expect(await screen.findByText('2 binding(s) will be deprovisioned.')).toBeTruthy();
		expect(confirm.disabled).toBe(false);
	});

	// #1164: a consequence can say the action cannot proceed yet.
	it('keeps confirmation locked when the action is blocked', async () => {
		render(ConfirmDialog, {
			props: {
				open: true,
				title: 'Remove connection',
				resourceName: 'orders',
				confirmLabel: 'Remove connection',
				typeToConfirm: true,
				blocked: true,
				consequences: ['Its engine warehouse must be deleted first.'],
				onconfirm: async () => {}
			}
		});

		await fireEvent.input(screen.getByLabelText('Type "orders" to confirm'), {
			target: { value: 'orders' }
		});
		const confirm = screen.getByRole('button', {
			name: 'Remove connection'
		}) as HTMLButtonElement;
		expect(confirm.disabled).toBe(true);
	});

	// #1164: a response from a previous open must not replace the current one.
	it('ignores the consequences of a superseded open', async () => {
		const resolvers: Array<(items: string[]) => void> = [];
		const loadConsequences = () =>
			new Promise<string[]>((resolve) => {
				resolvers.push(resolve);
			});
		const view = render(ConfirmDialog, {
			props: {
				open: true,
				title: 'Delete catalog',
				resourceName: 'orders',
				confirmLabel: 'Delete',
				typeToConfirm: true,
				loadConsequences,
				onconfirm: async () => {}
			}
		});

		// Close and reopen while the first load is still pending.
		await view.rerender({ open: false });
		await view.rerender({ open: true });
		expect(resolvers).toHaveLength(2);

		resolvers[1](['1 binding(s) will be deprovisioned.']);
		expect(await screen.findByText('1 binding(s) will be deprovisioned.')).toBeTruthy();
		await fireEvent.input(screen.getByLabelText('Type "orders" to confirm'), {
			target: { value: 'orders' }
		});
		// The reopened dialog, not the one the closed render discarded.
		const confirm = screen.getByRole('button', { name: 'Delete' }) as HTMLButtonElement;
		expect(confirm.disabled).toBe(false);

		// The stale response lands late and changes nothing.
		resolvers[0](['0 binding(s) will be deprovisioned.']);
		await tick();
		expect(screen.queryByText('0 binding(s) will be deprovisioned.')).toBeNull();
		expect(screen.getByText('1 binding(s) will be deprovisioned.')).toBeTruthy();
		expect(confirm.disabled).toBe(false);
	});

	// #1222: every confirmation says what it affects, in text a screen reader reads.
	it('names the resource when the title and the typed label do not', () => {
		render(ConfirmDialog, {
			props: {
				open: true,
				title: 'Suspend user',
				resourceName: 'Ada Lovelace',
				confirmLabel: 'Suspend',
				onconfirm: async () => {}
			}
		});
		const line = screen.getByText('Ada Lovelace');
		expect(line.closest('p')?.textContent).toContain('Affects:');
		expect(screen.getByRole('dialog').contains(line)).toBe(true);
	});

	it('does not repeat a name the caller says the title holds', () => {
		render(ConfirmDialog, {
			props: {
				open: true,
				title: 'Delete policy Ada Lovelace',
				titleNamesResource: true,
				resourceName: 'Ada Lovelace',
				confirmLabel: 'Delete',
				onconfirm: async () => {}
			}
		});
		expect(screen.queryByText('Affects:')).toBeNull();
	});

	// A title is not searched for the name: "Delete table" does not say which
	// table, even when the table is called "table".
	it('names the resource when the title only holds the same word', () => {
		render(ConfirmDialog, {
			props: {
				open: true,
				title: 'Delete table',
				resourceName: 'table',
				confirmLabel: 'Delete',
				onconfirm: async () => {}
			}
		});
		expect(screen.getByText('Affects:')).toBeTruthy();
		expect(screen.getByText('table', { selector: 'strong' })).toBeTruthy();
	});

	it('leaves the name to the typed-confirmation label', () => {
		render(ConfirmDialog, {
			props: {
				open: true,
				title: 'Delete table',
				resourceName: 'orders',
				confirmLabel: 'Delete',
				typeToConfirm: true,
				onconfirm: async () => {}
			}
		});
		expect(screen.queryByText('Affects:')).toBeNull();
		expect(screen.getByLabelText('Type "orders" to confirm')).toBeTruthy();
	});

	it('says nothing about an empty name', () => {
		render(ConfirmDialog, {
			props: {
				open: true,
				title: 'Delete table',
				resourceName: ' ',
				confirmLabel: 'Delete',
				onconfirm: async () => {}
			}
		});
		expect(screen.queryByText('Affects:')).toBeNull();
	});

	it('resets the typed text and the error when it opens for another resource', async () => {
		const view = render(ConfirmDialog, {
			props: {
				open: true,
				title: 'Delete table',
				resourceName: 'orders',
				confirmLabel: 'Delete',
				typeToConfirm: true,
				onconfirm: async () => {
					throw new Error('Server rejected the delete');
				}
			}
		});
		await fireEvent.input(screen.getByLabelText('Type "orders" to confirm'), {
			target: { value: 'orders' }
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Delete' }));
		expect(await screen.findByText('Server rejected the delete')).toBeTruthy();

		await view.rerender({ open: false });
		await view.rerender({ open: true, resourceName: 'customers' });

		expect(screen.queryByText('Server rejected the delete')).toBeNull();
		const input = screen.getByLabelText('Type "customers" to confirm') as HTMLInputElement;
		expect(input.value).toBe('');
		expect((screen.getByRole('button', { name: 'Delete' }) as HTMLButtonElement).disabled).toBe(
			true
		);
	});

	it('returns focus to the trigger after closing', async () => {
		const trigger = document.createElement('button');
		trigger.textContent = 'Open';
		document.body.appendChild(trigger);
		trigger.focus();
		expect(document.activeElement).toBe(trigger);

		render(ConfirmDialog, {
			props: {
				open: true,
				title: 'Delete table',
				resourceName: 'orders',
				confirmLabel: 'Delete',
				onconfirm: async () => {}
			}
		});

		await fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
		expect(document.activeElement).toBe(trigger);
		trigger.remove();
	});
});

// #1020: where to send a freshly issued key.
describe('ApiKeyUsage', () => {
	it('shows the API address, the header and a ready example', () => {
		render(ApiKeyUsage, { props: { secret: 'bal_abc' } });

		expect(screen.getByText('http://localhost:3000/api/v1')).toBeTruthy();
		expect(screen.getByText(/X-Api-Key header/)).toBeTruthy();
		expect(
			screen.getByText("curl -H 'X-Api-Key: bal_abc' http://localhost:3000/api/v1/workspaces")
		).toBeTruthy();
	});

	it('does not point the example at a route a key cannot call', () => {
		const { container } = render(ApiKeyUsage, { props: { secret: 'bal_abc' } });

		expect(container.textContent).not.toContain('/auth/');
	});
});
