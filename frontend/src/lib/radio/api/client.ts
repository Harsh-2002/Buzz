import type {
	ApiErrorBody,
	FeedbackRequest,
	PlaybackHandleStatus,
	PlaybackRequest,
	PlaybackSession,
	RadioEvent,
	RadioEventMap,
	RadioEventName,
	RadioState,
	ResetData,
	VoteResult
} from './types.ts';

export class RadioApiError extends Error {
	readonly status: number;
	readonly code: string;
	readonly retryAfterMs?: number;

	constructor(status: number, code: string, message: string, retryAfterMs?: number) {
		super(message);
		this.name = 'RadioApiError';
		this.status = status;
		this.code = code;
		this.retryAfterMs = retryAfterMs;
	}
}

export function retryAfterMs(response: Response): number | undefined {
	const value = response.headers.get('Retry-After');
	if (value === null) return undefined;
	const delay = /^\d+$/.test(value) ? Number(value) * 1000 : Date.parse(value) - Date.now();
	return Number.isFinite(delay) ? Math.max(0, delay) : undefined;
}

export interface RadioApiOptions {
	baseUrl?: string;
	fetchImpl?: typeof fetch;
	/** Sent on every mutation. The server returns it from GET /state. */
	csrfToken?: string | null;
	/** Matches auth.CSRFHeader in the Go backend. */
	csrfHeader?: string;
}

const DEFAULT_BASE = '/api/v1/radio';

export class RadioApi {
	readonly baseUrl: string;
	readonly csrfHeader: string;
	private readonly fetchImpl: typeof fetch;
	private csrfToken: string | null;

	constructor(options: RadioApiOptions = {}) {
		this.baseUrl = options.baseUrl ?? DEFAULT_BASE;
		this.csrfHeader = options.csrfHeader ?? 'X-CSRF-Token';
		this.fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis);
		this.csrfToken = options.csrfToken ?? null;
	}

	setCsrfToken(token: string | null): void {
		this.csrfToken = token;
	}

	getState(signal?: AbortSignal): Promise<RadioState> {
		return this.request<RadioState>('/state', { signal });
	}

	negotiatePlayback(body: PlaybackRequest, signal?: AbortSignal): Promise<PlaybackSession> {
		return this.request<PlaybackSession>('/playback', {
			method: 'POST',
			signal,
			body: JSON.stringify(body)
		});
	}

	getPlaybackHandle(handle: string): Promise<PlaybackHandleStatus> {
		return this.request<PlaybackHandleStatus>(`/playback/${encodeURIComponent(handle)}`);
	}

	setPlaybackPresence(handle: string, sequence: number, playing: boolean): Promise<void> {
		return this.request<void>(`/playback/${encodeURIComponent(handle)}/presence`, {
			method: 'PUT',
			body: JSON.stringify({ sequence, playing }),
			keepalive: !playing
		});
	}

	setVote(entryId: string, active: boolean): Promise<VoteResult> {
		return this.request<VoteResult>(`/entries/${encodeURIComponent(entryId)}/vote`, {
			method: active ? 'PUT' : 'DELETE'
		});
	}

	reportPlayback(transport: string, event: 'startup' | 'buffering' | 'fallback' | 'drift', ms: number): Promise<void> {
		return this.request<void>('/playback/metrics', {
			method: 'POST',
			body: JSON.stringify({ transport, event, ms: Math.min(60_000, Math.round(Math.abs(ms))) })
		});
	}

	sendFeedback(
		slotId: string,
		body: FeedbackRequest,
		options: { keepalive?: boolean } = {}
	): Promise<{ alreadyTracked: boolean } | undefined> {
		return this.request<{ alreadyTracked: boolean } | undefined>(`/slots/${encodeURIComponent(slotId)}/feedback`, {
			method: 'POST',
			body: JSON.stringify(body),
			keepalive: options.keepalive ?? false
		});
	}

	eventsUrl(after?: string | null): string {
		const origin = typeof window !== 'undefined' ? window.location.origin : 'http://localhost';
		const url = new URL(`${this.baseUrl}/events`, origin);
		if (after) url.searchParams.set('after', after);
		return `${url.pathname}${url.search}`;
	}

	private async request<T>(path: string, init: RequestInit = {}): Promise<T> {
		const url = `${this.baseUrl}${path}`;
		const headers = new Headers(init.headers);
		headers.set('Accept', 'application/json');
		if (init.body !== undefined) headers.set('Content-Type', 'application/json');
		if (init.method && init.method !== 'GET' && this.csrfToken) {
			headers.set(this.csrfHeader, this.csrfToken);
		}

		const callerSignal = init.signal;
		const controller = new AbortController();
		let timedOut = false;
		const abortFromCaller = () => controller.abort(callerSignal?.reason);
		if (callerSignal) {
			if (callerSignal.aborted) abortFromCaller();
			else callerSignal.addEventListener('abort', abortFromCaller, { once: true });
		}
		const timer = setTimeout(() => {
			timedOut = true;
			controller.abort();
		}, 8_000);
		let response: Response;
		try {
			response = await this.fetchImpl(url, {
				...init,
				signal: controller.signal,
				credentials: 'same-origin',
				cache: 'no-store',
				headers
			});
		} catch (error) {
			if (timedOut) throw new RadioApiError(0, 'timeout', 'The station took too long to respond.');
			if (callerSignal?.aborted && error instanceof DOMException && error.name === 'AbortError') {
				throw error;
			}
			throw error;
		} finally {
			clearTimeout(timer);
			callerSignal?.removeEventListener('abort', abortFromCaller);
		}

		if (!response.ok) {
			let body: ApiErrorBody | undefined;
			try {
				body = (await response.json()) as ApiErrorBody;
			} catch {
				// A proxy or auth failure may not return the JSON error envelope.
			}
			throw new RadioApiError(
				response.status,
				body?.error?.code ?? 'http_error',
				body?.error?.message ?? `Request failed (${response.status})`,
				body?.error?.retryAfterMs ?? retryAfterMs(response)
			);
		}

		if (response.status === 204) return undefined as T;
		const text = await response.text();
		if (!text.trim()) return undefined as T;
		return JSON.parse(text) as T;
	}
}

/* ---- SSE ---------------------------------------------------------------- */

export type RadioEventHandlerMap = {
	[K in RadioEventName]?: (event: RadioEvent<RadioEventMap[K]>) => void;
};

export interface RadioStreamHandlers extends RadioEventHandlerMap {
	onOpen?: () => void;
	onError?: (error: Event) => void;
	onReconnectScheduled?: (attempt: number, delayMs: number) => void;
}

const NAMED_EVENTS: readonly RadioEventName[] = [
	'program.changed',
	'queue.changed',
	'vote.changed',
	'reaction.batch',
	'station.status',
	'reset'
];

interface RadioStreamOptions {
	url: string;
	/** `<epoch>:<seq>` from GET /state. */
	cursor?: string | null;
	handlers?: RadioStreamHandlers;
}

/**
 * Small EventSource wrapper with an explicit reconnect ladder.
 *
 * The server's `reset` event closes the stream: refetch GET /state, then call
 * `connect(radio.snapshot.eventCursor)` again. Last-Event-ID wins in the
 * browser; this client passes `?after=<cursor>` for a fresh connection.
 */
export class RadioEventStream {
	private readonly url: string;
	private readonly handlers: RadioStreamHandlers;
	private cursor: string | null;
	private source: EventSource | null = null;
	private retryTimer: ReturnType<typeof setTimeout> | null = null;
	private stableTimer: ReturnType<typeof setTimeout> | null = null;
	private attempts = 0;
	private disposed = false;

	constructor(options: RadioStreamOptions) {
		this.url = options.url;
		this.cursor = options.cursor ?? null;
		this.handlers = options.handlers ?? {};
	}

	get connected(): boolean {
		return !!this.source && this.source.readyState === 1;
	}

	get lastEventId(): string | null {
		return this.cursor;
	}

	connect(cursor: string | null = this.cursor): void {
		if (this.disposed || typeof window === 'undefined' || typeof EventSource === 'undefined') {
			return;
		}
		this.clearRetry();
		this.closeSource();
		this.cursor = cursor;

		const url = new URL(this.url, window.location.origin);
		if (cursor) url.searchParams.set('after', cursor);

		const source = new EventSource(url.pathname + url.search, { withCredentials: true });
		this.source = source;

		source.onopen = () => {
			this.handlers.onOpen?.();
			// An open that immediately drops is not a healthy connection:
			// only reset the backoff after the stream has stayed open.
			if (this.stableTimer) clearTimeout(this.stableTimer);
			this.stableTimer = setTimeout(() => {
				this.stableTimer = null;
				this.attempts = 0;
			}, 5_000);
		};

		source.onerror = (event) => {
			this.handlers.onError?.(event);
			// EventSource retries on its own; replace it so the retry uses our
			// cursor and bounded backoff instead of a busy loop on 401/503.
			this.closeSource();
			this.scheduleReconnect();
		};

		for (const name of NAMED_EVENTS) {
			source.addEventListener(name, (event) => {
				this.dispatch(name, event as MessageEvent<string>);
			});
		}
	}

	reconnectNow(): void {
		if (this.disposed || this.source) return;
		this.clearRetry();
		this.connect();
	}

	close(): void {
		this.disposed = true;
		this.clearRetry();
		this.closeSource();
	}

	private dispatch(name: RadioEventName, message: MessageEvent<string>): void {
		let event: RadioEvent<RadioEventMap[RadioEventName]>;
		try {
			event = JSON.parse(message.data) as RadioEvent<RadioEventMap[RadioEventName]>;
		} catch {
			this.handlers.reset?.({
				epoch: '', seq: 0, serverTimeMs: 0, data: { reason: 'out_of_range' }
			});
			return;
		}

		if (name === 'station.status') {
			this.handlers['station.status']?.(event as RadioEvent<RadioEventMap['station.status']>);
			return;
		}
		if (message.lastEventId) {
			this.cursor = message.lastEventId;
		} else if (event.epoch && typeof event.seq === 'number') {
			this.cursor = `${event.epoch}:${event.seq}`;
		}

		if (name === 'reset') {
			const reset = event as RadioEvent<ResetData>;
			this.handlers.reset?.(reset);
			this.closeSource();
			this.clearRetry();
			return;
		}

		const handler = this.handlers[name] as
			| ((payload: RadioEvent<RadioEventMap[RadioEventName]>) => void)
			| undefined;
		handler?.(event);
	}

	private scheduleReconnect(): void {
		if (this.disposed || this.retryTimer) return;
		this.attempts += 1;
		const base = Math.min(30_000, 1_000 * 2 ** Math.min(this.attempts - 1, 5));
		const delay = Math.round(base * (0.75 + Math.random() * 0.5));
		this.handlers.onReconnectScheduled?.(this.attempts, delay);
		this.retryTimer = setTimeout(() => {
			this.retryTimer = null;
			this.connect();
		}, delay);
	}

	private clearRetry(): void {
		if (this.retryTimer) clearTimeout(this.retryTimer);
		this.retryTimer = null;
	}

	private closeSource(): void {
		if (this.stableTimer) {
			clearTimeout(this.stableTimer);
			this.stableTimer = null;
		}
		if (!this.source) return;
		this.source.onopen = null;
		this.source.onerror = null;
		this.source.close();
		this.source = null;
	}
}
