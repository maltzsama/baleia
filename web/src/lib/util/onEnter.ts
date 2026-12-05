/**
 * A keydown handler that runs `run` when Enter is pressed in a text field, so a
 * search with a submit button also submits from the keyboard (#1245). Enter that
 * confirms an input-method composition is left alone.
 */
export function onEnter(run: () => void): (event: KeyboardEvent) => void {
	return (event) => {
		if (event.key !== 'Enter' || event.isComposing) return;
		event.preventDefault();
		run();
	};
}
