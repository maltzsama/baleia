import { describe, expect, it } from 'vitest';
import {
	definitionsFor,
	findParameterNames,
	newState,
	parameterOfField,
	statesFromDefinitions,
	valuesFor
} from './queryParams';

describe('findParameterNames', () => {
	it.each([
		['SELECT :a, :b, :a', ['a', 'b']],
		['SELECT \':a\', ":b", `:c`', []],
		['SELECT 1 -- :a\n, :b', ['b']],
		['SELECT /* :a */ :b', ['b']],
		['SELECT x::date, y::text', []],
		['SELECT a[1:2], doc:field, t.c:x', []],
		['SELECT :1, : a, :', []],
		["SELECT 'it''s :a', :b", ['b']],
		['SELECT :_x1 + :X', ['_x1', 'X']],
		['WHERE a=:a AND(b=:b)', ['a', 'b']],
		[
			'SELECT :constructor, :toString, :__proto__, :constructor',
			['constructor', 'toString', '__proto__']
		],
		['SELECT $$it\'s :a$$, $q$ " :b $q$, :c, $1', ['c']]
	])('%s', (sql, names) => {
		expect(findParameterNames(sql)).toEqual(names);
	});
});

describe('values and definitions', () => {
	it('sends one value per name in the run text, NULL as null', () => {
		const states = { a: { ...newState('number'), value: '3' }, b: { ...newState(), isNull: true } };
		expect(valuesFor('SELECT :a, :b, :c', states)).toEqual([
			{ name: 'a', type: 'number', value: '3' },
			{ name: 'b', type: 'text', value: null },
			{ name: 'c', type: 'text', value: '' }
		]);
		expect(valuesFor('SELECT 1', states)).toBeUndefined();
	});

	it('keeps a default only when asked, and never for a sensitive parameter', () => {
		const states = {
			a: { ...newState('date'), value: '2026-01-01', keepDefault: true },
			b: { ...newState(), value: 'typed' },
			c: { ...newState(), value: 'secret', sensitive: true, keepDefault: true }
		};
		expect(definitionsFor('SELECT :a, :b, :c', states)).toEqual([
			{ name: 'a', type: 'date', default: '2026-01-01' },
			{ name: 'b', type: 'text' },
			{ name: 'c', type: 'text', sensitive: true }
		]);
	});

	it('fills a tab from saved definitions', () => {
		expect(statesFromDefinitions([{ name: 'a', type: 'date', default: '2026-01-01' }])).toEqual({
			a: { type: 'date', value: '2026-01-01', isNull: false, sensitive: false, keepDefault: true }
		});
		expect(parameterOfField('parameters.region')).toBe('region');
		expect(parameterOfField('sql')).toBeNull();
	});
});
