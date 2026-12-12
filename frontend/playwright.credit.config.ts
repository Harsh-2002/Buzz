import { defineConfig, devices } from '@playwright/test';

// A dedicated fixture because the canonical seed has no artist that owns tracks
// but no albums. credit-server.mjs serves a temporary derived copy with one
// credit-string artist ("A feat. B"); the canonical seed stays untouched. Ports
// are overridable so a verification copy can avoid a busy station.
const fixturePort = Number(process.env.MUSIC_CREDIT_FIXTURE_PORT ?? 4821);
const webPort = Number(process.env.MUSIC_CREDIT_WEB_PORT ?? 4875);

export default defineConfig({
	testDir: './tests',
	testMatch: /artists-credit\.spec\.ts/,
	fullyParallel: false,
	workers: 1,
	timeout: 45_000,
	expect: { timeout: 10_000 },
	reporter: [['list']],
	use: {
		baseURL: `http://127.0.0.1:${webPort}`,
		trace: 'retain-on-failure'
	},
	webServer: [
		{
			command: `FIXTURE_PORT=${fixturePort} node ../fixtures/app/test/credit-server.mjs`,
			url: `http://127.0.0.1:${fixturePort}/healthz`,
			reuseExistingServer: false,
			timeout: 30_000
		},
		{
			command: `VITE_API_MODE=fixture npx vite dev --host 127.0.0.1 --port ${webPort} --strictPort`,
			url: `http://127.0.0.1:${webPort}`,
			reuseExistingServer: false,
			timeout: 120_000,
			env: {
				VITE_API_MODE: 'fixture',
				FIXTURE_API_TARGET: `http://127.0.0.1:${fixturePort}`
			}
		}
	],
	projects: [
		{
			name: 'chromium',
			use: { ...devices['Desktop Chrome'] }
		}
	]
});
