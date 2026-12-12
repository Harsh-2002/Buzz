import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { readFileSync } from 'node:fs';
import { defineConfig } from 'vite';

const appVersion = (
	JSON.parse(readFileSync(new URL('./package.json', import.meta.url), 'utf8')) as { version: string }
).version;
const fixtureMode = process.env.VITE_API_MODE === 'fixture';
const fixtureTarget = process.env.FIXTURE_API_TARGET ?? 'http://127.0.0.1:4310';

const fixtureProxy = fixtureMode
	? {
			'/api': { target: fixtureTarget, changeOrigin: false },
			'/healthz': { target: fixtureTarget, changeOrigin: false },
			'/readyz': { target: fixtureTarget, changeOrigin: false }
		}
	: undefined;

export default defineConfig({
	define: { __APP_VERSION__: JSON.stringify(appVersion) },
	plugins: [
		sveltekit({
			compilerOptions: {
				runes: ({ filename }) =>
					filename.split(/[/\\]/).includes('node_modules') ? undefined : true
			},
			adapter: adapter({
				fallback: '200.html'
			})
		})
	],
	server: {
		proxy: fixtureProxy
	},
	preview: {
		proxy: fixtureProxy
	}
});
