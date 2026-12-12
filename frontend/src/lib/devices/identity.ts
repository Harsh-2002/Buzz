/**
 * Coarse, deterministic device label derived on the client by feature
 * detection only. Browsers expose no real device name: this module combines
 * the platform/form factor and the browser family into a label such as
 * "Chrome on Mac", "Safari on iPhone" or "Music on iPhone" (installed app).
 * Only { name, kind, standalone } ever leaves the device — never the
 * User-Agent string or other fingerprints. The same browser always derives
 * the same label; each browser profile is its own device, and identical
 * labels are disambiguated server-side with an ordinal.
 *
 * Label contract (proven by the corpus in tests/devices-identity.unit.ts):
 *   tab/window:  "<Browser> on <Platform>"   (e.g. "Chrome on Mac")
 *   installed:   "Music on <Platform>"       (standalone PWA, any browser)
 *   unknown:     "<Platform>" or "This device"
 * <Platform> is Mac / Windows / Linux / ChromeOS / iPhone / iPad /
 * "Android phone" / "Android tablet" / an Android model name. kind is
 * phone|tablet|computer from the form factor. A browser update must never
 * change the label: versions are never read, only family tokens and the
 * UA Client Hints brand list (GREASE decoys skipped). Labels contain only
 * letters, digits, spaces, hyphens and parentheses, at most 40 characters.
 */

export type DeviceIdentityKind = 'phone' | 'tablet' | 'computer';

export interface DeviceIdentity {
	name: string;
	kind: DeviceIdentityKind;
	standalone: boolean;
}

export interface NavigatorLike {
	userAgent?: string;
	platform?: string;
	maxTouchPoints?: number;
	standalone?: boolean;
	userAgentData?: {
		platform?: string;
		mobile?: boolean;
		brands?: Array<{ brand?: string; version?: string }>;
		getHighEntropyValues?: (hints: string[]) => Promise<{ model?: string }>;
	} | null;
	/** Brave only: `navigator.brave.isBrave()` feature detection. */
	brave?: { isBrave?: () => Promise<boolean> } | null;
	screen?: { width?: number; height?: number } | null;
}

export type MatchMediaLike =
	| ((query: string) => { matches?: boolean })
	| null
	| undefined;

const MAX_NAME = 40;

function clean(value: string): string {
	// Strip control/format characters, map anything outside the label
	// charset (letters, digits, space, hyphen, parentheses) to a space,
	// collapse whitespace, and bound the length. This is what keeps the
	// label contract true for hostile inputs: Android model names with
	// '+'/'/', GREASE-like brand spellings with ';'/'=', control chars.
	return value
		.replace(/[\u0000-\u001f\u007f-\u009f\u200b-\u200f\u202a-\u202e\u2060-\u2064\ufeff]/g, '')
		.replace(/[^\p{L}\p{N} ()-]/gu, ' ')
		.replace(/\s+/g, ' ')
		.trim()
		.slice(0, MAX_NAME)
		.trim();
}

export function isDecoyBrand(brand: string): boolean {
	return /^not[^a-z]*a[^a-z]*brand$/i.test(brand.trim());
}

function browserFromBrands(
	brands: Array<{ brand?: string }> | undefined
): string | null {
	if (!brands?.length) return null;
	const wanted: Array<[RegExp, string]> = [
		[/edge/i, 'Edge'],
		[/opera/i, 'Opera'],
		[/samsung/i, 'Samsung Internet'],
		[/brave/i, 'Brave'],
		[/vivaldi/i, 'Vivaldi'],
		[/yandex/i, 'Yandex'],
		[/duckduckgo/i, 'DuckDuckGo'],
		[/chrome/i, 'Chrome']
	];
	for (const [pattern, label] of wanted) {
		if (brands.some((b) => b.brand && pattern.test(b.brand))) return label;
	}
	// Chromium sends a GREASE decoy brand whose spelling changes with the
	// version: 'Not A Brand', 'Not/A)Brand', 'Not;A=Brand', 'Not_A Brand',
	// 'Not)A;Brand', 'Not.A/Brand'. Skip every spelling, never a real name.
	const generic = brands.find(
		(b) => b.brand && !/chromium|headless/i.test(b.brand) && !isDecoyBrand(b.brand)
	);
	return generic?.brand ? clean(generic.brand) || null : null;
}

/**
 * userAgentData is only trusted when it agrees with the UA's own platform
 * class. Emulated/spoofed user agents (device toolbars, test contexts) pair
 * a mobile UA with the host's desktop brands; the UA the user asked to
 * present wins in that case.
 */
export function uaDataTrustworthy(nav: NavigatorLike): boolean {
	const uad = nav.userAgentData;
	if (!uad) return false;
	const ua = nav.userAgent ?? '';
	const uaMobile = /iPhone|iPad|iPod|Android/.test(ua);
	if (uaMobile && uad.mobile === false) return false;
	if (!uaMobile && /Windows|Macintosh|Linux|CrOS/.test(ua) && uad.mobile === true) return false;
	// iOS browsers are WebKit and expose no UA Client Hints at all; any
	// hints paired with an iOS UA come from emulation on another host.
	if (/iPhone|iPad|iPod/.test(ua) || /iphone|ipad|ios/.test((uad.platform ?? '').toLowerCase())) return false;
	const plat = (uad.platform ?? '').toLowerCase();
	const desktopPlat = /windows|mac|linux|chrome ?os|cros/.test(plat);
	if (uaMobile && desktopPlat) return false;
	return true;
}

export function browserLabel(nav: NavigatorLike): string | null {
	const branded = uaDataTrustworthy(nav)
		? browserFromBrands(nav.userAgentData?.brands ?? undefined)
		: null;
	if (branded) return branded;
	const ua = nav.userAgent ?? '';
	// Order matters: specialised tokens ship inside Chrome/Safari strings.
	// In-app webviews first: their host app is the honest label, not the
	// engine token they pad with.
	if (/Instagram/.test(ua)) return 'Instagram';
	if (/FBAN|FBAV|FB_IAB|Facebook/.test(ua)) return 'Facebook';
	if (/Line\//.test(ua)) return 'LINE';
	// Edge: Edg (desktop), EdgA (Android), EdgiOS (iOS).
	if (/EdgA\/|EdgiOS\/|Edg\//.test(ua)) return 'Edge';
	// Opera: OPR (desktop/Android), OPiOS (iOS), Opera (legacy/Mini).
	if (/OPR\/|OPiOS\/|Opera/.test(ua)) return 'Opera';
	if (/SamsungBrowser/.test(ua)) return 'Samsung Internet';
	if (/YaBrowser\//.test(ua)) return 'Yandex';
	if (/Vivaldi\//.test(ua)) return 'Vivaldi';
	if (/DuckDuckGo\//.test(ua)) return 'DuckDuckGo';
	if (/Firefox\/|FxiOS/.test(ua)) return 'Firefox';
	if (/CriOS/.test(ua)) return 'Chrome';
	if (/Chrome\//.test(ua)) return 'Chrome';
	if (/Chromium\//.test(ua)) return 'Chromium';
	if (/Safari/.test(ua)) return 'Safari';
	return null;
}

/**
 * Brave detection. Brave's UA string is byte-identical to Chrome's; modern
 * Brave names itself in the UA Client Hints brand list (handled above), and
 * exposes `navigator.brave.isBrave()` as its official feature-detection API.
 * Async with a short timeout so registration can wait for the final label
 * instead of flapping Chrome -> Brave. Resolves false on any failure.
 */
export async function detectBrave(nav: NavigatorLike, timeoutMs = 300): Promise<boolean> {
	const probe = nav.brave?.isBrave;
	if (typeof probe !== 'function') return false;
	try {
		const result = await Promise.race([
			probe.call(nav.brave),
			new Promise<null>((resolve) => setTimeout(() => resolve(null), timeoutMs))
		]);
		return result === true;
	} catch {
		return false;
	}
}

/**
 * The registration identity: synchronous label, refined by Brave feature
 * detection. Callers await this (bounded by detectBrave's timeout) before
 * first registration so the server never sees a Chrome label that becomes
 * Brave a moment later. An installed PWA keeps its "Music on …" label.
 */
export async function registrationIdentity(
	nav: NavigatorLike,
	matchMedia?: MatchMediaLike | null,
	androidModelValue?: string | null,
	timeoutMs = 300
): Promise<DeviceIdentity> {
	const base = deviceIdentity(nav, matchMedia, androidModelValue);
	if (base.standalone) return base;
	if (base.name.startsWith('Brave on ')) return base;
	if (!(await detectBrave(nav, timeoutMs))) return base;
	if (base.name.startsWith('Chrome on ')) {
		return { ...base, name: clean(`Brave on ${base.name.slice('Chrome on '.length)}`) };
	}
	return base;
}

export interface PlatformLabel {
	device: string | null;
	kind: DeviceIdentityKind | null;
}

/** Form factor + device word from userAgentData platform / UA, minimally parsed. */
export function platformLabel(nav: NavigatorLike): PlatformLabel {
	const ua = nav.userAgent ?? '';
	const trusted = uaDataTrustworthy(nav);
	const platform = (trusted ? nav.userAgentData?.platform : undefined) ?? nav.platform ?? '';
	const mobileFlag = trusted ? nav.userAgentData?.mobile : undefined;
	const screenW = nav.screen?.width ?? 0;
	const screenH = nav.screen?.height ?? 0;
	const longest = Math.max(screenW, screenH);

	const isAndroid = /android/i.test(platform) || /Android/.test(ua);
	if (isAndroid) {
		// getHighEntropyValues(['model']) is async and handled by the caller;
		// the synchronous label falls back to the form factor.
		if (mobileFlag === true) return { device: 'Android phone', kind: 'phone' };
		if (mobileFlag === false) return { device: 'Android tablet', kind: 'tablet' };
		if (/Mobile/.test(ua)) return { device: 'Android phone', kind: 'phone' };
		return { device: 'Android tablet', kind: 'tablet' };
	}

	if (/iPod/.test(ua) || /ipod/i.test(platform)) {
		return { device: 'iPod touch', kind: 'phone' };
	}
	if (/iPhone/.test(ua) || /iphone/i.test(platform)) {
		return { device: 'iPhone', kind: 'phone' };
	}
	if (/iPad/.test(ua) || /ipad/i.test(platform)) {
		return { device: 'iPad', kind: 'tablet' };
	}

	// iPadOS 13+ in desktop mode reports as Macintosh with touch points. This
	// runs after the explicit iPhone/iPad tokens: an iPhone UA also contains
	// "like Mac OS X" and must not be read as an iPad.
	const isMac = /mac/i.test(platform) || /Macintosh|Mac OS X/.test(ua);
	if (isMac && (nav.maxTouchPoints ?? 0) > 1 && longest >= 768) {
		return { device: 'iPad', kind: 'tablet' };
	}

	if (/windows/i.test(platform) || /Windows/.test(ua)) {
		return { device: 'Windows', kind: 'computer' };
	}
	if (/mac/i.test(platform) || /Macintosh|Mac OS X/.test(ua)) {
		return { device: 'Mac', kind: 'computer' };
	}
	if (/chrome ?os|cros/i.test(platform) || /CrOS/.test(ua)) {
		return { device: 'ChromeOS', kind: 'computer' };
	}
	if (/linux/i.test(platform) || /Linux/.test(ua)) {
		return { device: 'Linux', kind: 'computer' };
	}
	return { device: null, kind: null };
}

export function isStandalone(
	nav: NavigatorLike,
	matchMedia?: MatchMediaLike | null
): boolean {
	try {
		if (matchMedia?.('(display-mode: standalone)')?.matches) return true;
	} catch {
		// Feature detection only; a throwing stub means "not standalone".
	}
	return nav.standalone === true;
}

export function deviceIdentity(
	nav: NavigatorLike,
	matchMedia?: MatchMediaLike | null,
	androidModel?: string | null
): DeviceIdentity {
	const standalone = isStandalone(nav, matchMedia);
	const { device, kind } = platformLabel(nav);
	const model = androidModel ? clean(androidModel) : '';
	const devicePart = model || device;
	const fallbackKind: DeviceIdentityKind = kind ?? 'computer';
	if (standalone) {
		return {
			name: clean(devicePart ? `Buzz on ${devicePart}` : 'Buzz'),
			kind: fallbackKind,
			standalone
		};
	}
	const browser = browserLabel(nav);
	if (browser && devicePart) {
		return { name: clean(`${browser} on ${devicePart}`), kind: fallbackKind, standalone };
	}
	if (devicePart) {
		return { name: clean(devicePart), kind: fallbackKind, standalone };
	}
	return { name: 'This device', kind: fallbackKind, standalone };
}

/**
 * Best-effort Android model via userAgentData, with a short timeout. Resolves
 * null on any failure; callers ignore the result rather than delaying.
 */
export async function androidModel(nav: NavigatorLike, timeoutMs = 300): Promise<string | null> {
	const getter = nav.userAgentData?.getHighEntropyValues;
	if (typeof getter !== 'function') return null;
	try {
		const result = await Promise.race([
			getter.call(nav.userAgentData, ['model']),
			new Promise<null>((resolve) => setTimeout(() => resolve(null), timeoutMs))
		]);
		const model = result && typeof result.model === 'string' ? clean(result.model) : '';
		return model || null;
	} catch {
		return null;
	}
}

/** Kind word for picker icons/sub-lines. */
export function kindLabel(kind: string): string {
	if (kind === 'phone') return 'Phone';
	if (kind === 'tablet') return 'Tablet';
	if (kind === 'computer' || kind === 'desktop') return 'Computer';
	return 'Device';
}
