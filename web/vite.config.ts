import { paraglideVitePlugin } from '@inlang/paraglide-js';
import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { vitePreprocess } from '@sveltejs/vite-plugin-svelte';
import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'vite';
import { releaseVersion } from './release-version';

export default defineConfig({
	define: { __APP_VERSION__: JSON.stringify(releaseVersion()) },
	// Keep Kit's cookie version in the server bundle instead of resolving MSW's hoisted major.
	ssr: { noExternal: ['cookie'] },
	// The app calls /api/v1 on its own origin, so the dev server forwards it,
	// execution WebSocket included, to the API `make dev` runs.
	server: { proxy: { '/api': { target: 'http://localhost:9000', ws: true } } },
	plugins: [
		tailwindcss(),
		// Compiled, tree-shakable messages (#67). A missing m.* key is a
		// TypeScript error because emitTsDeclarations types the generated module.
		paraglideVitePlugin({
			project: './project.inlang',
			outdir: './src/lib/paraglide',
			strategy: ['globalVariable', 'localStorage', 'preferredLanguage', 'baseLocale'],
			emitTsDeclarations: true,
			// Match CLI generation so tests can consume the same physical message files.
			outputStructure: 'message-modules'
		}),
		sveltekit({
			preprocess: vitePreprocess(),
			adapter: adapter({
				pages: 'build',
				assets: 'build',
				fallback: 'app.html',
				precompress: false
			})
		})
	]
});
