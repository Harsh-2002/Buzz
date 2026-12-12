import { ApiError, request } from '#lib/api/client.ts';
import { session } from '#lib/state/session.svelte.ts';

const PREFS_PATH = '/preferences/library';
const REFRESH_PATH = '/library/refresh';
const CACHE_PREFIX = 'music.library-refresh.';
const SAVED_VISIBLE_MS = 2500;
/** After "Refresh now", re-read the status a few times until the build ends. */
const FOLLOW_DELAYS_MS = [1200, 2500, 5000, 10_000, 15_000];

export const DEFAULT_REFRESH_MINUTES = 15;
export const MIN_REFRESH_MINUTES = 1;
export const MAX_REFRESH_MINUTES = 1440;

interface LibraryRefreshState {
	refreshMinutes: number;
	revision: number;
	lastRefreshedAt: string | null;
	nextRefreshAt: string | null;
	refreshing: boolean;
}

export type LibraryRefreshStatus = 'idle' | 'saving' | 'saved';

export function validRefreshMinutes(value: number): boolean {
	return Number.isInteger(value) && value >= MIN_REFRESH_MINUTES && value <= MAX_REFRESH_MINUTES;
}

function validTime(value: unknown): value is string | null {
	return value === null || (typeof value === 'string' && !Number.isNaN(Date.parse(value)));
}

function validState(value: unknown): value is LibraryRefreshState {
	const state = value as Partial<LibraryRefreshState> | null;
	return (
		typeof state === 'object' && state !== null &&
		typeof state.refreshMinutes === 'number' && validRefreshMinutes(state.refreshMinutes) &&
		typeof state.revision === 'number' && Number.isSafeInteger(state.revision) && state.revision >= 0 &&
		validTime(state.lastRefreshedAt) && validTime(state.nextRefreshAt) &&
		typeof state.refreshing === 'boolean'
	);
}

/**
 * How often the Music server may refresh this account's library from
 * Jellyfin, plus the last and next refresh. The server never refreshes more
 * often than the interval; everything shown here is read from its cache, not
 * from Jellyfin. Saved per Jellyfin account like the palettes and profile name.
 */
class LibraryRefreshStore {
	refreshMinutes = $state(DEFAULT_REFRESH_MINUTES);
	revision = $state(0);
	lastRefreshedAt = $state<string | null>(null);
	nextRefreshAt = $state<string | null>(null);
	refreshing = $state(false);
	/** True once a server answer (or this device's cache) has filled the fields. */
	loaded = $state(false);
	status = $state<LibraryRefreshStatus>('idle');
	error = $state<string | null>(null);
	refreshNotice = $state<string | null>(null);
	/** After a rate-limited "Refresh now": the time it is allowed again. */
	cooldownUntil = $state(0);
	private accountKey: string | null = null;
	private accountVersion = 0;
	private read: AbortController | null = null;
	private savedTimer: ReturnType<typeof setTimeout> | null = null;
	private followTimer: ReturnType<typeof setTimeout> | null = null;
	private queue: Promise<void> = Promise.resolve();

	useAccount(accountKey: string | null): void {
		if (this.accountKey === accountKey) return;
		this.read?.abort();
		this.read = null;
		this.clearTimers();
		this.accountKey = accountKey;
		this.accountVersion += 1;
		this.status = 'idle';
		this.error = null;
		this.refreshNotice = null;
		this.cooldownUntil = 0;
		this.refreshMinutes = DEFAULT_REFRESH_MINUTES;
		this.revision = 0;
		this.lastRefreshedAt = null;
		this.nextRefreshAt = null;
		this.refreshing = false;
		this.loaded = false;
		if (!accountKey) return;
		try {
			const saved = JSON.parse(localStorage.getItem(CACHE_PREFIX + accountKey) ?? 'null');
			if (validState(saved)) {
				this.apply({ ...saved, refreshing: false });
				this.loaded = true;
			}
		} catch {
			// The setting still works without storage.
		}
	}

	async refresh(): Promise<void> {
		// Bind to the current account first: Settings can ask before the layout
		// has done it. useAccount is a no-op for the account already bound.
		if (session.accountKey) this.useAccount(session.accountKey);
		const key = this.accountKey;
		if (!key || key !== session.accountKey || !session.canMutate || this.status === 'saving' || this.read) return;
		const version = this.accountVersion;
		const controller = new AbortController();
		this.read = controller;
		try {
			const state = await request<LibraryRefreshState>(PREFS_PATH, { signal: controller.signal });
			if (!controller.signal.aborted && this.isCurrent(key, version) && validState(state)) {
				this.accept(key, state);
			}
		} catch {
			// Keep the cached values when the server is temporarily unavailable.
		} finally {
			if (this.read === controller) this.read = null;
		}
	}

	clearError(): void {
		this.error = null;
	}

	/** Saves a new interval with an optimistic update; false means it was not saved. */
	save(minutes: number): Promise<boolean> {
		const run = this.queue.then(() => this.write(minutes));
		this.queue = run.then(() => undefined, () => undefined);
		return run;
	}

	private async write(minutes: number): Promise<boolean> {
		const key = this.accountKey;
		if (!key || key !== session.accountKey || !session.canMutate) return false;
		if (!validRefreshMinutes(minutes)) {
			this.error = `Use a whole number from ${MIN_REFRESH_MINUTES} to ${MAX_REFRESH_MINUTES}.`;
			return false;
		}
		this.error = null;
		if (minutes === this.refreshMinutes) return true;

		const version = this.accountVersion;
		const previous = this.snapshot();
		this.read?.abort();
		this.read = null;
		this.clearSavedTimer();
		this.status = 'saving';
		this.refreshMinutes = minutes;
		this.nextRefreshAt = this.lastRefreshedAt
			? new Date(Date.parse(this.lastRefreshedAt) + minutes * 60_000).toISOString()
			: this.nextRefreshAt;
		try {
			const saved = await request<LibraryRefreshState>(PREFS_PATH, {
				method: 'PUT',
				body: { refreshMinutes: minutes, revision: previous.revision },
				csrf: session.csrf
			});
			if (!validState(saved)) throw new Error('Invalid library response');
			if (this.isCurrent(key, version)) {
				this.accept(key, saved);
				this.showSaved();
			}
			return true;
		} catch (error) {
			if (this.isCurrent(key, version)) {
				this.apply(previous);
				this.status = 'idle';
				this.error = failureMessage(error);
				if (error instanceof ApiError && error.status === 409) await this.refresh();
			}
			return false;
		} finally {
			if (this.accountVersion === version && this.status === 'saving') this.status = 'idle';
		}
	}

	/** Starts an immediate refresh and follows it briefly until it finishes. */
	async refreshNow(): Promise<void> {
		const key = this.accountKey;
		if (!key || key !== session.accountKey || !session.canMutate || this.refreshing) return;
		if (Date.now() < this.cooldownUntil) return;
		const version = this.accountVersion;
		this.refreshNotice = null;
		this.refreshing = true;
		try {
			const state = await request<LibraryRefreshState>(REFRESH_PATH, { method: 'POST', csrf: session.csrf });
			if (!this.isCurrent(key, version)) return;
			if (validState(state)) this.accept(key, state);
			this.follow(key, version, 0);
		} catch (error) {
			if (!this.isCurrent(key, version)) return;
			this.refreshing = false;
			if (error instanceof ApiError && error.status === 429) {
				this.cooldownUntil = Date.now() + (error.retryAfterFullMs ?? 30_000);
				this.refreshNotice = 'Refreshed a moment ago. Try again shortly.';
			} else {
				this.refreshNotice = 'Couldn’t start a refresh. Try again.';
			}
		}
	}

	private follow(key: string, version: number, attempt: number): void {
		if (!this.refreshing || attempt >= FOLLOW_DELAYS_MS.length) {
			// Give up following; the next read shows the real state.
			if (this.isCurrent(key, version)) this.refreshing = false;
			return;
		}
		this.followTimer = setTimeout(async () => {
			this.followTimer = null;
			if (!this.isCurrent(key, version)) return;
			try {
				const state = await request<LibraryRefreshState>(PREFS_PATH);
				if (!this.isCurrent(key, version)) return;
				if (validState(state)) this.accept(key, state);
			} catch {
				// The next attempt (or the next ordinary read) catches up.
			}
			this.follow(key, version, attempt + 1);
		}, FOLLOW_DELAYS_MS[attempt]);
	}

	private snapshot(): LibraryRefreshState {
		return {
			refreshMinutes: this.refreshMinutes,
			revision: this.revision,
			lastRefreshedAt: this.lastRefreshedAt,
			nextRefreshAt: this.nextRefreshAt,
			refreshing: this.refreshing
		};
	}

	private isCurrent(key: string, version: number): boolean {
		return this.accountVersion === version && session.accountKey === key;
	}

	private apply(state: LibraryRefreshState): void {
		this.refreshMinutes = state.refreshMinutes;
		this.revision = state.revision;
		this.lastRefreshedAt = state.lastRefreshedAt;
		this.nextRefreshAt = state.nextRefreshAt;
		this.refreshing = state.refreshing;
	}

	private accept(key: string, state: LibraryRefreshState): void {
		this.apply(state);
		this.loaded = true;
		try {
			localStorage.setItem(CACHE_PREFIX + key, JSON.stringify({ ...state, refreshing: false }));
		} catch {
			// The server remains the source of truth.
		}
	}

	private showSaved(): void {
		this.status = 'saved';
		this.savedTimer = setTimeout(() => {
			this.savedTimer = null;
			if (this.status === 'saved') this.status = 'idle';
		}, SAVED_VISIBLE_MS);
	}

	private clearSavedTimer(): void {
		if (this.savedTimer) clearTimeout(this.savedTimer);
		this.savedTimer = null;
	}

	private clearTimers(): void {
		this.clearSavedTimer();
		if (this.followTimer) clearTimeout(this.followTimer);
		this.followTimer = null;
	}
}

function failureMessage(error: unknown): string {
	if (error instanceof ApiError) {
		if (error.code === 'invalid_request') return error.message;
		if (error.status === 409) return 'Your library setting changed on another device. Try again.';
	}
	return 'Couldn’t save this setting. Try again.';
}

export const libraryRefresh = new LibraryRefreshStore();
