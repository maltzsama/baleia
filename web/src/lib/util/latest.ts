/**
 * Keeps only the answer of the latest request. `begin()` starts one and returns
 * a check that stays true until another request begins or `cancel()` runs, so a
 * slower answer for a previous workspace, engine or filter is dropped instead of
 * overwriting what is on screen.
 */
export function createLatest() {
	let run = 0;
	return {
		begin(): () => boolean {
			const mine = ++run;
			return () => mine === run;
		},
		/** Makes every request in flight stale. */
		cancel(): void {
			run++;
		}
	};
}
