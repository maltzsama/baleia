import { fileURLToPath } from 'node:url';
import { sveltekit } from '@sveltejs/kit/vite';
import { svelteTesting } from '@testing-library/svelte/vite';
import { defineConfig } from 'vitest/config';
import { releaseVersion } from './release-version';

export default defineConfig({
	plugins: [sveltekit(), svelteTesting()],
	// Every spec file reloads the messages, so `pretest` compiles one module per
	// locale instead of one per message. It has its own directory so that running
	// tests leaves the output of `vite dev` and the build alone.
	resolve: {
		alias: [
			{
				find: /^#lib\/paraglide\//,
				replacement: fileURLToPath(new URL('./.paraglide-test/', import.meta.url))
			}
		]
	},
	// openapi-fetch builds absolute URLs; jsdom has no base URL to resolve a
	// relative `/api/v1` against.
	define: {
		// Matches jsdom's default origin so MSW's relative handlers resolve.
		'import.meta.env.VITE_API_BASE': JSON.stringify('http://localhost:3000'),
		__APP_VERSION__: JSON.stringify(releaseVersion())
	},
	test: {
		environment: 'jsdom',
		server: {
			deps: {
				// MSW must be bundled so its interceptors replace the real fetch.
				inline: ['msw', '@mswjs/interceptors']
			}
		},
		include: ['src/**/*.{test,spec}.{js,ts}', 'src/**/*.svelte.{test,spec}.{js,ts}'],
		setupFiles: ['./src/test/setup.ts'],
		globals: false
	}
});
