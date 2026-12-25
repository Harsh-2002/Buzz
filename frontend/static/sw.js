const CACHE_PREFIX = 'music-shell-';
const FALLBACK_CACHE = `${CACHE_PREFIX}fallback-v1`;
const ACTIVE_CACHE = 'music-active-cache';
const PENDING_CACHE = 'music-pending-cache';

const FALLBACK_SHELL = [
	'/',
	'/200.html',
	'/manifest.webmanifest',
	'/offline.html',
	'/favicon.svg',
	'/favicon.ico',
	'/favicon-16.png',
	'/favicon-32.png',
	'/icons/icon.svg',
	'/icons/icon-192.png',
	'/icons/icon-512.png',
	'/icons/icon-maskable-512.png',
	'/icons/apple-touch-icon.png'
];

function validManifest(manifest) {
	return (
		manifest &&
		typeof manifest.version === 'string' &&
		/^[a-f0-9]{12,64}$/i.test(manifest.version) &&
		Array.isArray(manifest.urls) &&
		manifest.urls.length > 0
	);
}

async function readCacheName(cacheName) {
	try {
		if (!(await caches.has(cacheName))) return null;
		const cache = await caches.open(cacheName);
		const response = await cache.match('/name');
		return response ? (await response.text()).trim() || null : null;
	} catch {
		return null;
	}
}

async function writeCacheName(cacheName, value) {
	const cache = await caches.open(cacheName);
	await cache.put('/name', new Response(value));
}

async function loadPrecacheManifest() {
	// Release builds embed the manifest in sw.js. The JSON fetch is a fallback
	// for older/custom builds and is never used for API data.
	const embedded = self.__MUSIC_PRECACHE_MANIFEST__;
	if (validManifest(embedded)) return embedded;

	const response = await fetch('/precache-manifest.json', { cache: 'no-store' });
	if (!response.ok) throw new Error('Precache manifest unavailable');
	const manifest = await response.json();
	if (!validManifest(manifest)) throw new Error('Precache manifest invalid');
	return manifest;
}

function validAssetUrl(value) {
	return (
		typeof value === 'string' &&
		value.startsWith('/') &&
		!value.startsWith('//') &&
		!value.startsWith('/api/')
	);
}

async function cacheShell(cache) {
	try {
		const response = await fetch('/', { cache: 'no-store' });
		if (!response.ok) return;
		let html = await response.text();
		if (!/<base\s/i.test(html)) {
			html = html.replace(/<head([^>]*)>/i, '<head$1><base href="/">');
		}
		html = html.replace(
			/base:\s*new URL\(["']\.["'],\s*location\)\.pathname\.slice\(0,\s*-1\)/,
			'base: ""'
		);
		const shell = new Response(html, {
			headers: { 'Content-Type': 'text/html; charset=utf-8' }
		});
		// Keep the exact built 200.html from the manifest; only synthesize it if
		// install could not fetch that file separately.
		if (!(await cache.match('/200.html', { ignoreVary: true }))) {
			await cache.put('/200.html', shell.clone());
		}
		await cache.put('/', shell);
	} catch {
		// A precached /200.html remains usable if / is unavailable during install.
	}
}

async function installShell() {
	let manifest = null;
	try {
		manifest = await loadPrecacheManifest();
	} catch (error) {
		console.warn('[music-sw] precache manifest unavailable; using shell fallback', error);
	}

	const cacheName = manifest ? `${CACHE_PREFIX}${manifest.version}` : FALLBACK_CACHE;
	const cache = await caches.open(cacheName);

	if (manifest) {
		const urls = [...new Set(manifest.urls.filter(validAssetUrl))];
		try {
			await cache.addAll(urls);
		} catch (error) {
			console.warn('[music-sw] some precache entries failed; retrying individually', error);
			await Promise.allSettled(urls.map((url) => cache.add(url)));
		}
	} else {
		await Promise.allSettled(FALLBACK_SHELL.map((url) => cache.add(url)));
	}

	await cacheShell(cache);

	// Carry the installed cache name across a service-worker restart into activate.
	await writeCacheName(PENDING_CACHE, cacheName);
	return cacheName;
}

let installingCacheName = null;

self.addEventListener('install', (event) => {
	event.waitUntil(
		(async () => {
			installingCacheName = await installShell();
		})()
	);
});

self.addEventListener('activate', (event) => {
	event.waitUntil(
		(async () => {
			const cacheName =
				installingCacheName ||
				(await readCacheName(PENDING_CACHE)) ||
				(await readCacheName(ACTIVE_CACHE)) ||
				FALLBACK_CACHE;

			await writeCacheName(ACTIVE_CACHE, cacheName);
			await caches.delete(PENDING_CACHE);
			const keys = await caches.keys();
			await Promise.all(
				keys
					.filter((key) => key.startsWith(CACHE_PREFIX) && key !== cacheName)
					.map((key) => caches.delete(key))
			);
			await self.clients.claim();
		})()
	);
});

self.addEventListener('message', (event) => {
	if (event.data?.type === 'SKIP_WAITING') self.skipWaiting();
});

async function currentCache() {
	const active = await readCacheName(ACTIVE_CACHE);
	if (active) return caches.open(active);
	const keys = await caches.keys();
	const existing = keys.find((key) => key.startsWith(CACHE_PREFIX));
	return caches.open(existing || FALLBACK_CACHE);
}

self.addEventListener('fetch', (event) => {
	const request = event.request;
	if (request.method !== 'GET') return;
	const url = new URL(request.url);
	if (url.origin !== self.location.origin) return;
	if (
		url.pathname.startsWith('/api/') ||
		url.pathname.startsWith('/radio/live/') ||
		url.pathname === '/healthz' ||
		url.pathname === '/readyz'
	) {
		return;
	}

	if (request.mode === 'navigate') {
		event.respondWith(
			(async () => {
				const cache = await currentCache();
				const cachedShell = async () =>
					(await cache.match('/200.html', { ignoreVary: true })) ||
					(await cache.match('/', { ignoreVary: true })) ||
					(await cache.match('/offline.html', { ignoreVary: true }));
				// A weak network can connect without ever answering. Race the
				// network against a short deadline and boot the cached shell
				// instead of leaving the installed app blank.
				const controller = new AbortController();
				const timer = setTimeout(() => controller.abort(), 1500);
				try {
					const response = await Promise.race([
						fetch(request, { signal: controller.signal }),
						new Promise((_, reject) => {
							controller.signal.addEventListener('abort', () => reject(new Error('navigation timeout')), {
								once: true
							});
						})
					]);
					return response;
				} catch {
					return (
						(await cachedShell()) ||
						new Response('Offline', { status: 503, headers: { 'Content-Type': 'text/plain' } })
					);
				} finally {
					clearTimeout(timer);
				}
			})()
		);
		return;
	}

	if (
		url.pathname.startsWith('/_app/immutable/') ||
		url.pathname.startsWith('/icons/') ||
		url.pathname.startsWith('/manifests/') ||
		url.pathname === '/manifest.webmanifest' ||
		url.pathname === '/offline.html' ||
		url.pathname === '/precache-manifest.json'
	) {
		event.respondWith(
			(async () => {
				const cache = await currentCache();
				const cached = await cache.match(request, { ignoreVary: true });
				if (cached) return cached;
				const response = await fetch(request);
				if (response.ok) await cache.put(request, response.clone());
				return response;
			})()
		);
	}
});
