import { describe, expect, it } from 'vitest';
import type { FieldNode } from './explore';
import {
	addValue,
	entryText,
	kindOf,
	labelOf,
	nullOp,
	parseEntry,
	reconcileValues,
	removeValue,
	valueKey
} from './filterValues';
import { wireValue } from './suggest';

function dim(type: FieldNode['type']): FieldNode {
	return { name: 'f', label: 'F', kind: 'dimension', type, grains: [], model: 'm' };
}

describe('kindOf', () => {
	it('follows the logical type and treats a measure as a number', () => {
		expect(kindOf(dim('string'))).toBe('text');
		expect(kindOf(dim('int64'))).toBe('integer');
		expect(kindOf(dim('float64'))).toBe('number');
		expect(kindOf(dim('date'))).toBe('date');
		expect(kindOf(dim('timestamptz'))).toBe('timestamptz');
		expect(kindOf({ ...dim('string'), kind: 'metric' })).toBe('number');
		expect(kindOf(undefined)).toBe('number');
	});
});

describe('parseEntry', () => {
	it('keeps text exactly as typed', () => {
		expect(parseEntry('text', ' a, b ')).toEqual({ ok: true, value: ' a, b ' });
		expect(parseEntry('text', '')).toEqual({ ok: true, value: '' });
	});
	it('reads integers, exact beyond 2^53', () => {
		expect(parseEntry('integer', ' 42 ')).toEqual({ ok: true, value: 42 });
		expect(parseEntry('integer', '-7')).toEqual({ ok: true, value: -7 });
		expect(parseEntry('integer', '9007199254740993')).toEqual({
			ok: true,
			value: '9007199254740993'
		});
		expect(parseEntry('integer', '1.5')).toEqual({ ok: false });
		expect(parseEntry('integer', '')).toEqual({ ok: false });
	});
	it('reads numbers', () => {
		expect(parseEntry('number', '1.5')).toEqual({ ok: true, value: 1.5 });
		expect(parseEntry('number', 'abc')).toEqual({ ok: false });
		expect(parseEntry('number', '')).toEqual({ ok: false });
		expect(parseEntry('number', 'Infinity')).toEqual({ ok: false });
	});
	it('reads dates and refuses days that do not exist', () => {
		expect(parseEntry('date', '2026-01-31')).toEqual({ ok: true, value: '2026-01-31' });
		expect(parseEntry('date', '2026-02-31')).toEqual({ ok: false });
		expect(parseEntry('date', '31/01/2026')).toEqual({ ok: false });
	});
	it('reads timestamps and gives a timestamptz its UTC marker', () => {
		expect(parseEntry('timestamp', '2026-01-31T10:30')).toEqual({
			ok: true,
			value: '2026-01-31T10:30'
		});
		expect(parseEntry('timestamptz', '2026-01-31T10:30')).toEqual({
			ok: true,
			value: '2026-01-31T10:30:00Z'
		});
		expect(parseEntry('timestamptz', '2026-01-31T10:30:15.5')).toEqual({
			ok: true,
			value: '2026-01-31T10:30:15.5Z'
		});
		expect(parseEntry('timestamp', 'yesterday')).toEqual({ ok: false });
	});
});

describe('entryText', () => {
	it('shows a value as it is typed', () => {
		expect(entryText('integer', 5)).toBe('5');
		expect(entryText('text', '')).toBe('');
		expect(entryText('text', null)).toBe('');
		expect(entryText('timestamptz', '2026-01-31T10:30:00Z')).toBe('2026-01-31T10:30');
		expect(entryText('timestamp', '2026-01-31 10:30:15')).toBe('2026-01-31T10:30:15');
		// A link may carry an offset: the input shows the same instant in UTC, which
		// is what typing it back reads.
		expect(entryText('timestamptz', '2026-01-31T10:30:00+02:00')).toBe('2026-01-31T08:30');
		expect(entryText('timestamptz', '2026-01-31T10:30:15.250-0300')).toBe(
			'2026-01-31T13:30:15.250'
		);
	});
});

describe('value lists', () => {
	it('tells 1 from "1" and NULL from the empty string', () => {
		expect(valueKey(1)).not.toBe(valueKey('1'));
		expect(valueKey(null)).not.toBe(valueKey(''));
		expect(addValue([1], '1')).toEqual([1, '1']);
		expect(addValue([1], 1)).toEqual([1]);
		expect(removeValue([1, '1', ''], '1')).toEqual([1, '']);
	});
	it('labels the empty string and NULL', () => {
		expect(labelOf('')).toEqual({ text: '', special: 'empty' });
		expect(labelOf(null)).toEqual({ text: '', special: 'null' });
		expect(labelOf('a')).toEqual({ text: 'a', special: null });
	});
	it('keeps what still fits when the operator changes', () => {
		expect(reconcileValues(['a', 'b'], '=')).toEqual(['a']);
		expect(reconcileValues(['a', 'b'], 'in')).toEqual(['a', 'b']);
		expect(reconcileValues(['a'], 'is_null')).toEqual([]);
	});
	it('maps a NULL pick to the operator that matches the filter', () => {
		expect(nullOp('in')).toBe('is_null');
		expect(nullOp('=')).toBe('is_null');
		expect(nullOp('not_in')).toBe('is_not_null');
		expect(nullOp('!=')).toBe('is_not_null');
	});
});

describe('wireValue', () => {
	const col = (kind: string) =>
		({ name: 'c', type: '', nativeType: '', kind, nested: false }) as never;
	it('keeps 64-bit integers exact', () => {
		expect(wireValue('integer', 5n, col('number'))).toBe(5);
		expect(wireValue('integer', 9007199254740993n, col('number'))).toBe('9007199254740993');
	});
	it('writes dates and timestamps as the text a filter carries', () => {
		expect(wireValue('date', Date.UTC(2026, 0, 31), col('date'))).toBe('2026-01-31');
		expect(wireValue('timestamp', Date.UTC(2026, 0, 31, 10, 30), col('timestamp'))).toBe(
			'2026-01-31T10:30:00'
		);
		expect(wireValue('timestamptz', Date.UTC(2026, 0, 31, 10, 30), col('timestamp'))).toBe(
			'2026-01-31T10:30:00Z'
		);
	});
	it('reads text and numbers', () => {
		expect(wireValue('text', 'a, b', col('string'))).toBe('a, b');
		expect(wireValue('number', 1.5, col('number'))).toBe(1.5);
	});
});
