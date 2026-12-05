import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { afterEach, describe, expect, it } from 'vitest';
import ParametersPanel from './ParametersPanel.svelte';
import { newState, type ParameterState } from './queryParams';

afterEach(cleanup);

function panel(params: Record<string, ParameterState>, errors: Record<string, string> = {}) {
	return render(ParametersPanel, { names: Object.keys(params), params, errors });
}

describe('ParametersPanel (#1216)', () => {
	it('draws an input per parameter and writes what is typed into the tab', async () => {
		const params = { region: newState(), day: newState('date') };
		panel(params);
		const region = screen.getByLabelText('Value of :region');
		await fireEvent.input(region, { target: { value: 'emea' } });
		expect(params.region.value).toBe('emea');
		expect((screen.getByLabelText('Value of :day') as HTMLInputElement).type).toBe('date');
	});

	it('masks a sensitive value and offers no default for it', () => {
		const params = { token: { ...newState(), sensitive: true } };
		panel(params);
		expect((screen.getByLabelText('Value of :token') as HTMLInputElement).type).toBe('password');
		expect((screen.getByLabelText('Keep as default') as HTMLInputElement).disabled).toBe(true);
	});

	it('marking a parameter sensitive drops its default', async () => {
		const params = { token: { ...newState(), value: 'x', keepDefault: true } };
		panel(params);
		await fireEvent.click(screen.getByLabelText('Sensitive'));
		expect(params.token.sensitive).toBe(true);
		expect(params.token.keepDefault).toBe(false);
	});

	it('NULL is kept on the tab, and the server error shows on its input', async () => {
		const params = { a: newState(), b: newState() };
		panel(params, { b: 'A value is required.' });
		expect(screen.getByText('A value is required.')).not.toBeNull();
		await fireEvent.click(screen.getAllByLabelText('NULL')[0]);
		expect(params.a.isNull).toBe(true);
	});

	it('changing the type does not carry the value over', async () => {
		const params = { n: { ...newState(), value: 'abc' } };
		panel(params);
		await fireEvent.change(screen.getByLabelText('Type of :n'), { target: { value: 'boolean' } });
		expect(params.n.type).toBe('boolean');
		expect(params.n.value).toBe('true');
	});
});
