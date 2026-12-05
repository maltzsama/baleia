import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';

// #1200: the column type chips read theme tokens; every pair meets WCAG AA in
// both themes.
const css = readFileSync(resolve(process.cwd(), 'src/app.css'), 'utf8');
const component = readFileSync(
	resolve(process.cwd(), 'src/lib/components/TableDetail.svelte'),
	'utf8'
);

const KINDS = ['string', 'numeric', 'temporal', 'bool', 'other'];

function block(selector: string): string {
	const start = css.indexOf(`${selector} {`);
	return css.slice(start, css.indexOf('\n}', start));
}

function token(scope: string, name: string): string {
	const match = new RegExp(`--color-type-${name}:\\s*(#[0-9a-fA-F]{6});`).exec(scope);
	if (!match) throw new Error(`token ${name} missing`);
	return match[1];
}

function luminance(hex: string): number {
	const [r, g, b] = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255);
	const channel = (c: number) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
	return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b);
}

function contrast(a: string, b: string): number {
	const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
	return (hi + 0.05) / (lo + 0.05);
}

describe('column type chips', () => {
	it('take their colors from theme tokens, not literals', () => {
		const style = component.slice(component.indexOf('<style>'));
		expect(style).not.toMatch(/:\s*#[0-9a-fA-F]{3,8}/);
		for (const kind of KINDS) {
			expect(style).toContain(`var(--color-type-${kind})`);
			expect(style).toContain(`var(--color-type-${kind}-bg)`);
			expect(style).toContain(`var(--color-type-${kind}-border)`);
		}
	});

	for (const [theme, scope] of [
		['light', block('@theme')],
		['dark', block('.dark')]
	] as const) {
		for (const kind of KINDS) {
			it(`meets AA contrast for ${kind} in the ${theme} theme`, () => {
				expect(contrast(token(scope, kind), token(scope, `${kind}-bg`))).toBeGreaterThanOrEqual(
					4.5
				);
			});
		}
	}
});
