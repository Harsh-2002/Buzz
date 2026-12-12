/**
 * How a guest page retries when the room cannot be reached. Pure, so the
 * policy is tested without a browser.
 */

// A refused connect (429, 503) closes an EventSource for good, so the store
// reopens it itself and slows down the more often it fails.
export const BACKOFF_MS = [1000, 2000, 4000, 8000, 15000, 30000, 60000];

/** After this long without a healthy stream the page stops and offers Retry. */
export const OUTAGE_LIMIT_MS = 10 * 60_000;

/** A stream that stayed open this long counts as healthy when it later drops. */
export const STABLE_STREAM_MS = 30_000;

/** Never read the snapshot more often than this, however many wake-ups arrive. */
export const REFRESH_FLOOR_MS = 1500;

/**
 * Why a guest session ended, as the server sends it: in the final `end`
 * frame of the event stream and in `error.reason` on the 401s that follow.
 * A voluntary leave, forget or replacement sends neither.
 */
export type GuestEndReason = 'private' | 'ended' | 'idle' | 'removed' | 'restart_or_unknown';

/** The end screen a reason lands on; `expired` is the generic session-ended one. */
export type GuestEndKind = 'private' | 'ended' | 'idle' | 'removed' | 'expired';

const GUEST_END_REASONS: readonly GuestEndReason[] = [
	'private',
	'ended',
	'idle',
	'removed',
	'restart_or_unknown'
];

/** The reason in a value the server sent, or null when it is not one of them. */
export function guestEndReason(value: unknown): GuestEndReason | null {
	return typeof value === 'string' && (GUEST_END_REASONS as readonly string[]).includes(value)
		? (value as GuestEndReason)
		: null;
}

/** The reason in an `end` frame's data (`{"reason":"…"}`), or null when unreadable. */
export function guestEndFrameReason(data: string): GuestEndReason | null {
	try {
		const parsed = JSON.parse(data) as { reason?: unknown } | null;
		return guestEndReason(parsed?.reason);
	} catch {
		return null;
	}
}

/**
 * The end screen for a reason. A restart, an unreadable frame and a 401
 * with no reason at all (an unknown or expired-ring cookie) all land on
 * the generic session-ended screen.
 */
export function guestEndForReason(reason: GuestEndReason | null | undefined): GuestEndKind {
	switch (reason) {
		case 'private':
			return 'private';
		case 'ended':
			return 'ended';
		case 'idle':
			return 'idle';
		case 'removed':
			return 'removed';
		default:
			return 'expired';
	}
}

export function backoffDelay(attempts: number): number {
	return BACKOFF_MS[Math.max(0, Math.min(attempts, BACKOFF_MS.length - 1))];
}

/**
 * Wait for the longer of the backoff step and any `Retry-After` the server
 * sent. An EventSource cannot read headers, so the hold comes from the last
 * refused snapshot read.
 */
export function reopenDelay(attempts: number, holdUntil: number, now: number): number {
	return Math.max(backoffDelay(attempts), Math.ceil(holdUntil - now), 0);
}

/** The time left on a server-imposed hold, or 0. */
export function holdRemaining(holdUntil: number, now: number): number {
	return Math.max(0, Math.ceil(holdUntil - now));
}

export function outageExpired(since: number | null, now: number, limit = OUTAGE_LIMIT_MS): boolean {
	return since !== null && now - since >= limit;
}

/** The stream opened and has stayed open long enough to trust. */
export function streamStable(openedAt: number, now: number): boolean {
	return openedAt > 0 && now - openedAt >= STABLE_STREAM_MS;
}

/**
 * Where an outage stands after a stream error: a stream that was healthy for a
 * while starts a fresh outage and resets the backoff; one that opened and
 * dropped at once (a server that accepts and then closes) keeps the clock and
 * the backoff running, so flapping cannot hold the page open for ever.
 */
export function afterStreamError(
	state: { since: number | null; attempts: number; openedAt: number },
	now: number
): { since: number | null; attempts: number } {
	if (streamStable(state.openedAt, now)) return { since: now, attempts: 0 };
	return { since: state.since ?? now, attempts: state.attempts };
}
