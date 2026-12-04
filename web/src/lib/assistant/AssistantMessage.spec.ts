import { fireEvent, render, screen } from '@testing-library/svelte';
import { describe, expect, it, vi } from 'vitest';
import AssistantMessage from './AssistantMessage.svelte';

const answer = [
	'Revenue grew **12%**.',
	'',
	'```sql',
	'SELECT region, sum(total) FROM orders GROUP BY 1',
	'```',
	'',
	'Then check:',
	'',
	'```json',
	'{"a": 1}',
	'```'
].join('\n');

// #1271: SQL in an answer can be copied or opened in the workbench, never run.
describe('AssistantMessage', () => {
	it('keeps the prose and gives each code block its own named region', () => {
		render(AssistantMessage, { props: { source: answer, onopensql: vi.fn() } });
		expect(screen.getByText('12%')).toBeTruthy();
		expect(screen.getByText('Then check:')).toBeTruthy();
		expect(screen.getAllByLabelText('Code from the assistant')).toHaveLength(2);
	});

	it('offers Open in workbench for SQL only, and passes the SQL', async () => {
		const open = vi.fn();
		render(AssistantMessage, { props: { source: answer, onopensql: open } });

		const buttons = screen.getAllByRole('button', { name: 'Open in workbench' });
		expect(buttons).toHaveLength(1);
		await fireEvent.click(buttons[0]);
		expect(open).toHaveBeenCalledWith('SELECT region, sum(total) FROM orders GROUP BY 1');
	});

	it('treats an unlabeled SELECT as SQL and an unlabeled note as text', () => {
		render(AssistantMessage, {
			props: { source: '```\nselect 1\n```\n\n```\nhello\n```', onopensql: vi.fn() }
		});
		expect(screen.getAllByRole('button', { name: 'Open in workbench' })).toHaveLength(1);
	});

	it('copies the code', async () => {
		const write = vi.fn().mockResolvedValue(undefined);
		Object.defineProperty(navigator, 'clipboard', {
			value: { writeText: write },
			configurable: true
		});
		render(AssistantMessage, { props: { source: answer, onopensql: vi.fn() } });

		await fireEvent.click(screen.getAllByRole('button', { name: /Copy/ })[0]);
		expect(write).toHaveBeenCalledWith('SELECT region, sum(total) FROM orders GROUP BY 1');
	});

	it('shows no Open in workbench where the caller cannot open', () => {
		render(AssistantMessage, { props: { source: answer } });
		expect(screen.queryByRole('button', { name: 'Open in workbench' })).toBeNull();
	});
});
