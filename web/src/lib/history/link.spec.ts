import { describe, expect, it } from 'vitest';
import { executionLink, executionPath } from './link';

describe('execution link', () => {
	it('names the workspace and the run, and nothing else', () => {
		expect(executionPath('ws 1', 'ex/1')).toBe('/history?ws=ws+1&execution=ex%2F1');
		expect(executionLink('https://baleia.example', 'w1', 'e1')).toBe(
			'https://baleia.example/history?ws=w1&execution=e1'
		);
	});
});
