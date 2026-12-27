// What an engine's page warns about, read from its provider and its connection:
// no page names an engine kind (FD6).
import { getConnection, loadProviders } from '#lib/connections/api.js';
import type { Engine } from './admin.js';

export type EngineRisk = { experimental: boolean; plaintext: boolean };

export async function engineRisk(engine: Engine): Promise<EngineRisk> {
	const provider = (await loadProviders()).find((p) => p.kind === engine.kind);
	const experimental = provider?.status.state === 'experimental';
	const field = provider?.config_schema.find((f) => f.user_token_exposed_when_off);
	if (!field) return { experimental, plaintext: false };
	// Who may not read the connection is not told how it is configured.
	const connection = await getConnection(engine.connection_id).catch(() => null);
	const value = connection && (connection.config?.[field.key] ?? field.default);
	return { experimental, plaintext: value === 'false' };
}
