import { ApiError, request } from '#lib/api/client.ts';
import { idbDelete, idbDeletePrefix, idbGet, idbSet } from '#lib/cache/idb.ts';
import { network } from '#lib/state/network.svelte.ts';
import { projectionStatus } from '#lib/state/projection.svelte.ts';
import { session } from '#lib/state/session.svelte.ts';

export type CachedLoaded<T> =
	| { state: 'ok'; value: T; offline: boolean; syncedAt: string | null }
	| { state: 'unauthorized' }
	| { state: 'error'; message: string; code: string; retryable: boolean };

interface CachedResponse<T> {
	value: T;
	syncedAt: string;
}

const PROJECTION_BUDGET_MS = 30_000;
const PROJECTION_WAIT_BASE_MS = 500;
const PROJECTION_WAIT_MIN_MS = 500;
const PROJECTION_WAIT_MAX_MS = 2_000;
const PROJECTION_WAIT_JITTER = 0.2;
const RECENT_MS = 30_000;
const MAX_RECENT = 40;
const recent = new Map<string, { result: CachedLoaded<unknown>; expires: number }>();
const requests = new Map<string, Promise<CachedLoaded<unknown>>>();
const retryWaiters = new Set<() => void>();
let cacheRevision = 0;
let retryCycle = 0;

class ProjectionRetryCancelled extends Error {
	constructor() {
		super('Projection retry cancelled.');
		this.name = 'ProjectionRetryCancelled';
	}
}

function reuseInSession(path: string): boolean {
	const [pathname, search] = path.split('?', 2);
	if (!/^\/(?:albums|artists|genres|tracks)(?:\/[^/]+)?$/.test(pathname)) return false;
	const query = new URLSearchParams(search);
	return !query.has('q') && !query.has('favorite') && query.get('sort') !== 'played';
}

export function resetCatalogNavigationCache(): void {
	cacheRevision += 1;
	recent.clear();
	requests.clear();
}

// A new navigation or an account/cache reset must stop waits that belong to an
// abandoned load. Waking the waits makes the owning loader settle immediately;
// clearing the in-flight map stops a new load joining the abandoned promise.
export function cancelCatalogRetries(): void {
	retryCycle += 1;
	requests.clear();
	const waiters = [...retryWaiters];
	retryWaiters.clear();
	for (const wake of waiters) wake();
}

function keyFor(accountKey: string, path: string): string {
	return `${accountKey}|${path}`;
}

function hasNoMusicLibrary(value: unknown): boolean {
	return typeof value === 'object' && value !== null &&
		'reason' in value && value.reason === 'no_music_library';
}

function isAbortError(error: unknown, signal?: AbortSignal): boolean {
	return (
		Boolean(signal?.aborted) ||
		(error instanceof DOMException && error.name === 'AbortError')
	);
}

function abortError(): DOMException {
	return new DOMException('The operation was aborted.', 'AbortError');
}

function waitForRetry(ms: number, signal?: AbortSignal): Promise<void> {
	if (signal?.aborted) return Promise.reject(abortError());
	return new Promise((resolve, reject) => {
		let timer: ReturnType<typeof setTimeout> | undefined;
		let settled = false;

		function cleanup(): void {
			if (timer !== undefined) clearTimeout(timer);
			signal?.removeEventListener('abort', onAbort);
			if (typeof window !== 'undefined') {
				window.removeEventListener('offline', wake);
			}
			retryWaiters.delete(wake);
		}

		function settle(error?: Error): void {
			if (settled) return;
			settled = true;
			cleanup();
			if (error) reject(error);
			else resolve();
		}

		function onAbort(): void {
			settle(abortError());
		}

		function wake(): void {
			settle();
		}

		timer = setTimeout(() => settle(), ms);
		retryWaiters.add(wake);
		signal?.addEventListener('abort', onAbort, { once: true });
		// Stop the wait promptly when the browser goes offline. The next loop
		// attempt reports the network failure; reconnecting refreshes the route.
		if (typeof window !== 'undefined') {
			window.addEventListener('offline', wake, { once: true });
		}
	});
}

// Retry-After is honoured but bounded so a stale or optimistic hint can never
// make the UI wait too long. The exponential floor reduces load on the server
// while a large projection builds; additive jitter keeps parallel clients apart
// without retrying before the server's hint.
function projectionRetryDelay(attempt: number, retryAfterMs: number | null): number {
	const exponential = Math.min(
		PROJECTION_WAIT_BASE_MS * 2 ** Math.max(0, attempt - 1),
		PROJECTION_WAIT_MAX_MS
	);
	const requested = retryAfterMs !== null && retryAfterMs > 0 ? retryAfterMs : 0;
	const base = Math.min(
		Math.max(requested, exponential, PROJECTION_WAIT_MIN_MS),
		PROJECTION_WAIT_MAX_MS
	);
	const jitter = 1 + Math.random() * PROJECTION_WAIT_JITTER;
	return Math.min(
		Math.max(Math.round(base * jitter), PROJECTION_WAIT_MIN_MS),
		PROJECTION_WAIT_MAX_MS
	);
}

async function requestWithProjectionRetry<T>(
	fetcher: typeof fetch,
	path: string,
	signal: AbortSignal | undefined,
	accountKey: string
): Promise<T> {
	const cycle = retryCycle;
	let budget = PROJECTION_BUDGET_MS;
	let attempt = 0;
	let preparing = false;

	const ensureActive = () => {
		if (signal?.aborted) throw abortError();
		if (cycle !== retryCycle) throw new ProjectionRetryCancelled();
		if (!session.signedIn || session.accountKey !== accountKey) {
			throw new ProjectionRetryCancelled();
		}
	};

	try {
		for (;;) {
			ensureActive();
			if (!network.online) {
				throw new ApiError(0, 'network', "Can't reach your server.", true);
			}
			const requestStarted = Date.now();
			try {
				// Bounded so a stalled catalog read fails over, yet long enough
				// that a slow first load (or a slow projection) still lands
				// instead of revealing an error splash around the four-second mark.
				return await request<T>(path, { fetcher, signal, timeoutMs: 8_000 });
			} catch (error) {
				if (
					!(error instanceof ApiError) ||
					error.status !== 503 ||
					error.code !== 'projection_building'
				) {
					throw error;
				}
				budget -= Date.now() - requestStarted;
				if (budget <= 0) throw error;
				attempt += 1;
				ensureActive();
				const wait = Math.min(
					projectionRetryDelay(attempt, error.retryAfterMs),
					budget
				);
				if (!preparing) {
					preparing = true;
					projectionStatus.begin();
				}
				const waitStarted = Date.now();
				await waitForRetry(wait, signal);
				budget -= Date.now() - waitStarted;
				ensureActive();
				if (budget <= 0) throw error;
			}
		}
	} finally {
		if (preparing) projectionStatus.end();
	}
}

function errorResult<T>(error: unknown): CachedLoaded<T> {
	if (error instanceof ApiError) {
		if (error.status === 503 && error.code === 'projection_building') {
			return {
				state: 'error',
				code: 'projection_building',
				message: 'Your music library is still being prepared. Try again in a moment.',
				retryable: true
			};
		}
		return {
			state: 'error',
			message: error.message,
			code: error.code,
			retryable: error.retryable
		};
	}
	return {
		state: 'error',
		message: "Can't reach your server.",
		code: 'network',
		retryable: true
	};
}

async function readCached<T>(key: string): Promise<CachedLoaded<T> | null> {
	const cached = await idbGet<CachedResponse<T>>('responses', key);
	if (!cached) return null;
	network.markCache(cached.syncedAt);
	return {
		state: 'ok',
		value: cached.value,
		offline: true,
		syncedAt: cached.syncedAt
	};
}

const noMusicLibrary = {
	state: 'error',
	code: 'no_music_library',
	message: 'No music library is available to your Jellyfin account. Check library access in Jellyfin.',
	retryable: true
} as const;

export async function loadCached<T>(
	fetcher: typeof fetch,
	path: string,
	options: { signal?: AbortSignal } = {}
): Promise<CachedLoaded<T>> {
	await session.ensure();
	if (!session.signedIn || !session.accountKey) return { state: 'unauthorized' };
	const accountKey = session.accountKey;
	const key = keyFor(accountKey, path);
	if (options.signal || !network.online || session.offline) {
		return loadCatalogRequest<T>(fetcher, path, options.signal, accountKey, key);
	}
	const reusable = reuseInSession(path);
	if (reusable) {
		const previous = recent.get(key);
		if (previous && previous.expires > Date.now()) return previous.result as CachedLoaded<T>;
	}
	// One in-flight request per account and path. This covers list pages and
	// detail pages, including a hover prefetch followed by the real navigation;
	// the second load joins the first retry loop instead of starting a duplicate.
	const requestInFlight = requests.get(key);
	if (requestInFlight) return requestInFlight as Promise<CachedLoaded<T>>;

	const revision = cacheRevision;
	const task = loadCatalogRequest<T>(fetcher, path, undefined, accountKey, key);
	requests.set(key, task);
	try {
		const result = await task;
		if (reusable && revision === cacheRevision && result.state === 'ok' && !result.offline) {
			recent.delete(key);
			if (recent.size >= MAX_RECENT) {
				const oldest = recent.keys().next();
				if (!oldest.done) recent.delete(oldest.value);
			}
			recent.set(key, { result, expires: Date.now() + RECENT_MS });
		}
		return result;
	} finally {
		if (requests.get(key) === task) requests.delete(key);
	}
}

async function loadCatalogRequest<T>(
	fetcher: typeof fetch,
	path: string,
	signal: AbortSignal | undefined,
	accountKey: string,
	key: string
): Promise<CachedLoaded<T>> {
	const revision = cacheRevision;
	const accountUnchanged = () => session.signedIn && session.accountKey === accountKey;

	if (!network.online || session.offline) {
		const cached = await readCached<T>(key);
		if (cached) {
			if (!accountUnchanged()) return { state: 'unauthorized' };
			return cached;
		}
		if (session.offline || !network.online) {
			return errorResult<T>(new ApiError(0, 'network', "Can't reach your server.", true));
		}
	}

	const fallBack = async (error: unknown): Promise<CachedLoaded<T>> => {
		if (!accountUnchanged()) return { state: 'unauthorized' };
		// A 403 or 404 is authoritative. Never serve a stale copy that could
		// contradict a removed item or a library-access change.
		if (error instanceof ApiError && (error.status === 403 || error.status === 404)) {
			if (error.status === 403) {
				await purgeCatalog(accountKey).catch(() => undefined);
			} else {
				resetCatalogNavigationCache();
				await idbDelete('responses', key).catch(() => undefined);
			}
			return errorResult<T>(error);
		}
		const cached = await readCached<T>(key);
		if (cached) {
			if (!accountUnchanged()) return { state: 'unauthorized' };
			return cached;
		}
		return errorResult<T>(error);
	};

	const accept = async (value: T): Promise<CachedLoaded<T>> => {
		if (!accountUnchanged()) return { state: 'unauthorized' };
		if (hasNoMusicLibrary(value)) {
			await purgeCatalog(accountKey).catch(() => undefined);
			return noMusicLibrary;
		}
		const syncedAt = new Date().toISOString();
		if (revision === cacheRevision) await idbSet('responses', key, { value, syncedAt });
		if (!accountUnchanged()) return { state: 'unauthorized' };
		network.markFresh();
		return { state: 'ok', value, offline: false, syncedAt };
	};

	try {
		return await accept(await requestWithProjectionRetry<T>(fetcher, path, signal, accountKey));
	} catch (error) {
		if (error instanceof ProjectionRetryCancelled) {
			return {
				state: 'error',
				code: 'cancelled',
				message: 'Preparing your music was interrupted.',
				retryable: true
			};
		}
		if (isAbortError(error, signal)) throw error;
		if (error instanceof ApiError) {
			if (error.status === 401) {
				await session.refresh(true);
				if (session.accountKey !== accountKey) return { state: 'unauthorized' };
				if (session.signedIn) {
					try {
						const value = await requestWithProjectionRetry<T>(
							fetcher,
							path,
							signal,
							accountKey
						);
						return await accept(value);
					} catch (retry) {
						if (retry instanceof ProjectionRetryCancelled) {
							return {
								state: 'error',
								code: 'cancelled',
								message: 'Preparing your music was interrupted.',
								retryable: true
							};
						}
						if (isAbortError(retry, signal)) throw retry;
						if (!(retry instanceof ApiError) || retry.status !== 401) {
							return fallBack(retry);
						}
					}
				}
				if (session.accountKey !== accountKey) return { state: 'unauthorized' };
				session.markSignedOut();
				return { state: 'unauthorized' };
			}
			return fallBack(error);
		}
		return fallBack(error);
	}
}

export async function purgeCatalog(accountKey: string): Promise<void> {
	cancelCatalogRetries();
	resetCatalogNavigationCache();
	await idbDeletePrefix('responses', `${accountKey}|`);
}
