// Library refresh preference and "Refresh now" (docs/API.md "Library refresh").
// This mirrors backend/internal/api/library_prefs.go. The projection's build
// time is simulated per account: it is set when the account first appears,
// and a refresh finishes shortly after it starts.

export const DEFAULT_REFRESH_MINUTES = 15;
export const MIN_REFRESH_MINUTES = 1;
export const MAX_REFRESH_MINUTES = 1440;
export const REFRESH_NOW_INTERVAL_MS = 30_000;
const REFRESH_DURATION_MS = Number(process.env.FIXTURE_REFRESH_MS ?? 400);

export function createLibraryPrefsFixture({ ensureMethod, fail, readJson, requireCsrf, writeJson }) {
	const byUser = new Map();
	const accountState = (userId) => {
		let state = byUser.get(userId);
		if (!state) {
			state = { minutes: DEFAULT_REFRESH_MINUTES, revision: 0, builtAt: Date.now(), refreshUntil: 0, lastNowAt: 0 };
			byUser.set(userId, state);
		}
		// A refresh that has run its course counts as built when it finished.
		if (state.refreshUntil && Date.now() >= state.refreshUntil) {
			state.builtAt = state.refreshUntil;
			state.refreshUntil = 0;
		}
		return state;
	};
	const view = (state) => ({
		refreshMinutes: state.minutes,
		revision: state.revision,
		lastRefreshedAt: new Date(state.builtAt).toISOString(),
		nextRefreshAt: state.refreshUntil ? null : new Date(state.builtAt + state.minutes * 60_000).toISOString(),
		refreshing: state.refreshUntil > 0
	});

	async function handlePreferences(req, res, session) {
		ensureMethod(req, ['GET', 'PUT']);
		const state = accountState(session.userId);
		if (req.method === 'PUT') {
			requireCsrf(req, session);
			const body = await readJson(req);
			if (body === null || typeof body !== 'object' || Array.isArray(body)) {
				fail(400, 'invalid_request', 'Send a JSON object with refreshMinutes.');
			}
			if (!('refreshMinutes' in body)) {
				fail(400, 'invalid_request', 'Send refreshMinutes.', { field: 'refreshMinutes' });
			}
			for (const key of Object.keys(body)) {
				if (key !== 'refreshMinutes' && key !== 'revision') {
					fail(400, 'invalid_request', 'Use refreshMinutes and an optional revision.');
				}
			}
			if ('revision' in body && (!Number.isSafeInteger(body.revision) || body.revision < 0)) {
				fail(400, 'invalid_request', 'revision must be a non-negative integer.', { field: 'revision' });
			}
			const minutes = body.refreshMinutes;
			if (!Number.isSafeInteger(minutes) || minutes < MIN_REFRESH_MINUTES || minutes > MAX_REFRESH_MINUTES) {
				fail(400, 'invalid_request', 'Use a whole number of minutes from 1 to 1440.', { field: 'refreshMinutes' });
			}
			if ('revision' in body && body.revision !== state.revision) {
				fail(409, 'conflict', 'Your library settings changed on another device.');
			}
			state.minutes = minutes;
			state.revision += 1;
		}
		writeJson(res, 200, view(state));
	}

	async function handleRefresh(req, res, session) {
		ensureMethod(req, ['POST']);
		requireCsrf(req, session);
		const state = accountState(session.userId);
		const now = Date.now();
		if (state.lastNowAt && now - state.lastNowAt < REFRESH_NOW_INTERVAL_MS) {
			fail(429, 'rate_limited', 'Refreshed a moment ago. Try again shortly.', {
				headers: { 'Retry-After': String(Math.ceil(REFRESH_NOW_INTERVAL_MS / 1000)) }
			});
		}
		state.lastNowAt = now;
		if (!state.refreshUntil) state.refreshUntil = now + REFRESH_DURATION_MS;
		writeJson(res, 202, view(state));
	}

	return { handlePreferences, handleRefresh };
}
