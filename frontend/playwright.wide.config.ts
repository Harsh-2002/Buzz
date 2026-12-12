import { defineConfig, devices } from '@playwright/test';

// A dedicated fixture because the canonical seed (24 tracks total) cannot
// fill a wide Home row. wide-server.mjs serves a derived copy with 28 extra
// single-track albums; the canonical seed stays untouched. Ports are
// overridable so a verification copy can avoid a busy station.
const fixturePort = Number(process.env.MUSIC_WIDE_FIXTURE_PORT ?? 5410);
const webPort = Number(process.env.MUSIC_WIDE_WEB_PORT ?? 5411);

export default defineConfig({
	testDir: './tests',
	testMatch: /wide-shelves\.spec\.ts/,
	fullyParallel: false,
	workers: 1,
	timeout: 60_000,
	expect: { timeout: 10_000 },
	reporter: [['list']],
	use: {
		baseURL: `http://127.0.0.1:${webPort}`,
		trace: 'retain-on-failure'
	},
	webServer: [
		{
			command: `FIXTURE_PORT=${fixturePort} node ../fixtures/app/test/wide-server.mjs`,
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
