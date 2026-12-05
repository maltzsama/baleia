// Where the product documentation lives (#1260). Links that leave the app are
// built here, so the site is named once and a provider without a page of its
// own still points somewhere useful.
import type { ConnectionProvider } from '#lib/connections/providers.js';

export const DOCS_URL = 'https://baleia.galileostd.io/docs';

/** The page that lists every provider, for a provider with no page of its own. */
const PROVIDERS_INDEX = 'connections';

export type DocsLink = {
	href: string;
	/** The provider has no page: the link goes to the list of providers instead. */
	fallback: boolean;
};

/** The documentation of a provider: its own page when the registry names one. */
export function providerDocs(provider: Pick<ConnectionProvider, 'docs_path'>): DocsLink {
	const path = provider.docs_path?.replace(/^\/+|\/+$/g, '');
	return path
		? { href: `${DOCS_URL}/${path}`, fallback: false }
		: { href: `${DOCS_URL}/${PROVIDERS_INDEX}`, fallback: true };
}
