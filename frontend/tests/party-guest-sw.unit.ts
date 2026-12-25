import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import vm from 'node:vm';

/**
 * Runs the real service worker against a fake scope. A guest page must not be
 * cached by it, and the guest API must never pass through it.
 */
function load() {
	const listeners = new Map<string, (event: unknown) => void>();
	const stored: string[] = [];
	const cache = {
		match: async () => undefined,
		put: async (request: unknown) => {
			stored.push(String((request as { url?: string }).url ?? request));
		},
		addAll: async () => undefined,
		add: async () => undefined,
		keys: async () => []
	};
	const scope = {
		location: new URL('https://music.example/'),
		addEventListener: (type: string, listener: (event: unknown) => void) => listeners.set(type, listener),
		clients: { claim: async () => undefined },
		skipWaiting: () => undefined
	};
	const context = vm.createContext({
		self: scope,
		caches: { has: async () => true, open: async () => cache, keys: async () => [], delete: async () => true },
		fetch: async () => new Response('<html>shell</html>', { status: 200 }),
		Response,
		URL,
		console,
		Promise,
		AbortController,
		setTimeout,
		clearTimeout
	});
	vm.runInContext(readFileSync(new URL('../static/sw.js', import.meta.url), 'utf8'), context);
	return { listeners, stored };
}

function fetchEvent(url: string, mode: string) {
	const event = {
		request: { method: 'GET', url, mode },
		responded: false,
		result: undefined as Promise<Response> | undefined,
		respondWith(value: Promise<Response>) {
			event.responded = true;
			event.result = value;
		}
	};
	return event;
}

test('the guest API never passes through the service worker', () => {
	const { listeners } = load();
	const fetchListener = listeners.get('fetch');
	assert.ok(fetchListener);
	for (const path of [
		'/api/v1/party/rooms/room_x/guest',
		'/api/v1/party/rooms/room_x/guest/events',
		'/api/v1/party/rooms/room_x/guest/join',
		'/api/v1/party/capabilities'
	]) {
		const event = fetchEvent(`https://music.example${path}`, 'cors');
		fetchListener(event);
		assert.equal(event.responded, false, path);
	}
});

test('a guest page navigation goes to the network and is never stored', async () => {
	const { listeners, stored } = load();
	const fetchListener = listeners.get('fetch');
	assert.ok(fetchListener);
	const event = fetchEvent('https://music.example/party?room=room_x&guest=1', 'navigate');
	fetchListener(event);
	assert.equal(event.responded, true);
	const response = await event.result;
	assert.equal(response?.status, 200);
	assert.deepEqual(stored, []);
});

test('Radio station data and media bypass the service worker', () => {
	const { listeners } = load();
	const fetchListener = listeners.get('fetch');
	assert.ok(fetchListener);
	for (const [path, mode] of [
		['/api/v1/radio/state', 'cors'],
		['/api/v1/radio/events', 'cors'],
		['/radio/live/epoch/aac.m3u8', 'navigate'],
		['/radio/live/epoch/aac/1', 'no-cors'],
		['/radio/live/epoch/mp3/handle', 'navigate']
	]) {
		const event = fetchEvent(`https://music.example${path}`, mode);
		fetchListener(event);
		assert.equal(event.responded, false, path);
	}
});
