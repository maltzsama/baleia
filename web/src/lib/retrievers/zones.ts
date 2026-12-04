// Showing a schedule's runs in the zone that controls it and in the viewer's own
// (#1269). The server returns instants and names the zone; this only formats.

/** The viewer's own IANA zone. */
export function viewerZone(): string {
	return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
}

/** An instant as a date and time in an IANA zone; UTC when the zone is not known here. */
export function formatInZone(iso: string, zone: string, locale?: string): string {
	const options: Intl.DateTimeFormatOptions = {
		dateStyle: 'medium',
		timeStyle: 'short'
	};
	try {
		return new Intl.DateTimeFormat(locale, { ...options, timeZone: zone }).format(new Date(iso));
	} catch {
		// A zone the browser does not know: the instant is still right in UTC.
		return new Intl.DateTimeFormat(locale, { ...options, timeZone: 'UTC' }).format(new Date(iso));
	}
}
