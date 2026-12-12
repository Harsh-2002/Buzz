import { defineConfig, devices } from '@playwright/test';

const configuredOrigin = process.env.MUSIC_E2E_ORIGIN?.trim();
const composedOrigin = configuredOrigin ? configuredOrigin.replace(/\/+$/, '') : null;
const fixturePreview = composedOrigin === null;

export default defineConfig({
	testDir: './tests',
	testMatch: /(downloads-offline\.spec|party-guest\.preview\.spec)\.ts/,
	fullyParallel: false,
	workers: 1,
	timeout: 120_000,
	expect: { timeout: 20_000 },
	reporter: [['list']],
	use: {
		baseURL: composedOrigin ?? 'http://127.0.0.1:4175',
		trace: 'retain-on-failure'
	},
	webServer: fixturePreview
		? [
				{
					command: 'node ../fixtures/app/server.mjs',
					url: 'http://127.0.0.1:4310/healthz',
					reuseExistingServer: false,
					timeout: 30_000,
					// Specs make many joins from one address; the join limiter has
					// its own contract test and a mocked 429 spec.
					env: { FIXTURE_PARTY_RATE_LIMIT: '0', FIXTURE_PARTY_MAX_ROOMS: '256', FIXTURE_PARTY_MAX_PUBLIC_ROOMS: '256' }
				},
				{
					command:
						'npm run build && VITE_API_MODE=fixture npx vite preview --host 127.0.0.1 --port 4175 --strictPort',
					url: 'http://127.0.0.1:4175',
					reuseExistingServer: false,
					timeout: 240_000,
					env: {
						VITE_API_MODE: 'fixture',
						FIXTURE_API_TARGET: 'http://127.0.0.1:4310'
					}
				}
			]
		: undefined,
	projects: [
		{
			name: 'chromium',
			use: { ...devices['Desktop Chrome'] }
		}
	]
});
