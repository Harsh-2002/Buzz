import { request } from '#lib/api/client.ts';
import { session } from '#lib/state/session.svelte.ts';
import { applyThemeAssets } from './app-icons.ts';
import {
	DEFAULT_PALETTES,
	PALETTES,
	PALETTE_ROLES,
	paletteColors,
	validPalettes,
	type AppearancePalettes,
	type PaletteName,
	type PaletteSlot
} from './theme-palettes.ts';

export type ThemeMode = 'system' | 'light' | 'dark';
export type ResolvedTheme = 'light' | 'dark';

/**
 * The appearance the server stores per account: the day/night palette pair
 * plus the theme mode. `modeSet` is false until the account has explicitly
 * saved a mode (the default is System); it is what lets a browser seed the
 * account once from its legacy local choice (see THEME_STORAGE_KEY).
 */
export type AppearancePreferences = AppearancePalettes & {
	mode: ThemeMode;
	modeSet: boolean;
};

/** Legacy per-browser mode key. No longer a source of truth: it is read only
 * as the one-time migration seed for an account with no saved mode, and
 * removed once that seed (or any explicit save) lands on the server. */
export const THEME_STORAGE_KEY = 'music-theme';
export const THEME_OPTIONS: ReadonlyArray<{ value: ThemeMode; label: string }> = [
	{ value: 'system', label: 'System' },
	{ value: 'light', label: 'Light' },
	{ value: 'dark', label: 'Dark' }
];

const APPEARANCE_PATH = '/preferences/appearance';
const CACHE_PREFIX = 'music.appearance.';
const DEFAULT_MODE: ThemeMode = 'system';

function isThemeMode(value: unknown): value is ThemeMode {
	return value === 'system' || value === 'light' || value === 'dark';
}

/** The legacy local choice, when a browser recorded one before modes synced. */
function legacyMode(): ThemeMode | null {
	try {
		const value = localStorage.getItem(THEME_STORAGE_KEY);
		return isThemeMode(value) ? value : null;
	} catch {
		return null;
	}
}

function clearLegacyMode(): void {
	try {
		localStorage.removeItem(THEME_STORAGE_KEY);
	} catch {
		// Storage can be unavailable in private or hardened contexts.
	}
}

function isDefaultPalettes(palettes: AppearancePalettes): boolean {
	return palettes.day === DEFAULT_PALETTES.day && palettes.night === DEFAULT_PALETTES.night;
}

class ThemeStore {
	mode = $state<ThemeMode>(DEFAULT_MODE);
	resolved = $state<ResolvedTheme>('dark');
	palettes = $state<AppearancePalettes>({ ...DEFAULT_PALETTES });
	savingPalette = $state(false);
	paletteError = $state<string | null>(null);
	savingMode = $state(false);
	modeError = $state<string | null>(null);
	private ready = false;
	private accountKey: string | null = null;
	private accountVersion = 0;
	private appearanceRead: AbortController | null = null;
	private media: MediaQueryList | null = null;
	private switchTimer: ReturnType<typeof setTimeout> | null = null;
	private playerChromeColor: string | null = null;
	// Whether the server holds an explicit mode for this account. While it
	// does not, a legacy local choice may still seed it (once).
	private serverModeSet = false;

	get canvasColor(): string {
		return this.colors[0];
	}

	private get colors() {
		const slot = this.resolved === 'dark' ? 'night' : 'day';
		return PALETTES[this.palettes[slot]][slot];
	}

	/**
	 * Bind the store to an account (or, with null, to the signed-out state).
	 * Signed out — sign-in page, Quick Connect, session expiry, a guest page
	 * — always means System mode with the Mono pair: any cached account
	 * mode/palette is ignored here, so signing out returns to System+Mono
	 * at once. A null key while auth is still loading is a no-op only when
	 * nothing account-specific is showing yet (the layout calls
	 * useSignedOut() once the session is known to be signed out).
	 */
	useAccount(accountKey: string | null): void {
		if (!accountKey) {
			this.useSignedOut();
			return;
		}
		if (this.accountKey === accountKey) return;
		this.appearanceRead?.abort();
		this.appearanceRead = null;
		this.accountKey = accountKey;
		this.accountVersion += 1;
		this.savingPalette = false;
		this.paletteError = null;
		this.savingMode = false;
		this.modeError = null;
		this.serverModeSet = false;
		this.palettes = { ...DEFAULT_PALETTES };
		this.mode = DEFAULT_MODE;
		this.resolved = this.resolve(this.mode);
		this.loadCachedAppearance(accountKey);
		this.apply(false);
	}

	/** Force the signed-out appearance: System mode, Mono palettes. */
	useSignedOut(): void {
		const already =
			this.accountKey === null &&
			this.mode === DEFAULT_MODE &&
			isDefaultPalettes(this.palettes) &&
			this.resolved === this.resolve(DEFAULT_MODE);
		if (already) return;
		this.appearanceRead?.abort();
		this.appearanceRead = null;
		this.accountKey = null;
		this.accountVersion += 1;
		this.savingPalette = false;
		this.paletteError = null;
		this.savingMode = false;
		this.modeError = null;
		this.serverModeSet = false;
		this.palettes = { ...DEFAULT_PALETTES };
		this.mode = DEFAULT_MODE;
		this.resolved = this.resolve(DEFAULT_MODE);
		this.apply(false);
	}

	async refreshPalettes(): Promise<void> {
		const key = this.accountKey;
		if (!key || key !== session.accountKey || !session.canMutate || this.appearanceRead) return;
		if (this.savingPalette || this.savingMode) return;
		const version = this.accountVersion;
		const controller = new AbortController();
		this.appearanceRead = controller;
		try {
			const saved = this.normalize(
				await request<Partial<AppearancePreferences>>(APPEARANCE_PATH, { signal: controller.signal })
			);
			if (controller.signal.aborted || !this.isCurrentAccount(key, version)) return;
			if (!saved.modeSet) {
				// One-time migration: an account that has never saved a mode
				// inherits this browser's legacy local choice, if it made
				// one, so an upgrade does not reset what the person picked.
				// A failed seed keeps the local key and simply retries on
				// the next refresh; the server value stands meanwhile.
				const seed = legacyMode();
				if (seed) {
					try {
						const seeded = this.normalize(
							await request<Partial<AppearancePreferences>>(APPEARANCE_PATH, {
								method: 'PUT',
								body: { mode: seed },
								csrf: session.csrf
							})
						);
						if (this.isCurrentAccount(key, version)) {
							this.acceptAppearance(key, seeded);
							clearLegacyMode();
						}
						return;
					} catch {
						// Fall through and accept the server state below.
					}
				}
			}
			if (this.isCurrentAccount(key, version)) this.acceptAppearance(key, saved);
		} catch {
			// Keep the last saved appearance when the server is unavailable.
		} finally {
			if (this.appearanceRead === controller) this.appearanceRead = null;
		}
	}

	async setPalette(slot: PaletteSlot, name: PaletteName): Promise<void> {
		const key = this.accountKey;
		if (!key || key !== session.accountKey || !session.canMutate || this.savingPalette ||
			this.palettes[slot] === name) return;

		const version = this.accountVersion;
		const previous = { ...this.palettes };
		this.appearanceRead?.abort();
		this.appearanceRead = null;
		this.savingPalette = true;
		this.paletteError = null;
		this.applyAppearance({ ...previous, [slot]: name }, this.mode, this.serverModeSet);
		try {
			const saved = await request<Partial<AppearancePreferences>>(APPEARANCE_PATH, {
				method: 'PUT', body: { [slot]: name }, csrf: session.csrf
			});
			if (this.isCurrentAccount(key, version)) this.acceptAppearance(key, this.normalize(saved));
		} catch {
			if (this.isCurrentAccount(key, version)) {
				this.applyAppearance(previous, this.mode, this.serverModeSet);
				this.paletteError = 'Couldn’t save this palette. Try again.';
			}
		} finally {
			if (this.accountVersion === version) this.savingPalette = false;
		}
	}

	/**
	 * Set the account's theme mode: applied instantly (optimistically, so
	 * Settings never flickers), then saved to the server like the palettes.
	 * A failed save reverts quietly with the same notice pattern.
	 */
	async setMode(mode: ThemeMode): Promise<void> {
		if (mode === this.mode) return;
		const key = this.accountKey;
		if (!key || key !== session.accountKey) {
			// Signed out there is no account mode to save; the signed-out
			// appearance (System+Mono) is owned by useSignedOut().
			return;
		}
		const version = this.accountVersion;
		const previousMode = this.mode;
		const previousSet = this.serverModeSet;
		this.appearanceRead?.abort();
		this.appearanceRead = null;
		this.savingMode = true;
		this.modeError = null;
		this.applyMode(mode);
		this.writeCache(key, this.palettes, mode, true);
		try {
			const saved = await request<Partial<AppearancePreferences>>(APPEARANCE_PATH, {
				method: 'PUT', body: { mode }, csrf: session.csrf
			});
			if (this.isCurrentAccount(key, version)) {
				this.acceptAppearance(key, this.normalize(saved));
				clearLegacyMode();
			}
		} catch {
			if (this.isCurrentAccount(key, version)) {
				this.applyMode(previousMode);
				this.serverModeSet = previousSet;
				this.writeCache(key, this.palettes, previousMode, previousSet);
				this.modeError = 'Couldn’t save this theme. Try again.';
			}
		} finally {
			if (this.accountVersion === version) this.savingMode = false;
		}
	}

	private isCurrentAccount(key: string, version: number): boolean {
		return this.accountVersion === version && session.accountKey === key;
	}

	/** A server (or fixture) appearance, tolerating a missing mode from an
	 * older server: that is exactly the not-yet-explicit System default. */
	private normalize(value: Partial<AppearancePreferences> | null | undefined): AppearancePreferences {
		if (!validPalettes(value)) throw new Error('Invalid appearance preferences');
		const extra = value as Partial<AppearancePreferences>;
		return {
			day: value.day,
			night: value.night,
			mode: isThemeMode(extra.mode) ? extra.mode : DEFAULT_MODE,
			modeSet: extra.modeSet === true
		};
	}

	private acceptAppearance(key: string, saved: AppearancePreferences): void {
		this.serverModeSet = saved.modeSet;
		this.applyAppearance(
			{ day: saved.day, night: saved.night },
			saved.mode,
			saved.modeSet
		);
		this.writeCache(key, this.palettes, saved.mode, saved.modeSet);
	}

	private writeCache(
		key: string,
		palettes: AppearancePalettes,
		mode: ThemeMode,
		modeSet: boolean
	): void {
		try {
			localStorage.setItem(CACHE_PREFIX + key, JSON.stringify({
				palettes,
				mode,
				modeSet,
				dayCanvas: PALETTES[palettes.day].day[0],
				nightCanvas: PALETTES[palettes.night].night[0],
				dayBoot: paletteColors(palettes.day, 'day'),
				nightBoot: paletteColors(palettes.night, 'night')
			}));
		} catch {
			// The server remains the source of truth.
		}
	}

	private applyAppearance(
		palettes: AppearancePalettes,
		mode: ThemeMode,
		modeSet: boolean
	): void {
		this.serverModeSet = modeSet;
		const previousColors = this.colors;
		const previousResolved = this.resolved;
		const nextResolved = this.resolve(mode);
		const changed =
			palettes.day !== this.palettes.day ||
			palettes.night !== this.palettes.night ||
			mode !== this.mode;
		this.palettes = palettes;
		this.mode = mode;
		this.resolved = nextResolved;
		if (!changed) {
			// Still repaint the assets/tokens: a same-value accept after an
			// optimistic write is a no-op visually, and apply() is cheap.
			this.apply(false);
			return;
		}
		this.apply(previousResolved !== nextResolved || previousColors !== this.colors);
	}

	private applyPalettes(palettes: AppearancePalettes): void {
		this.applyAppearance(palettes, this.mode, this.serverModeSet);
	}

	setPlayerChromeColor(color: string | null): void {
		this.playerChromeColor = color;
		if (color) document.documentElement.style.setProperty('--now-playing-edge', color);
		else document.documentElement.style.removeProperty('--now-playing-edge');
		this.updateChromeColor();
	}

	private updateChromeColor(): void {
		document
			.querySelector('meta[name="theme-color"]')
			?.setAttribute('content', this.playerChromeColor ?? this.canvasColor);
	}

	private cachedAccountKey(): string | null {
		try {
			const value = JSON.parse(localStorage.getItem('music.account.v1') ?? 'null');
			return value?.authenticated === true && typeof value.accountKey === 'string'
				? value.accountKey
				: null;
		} catch {
			return null;
		}
	}

	/**
	 * Load one account's cached appearance (palettes + mode) so the first
	 * paint matches the server without a flash. A cache written before modes
	 * synced has no mode: the legacy local choice previews it (the server
	 * refresh then seeds it), and with neither the mode is System.
	 */
	private loadCachedAppearance(accountKey: string): void {
		try {
			const saved = JSON.parse(localStorage.getItem(CACHE_PREFIX + accountKey) ?? 'null');
			if (validPalettes(saved?.palettes)) this.palettes = saved.palettes;
			if (isThemeMode(saved?.mode)) {
				this.mode = saved.mode;
				this.serverModeSet = saved.modeSet === true;
			} else {
				this.mode = legacyMode() ?? DEFAULT_MODE;
				this.serverModeSet = false;
			}
			this.resolved = this.resolve(this.mode);
		} catch {
			// The server remains the source of truth.
		}
	}

	ensure(): void {
		if (this.ready || typeof window === 'undefined') return;
		this.ready = true;
		this.media = window.matchMedia('(prefers-color-scheme: light)');
		this.mode = DEFAULT_MODE;
		this.resolved = this.resolve(this.mode);
		this.palettes = { ...DEFAULT_PALETTES };
		// A guest link is signed-out state: System+Mono whatever this
		// browser last cached for an account.
		const guestLink = document.documentElement.hasAttribute('data-music-guest-link');
		// Load the account's cached appearance before the first apply so the
		// favicon and manifest links do not flash the Mono
		// default while the layout is still waiting for auth state. Do not
		// claim the account key here: the layout owns that transition and a
		// transient null must not reset the pair. With no authenticated
		// cached account (signed out, the sign-in page) the appearance stays
		// System+Mono and any legacy local mode is only a seed for later.
		const key = guestLink ? null : this.cachedAccountKey();
		if (key) this.loadCachedAppearance(key);
		this.apply(false);
		this.media.addEventListener('change', this.onSystemChange);
		window.addEventListener('storage', this.onStorage);
	}

	private resolve(mode: ThemeMode): ResolvedTheme {
		if (mode !== 'system') return mode;
		return this.media?.matches ? 'light' : 'dark';
	}

	private applyMode(mode: ThemeMode): void {
		const next = this.resolve(mode);
		const animate = next !== this.resolved;
		this.mode = mode;
		this.resolved = next;
		this.apply(animate);
	}

	private apply(animate: boolean): void {
		if (typeof document === 'undefined') return;
		const root = document.documentElement;
		if (
			animate &&
			!window.matchMedia('(prefers-reduced-motion: reduce)').matches
		) {
			root.classList.add('theme-switching');
			if (this.switchTimer) clearTimeout(this.switchTimer);
			this.switchTimer = setTimeout(() => {
				root.classList.remove('theme-switching');
				this.switchTimer = null;
			}, 260);
		}
		root.dataset.theme = this.resolved;
		root.dataset.themeMode = this.mode;
		root.dataset.palette = this.palettes[this.resolved === 'dark' ? 'night' : 'day'];
		const colors = this.colors;
		PALETTE_ROLES.forEach((role, index) => root.style.setProperty(`--${role}`, colors[index]));
		// While the boot splash is still mounted, its --boot-* tokens follow the
		// live palette too: a server palette arriving after first paint must
		// change on the splash itself, never ghost between splash and app.
		if (document.getElementById('music-boot')) {
			const slot = this.resolved === 'dark' ? 'night' : 'day';
			const boot = paletteColors(this.palettes[slot], slot);
			const tokens: Array<[keyof typeof boot, string]> = [
				['bg', '--boot-bg'],
				['ink', '--boot-ink'],
				['muted', '--boot-muted'],
				['line', '--boot-line'],
				['accent', '--boot-accent'],
				['accentHover', '--boot-accent-hover'],
				['accentInk', '--boot-accent-ink']
			];
			for (const [name, token] of tokens) root.style.setProperty(token, boot[name]);
		}
		this.updateChromeColor();
		applyThemeAssets(this.palettes, this.resolved);
		document
			.querySelector('meta[name="color-scheme"]')
			?.setAttribute('content', this.resolved);
		document
			.querySelector('meta[name="apple-mobile-web-app-status-bar-style"]')
			?.setAttribute('content', this.resolved === 'light' ? 'default' : 'black-translucent');
	}

	private onSystemChange = (): void => {
		if (this.mode !== 'system') return;
		const next = this.resolve('system');
		if (next === this.resolved) return;
		this.resolved = next;
		this.apply(true);
	};

	private onStorage = (event: StorageEvent): void => {
		if (this.accountKey && event.key === CACHE_PREFIX + this.accountKey) {
			// The other tab already saved this appearance. Apply its cached
			// value immediately; a server refresh can wait.
			if (event.newValue) {
				try {
					const saved = JSON.parse(event.newValue) as {
						palettes?: unknown;
						mode?: unknown;
						modeSet?: unknown;
					} | null;
					if (validPalettes(saved?.palettes)) {
						this.applyAppearance(
							saved.palettes,
							isThemeMode(saved.mode) ? saved.mode : this.mode,
							saved.modeSet === true
						);
						return;
					}
				} catch {
					// Fall through to the server when storage is unreadable.
				}
			}
			void this.refreshPalettes();
			return;
		}
		// The legacy global key is only a migration seed now. Signed out it
		// changes nothing (System+Mono stands); signed in, while the account
		// has no saved mode yet, it previews and seeds through a refresh.
		// Anything unreadable falls back to System, never Dark.
		if (event.key !== THEME_STORAGE_KEY) return;
		if (!this.accountKey || this.serverModeSet) return;
		const mode = isThemeMode(event.newValue) ? event.newValue : DEFAULT_MODE;
		this.applyMode(mode);
		if (isThemeMode(event.newValue)) void this.refreshPalettes();
	};
}

export const theme = new ThemeStore();

if (typeof window !== 'undefined') theme.ensure();
