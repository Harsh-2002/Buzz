import { idbDeletePrefix, idbGet, idbSet } from '#lib/cache/idb.ts';

const ART_FETCH_TIMEOUT_MS = 6_000;

function browserOnline(): boolean {
	return typeof navigator === 'undefined' || navigator.onLine !== false;
}

const TTL = 30 * 24 * 60 * 60 * 1000;
const objectUrls = new Map<string, string>();
const pending = new Map<string, Promise<string | null>>();
const decoded = new Set<string>();
let cacheRevision = 0;
const accountRevisions = new Map<string, number>();

interface CachedArt {
	blob: Blob;
	expiresAt: number;
}

function validUrl(url: string): boolean {
	return url.startsWith('/api/v1/art/');
}

export async function resolveArt(
	url: string | null | undefined,
	accountKey: string | null
): Promise<string | null> {
	if (url?.startsWith('blob:')) return url;
	if (!url || !accountKey || !validUrl(url)) return null;
	const key = `${accountKey}|${url}`;
	const memory = objectUrls.get(key);
	if (memory) return memory;
	const inFlight = pending.get(key);
	if (inFlight) return inFlight;

	const revision = cacheRevision;
	const accountRevision = accountRevisions.get(accountKey);
	const current = () =>
		revision === cacheRevision && accountRevisions.get(accountKey) === accountRevision;
	const task = (async () => {
		try {
			const cached = await idbGet<CachedArt>('art', key);
			if (!current()) return null;
			if (cached && cached.expiresAt > Date.now()) {
				const objectUrl = URL.createObjectURL(cached.blob);
				objectUrls.set(key, objectUrl);
				return objectUrl;
			}
			// A busy moment (a device switch, a flaky connection) must not make this
			// cover unavailable for every consumer until the song changes. Skip
			// retrying entirely while the browser knows it is offline.
			let response: Response | null = null;
			for (let attempt = 0; attempt < 3 && current() && browserOnline(); attempt += 1) {
				const controller = new AbortController();
				const timer = setTimeout(() => controller.abort(), ART_FETCH_TIMEOUT_MS);
				try {
					response = await fetch(url, {
						credentials: 'same-origin',
						signal: controller.signal
					});
				} catch {
					response = null;
				} finally {
					clearTimeout(timer);
				}
				if (response?.ok) break;
				if (attempt < 2) await new Promise((resolve) => setTimeout(resolve, [600, 1800][attempt]));
			}
			if (!response?.ok) return null;
			const type = response.headers.get('content-type') ?? '';
			if (!['image/jpeg', 'image/png', 'image/webp'].includes(type)) return null;
			const blob = await response.blob();
			if (!current()) return null;
			const objectUrl = URL.createObjectURL(blob);
			objectUrls.set(key, objectUrl);
			await idbSet('art', key, { blob, expiresAt: Date.now() + TTL });
			return current() ? objectUrl : null;
		} catch {
			return null;
		}
	})();

	pending.set(key, task);
	try {
		return await task;
	} finally {
		if (pending.get(key) === task) pending.delete(key);
	}
}

export interface MediaArtwork {
	src: string;
	sizes: string;
	type: string;
}

const mediaArtwork = new Map<string, MediaArtwork[]>();
/** Ascending widths. iOS shows one image from the list (older versions only a
 * small one: a large image became a grey box), the first, so the smallest
 * leads; newer systems pick the best fit and take a bigger one. */
const MEDIA_ARTWORK_WIDTHS = [128, 256, 320] as const;

/**
 * The cover for the OS now-playing surfaces (lock screen, Control Center,
 * Bluetooth displays): a few small JPEGs drawn from the cover the player
 * already holds (same URL, so no extra request), as embedded `data:` images
 * with their size and type. The OS loads this itself: it cannot read a page's
 * `blob:` URL or send its cookie, a WebP can be refused, and an image whose
 * size it cannot read is dropped, so every entry is a JPEG of a known size.
 * At most eight songs are kept.
 */
export async function resolveMediaArtwork(
	url: string | null | undefined,
	accountKey: string | null
): Promise<MediaArtwork[] | null> {
	// A downloaded song's cover is a local `blob:` image the page already holds
	// (it works offline); anything else must be the account's art route.
	if (!url || !accountKey || !(url.startsWith('blob:') || validUrl(url))) return null;
	const key = `${accountKey}|${url}`;
	const known = mediaArtwork.get(key);
	if (known) return known;
	const objectUrl = await resolveArt(url, accountKey);
	if (!objectUrl) return null;
	let entries: MediaArtwork[];
	try {
		const image = new Image();
		image.decoding = 'async';
		image.src = objectUrl;
		await image.decode();
		const natural = Math.min(image.naturalWidth, image.naturalHeight);
		if (!natural) return null;
		const widths: number[] = MEDIA_ARTWORK_WIDTHS.filter((width) => width <= natural);
		if (widths.length === 0) widths.push(natural);
		entries = widths.map((width) => {
			const canvas = document.createElement('canvas');
			canvas.width = width;
			canvas.height = width;
			const context = canvas.getContext('2d');
			if (!context) throw new Error('no canvas');
			// Centre-crop to a square, then scale.
			const side = Math.min(image.naturalWidth, image.naturalHeight);
			const sx = (image.naturalWidth - side) / 2;
			const sy = (image.naturalHeight - side) / 2;
			context.drawImage(image, sx, sy, side, side, 0, 0, width, width);
			return {
				src: canvas.toDataURL('image/jpeg', 0.9),
				sizes: `${width}x${width}`,
				type: 'image/jpeg'
			};
		});
	} catch {
		return null;
	}
	mediaArtwork.set(key, entries);
	while (mediaArtwork.size > 8) {
		const oldest = mediaArtwork.keys().next().value;
		if (oldest === undefined) break;
		mediaArtwork.delete(oldest);
	}
	return entries;
}

interface Decodable {
	src: string;
	decode(): Promise<void>;
}

/**
 * Resolve the cover into the account-scoped blob cache and decode it, so the
 * player can swap to it without waiting on the network or on first paint.
 * It adds no request beyond `resolveArt`'s single one, and a failure is quiet:
 * the visible cover simply loads when it is needed.
 */
export async function preloadArt(
	url: string | null | undefined,
	accountKey: string | null,
	createImage: () => Decodable = () => new Image()
): Promise<string | null> {
	const resolved = await resolveArt(url, accountKey);
	if (!resolved || decoded.has(resolved)) return resolved;
	try {
		const image = createImage();
		image.src = resolved;
		await image.decode();
		decoded.add(resolved);
	} catch {
		// An unsupported or revoked image is handled where it is displayed.
	}
	return resolved;
}

export async function purgeArt(accountKey?: string): Promise<void> {
	const prefix = accountKey ? `${accountKey}|` : '';
	if (accountKey) {
		accountRevisions.set(accountKey, (accountRevisions.get(accountKey) ?? 0) + 1);
		for (const key of pending.keys()) {
			if (key.startsWith(prefix)) pending.delete(key);
		}
	} else {
		cacheRevision += 1;
		accountRevisions.clear();
		pending.clear();
	}
	for (const [key, url] of objectUrls) {
		if (!prefix || key.startsWith(prefix)) {
			decoded.delete(url);
			URL.revokeObjectURL(url);
			objectUrls.delete(key);
		}
	}
	if (accountKey) await idbDeletePrefix('art', `${accountKey}|`);
	else await idbDeletePrefix('art', '');
}
