import { describe, expect, it, vi } from 'vitest';
import { selectRows, type SelectRowsDeps } from './selectRows';
import type { GenerateTarget } from './sqlTemplates';

const target: GenerateTarget = {
	tableId: 't1',
	tableName: 'orders',
	namespace: ['sales'],
	catalogId: 'c1',
	catalog: 'lake'
};

function deps(overrides: Partial<SelectRowsDeps> = {}): SelectRowsDeps {
	return {
		workspaceId: 'w1',
		scope: { catalogId: 'c1', bindingId: 'b1' },
		activeTab: () => '1',
		visit: () => '0',
		load: vi.fn().mockResolvedValue({ preview_sql: 'SELECT * FROM lake.sales.orders LIMIT 100' }),
		insert: vi.fn(),
		template: vi.fn(),
		failed: vi.fn(),
		...overrides
	};
}

describe('selectRows (#1331)', () => {
	it('inserts the rendered query in the tab that asked', async () => {
		const d = deps();
		await selectRows(target, d);
		expect(d.load).toHaveBeenCalledWith('t1', 'b1');
		expect(d.insert).toHaveBeenCalledWith('SELECT * FROM lake.sales.orders LIMIT 100', '1', 'b1');
		expect(d.template).not.toHaveBeenCalled();
	});

	it('uses the template when the tab targets another catalog, so no other engine dialect leaks in', async () => {
		const d = deps({ scope: { catalogId: 'other', bindingId: 'b9' } });
		await selectRows(target, d);
		expect(d.load).not.toHaveBeenCalled();
		expect(d.template).toHaveBeenCalledOnce();
	});

	it('uses the template without a binding or a workspace', async () => {
		for (const d of [
			deps({ scope: { catalogId: 'c1', bindingId: '' } }),
			deps({ scope: null }),
			deps({ workspaceId: undefined })
		]) {
			await selectRows(target, d);
			expect(d.template).toHaveBeenCalledOnce();
			expect(d.insert).not.toHaveBeenCalled();
		}
	});

	it('falls back to the template when the server has no query', async () => {
		const d = deps({ load: vi.fn().mockResolvedValue({ preview_sql: null }) });
		await selectRows(target, d);
		expect(d.template).toHaveBeenCalledOnce();
		expect(d.insert).not.toHaveBeenCalled();
	});

	it('writes nowhere when the person changed tab while the table loaded', async () => {
		let active = '1';
		const d = deps({
			activeTab: () => active,
			load: vi.fn().mockImplementation(async () => {
				active = '2';
				return { preview_sql: 'SELECT 1' };
			})
		});
		await selectRows(target, d);
		expect(d.insert).not.toHaveBeenCalled();
		expect(d.template).not.toHaveBeenCalled();
	});

	it('writes nowhere when the visit changed while the table loaded: another tab, the same tab again, replaced tabs or a left workbench', async () => {
		let visit = '0';
		const d = deps({
			visit: () => visit,
			load: vi.fn().mockImplementation(async () => {
				visit = '1';
				return { preview_sql: 'SELECT 1' };
			})
		});
		await selectRows(target, d);
		expect(d.insert).not.toHaveBeenCalled();
		expect(d.template).not.toHaveBeenCalled();
	});

	it('reports a table that could not be loaded', async () => {
		const d = deps({ load: vi.fn().mockRejectedValue(new Error('down')) });
		await selectRows(target, d);
		expect(d.failed).toHaveBeenCalledOnce();
	});
});
