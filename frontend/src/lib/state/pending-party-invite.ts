import { partyDestination, partyLink } from './party.ts';

// Match the Quick Connect sign-in window. The room can expire sooner.
const RESUME_WINDOW_MS = 10 * 60 * 1000;
let pending: { id: string; invite: string; expiresAt: number } | undefined;
let expiryTimer: ReturnType<typeof setTimeout> | undefined;

export function rememberPartyInvite(url: URL): void {
	clearPartyInvite();
	if (url.origin !== window.location.origin || url.searchParams.getAll('room').length !== 1) return;
	const destination = partyDestination(url);
	if (!destination || !/^[A-Za-z0-9_-]{1,128}$/.test(destination.invite)) return;

	// Both routes run in this document. Keep the secret out of browser storage.
	pending = { ...destination, expiresAt: Date.now() + RESUME_WINDOW_MS };
	expiryTimer = setTimeout(clearPartyInvite, RESUME_WINDOW_MS);
}

export function takePartyInvite(): URL | null {
	const destination = pending;
	clearPartyInvite();
	if (!destination || Date.now() >= destination.expiresAt) return null;
	return partyLink(window.location.origin, destination.id, destination.invite);
}

export function clearPartyInvite(): void {
	pending = undefined;
	clearTimeout(expiryTimer);
	expiryTimer = undefined;
}
