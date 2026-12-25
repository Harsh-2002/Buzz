import { ApiError, request } from '#lib/api/client.ts';
import type {
	AuthState,
	OidcAvailability,
	QuickConnectStart,
	QuickConnectStatus
} from '#lib/api/types.ts';
import { network } from '#lib/state/network.svelte.ts';

type SessionStatus = 'unknown' | 'loading' | 'signed_in' | 'signed_out' | 'unavailable';

const DEVICE_KEY = 'music.deviceId';
const ACCOUNT_KEY = 'music.account.v1';

function safeStorage(): Storage | null {
	try {
		return typeof localStorage === 'undefined' ? null : localStorage;
	} catch {
		return null;
	}
}

// In-memory memo of the browser device id. Within one page load the id
// must never change — a mid-session storage clear (Brave Shields, "clear
// cookies on exit", quota eviction) must not silently re-key the tab onto
// a second server device row when it next registers. The memo also covers
// storage-blocked contexts (private mode, quota): one key per page load,
// never a shared constant (which would collapse every storage-blocked
// browser profile into a single server device row).
let memoryDeviceId: string | null = null;

function randomDeviceSuffix(): string {
	try {
		return crypto.randomUUID();
	} catch {
		return `${Date.now().toString(36)}${Math.random().toString(36).slice(2)}${Math.random().toString(36).slice(2)}`;
	}
}

export function ensureDeviceId(): string {
	if (memoryDeviceId) return memoryDeviceId;
	const storage = safeStorage();
	if (!storage) {
		memoryDeviceId = `music-${randomDeviceSuffix()}`;
		return memoryDeviceId;
	}
	try {
		const existing = storage.getItem(DEVICE_KEY);
		if (existing && /^[A-Za-z0-9._-]{8,64}$/.test(existing)) {
			memoryDeviceId = existing;
			return memoryDeviceId;
		}
		const created = `music-${randomDeviceSuffix()}`;
		memoryDeviceId = created;
		try {
			storage.setItem(DEVICE_KEY, created);
		} catch {
			// The memo above still holds this tab's id for its lifetime.
		}
		return memoryDeviceId;
	} catch {
		memoryDeviceId = `music-${randomDeviceSuffix()}`;
		return memoryDeviceId;
	}
}

class SessionStore {
	status = $state<SessionStatus>('unknown');
	auth = $state<AuthState | null>(null);
	error = $state<string | null>(null);
	offline = $state(false);
	private readyPromise: Promise<void> | null = null;
	private stateGeneration = 0;
	private started = false;
	private persisted: AuthState | null = null;

	constructor() {
		this.persisted = this.readPersisted();
	}

	get signedIn(): boolean {
		return this.status === 'signed_in' && this.auth?.authenticated === true;
	}

	get csrf(): string | null {
		return this.auth?.csrfToken ?? null;
	}

	get accountKey(): string | null {
		return this.auth?.accountKey ?? null;
	}

	get user(): AuthState['user'] {
		return this.auth?.user ?? null;
	}

	get library(): AuthState['library'] {
		return this.auth?.library ?? null;
	}

	get oidc(): OidcAvailability | null {
		return this.auth?.oidc ?? null;
	}

	setOidc(oidc: OidcAvailability): void {
		if (!this.auth) return;
		// Mutate the nested field so unrelated screen effects keyed on
		// accountKey/signedIn do not rerun and clear their save feedback.
		this.auth.oidc = oidc;
	}

	get canMutate(): boolean {
		return this.signedIn && this.onlineSafe && Boolean(this.csrf);
	}

	private get onlineSafe(): boolean {
		return network.online && !this.offline;
	}

	async ensure(): Promise<void> {
		if (this.status === 'signed_in' || this.status === 'signed_out') return;
		if (this.readyPromise) return this.readyPromise;
		await this.refresh(false);
	}

	async refresh(force = false): Promise<void> {
		const pending = this.readyPromise;
		if (pending) {
			if (!force) return pending;
			const generation = this.stateGeneration;
			await pending;
			if (this.readyPromise) return this.readyPromise;
			if (generation !== this.stateGeneration) return;
		}
		if (this.started && !force && this.status !== 'unavailable') return;

		const task = this.loadState(++this.stateGeneration);
		this.readyPromise = task;
		try {
			await task;
		} finally {
			if (this.readyPromise === task) this.readyPromise = null;
		}
	}

	private async loadState(generation: number): Promise<void> {
		this.started = true;
		if (this.status !== 'signed_in') this.status = 'loading';
		this.error = null;
		try {
			// Boot must settle quickly even on a dead network so the shell can
			// fail open to the persisted account or a usable sign-in screen.
			const state = await request<AuthState>('/auth/state', { timeoutMs: 2500 });
			if (generation !== this.stateGeneration) return;
			this.auth = state;
			this.offline = false;
			if (state.authenticated) {
				this.status = 'signed_in';
				this.persisted = state;
				this.writePersisted(state);
			} else {
				this.status = 'signed_out';
				this.persisted = null;
				this.clearPersisted();
			}
		} catch (error) {
			if (generation !== this.stateGeneration) return;
			if (this.persisted?.authenticated) {
				this.auth = { ...this.persisted, csrfToken: null };
				this.status = 'signed_in';
				this.offline = true;
				this.error = "Can't reach your server.";
			} else {
				this.auth = null;
				this.status = 'unavailable';
				this.offline = false;
				this.error = error instanceof ApiError ? error.message : "Can't reach your server.";
			}
		}
	}

	async login(username: string, password: string): Promise<void> {
		await request<{ authenticated: true }>('/auth/password', {
			method: 'POST',
			body: { username, password, deviceId: ensureDeviceId() }
		});
		await this.refresh(true);
		if (this.status !== 'signed_in') {
			throw new ApiError(500, 'internal', 'Sign-in did not complete.', true);
		}
	}

	async startQuickConnect(): Promise<QuickConnectStart> {
		const flow = await request<QuickConnectStart>('/auth/quick-connect/start', {
			method: 'POST',
			body: { deviceId: ensureDeviceId() }
		});
		return flow;
	}

	async quickConnectStatus(flowId: string): Promise<QuickConnectStatus> {
		return request<QuickConnectStatus>(
			`/auth/quick-connect/${encodeURIComponent(flowId)}`
		);
	}

	async completeQuickConnect(flowId: string): Promise<void> {
		await request<{ authenticated: true }>(
			`/auth/quick-connect/${encodeURIComponent(flowId)}/complete`,
			{ method: 'POST' }
		);
	}

	async logout(): Promise<void> {
		const token = this.csrf;
		try {
			if (token) await request<void>('/auth/logout', { method: 'POST', csrf: token });
		} catch {
			// Local state still has to clear if the upstream session cannot be closed.
		}
		this.clearLocal();
		// Keep signed-out provider availability (OIDC / Quick Connect / Jellyfin
		// Web) in sync for the login page after an in-app sign-out.
		try {
			const state = await request<AuthState>('/auth/state');
			if (!state.authenticated) {
				this.auth = state;
				this.status = 'signed_out';
			}
		} catch {
			// The sign-in page remains usable offline.
		}
	}

	markSignedOut(): void {
		this.clearLocal();
	}

	private clearLocal(): void {
		this.stateGeneration += 1;
		this.readyPromise = null;
		this.auth = null;
		this.error = null;
		this.status = 'signed_out';
		this.offline = false;
		this.persisted = null;
		this.clearPersisted();
	}

	private readPersisted(): AuthState | null {
		const storage = safeStorage();
		if (!storage) return null;
		try {
			const raw = storage.getItem(ACCOUNT_KEY);
			if (!raw) return null;
			const value = JSON.parse(raw) as AuthState;
			if (!value?.accountKey || !value?.user || !value?.library) return null;
			return { ...value, authenticated: true, csrfToken: null };
		} catch {
			return null;
		}
	}

	private writePersisted(state: AuthState): void {
		const storage = safeStorage();
		if (!storage) return;
		try {
			storage.setItem(
				ACCOUNT_KEY,
				JSON.stringify({ ...state, csrfToken: null, authenticated: true })
			);
		} catch {
			// Persisting the account snapshot is optional.
		}
	}

	private clearPersisted(): void {
		const storage = safeStorage();
		try {
			storage?.removeItem(ACCOUNT_KEY);
		} catch {
			// Ignore unavailable storage.
		}
	}
}

export const session = new SessionStore();
