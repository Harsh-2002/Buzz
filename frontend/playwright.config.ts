import { defineConfig, devices } from '@playwright/test';

const configuredOrigin = process.env.MUSIC_E2E_ORIGIN?.trim();
const composedOrigin = configuredOrigin ? configuredOrigin.replace(/\/+$/, '') : null;
const fixtureMode = composedOrigin === null;

export default defineConfig({
	testDir: './tests',
	testIgnore: [
		/downloads-offline\.spec\.ts/,
		/downloads-formats\.spec\.ts/,
		/artists-credit\.spec\.ts/,
		/wide-shelves\.spec\.ts/,
		/party-guest\.preview\.spec\.ts/
	],
	fullyParallel: false,
	workers: 1,
	timeout: 45_000,
	expect: { timeout: 10_000 },
	reporter: [['list']],
	use: {
		baseURL: composedOrigin ?? 'http://127.0.0.1:4174',
		trace: 'retain-on-failure'
	},
	webServer: fixtureMode
		? [
				{
					command: 'node ../fixtures/app/server.mjs',
					url: 'http://127.0.0.1:4310/healthz',
					reuseExistingServer: false,
					timeout: 30_000,
					// Specs make many joins from one address; the join limiter has
					// its own contract test and a mocked 429 spec. One fixture
					// serves whole spec groups and specs leave rooms open, so
					// the production room caps (16 total, 8 public) would be
					// exhausted mid-run; raise them for the browser run only.
					env: {
						FIXTURE_PARTY_RATE_LIMIT: '0',
						FIXTURE_PARTY_MAX_ROOMS: '256',
						FIXTURE_PARTY_MAX_PUBLIC_ROOMS: '256'
					}
				},
				{
					command:
						'VITE_API_MODE=fixture npx vite dev --host 127.0.0.1 --port 4174 --strictPort',
					url: 'http://127.0.0.1:4174',
					reuseExistingServer: false,
					timeout: 120_000,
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
