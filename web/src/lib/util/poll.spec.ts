import { describe, expect, it, vi } from 'vitest';
import { poll } from './poll';

describe('poll', () => {
	it('resolves when the terminal predicate matches', async () => {
		let calls = 0;
		const { done } = poll(async () => ++calls, {
			until: (value) => value >= 3,
			intervals: [1, 1],
			maxDurationMs: 1000
		});
		await expect(done).resolves.toBe(3);
	});

	it('stops and aborts the in-flight request', async () => {
		let signal: AbortSignal | undefined;
		const onValue = vi.fn();
		const { stop, done } = poll(
			(abortSignal) => {
				signal = abortSignal;
				return new Promise<number>((resolve) => {
					abortSignal.addEventListener('abort', () => resolve(0), { once: true });
				});
			},
			{ until: () => false, intervals: [1000], maxDurationMs: 1000, onValue }
		);
		await Promise.resolve();
		stop();
		expect(signal?.aborted).toBe(true);
		await expect(done).resolves.toBe('stopped');
		expect(onValue).not.toHaveBeenCalled();
	});

	it('keeps one polling chain when visibility resumes during a request', async () => {
		vi.useFakeTimers();
		const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
		let release = () => {};
		const pending = new Promise<void>((resolve) => (release = resolve));
		const request = vi
			.fn()
			.mockImplementationOnce(async () => {
				await pending;
				return 1;
			})
			.mockResolvedValue(2);
		const onValue = vi.fn();
		const controller = poll(request, { until: () => false, intervals: [100], onValue });
		try {
			hidden.mockReturnValue(true);
			document.dispatchEvent(new Event('visibilitychange'));
			hidden.mockReturnValue(false);
			document.dispatchEvent(new Event('visibilitychange'));
			document.dispatchEvent(new Event('visibilitychange'));
			expect(request).toHaveBeenCalledTimes(1);
			release();
			await vi.advanceTimersByTimeAsync(100);
			expect(request).toHaveBeenCalledTimes(2);
			expect(onValue.mock.calls).toEqual([[1], [2]]);
		} finally {
			controller.stop();
			release();
			hidden.mockRestore();
			vi.useRealTimers();
		}
	});

	it('times out after maxDurationMs', async () => {
		const { done } = poll(async () => 0, {
			until: () => false,
			intervals: [1],
			maxDurationMs: 5
		});
		await expect(done).resolves.toBe('timeout');
	});

	it('chooses the delay from the last value with intervalFor', async () => {
		const seen: number[] = [];
		const { done } = poll(async () => seen.length + 1, {
			until: (value) => value >= 3,
			intervalFor: (value) => {
				seen.push(value ?? 0);
				return 1;
			},
			maxDurationMs: 1000
		});
		await expect(done).resolves.toBe(3);
		expect(seen).toEqual([1, 2]);
	});
});
