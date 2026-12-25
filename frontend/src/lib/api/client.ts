const BASE = '/api/v1';

export class ApiError extends Error {
	status: number;
	code: string;
	retryable: boolean;
	field?: string;
	/** Retry-After, capped at 30 s for callers that poll. */
	retryAfterMs: number | null;
	/** Retry-After as sent (up to 10 minutes), for callers that show the wait. */
	retryAfterFullMs: number | null;
	/** Why a guest session ended; only guest 401 errors carry one. */
	reason?: string;

	constructor(
		status: number,
		code: string,
		message: string,
		retryable = false,
		field?: string,
		retryAfterMs: number | null = null,
		retryAfterFullMs: number | null = null,
		reason?: string
	) {
		super(message);
		this.name = 'ApiError';
		this.status = status;
		this.code = code;
		this.retryable = retryable;
		this.field = field;
		this.retryAfterMs = retryAfterMs;
		this.retryAfterFullMs = retryAfterFullMs;
		this.reason = reason;
	}
}

const MAX_RETRY_AFTER_MS = 30_000;
const MAX_FULL_RETRY_AFTER_MS = 10 * 60_000;
/** Every JSON request has a deadline so weak networks cannot freeze the UI. */
export const DEFAULT_REQUEST_TIMEOUT_MS = 10_000;

function retryAfterFrom(response: Response, cap = MAX_RETRY_AFTER_MS): number | null {
	const value = response.headers.get('Retry-After')?.trim();
	if (!value) return null;
	const seconds = Number(value);
	if (Number.isFinite(seconds) && seconds >= 0) {
		return Math.min(Math.round(seconds * 1000), cap);
	}
	const at = Date.parse(value);
	if (!Number.isNaN(at)) {
		return Math.min(Math.max(0, at - Date.now()), cap);
	}
	return null;
}

export interface RequestOptions {
	method?: 'GET' | 'POST' | 'PUT' | 'DELETE' | 'HEAD';
	body?: unknown;
	csrf?: string | null;
	signal?: AbortSignal;
	fetcher?: typeof fetch;
	/** Keep the request alive across page unload (pagehide flushes). */
	keepalive?: boolean;
	/** Per-request deadline in ms. Use null to disable for a background request. */
	timeoutMs?: number | null;
}

interface ErrorEnvelope {
	error?: {
		code?: string;
		message?: string;
		retryable?: boolean;
		field?: string;
		reason?: string;
	};
}

function tabClientId(): string | null {
	try {
		const id = typeof sessionStorage === 'undefined' ? null : sessionStorage.getItem('music.clientId');
		return id && /^[A-Za-z0-9_-]{1,128}$/.test(id) ? id : null;
	} catch {
		return null;
	}
}

export async function request<T>(path: string, options: RequestOptions = {}): Promise<T> {
	const fetcher = options.fetcher ?? fetch;
	const method = options.method ?? 'GET';
	const headers = new Headers({ Accept: 'application/json' });

	if (options.body !== undefined) {
		headers.set('Content-Type', 'application/json');
	}
	if (method !== 'GET' && method !== 'HEAD' && options.csrf) {
		headers.set('X-CSRF-Token', options.csrf);
	}
	if (method !== 'GET' && method !== 'HEAD') {
		// Name this tab so the account event for the change can skip its echo.
		const tab = tabClientId();
		if (tab) headers.set('X-Music-Client', tab);
	}

	const timeoutMs =
		options.timeoutMs === undefined ? DEFAULT_REQUEST_TIMEOUT_MS : options.timeoutMs;
	const controller = new AbortController();
	let timedOut = false;
	const abortFromCaller = () => controller.abort(options.signal?.reason);
	if (options.signal) {
		if (options.signal.aborted) abortFromCaller();
		else options.signal.addEventListener('abort', abortFromCaller, { once: true });
	}
	const timer =
		timeoutMs !== null && timeoutMs > 0
			? setTimeout(() => {
					timedOut = true;
					controller.abort();
				}, timeoutMs)
			: null;

	try {
		let response: Response;
		try {
			response = await fetcher(`${BASE}${path}`, {
				method,
				headers,
				credentials: 'same-origin',
				body: options.body === undefined ? undefined : JSON.stringify(options.body),
				signal: controller.signal,
				keepalive: options.keepalive ?? false
			});
		} catch (error) {
			if (timedOut) {
				throw new ApiError(0, 'timeout', 'The server took too long to respond.', true);
			}
			if (options.signal?.aborted) {
				if (error instanceof DOMException && error.name === 'AbortError') throw error;
				throw new DOMException('The operation was aborted.', 'AbortError');
			}
			if (error instanceof DOMException && error.name === 'AbortError') throw error;
			throw new ApiError(0, 'network', "Can't reach your server.", true);
		}

		if (!response.ok) {
			let envelope: ErrorEnvelope = {};
			try {
				envelope = (await response.json()) as ErrorEnvelope;
			} catch {
				if (timedOut) {
					throw new ApiError(0, 'timeout', 'The server took too long to respond.', true);
				}
				// A binary error or an empty body still needs a safe client message.
			}
			throw new ApiError(
				response.status,
				envelope.error?.code ?? 'internal',
				envelope.error?.message ?? 'Something went wrong.',
				envelope.error?.retryable ?? response.status >= 500,
				envelope.error?.field,
				retryAfterFrom(response),
				retryAfterFrom(response, MAX_FULL_RETRY_AFTER_MS),
				envelope.error?.reason
			);
		}

		if (response.status === 204) return undefined as T;

		try {
			return (await response.json()) as T;
		} catch {
			if (timedOut) {
				throw new ApiError(0, 'timeout', 'The server took too long to respond.', true);
			}
			throw new ApiError(response.status, 'server_bad_response', 'The server sent an unreadable reply.', true);
		}
	} finally {
		if (timer !== null) clearTimeout(timer);
		options.signal?.removeEventListener('abort', abortFromCaller);
	}
}

export function query(params: Record<string, string | number | boolean | null | undefined>): string {
	const search = new URLSearchParams();
	for (const [key, value] of Object.entries(params)) {
		if (value === undefined || value === null || value === '') continue;
		search.set(key, String(value));
	}
	const encoded = search.toString();
	return encoded ? `?${encoded}` : '';
}
