import assert from 'node:assert/strict';
import { test } from 'node:test';
import { ApiError, request } from '../src/lib/api/client.ts';

test('a stalled request times out with a retryable timeout error and aborts the fetch', async () => {
	let aborted = false;
	const fetcher = ((
		_input: RequestInfo | URL,
		init?: RequestInit
	) =>
		new Promise<Response>((_resolve, reject) => {
			init?.signal?.addEventListener(
				'abort',
				() => {
					aborted = true;
					reject(new DOMException('The operation was aborted.', 'AbortError'));
				},
				{ once: true }
			);
		})) as typeof fetch;

	const started = Date.now();
	await assert.rejects(
		request('/slow', { fetcher, timeoutMs: 40 }),
		(error: unknown) =>
			error instanceof ApiError &&
			error.code === 'timeout' &&
			error.status === 0 &&
			error.retryable
	);
	assert.equal(aborted, true);
	assert.ok(Date.now() - started < 2_000);
});

test('a caller abort still rejects with AbortError rather than a timeout', async () => {
	const controller = new AbortController();
	const fetcher = ((
		_input: RequestInfo | URL,
		init?: RequestInit
	) =>
		new Promise<Response>((_resolve, reject) => {
			init?.signal?.addEventListener(
				'abort',
				() => reject(new DOMException('The operation was aborted.', 'AbortError')),
				{ once: true }
			);
		})) as typeof fetch;

	const pending = request('/abort', {
		fetcher,
		timeoutMs: null,
		signal: controller.signal
	});
	controller.abort();
	await assert.rejects(
		pending,
		(error: unknown) => error instanceof DOMException && error.name === 'AbortError'
	);
});
