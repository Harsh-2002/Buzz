import { defineConfig, devices } from '@playwright/test';

// A dedicated fixture because it swaps two tracks in a temporary copy of the
// canonical seed to Opus/OGG and WAV. It runs on its own ports so the normal
// download/offline suites keep their canonical media.
export default defineConfig({
	testDir: './tests',
	testMatch: /downloads-formats\.spec\.ts/,
	fullyParallel: false,
	workers: 1,
	timeout: 120_000,
	expect: { timeout: 20_000 },
	reporter: [['list']],
	use: {
		baseURL: 'http://127.0.0.1:4874',
		trace: 'retain-on-failure'
	},
	webServer: [
		{
			command: 'FIXTURE_PORT=4811 node ../fixtures/app/test/format-server.mjs',
			url: 'http://127.0.0.1:4811/healthz',
			reuseExistingServer: false,
			timeout: 30_000
		},
		{
			command:
				'VITE_API_MODE=fixture npm run build && npx vite preview --host 127.0.0.1 --port 4874 --strictPort',
			url: 'http://127.0.0.1:4874',
			reuseExistingServer: false,
			timeout: 120_000,
			env: {
				VITE_API_MODE: 'fixture',
				FIXTURE_API_TARGET: 'http://127.0.0.1:4811'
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
