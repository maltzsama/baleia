import { afterEach, describe, expect, it } from 'vitest';
import {
	agentStatusLabel,
	authProviderLabel,
	bindingModeLabel,
	checkStatusLabel,
	engineClassLabel,
	executionOriginLabel,
	healthStatusLabel,
	importActionLabel,
	originLabel,
	outcomeLabel,
	spaceRoleLabel,
	teamRoleLabel,
	userRoleLabel,
	userStatusLabel
} from './enumLabel';
import { setAppLocale } from './locale.svelte';

afterEach(() => setAppLocale('en'));

// One row per label function: a known value in both languages, then a value
// this build does not know, which must come through as sent (#1246).
const cases: [string, (value: string | null | undefined) => string, string, string, string][] = [
	['user role', userRoleLabel, 'member', 'Member', 'Membro'],
	['team role', teamRoleLabel, 'owner', 'Owner', 'Proprietário'],
	['space role', spaceRoleLabel, 'viewer', 'Viewer', 'Leitor'],
	['user status', userStatusLabel, 'suspended', 'Suspended', 'Suspenso'],
	['auth provider', authProviderLabel, 'service', 'Service', 'Serviço'],
	['audit outcome', outcomeLabel, 'denied', 'Denied', 'Negado'],
	[
		'audit outcome (safety)',
		outcomeLabel,
		'aborted_safety',
		'Aborted for safety',
		'Abortado por segurança'
	],
	['catalog origin', originLabel, 'native', 'Native', 'Nativo'],
	['execution origin', executionOriginLabel, 'maintenance', 'Maintenance', 'Manutenção'],
	['execution origin (bi)', executionOriginLabel, 'bi', 'BI', 'BI'],
	['binding mode', bindingModeLabel, 'adopted', 'Adopted', 'Adotado'],
	['engine class', engineClassLabel, 'federated', 'Federated', 'Federado'],
	['agent status', agentStatusLabel, 'disabled', 'Disabled', 'Desativado'],
	['health status', healthStatusLabel, 'unreachable', 'Unreachable', 'Inacessível'],
	['check status', checkStatusLabel, 'skipped', 'Skipped', 'Ignorado'],
	['import action', importActionLabel, 'NO_CHANGES', 'No changes', 'Sem alterações'],
	['import action (created)', importActionLabel, 'CREATE', 'Created', 'Criado']
];

describe('enum labels', () => {
	it.each(cases)('%s is translated and follows the language', (_, label, value, en, pt) => {
		setAppLocale('en');
		expect(label(value)).toBe(en);
		setAppLocale('pt-BR');
		expect(label(value)).toBe(pt);
		setAppLocale('en');
		expect(label(value)).toBe(en);
	});

	it.each(cases)('%s shows a value it does not know as it came', (_, label) => {
		setAppLocale('pt-BR');
		expect(label('brand_new_value')).toBe('brand_new_value');
		// Names that exist on every object must not be taken for labels.
		expect(label('constructor')).toBe('constructor');
		expect(label('toString')).toBe('toString');
		expect(label(null)).toBe('');
		expect(label(undefined)).toBe('');
	});
});
