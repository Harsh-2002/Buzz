import { ApiError, request } from '#lib/api/client.ts';
import { session } from '#lib/state/session.svelte.ts';
import { cleanProfileName } from './profile-name.ts';

const PROFILE_PATH = '/preferences/profile';
const CACHE_PREFIX = 'music.profile.';
const SAVED_VISIBLE_MS = 2500;

interface ProfileState {
	displayName: string | null;
	revision: number;
}

export type ProfileStatus = 'idle' | 'saving' | 'saved';

function validState(value: unknown): value is ProfileState {
	const state = value as Partial<ProfileState> | null;
	return (
		typeof state === 'object' && state !== null &&
		(state.displayName === null || (typeof state.displayName === 'string' && state.displayName !== '')) &&
		typeof state.revision === 'number' && Number.isSafeInteger(state.revision) && state.revision >= 0
	);
}

/**
 * The account's optional profile name. It is display text only: Jellyfin keeps
 * identity, and the sign-in name stays available as `session.user.name`. Like
 * the palettes it is saved on the server per Jellyfin account and cached per
 * account on this device so it shows before the first request returns.
 */
class ProfileStore {
	displayName = $state<string | null>(null);
	revision = $state(0);
	status = $state<ProfileStatus>('idle');
	error = $state<string | null>(null);
	/** True when `error` is about the text itself (it is not a valid name), so the field keeps it to be fixed. */
	refused = $state(false);
	private accountKey: string | null = null;
	private accountVersion = 0;
	private read: AbortController | null = null;
	private savedTimer: ReturnType<typeof setTimeout> | null = null;
	private queue: Promise<void> = Promise.resolve();

	/** What Music calls the signed-in person: the profile name, else the sign-in name. */
	get shownName(): string {
		return this.displayName ?? session.user?.name ?? 'Account';
	}

	useAccount(accountKey: string | null): void {
		if (this.accountKey === accountKey) return;
		this.read?.abort();
		this.read = null;
		this.clearSavedTimer();
		this.accountKey = accountKey;
		this.accountVersion += 1;
		this.status = 'idle';
		this.error = null;
		this.refused = false;
		this.displayName = null;
		this.revision = 0;
		if (!accountKey) return;
		try {
			const saved = JSON.parse(localStorage.getItem(CACHE_PREFIX + accountKey) ?? 'null');
			if (validState(saved)) this.apply(saved);
		} catch {
			// The name still works without storage.
		}
		window.addEventListener('storage', this.onStorage);
	}

	async refresh(): Promise<void> {
		const key = this.accountKey;
		if (!key || key !== session.accountKey || !session.canMutate || this.status === 'saving' || this.read) return;
		const version = this.accountVersion;
		const controller = new AbortController();
		this.read = controller;
		try {
			const state = await request<ProfileState>(PROFILE_PATH, { signal: controller.signal });
			if (!controller.signal.aborted && this.isCurrent(key, version) && validState(state)) {
				this.accept(key, state);
			}
		} catch {
			// Keep the cached name when the server is temporarily unavailable.
		} finally {
			if (this.read === controller) this.read = null;
		}
	}

	clearError(): void {
		this.error = null;
		this.refused = false;
	}

	/**
	 * Saves `text` ("" clears it) with an optimistic update. Returns whether the
	 * server now holds that name. On failure the previous name comes back and
	 * `error` says why.
	 */
	save(text: string): Promise<boolean> {
		// Saves run one after another, so blurring the field and then pressing
		// "Use sign-in name" cannot overlap or reuse a stale revision.
		const run = this.queue.then(() => this.write(text));
		this.queue = run.then(() => undefined, () => undefined);
		return run;
	}

	private async write(text: string): Promise<boolean> {
		const key = this.accountKey;
		if (!key || key !== session.accountKey || !session.canMutate) return false;
		const cleaned = cleanProfileName(text);
		if (cleaned.problem) {
			this.error = cleaned.problem;
			this.refused = true;
			return false;
		}
		const next = cleaned.name ? cleaned.name : null;
		this.error = null;
		this.refused = false;
		if (next === this.displayName) return true;

		const version = this.accountVersion;
		const previous = { displayName: this.displayName, revision: this.revision };
		this.read?.abort();
		this.read = null;
		this.clearSavedTimer();
		this.status = 'saving';
		this.displayName = next;
		try {
			const saved = await request<ProfileState>(PROFILE_PATH, {
				method: 'PUT',
				body: { displayName: next, revision: previous.revision },
				csrf: session.csrf
			});
			if (!validState(saved)) throw new Error('Invalid profile response');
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
				this.refused = error instanceof ApiError && error.code === 'invalid_name';
				// Another device saved first: pick up what it saved.
				if (error instanceof ApiError && error.status === 409) await this.refresh();
			}
			return false;
		} finally {
			if (this.accountVersion === version && this.status === 'saving') this.status = 'idle';
		}
	}

	private isCurrent(key: string, version: number): boolean {
		return this.accountVersion === version && session.accountKey === key;
	}

	private apply(state: ProfileState): void {
		this.displayName = state.displayName;
		this.revision = state.revision;
	}

	private accept(key: string, state: ProfileState): void {
		this.apply(state);
		try {
			localStorage.setItem(CACHE_PREFIX + key, JSON.stringify(state));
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

	private onStorage = (event: StorageEvent): void => {
		// Another tab saved this account's name: apply it without a request.
		if (!this.accountKey || event.key !== CACHE_PREFIX + this.accountKey || this.status === 'saving') return;
		try {
			const saved = JSON.parse(event.newValue ?? 'null');
			if (validState(saved) && saved.revision >= this.revision) this.apply(saved);
		} catch {
			void this.refresh();
		}
	};
}

function failureMessage(error: unknown): string {
	if (error instanceof ApiError) {
		if (error.code === 'invalid_name') return error.message;
		if (error.status === 409) return 'Your profile name changed on another device. Try again.';
	}
	return 'Couldn’t save this name. Try again.';
}

export const profile = new ProfileStore();
