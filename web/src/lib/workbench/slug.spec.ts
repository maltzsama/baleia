import { describe, expect, it } from 'vitest';
import { SLUG_PATTERN, slugify } from './slug';

describe('slugify (#1185)', () => {
	it('keeps the ASCII form of a Latin name', () => {
		expect(slugify('Revenue by Region')).toBe('revenue_by_region');
		expect(slugify('Receita por Região')).toBe('receita_por_regiao');
	});

	it('generates a slug for a name with no Latin letters', () => {
		const slug = slugify('月次売上');
		expect(slug).toMatch(SLUG_PATTERN);
		expect(slugify('月次売上')).toBe(slug);
		expect(slugify('Ежемесячная выручка')).not.toBe(slug);
		expect(slugify('الإيرادات الشهرية')).not.toBe(slug);
	});

	it('always produces a slug the API accepts', () => {
		for (const name of ['月次売上', 'Ежемесячная выручка', 'الإيرادات', '123', '___', '  ', '🇧🇷'])
			expect(slugify(name)).toMatch(SLUG_PATTERN);
	});
});
