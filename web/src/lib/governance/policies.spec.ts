import { describe, expect, it } from 'vitest';
import { makeDataPolicy } from '../../test/factories';
import {
	combineWrites,
	groupByTable,
	maskExpression,
	matchMaskTemplate,
	subjectFromKey,
	subjectKey
} from './policies';

const ana = '00000000-0000-0000-0000-0000000000a0';
const bo = '00000000-0000-0000-0000-0000000000b0';
const team = '00000000-0000-0000-0000-0000000000c0';

// #1146: the governance screens' rules, from ADR 0028's policy model.
describe('subject keys', () => {
	it.each([
		[{ user: ana }, `user:${ana}`],
		[{ team }, `team:${team}`],
		[{ group: 'data-eu' }, 'group:data-eu'],
		[{ service_account: bo }, `service_account:${bo}`],
		[{ everyone: true }, 'everyone']
	])('round-trips %j', (subject, key) => {
		expect(subjectKey(subject)).toBe(key);
		expect(subjectFromKey(key)).toEqual(subject);
	});

	it('rejects a malformed key', () => {
		expect(subjectFromKey('')).toBeNull();
		expect(subjectFromKey('user:')).toBeNull();
		expect(subjectFromKey('role:x')).toBeNull();
	});
});

describe('groupByTable', () => {
	it('sorts tables, and filters before masks', () => {
		const groups = groupByTable([
			makeDataPolicy({ id: '1', table: 'b', kind: 'column_mask', column: 'email' }),
			makeDataPolicy({ id: '2', table: 'b' }),
			makeDataPolicy({ id: '3', table: 'a' })
		]);
		expect(groups.map((g) => [g.label, g.policies.map((p) => p.id)])).toEqual([
			['sales.a', ['3']],
			['sales.b', ['2', '1']]
		]);
	});

	it('keeps dotted schema and table names apart', () => {
		const groups = groupByTable([
			makeDataPolicy({ id: '1', schema: 'a.b', table: 'c' }),
			makeDataPolicy({ id: '2', schema: 'a', table: 'b.c' })
		]);
		expect(groups).toHaveLength(2);
		expect(groups.map((g) => g.label)).toEqual(['a.b.c', 'a.b.c']);
		expect(groups.map((g) => g.policies.map((p) => p.id)).sort()).toEqual([['1'], ['2']]);
		expect(new Set(groups.map((g) => g.key)).size).toBe(2);
	});
});

describe('combineWrites', () => {
	it('takes the most restrictive effect of each write', () => {
		const filter = makeDataPolicy();
		const mask = makeDataPolicy({
			kind: 'column_mask',
			writes: { insert: 'refused', update: 'refused', delete: 'refused', merge: 'refused' }
		});
		expect(combineWrites([filter])).toEqual(filter.writes);
		expect(combineWrites([filter, mask])).toEqual(mask.writes);
		expect(combineWrites([])).toBeNull();
	});
});

describe('maskExpression', () => {
	it('fills each template', () => {
		expect(maskExpression('null_value', 'email', { type: 'varchar' })).toBe(
			'CAST(NULL AS VARCHAR)'
		);
		expect(maskExpression('constant', 'email', { value: "it's" })).toBe("'it''s'");
		expect(maskExpression('partial', 'phone', { keep: 4, from: 'end' })).toBe(
			'concat(\'***\', substr("phone", -4))'
		);
		expect(maskExpression('partial', 'phone', { keep: 2, from: 'start' })).toBe(
			'concat(substr("phone", 1, 2), \'***\')'
		);
		expect(maskExpression('sha256', 'Tax ID')).toBe('to_hex(sha256(to_utf8("Tax ID")))');
		// A reserved word is a valid column once quoted.
		expect(maskExpression('sha256', 'order')).toBe('to_hex(sha256(to_utf8("order")))');
	});

	it('never puts anything but a type name into CAST', () => {
		expect(maskExpression('null_value', 'c', { type: 'varchar) OR (1=1' })).toBe(
			'CAST(NULL AS VARCHAR)'
		);
		expect(maskExpression('null_value', 'c', { type: 'decimal(10, 2)' })).toBe(
			'CAST(NULL AS DECIMAL(10, 2))'
		);
		for (const bad of [
			'varchar) OR (1=1',
			'varchar(',
			'varchar()',
			"varchar'; DROP",
			'array(varchar) -- x',
			'a) , (SELECT 1'
		]) {
			expect(maskExpression('null_value', 'c', { type: bad })).toBe('CAST(NULL AS VARCHAR)');
		}
	});

	// #1262: a structured column keeps its own type.
	it('keeps the type of a structured column', () => {
		expect(maskExpression('null_value', 'c', { type: 'array(varchar)' })).toBe(
			'CAST(NULL AS ARRAY(VARCHAR))'
		);
		expect(maskExpression('null_value', 'c', { type: 'row(a bigint, b varchar(5))' })).toBe(
			'CAST(NULL AS ROW(A BIGINT, B VARCHAR(5)))'
		);
		expect(maskExpression('null_value', 'c', { type: 'timestamp(3) with time zone' })).toBe(
			'CAST(NULL AS TIMESTAMP(3) WITH TIME ZONE)'
		);
	});
});

// #1262: a saved mask follows its template only when it is what it makes.
describe('matchMaskTemplate', () => {
	it.each([
		['null_value', 'email', { type: 'DECIMAL(10, 2)' }],
		['constant', 'email', { value: "it's" }],
		['partial', 'phone', { keep: 4, from: 'end' }],
		['partial', 'phone', { keep: 2, from: 'start' }],
		['sha256', 'Tax ID', {}]
	] as const)('reads back what %s made for %s', (template, column, options) => {
		const expression = maskExpression(template, column, options);
		expect(matchMaskTemplate(template, column, expression)).toMatchObject(options);
	});

	it('says no to a look-alike, another column or another template', () => {
		expect(matchMaskTemplate('sha256', 'email', 'to_hex(sha256(to_utf8("other")))')).toBeNull();
		expect(matchMaskTemplate('constant', 'email', "'***' || 'x'")).toBeNull();
		expect(
			matchMaskTemplate('partial', 'phone', 'concat(\'***\', substr("email", -4))')
		).toBeNull();
		expect(matchMaskTemplate('null_value', 'c', 'CAST(NULL AS varchar) ')).toBeNull();
		expect(matchMaskTemplate('constant', 'c', 'CAST(NULL AS VARCHAR)')).toBeNull();
	});
});
