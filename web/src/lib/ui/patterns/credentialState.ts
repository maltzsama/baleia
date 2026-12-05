/** How close to its end a credential is called "expiring soon" (#1275). */
export const EXPIRES_SOON_DAYS = 14;

export type ExpiryState = 'never' | 'ok' | 'soon' | 'expired';

/** Where a credential stands against its expiry time. */
export function expiryState(expiresAt: string | null | undefined, now = Date.now()): ExpiryState {
	if (!expiresAt) return 'never';
	const end = new Date(expiresAt).getTime();
	if (Number.isNaN(end)) return 'ok';
	if (end <= now) return 'expired';
	return end - now <= EXPIRES_SOON_DAYS * 24 * 3600 * 1000 ? 'soon' : 'ok';
}

export type UsageState = 'used' | 'never' | 'unknown';

/**
 * What a credential's last use says: a time, that it was never used, or that
 * nobody can say (it predates the recording of uses and was not seen since).
 */
export function usageState(credential: {
	last_used_at?: string | null;
	usage_tracked: boolean;
}): UsageState {
	if (credential.last_used_at) return 'used';
	return credential.usage_tracked ? 'never' : 'unknown';
}

/** Whether a credential was used within the last days, so a client may rely on it. */
export function usedRecently(lastUsedAt: string | null | undefined, days = 7, now = Date.now()) {
	if (!lastUsedAt) return false;
	const at = new Date(lastUsedAt).getTime();
	return !Number.isNaN(at) && now - at <= days * 24 * 3600 * 1000;
}
