import { ApiError, request } from '#lib/api/client.ts';
import type { AuthState } from '#lib/api/types.ts';
import {
	guestInviteFromHash,
	guestLinkRoom,
	guestLinkWithoutSecret,
	guestRoomPath,
	roomPosition,
	type PartyGuestEntry,
	type PartyGuestSearchItem,
	type PartyGuestSession,
	type PartyGuestSnapshot
} from '#lib/state/party.ts';
import { detectAudioFormats } from '#lib/audio/formats.ts';
import { PartyAudioUnavailableError } from '#lib/party/audio.ts';
import { attachGuestAudio, type GuestAudioController, type GuestAudioState } from '#lib/party/guest-audio.ts';
import { guestNameProblem, normalizeGuestName } from '#lib/state/guest-name.ts';
import {
	anchorKey,
	keepLiveEntries,
	newEntryIds,
	shouldAcceptSnapshot,
	type AnchorLike
} from '#lib/state/party-snapshot.ts';
import { network } from '#lib/state/network.svelte.ts';
import {
	REFRESH_FLOOR_MS,
	afterStreamError,
	backoffDelay,
	guestEndForReason,
	guestEndFrameReason,
	guestEndReason,
	holdRemaining,
	outageExpired,
	reopenDelay,
	streamStable,
	type GuestEndReason
} from '#lib/state/party-guest-retry.ts';

/**
 * A guest has no Jellyfin session and no library. This store owns the whole
 * guest experience: the one-time invite, the guest session, the room snapshot,
 * its event stream, and — only after the guest taps Listen, and only when the
 * host turned phone listening on — its own audio element. It never touches
 * the member session, the (member) player, or any storage. The invite lives
 * only in this object's memory and is dropped as soon as it is no longer
 * needed.
 */

// Presence changes only move online dots; read the snapshot at most this often.
const PRESENCE_FLOOR_MS = 3000;

export type GuestPhase = 'starting' | 'join' | 'joining' | 'room' | 'end';

export type GuestEnd =
	/** One message for a wrong, expired, rotated or incomplete link: no oracle. */
	| 'invalid'
	/** The link reached this page without its secret (a reload, or a partial copy). */
	| 'reopen'
	| 'private'
	| 'full'
	| 'removed'
	| 'ended'
	| 'idle'
	/** The generic session-ended screen: a restart, or a 401 with no reason. */
	| 'expired'
	| 'left'
	| 'unavailable';

/**
 * The invite handed over by the inline script in app.html, read once. The
 * fallback covers a page that loaded without it: read the fragment, strip it.
 */
function takeInvite(url: URL): string {
	const holder = window as unknown as { __musicGuestInvite?: unknown };
	const stashed = holder.__musicGuestInvite;
	if ('__musicGuestInvite' in holder) delete holder.__musicGuestInvite;
	if (typeof stashed === 'string' && guestInviteFromHash(`#${stashed}`)) return stashed;
	const fromHash = guestInviteFromHash(url.hash);
	if (url.hash) {
		window.history.replaceState(window.history.state, '', guestLinkWithoutSecret(url));
	}
	return fromHash;
}

class PartyGuestStore {
	phase = $state<GuestPhase>('starting');
	end = $state<GuestEnd | null>(null);
	room = $state.raw<PartyGuestSnapshot | null>(null);
	live = $state(false);
	busy = $state(false);
	nameError = $state('');
	formError = $state('');
	/** Join is held back until this time after a 429. */
	retryUntil = $state(0);
	clock = $state(0);
	/** Short confirmation line for a guest write ("Added …", removed, …). */
	notice = $state('');
	/** A guest queue/playback write is in flight. */
	writing = $state(false);
	/**
	 * Entries this guest added in this session. The guest snapshot carries
	 * display strings only (no addedBy), so removability is tracked here:
	 * the ids that appear when this guest's add succeeds.
	 */
	ownEntryIds = $state<string[]>([]);
	/** Search tokens already in the queue (added here, or refused as duplicates). */
	queuedTokens = $state<string[]>([]);
	/**
	 * The revision at which the host last refused an add (membersCanAdd off).
	 * The guest snapshot has no settings object, so a 403 is the signal; the
	 * next room revision clears it and the next attempt re-checks.
	 */
	addBlockedRevision = $state<number | null>(null);
	/** The name this device is remembered by, when the identity cookie is live. */
	identityName = $state<string | null>(null);
	/** Show the name field even though a name is remembered. */
	promptForName = $state(false);
	/**
	 * A signed-in Jellyfin member opened a public link: the member app takes
	 * over in this tab (see +layout.svelte) and PartyRoom consumes the held
	 * invite. Set only by the auth probe in recover().
	 */
	asMember = $state(false);

	roomId: string | null = null;
	private invite = '';
	private csrf = '';
	private playbackAt = 0;
	private stream: EventSource | undefined;
	private generation = 0;
	private announced: number | null = null;
	private refreshing: AbortController | undefined;
	private lastRefresh = 0;
	private refreshTimer: ReturnType<typeof setTimeout> | undefined;
	private reopenTimer: ReturnType<typeof setTimeout> | undefined;
	private attempts = 0;
	/** When the current run of failures began; null while the room is healthy. */
	private outageSince: number | null = null;
	/** When the stream last opened, or 0. */
	private openedAt = 0;
	/** A server-imposed pause (Retry-After) that reopening and reads must respect. */
	private holdUntil = 0;
	private clockTimer: ReturnType<typeof setInterval> | undefined;
	private retryTimer: ReturnType<typeof setTimeout> | undefined;
	private startToken = 0;
	private listening = false;
	/** A voluntary leave is in flight: the stream closes with no end frame. */
	private leaving = false;
	private forgetting = false;
	/**
	 * The member handoff captured at probe time, kept apart from `invite`:
	 * unmount teardown may clear `invite` before PartyRoom reads it, and a
	 * plain field has no teardown-order surprises. Cleared on consume.
	 */
	private memberHandoff: { roomId: string; invite: string } | null = null;

	/** The link still carries a secret that can be used to join. */
	canJoin = $state(false);

	/**
	 * Phone listening, off on every visit until the guest taps Listen. The
	 * <audio> element exists only while this is true (the page renders it
	 * then), so a guest who never opts in has no media element at all.
	 */
	listeningRequested = $state(false);
	guestAudioState = $state<GuestAudioState>('idle');
	private guestController: GuestAudioController | null = null;
	private guestAudioEl: HTMLAudioElement | null = null;
	/** The guest tapped Stop listening: never auto-start again this visit. */
	private listenStoppedByUser = false;
	private pendingEnded: { entryId: string; anchor: string; token: number } | null = null;
	private endedToken = 0;
	private endedTimer: ReturnType<typeof setTimeout> | undefined;
	private endedInFlight = false;
	private endedSentAnchor: string | null = null;

	get currentIndex(): number {
		const room = this.room;
		return room ? room.entries.findIndex((entry) => entry.id === room.playback.entryId) : -1;
	}

	get currentEntry(): PartyGuestEntry | null {
		const room = this.room;
		return room && this.currentIndex >= 0 ? room.entries[this.currentIndex] : null;
	}

	get positionMs(): number {
		const room = this.room;
		if (!room) return 0;
		const elapsed = Math.max(0, this.clock - this.playbackAt);
		return roomPosition(room.playback, elapsed, this.currentEntry?.durationMs);
	}

	get canWrite(): boolean {
		return Boolean(
			this.room && this.csrf && this.phase === 'room' && network.online && !this.writing && !this.busy
		);
	}

	get canControl(): boolean {
		return Boolean(this.room && this.room.permissions?.controlPlayback !== false);
	}

	/** Whether adding may work: room permission plus no fresh host refusal. */
	get canAdd(): boolean {
		if (!this.room) return false;
		if (this.room.permissions?.add === false) return false;
		return this.addBlockedRevision === null || this.room.revision !== this.addBlockedRevision;
	}

	get queueFull(): boolean {
		return Boolean(this.room && this.room.entries.length >= this.room.limits.entries);
	}

	get nextEntry(): PartyGuestEntry | null {
		const room = this.room;
		if (!room || this.currentIndex < 0) return null;
		return room.entries[this.currentIndex + 1] ?? null;
	}

	get previousEntry(): PartyGuestEntry | null {
		const room = this.room;
		if (!room || this.currentIndex <= 0) return null;
		return room.entries[this.currentIndex - 1];
	}

	isOwnEntry(entryId: string): boolean {
		return (
			this.ownEntryIds.includes(entryId) ||
			Boolean(this.room?.entries.find((entry) => entry.id === entryId)?.mine)
		);
	}

	/** Read the link, remove its secret from the address bar, then recover or prompt. */
	start(): void {
		const token = ++this.startToken;
		this.asMember = false;
		this.memberHandoff = null;
		const url = new URL(window.location.href);
		const id = guestLinkRoom(url);
		// Before any await. Whatever happens next the secret is held only here.
		const invite = takeInvite(url);
		this.reset();
		// A remount of the same page keeps the link it already holds.
		const kept = id !== null && id === this.roomId ? this.invite : '';
		this.roomId = id;
		this.setInvite(invite || kept);
		this.attachListeners();
		if (!id) {
			this.finish('invalid');
			return;
		}
		void this.recover(id, token);
	}

	/** Try again after the server could not be reached; the invite is kept. */
	retry(): void {
		const id = this.roomId;
		if (!id || this.phase !== 'end' || this.end !== 'unavailable') return;
		const token = ++this.startToken;
		this.reset();
		void this.recover(id, token);
	}

	dispose(): void {
		this.startToken += 1;
		this.detachListeners();
		this.stopGuestListening();
		this.guestController?.dispose();
		this.guestController = null;
		this.closeStream();
		this.refreshing?.abort();
		clearTimeout(this.refreshTimer);
		clearTimeout(this.retryTimer);
		this.clearEndedHint();
		this.stopClock();
		// When asMember flipped the page to PartyRoom, the held invite is the
		// handoff: PartyRoom consumes it and clears it.
		if (!this.asMember) this.setInvite('');
		this.csrf = '';
	}

	/** The invite held for a member handoff, for this room only. */
	heldInvite(roomId: string): string {
		if (this.memberHandoff && this.memberHandoff.roomId === roomId) {
			return this.memberHandoff.invite;
		}
		return this.asMember && this.roomId === roomId ? this.invite : '';
	}

	consumeInvite(roomId: string): void {
		if (this.memberHandoff?.roomId === roomId) this.memberHandoff = null;
		if (this.roomId === roomId) this.setInvite('');
	}

	/** Drop the member override (sign-out while the member app held a guest link). */
	resetAsMember(): void {
		this.memberHandoff = null;
		this.asMember = false;
	}

	/** “Not you? Change name”: reveal the name field. */
	promptName(): void {
		this.promptForName = true;
		this.nameError = '';
		this.formError = '';
	}

	/**
	 * The guest tapped Listen on this phone. The page mounts the <audio>
	 * element for this, and attachGuestAudio starts the controller inside
	 * the gesture. Nothing plays before this tap.
	 */
	listenOnPhone(): void {
		if (!this.room?.guestAudio.enabled || this.phase !== 'room') return;
		this.listeningRequested = true;
		this.guestController?.listen();
	}

	/** Retry after blocked/error/unavailable, from a fresh tap. */
	retryGuestListening(): void {
		this.listeningRequested = true;
		this.guestController?.listen();
	}

	stopGuestListening(): void {
		this.listenStoppedByUser = true;
		this.listeningRequested = false;
		this.guestController?.stop();
		this.guestAudioState = 'idle';
	}

	/**
	 * Joining a room whose host allows phone listening starts listening on
	 * this device right away. The browser may refuse the ungestured play();
	 * the controller then reports `blocked` and the page offers one tap.
	 */
	private maybeAutoListen(): void {
		if (!this.room?.guestAudio.enabled || this.listenStoppedByUser || this.listeningRequested) return;
		this.listeningRequested = true;
	}

	/**
	 * The page's <audio> element appeared (after the tap) or went away.
	 * The controller is created here so the element's identity and the
	 * store's snapshot updates stay in one place.
	 */
	attachGuestAudio(element: HTMLAudioElement | null): void {
		if (this.guestAudioEl === element) return;
		this.guestController?.dispose();
		this.guestController = null;
		this.guestAudioEl = element;
		if (!element) {
			this.guestAudioState = 'idle';
			return;
		}
		this.guestController = attachGuestAudio(element, {
			roomId: this.roomId ?? '',
			resolve: (entryId, positionMs, signal) => this.resolveGuestAudio(entryId, positionMs, signal),
			onStateChange: (state) => {
				this.guestAudioState = state;
			},
			onEnded: (end) => this.endedHint(end.entryId)
		});
		if (this.room) this.guestController.update(this.room, this.playbackAt);
		if (this.listeningRequested) this.guestController.listen();
	}

	private async resolveGuestAudio(
		entryId: string,
		positionMs: number,
		signal: AbortSignal
	): Promise<import('#lib/state/party.ts').PartyAudioStream> {
		const id = this.roomId;
		if (!id) throw new Error('Guest audio is unavailable.');
		const params = new URLSearchParams();
		params.set('formats', detectAudioFormats().join(','));
		params.set('positionMs', String(Math.max(0, Math.round(positionMs))));
		try {
			return await request(
				`${guestRoomPath(id)}/entries/${encodeURIComponent(entryId)}/audio?${params}`,
				{ signal }
			);
		} catch (cause) {
			// 415 (this device) and 409 (the host turned it off) are both
			// "cannot play here" for the guest; anything else is an error
			// the controller surfaces as a retry.
			if (cause instanceof ApiError && (cause.status === 415 || cause.status === 409)) {
				throw new PartyAudioUnavailableError(
					cause.status === 409 ? 'Phone listening is off for this party.' : cause.message || undefined
				);
			}
			throw cause;
		}
	}

	private setInvite(value: string): void {
		this.invite = value;
		this.canJoin = value !== '';
	}

	private async recover(id: string, token: number): Promise<void> {
		this.phase = 'starting';
		const [member, identity, session] = await Promise.all([
			this.probeMember(),
			this.readIdentity(),
			this.readSession(id)
		]);
		if (token !== this.startToken) return;
		// A signed-in Jellyfin user who opens a public link joins as a member,
		// never as a guest. The invite stays only in this store's memory for
		// the member page's confirm card; nothing is joined silently.
		if (member) {
			this.memberHandoff = { roomId: id, invite: this.invite };
			this.asMember = true;
			return;
		}
		this.identityName = identity;
		if (session.kind === 'ok') {
			this.csrf = session.csrf;
			this.identityName = session.name ?? identity;
			this.accept(session.room);
			this.phase = 'room';
			this.maybeAutoListen();
			this.watch();
			return;
		}
		if (session.kind === 'unavailable') {
			this.finish('unavailable');
		} else if (this.invite) {
			// A landing that presents the link secret must look like every
			// other landing: the session probe's verdict (removed, private,
			// ended, or no seat at all) is never shown here, because a
			// banned, private-room or dead landing would then be
			// distinguishable from a bogus link before any join is tried.
			// The join attempt is authoritative: a barred or dead link
			// answers the generic 404 and lands on the same dead-link
			// screen as a wrong invite, while an unbanned browser simply
			// rejoins. Without the secret, the specific end screens below
			// still tell a formerly seated guest exactly what happened.
			this.phase = 'join';
		} else if (session.kind === 'removed') {
			this.finish('removed');
		} else if (session.kind === 'ended') {
			// This browser's own cookie ended for a known reason (or just
			// stopped being accepted): say exactly that.
			this.finish(guestEndForReason(session.reason));
		} else {
			// No secret and no seat. Nothing here says whether the room exists,
			// so this is a local fact, not an oracle.
			this.finish('reopen');
		}
	}

	/** True only when this browser holds a live Jellyfin (member) session. */
	private async probeMember(): Promise<boolean> {
		try {
			const state = await request<AuthState>('/auth/state');
			return state.authenticated === true;
		} catch {
			// Unreachable or unreadable: the guest routes decide from here.
			return false;
		}
	}

	/** The remembered name for this device, or null when there is none. */
	private async readIdentity(): Promise<string | null> {
		try {
			const identity = await request<{ name: string }>('/party/guest/identity');
			return typeof identity.name === 'string' && identity.name !== '' ? identity.name : null;
		} catch {
			// 404 is the ordinary "no remembered name"; anything else is too.
			return null;
		}
	}

	private async readSession(
		id: string
	): Promise<
		| { kind: 'ok'; csrf: string; name: string | null; room: PartyGuestSnapshot }
		| { kind: 'none' | 'removed' | 'unavailable' }
		| { kind: 'ended'; reason: GuestEndReason | null }
	> {
		let session: { csrfToken: string; name?: string };
		try {
			session = await request<{ csrfToken: string; name?: string }>(
				`${guestRoomPath(id)}/session`
			);
		} catch (cause) {
			if (cause instanceof ApiError) {
				if (cause.code === 'guest_removed') return { kind: 'removed' };
				// A 401 whose reason names this cookie's end is exact; one
				// without a reason is indistinguishable from never having
				// had a seat, so recovering it stays with the caller.
				const reason = guestEndReason(cause.reason);
				if (cause.status === 401 && reason) return { kind: 'ended', reason };
				if (cause.status === 401 || cause.status === 404) return { kind: 'none' };
			}
			return { kind: 'unavailable' };
		}
		try {
			const room = await request<PartyGuestSnapshot>(guestRoomPath(id));
			return { kind: 'ok', csrf: session.csrfToken, name: session.name ?? null, room };
		} catch (cause) {
			if (cause instanceof ApiError) {
				if (cause.code === 'guest_removed') return { kind: 'removed' };
				// The session answered a moment ago, so this seat existed:
				// a 401 here is the session ending, with its reason when
				// the server knows it and the generic one when it does not.
				if (cause.status === 401 || cause.status === 404) {
					return { kind: 'ended', reason: guestEndReason(cause.reason) };
				}
			}
			return { kind: 'unavailable' };
		}
	}

	/**
	 * Join as a guest. With no name, the remembered identity name is used
	 * (one tap); with a name, it becomes the remembered one. The invite is
	 * kept in memory while seated so “Forget me” can return to the landing;
	 * it still never leaves this object's memory except in the join body.
	 */
	async join(rawName?: string): Promise<void> {
		const id = this.roomId;
		if (!id || !this.invite || this.busy || this.phase === 'room') return;
		if (Date.now() < this.retryUntil) return;
		const name = rawName?.trim() ? normalizeGuestName(rawName) : '';
		const problem = name
			? guestNameProblem(name)
			: this.identityName
				? ''
				: 'Enter a name.';
		this.nameError = problem;
		this.formError = '';
		if (problem) return;
		if (!network.online) {
			this.formError = 'You’re offline. Connect to join.';
			return;
		}
		this.busy = true;
		this.phase = 'joining';
		try {
			const joined = await request<{ room: PartyGuestSnapshot; guest: PartyGuestSession }>(
				`${guestRoomPath(id)}/join`,
				{
					method: 'POST',
					body: name ? { invite: this.invite, name } : { invite: this.invite }
				}
			);
			this.csrf = joined.guest.csrfToken;
			this.identityName = joined.guest.name;
			this.promptForName = false;
			this.accept(joined.room);
			this.phase = 'room';
			this.maybeAutoListen();
			this.watch();
		} catch (cause) {
			this.phase = 'join';
			this.failJoin(cause, name === '');
		} finally {
			this.busy = false;
		}
	}

	private failJoin(cause: unknown, usedRememberedName: boolean): void {
		if (!(cause instanceof ApiError)) return;
		if (cause.code === 'invalid_name' || cause.code === 'name_taken') {
			this.nameError = cause.message;
			if (usedRememberedName) {
				// The remembered name no longer works here: ask for a name.
				if (cause.code === 'invalid_name') this.identityName = null;
				this.promptForName = true;
			}
		} else if (cause.status === 404) {
			this.finish('invalid');
		} else if (cause.code === 'room_full') {
			this.finish('full');
		} else if (cause.status === 429) {
			const wait = cause.retryAfterFullMs ?? 30_000;
			this.retryUntil = Date.now() + wait;
			clearTimeout(this.retryTimer);
			this.retryTimer = setTimeout(() => {
				this.retryUntil = 0;
				this.formError = '';
			}, wait);
			this.formError = `Too many tries. Wait ${waitText(wait)} and try again.`;
		} else if (cause.status === 503) {
			this.formError = 'Party is busy right now. Try again in a moment.';
		} else if (cause.status === 0) {
			this.formError = 'Can’t reach the server. Check your connection and try again.';
		} else {
			this.formError = 'Couldn’t join the party. Try again.';
		}
	}

	/** Back to the name field after “room is full”, with the link still usable. */
	tryAgain(): void {
		if (this.phase !== 'end' || this.end !== 'full' || !this.invite) return;
		this.end = null;
		this.formError = '';
		this.phase = 'join';
	}

	async leave(): Promise<boolean> {
		const id = this.roomId;
		if (!id || this.busy) return false;
		this.busy = true;
		this.leaving = true;
		this.formError = '';
		try {
			await request<void>(`${guestRoomPath(id)}/session`, { method: 'DELETE', csrf: this.csrf });
		} catch (cause) {
			// A session that is already gone is as good as left.
			if (!(cause instanceof ApiError && (cause.status === 401 || cause.status === 404))) {
				this.leaving = false;
				this.formError = 'Couldn’t leave the party. Try again.';
				return false;
			}
		} finally {
			this.busy = false;
		}
		this.finish('left');
		return true;
	}

	/** Change the remembered name; it follows this identity's seats. */
	async changeName(rawName: string): Promise<boolean> {
		if (this.busy) return false;
		const problem = guestNameProblem(rawName);
		this.nameError = problem;
		this.formError = '';
		if (problem) return false;
		if (!network.online) {
			this.formError = 'You’re offline. Connect to change your name.';
			return false;
		}
		this.busy = true;
		try {
			const changed = await request<{ name: string }>('/party/guest/identity', {
				method: 'PUT',
				body: { name: normalizeGuestName(rawName) }
			});
			this.identityName = changed.name;
			this.promptForName = false;
			this.nameError = '';
			if (this.room) {
				const you = this.room.you;
				this.room = {
					...this.room,
					members: this.room.members.map((member) =>
						member.id === you ? { ...member, name: changed.name } : member
					)
				};
			}
			return true;
		} catch (cause) {
			if (cause instanceof ApiError && (cause.code === 'invalid_name' || cause.code === 'name_taken')) {
				this.nameError = cause.message;
			} else if (cause instanceof ApiError && cause.status === 404) {
				this.identityName = null;
				this.promptForName = true;
				this.formError = 'This device is no longer remembered. Enter your name again.';
			} else if (cause instanceof ApiError && cause.status === 429) {
				this.formError = 'Too many tries. Wait a moment and try again.';
			} else {
				this.formError = 'Couldn’t change your name. Try again.';
			}
			return false;
		} finally {
			this.busy = false;
		}
	}

	/**
	 * Forget this device: the identity is deleted, its seats close, and the
	 * landing comes back (the invite is still held in memory for it).
	 */
	async forgetMe(): Promise<boolean> {
		if (this.busy || this.forgetting) return false;
		this.forgetting = true;
		this.busy = true;
		this.formError = '';
		try {
			await request<void>('/party/guest/identity', { method: 'DELETE' });
		} catch (cause) {
			this.forgetting = false;
			this.busy = false;
			if (!(cause instanceof ApiError && cause.status === 0)) {
				this.formError = 'Couldn’t forget this device. Try again.';
				return false;
			}
			// Offline: the server still holds the identity; stay seated.
			this.formError = 'You’re offline. Connect to forget this device.';
			return false;
		}
		this.forgetting = false;
		this.busy = false;
		this.stopGuestListening();
		this.closeStream();
		this.refreshing?.abort();
		clearTimeout(this.refreshTimer);
		this.refreshTimer = undefined;
		this.room = null;
		this.live = false;
		this.csrf = '';
		this.identityName = null;
		this.promptForName = false;
		this.nameError = '';
		this.formError = '';
		this.stopClock();
		if (this.invite) {
			this.end = null;
			this.phase = 'join';
		} else {
			this.finish('reopen');
		}
		return true;
	}


	// ---- Jam writes (guest twin of the member routes) -----------------------

	/** Search the host's library through the guest route. Tokens stay opaque. */
	async searchSongs(term: string): Promise<PartyGuestSearchItem[]> {
		const id = this.roomId;
		const q = term.trim();
		if (!id || q.length < 2) return [];
		const params = new URLSearchParams({ q, limit: '20' });
		const found = await request<{ items: PartyGuestSearchItem[] }>(
			`${guestRoomPath(id)}/search?${params}`
		);
		return found.items ?? [];
	}

	async addSong(token: string, title: string): Promise<boolean> {
		const room = this.room;
		const id = this.roomId;
		if (!room || !id || !this.canWrite || !this.canAdd || this.queueFull) return false;
		const before = room.entries.map((entry) => entry.id);
		this.writing = true;
		this.notice = '';
		try {
			const snapshot = await request<PartyGuestSnapshot>(`${guestRoomPath(id)}/queue`, {
				method: 'POST',
				body: { token, revision: room.revision },
				csrf: this.csrf
			});
			const added = newEntryIds(before, snapshot.entries.map((entry) => entry.id));
			if (added.length) this.ownEntryIds = [...this.ownEntryIds, ...added];
			if (!this.queuedTokens.includes(token)) this.queuedTokens = [...this.queuedTokens, token];
			this.accept(snapshot);
			this.notice = `Added ${title}.`;
			return true;
		} catch (cause) {
			if (cause instanceof ApiError && cause.code === 'already_queued') {
				if (!this.queuedTokens.includes(token)) this.queuedTokens = [...this.queuedTokens, token];
				this.notice = 'That song is already in the queue.';
				void this.refresh();
			} else if (cause instanceof ApiError && cause.status === 403) {
				this.addBlockedRevision = this.room?.revision ?? null;
				this.notice = cause.message;
			} else if (cause instanceof ApiError && cause.status === 401) {
				this.handleLoss(cause);
			} else if (cause instanceof ApiError && cause.status === 409) {
				this.notice = 'The party changed. Try again.';
				void this.refresh();
			} else if (cause instanceof ApiError && cause.status === 429) {
				this.notice = 'Too many tries. Wait a moment and try again.';
			} else {
				this.notice = 'Couldn’t add that song. Try again.';
				void this.refresh();
			}
			return false;
		} finally {
			this.writing = false;
		}
	}

	async removeOwnEntry(entryId: string, title: string): Promise<void> {
		const room = this.room;
		const id = this.roomId;
		if (!room || !id || !this.canWrite) return;
		this.writing = true;
		this.notice = '';
		try {
			const snapshot = await request<PartyGuestSnapshot>(
				`${guestRoomPath(id)}/queue/${encodeURIComponent(entryId)}`,
				{ method: 'DELETE', body: { revision: room.revision }, csrf: this.csrf }
			);
			this.ownEntryIds = this.ownEntryIds.filter((own) => own !== entryId);
			this.accept(snapshot);
			this.notice = `Removed ${title}.`;
		} catch (cause) {
			if (cause instanceof ApiError && cause.status === 401) this.handleLoss(cause);
			else if (cause instanceof ApiError && cause.status === 403) {
				this.notice = cause.message;
				void this.refresh();
			} else if (cause instanceof ApiError && cause.status === 409) {
				this.notice = 'The party changed. Try again.';
				void this.refresh();
			} else {
				this.notice = 'Couldn’t remove that song. Try again.';
				void this.refresh();
			}
		} finally {
			this.writing = false;
		}
	}

	async updatePlayback(
		entryId: string | null,
		playing: boolean,
		positionMs: number,
		options: { ended?: boolean; quiet?: boolean } = {}
	): Promise<void> {
		const room = this.room;
		const id = this.roomId;
		if (!room || room.source === 'radio' || !id || !this.csrf || this.writing || this.busy) return;
		if (!this.canControl) {
			if (!options.quiet) this.notice = 'Only the host controls playback.';
			return;
		}
		this.writing = true;
		try {
			const body: Record<string, unknown> = {
				entryId,
				playing,
				positionMs,
				revision: room.revision,
				audioFormats: detectAudioFormats()
			};
			if (options.ended) body.ended = true;
			const snapshot = await request<PartyGuestSnapshot>(`${guestRoomPath(id)}/playback`, {
				method: 'PUT',
				body,
				csrf: this.csrf
			});
			this.accept(snapshot);
		} catch (cause) {
			if (cause instanceof ApiError && cause.status === 409) {
				// Stale anchor: refresh quietly and let the room's own state win.
				void this.refresh();
			} else if (cause instanceof ApiError && cause.status === 401) {
				this.handleLoss(cause);
			} else if (!options.quiet) {
				this.notice =
					cause instanceof ApiError ? cause.message : 'Couldn’t change playback. Try again.';
				void this.refresh();
			}
		} finally {
			this.writing = false;
		}
	}

	async togglePlayback(): Promise<void> {
		const room = this.room;
		if (!room?.playback.entryId) return;
		await this.updatePlayback(room.playback.entryId, !room.playback.playing, this.positionMs);
	}

	async next(): Promise<void> {
		const next = this.nextEntry;
		if (!next || !this.room) return;
		await this.updatePlayback(next.id, this.room.playback.playing, 0);
	}

	async previous(): Promise<void> {
		const room = this.room;
		if (!room) return;
		if (this.positionMs > 3000 || !this.previousEntry) {
			if (room.playback.entryId) {
				await this.updatePlayback(room.playback.entryId, room.playback.playing, 0);
			}
			return;
		}
		await this.updatePlayback(this.previousEntry.id, room.playback.playing, 0);
	}

	async selectEntry(entryId: string): Promise<void> {
		await this.updatePlayback(entryId, true, 0);
	}

	/**
	 * The local stream ended the current entry: offer the server one
	 * `ended` hint per anchor. The server's timer advances the room anyway;
	 * a refused hint (409) just refreshes.
	 */
	private endedHint(entryId: string): void {
		const room = this.room;
		if (!room || room.playback.entryId !== entryId || !room.playback.playing) return;
		// A guest without playback permission must not send an ended hint:
		// the server refuses it and still advances the room on its own clock.
		if (!this.canControl) return;
		const anchor = anchorKey(room.playback as AnchorLike);
		if (this.endedSentAnchor === anchor) return;
		const token = ++this.endedToken;
		this.pendingEnded = { entryId, anchor, token };
		clearTimeout(this.endedTimer);
		void this.flushEndedHint();
	}

	private async flushEndedHint(): Promise<void> {
		const pending = this.pendingEnded;
		const room = this.room;
		const id = this.roomId;
		if (!pending || !room || !id) return;
		if (
			room.playback.entryId !== pending.entryId ||
			!room.playback.playing ||
			anchorKey(room.playback as AnchorLike) !== pending.anchor ||
			this.endedSentAnchor === pending.anchor
		) {
			if (this.pendingEnded?.token === pending.token) this.pendingEnded = null;
			return;
		}
		if (!this.canControl) {
			if (this.pendingEnded?.token === pending.token) this.pendingEnded = null;
			clearTimeout(this.endedTimer);
			this.endedTimer = undefined;
			return;
		}
		if (this.endedInFlight || this.writing || this.busy || !network.online) {
			this.scheduleEndedHint(pending);
			return;
		}
		this.endedInFlight = true;
		clearTimeout(this.endedTimer);
		try {
			const snapshot = await request<PartyGuestSnapshot>(`${guestRoomPath(id)}/playback`, {
				method: 'PUT',
				body: {
					entryId: pending.entryId,
					playing: true,
					positionMs: 0,
					revision: room.revision,
					audioFormats: detectAudioFormats(),
					ended: true
				},
				csrf: this.csrf
			});
			if (this.pendingEnded?.token !== pending.token) return;
			this.endedSentAnchor = pending.anchor;
			this.pendingEnded = null;
			this.accept(snapshot);
		} catch (cause) {
			if (this.pendingEnded?.token !== pending.token) return;
			if (cause instanceof ApiError && cause.status === 401) {
				this.pendingEnded = null;
				this.handleLoss(cause);
				return;
			}
			if (cause instanceof ApiError && cause.status === 409) {
				this.pendingEnded = null;
				void this.refresh();
				return;
			}
			this.scheduleEndedHint(pending);
		} finally {
			this.endedInFlight = false;
		}
	}

	private scheduleEndedHint(pending: { entryId: string; anchor: string; token: number }): void {
		if (this.pendingEnded?.token !== pending.token || this.endedTimer) return;
		this.endedTimer = setTimeout(() => {
			this.endedTimer = undefined;
			if (this.pendingEnded?.token === pending.token) void this.flushEndedHint();
		}, 1500);
	}

	private clearEndedHint(): void {
		this.pendingEnded = null;
		clearTimeout(this.endedTimer);
		this.endedTimer = undefined;
	}

	private accept(snapshot: PartyGuestSnapshot): void {
		if (this.room && this.room.id !== snapshot.id) return;
		if (!shouldAcceptSnapshot(this.room?.revision ?? null, snapshot.revision)) return;
		// A guest snapshot is public by construction; anything else means the
		// host made the room private and this seat is over.
		if (snapshot.visibility !== 'public') {
			this.finish('private');
			return;
		}
		this.room = snapshot;
		this.ownEntryIds = keepLiveEntries(this.ownEntryIds, snapshot.entries.map((entry) => entry.id));
		this.playbackAt = performance.now();
		this.clock = performance.now();
		this.syncClock();
		if (snapshot.permissions?.controlPlayback === false) {
			// A permission change can arrive between a track ending and the
			// hint going out; drop it before the next write would be refused.
			this.clearEndedHint();
		}
		if (snapshot.source === 'radio') {
			this.clearEndedHint();
			const stoppedByUser = this.listenStoppedByUser;
			if (this.listeningRequested) this.stopGuestListening();
			this.listenStoppedByUser = stoppedByUser;
			return;
		}
		// Phone listening follows the pushed snapshot: the host turning it
		// off (or the room leaving public) stops the element at once, and a
		// later turn back on may auto-start again (that stop was the host's,
		// not the guest's own choice).
		if (this.listeningRequested && !snapshot.guestAudio.enabled) {
			this.stopGuestListening();
			this.listenStoppedByUser = false;
		} else if (!snapshot.guestAudio.enabled) {
			this.listenStoppedByUser = false;
		} else {
			this.guestController?.update(snapshot, this.playbackAt);
			// Listening on this device is the default in a guest-audio room:
			// joining, recovering, or the host turning it on starts it here.
			this.maybeAutoListen();
		}
	}

	private finish(end: GuestEnd): void {
		this.stopGuestListening();
		this.closeStream();
		this.refreshing?.abort();
		clearTimeout(this.refreshTimer);
		this.refreshTimer = undefined;
		this.room = null;
		this.live = false;
		this.csrf = '';
		this.end = end;
		this.phase = 'end';
		// A full room or a flaky network may be retried with the same link.
		if (end !== 'full' && end !== 'unavailable') this.setInvite('');
		this.syncClock();
	}

	// ---- Live updates ------------------------------------------------------

	private watch(): void {
		this.closeStream();
		const id = this.roomId;
		if (!id) return;
		const generation = ++this.generation;
		this.announced = null;
		this.live = false;
		const stream = new EventSource(`/api/v1${guestRoomPath(id)}/events`);
		this.stream = stream;
		stream.addEventListener('open', () => {
			if (generation !== this.generation) return;
			// Not a recovery yet: a server that accepts and closes opens too.
			this.openedAt = Date.now();
		});
		stream.addEventListener('revision', (event: MessageEvent<string>) => {
			if (generation !== this.generation) return;
			const data = event.data.trim();
			const revision = Number(data);
			if (!/^(0|[1-9]\d*)$/.test(data) || !Number.isSafeInteger(revision)) return;
			if (this.announced !== null && revision <= this.announced) return;
			this.announced = revision;
			void this.refresh();
		});
		// Presence is not room content: it never moves the revision. At most one
		// snapshot read per few seconds keeps the online dots fresh.
		stream.addEventListener('presence', (event: MessageEvent<string>) => {
			if (generation !== this.generation) return;
			if (!/^(0|[1-9]\d*)$/.test(event.data.trim())) return;
			this.schedulePresenceRefresh();
		});
		// The server's last frame before it closes a guest stream for its own
		// reasons. Terminal, exactly as named; a voluntary leave, forget or
		// replacement closes the stream with no frame at all.
		stream.addEventListener('end', (event: MessageEvent<string>) => {
			if (generation !== this.generation || this.forgetting || this.leaving) return;
			this.finish(guestEndForReason(guestEndFrameReason(event.data)));
		});
		stream.addEventListener('error', () => {
			if (generation !== this.generation || this.forgetting || this.leaving) return;
			this.live = false;
			this.announced = null;
			const next = afterStreamError(
				{ since: this.outageSince, attempts: this.attempts, openedAt: this.openedAt },
				Date.now()
			);
			this.outageSince = next.since;
			this.attempts = next.attempts;
			this.openedAt = 0;
			this.syncClock();
			if (this.giveUp()) return;
			// A closed stream never retries on its own (a 401 or 404 ends it);
			// one that is still connecting does. Either way, ask the session.
			this.scheduleRefresh();
			if (stream.readyState === EventSource.CLOSED) this.scheduleReopen();
		});
	}

	private closeStream(): void {
		this.generation += 1;
		this.stream?.close();
		this.stream = undefined;
		clearTimeout(this.reopenTimer);
		this.reopenTimer = undefined;
	}

	private scheduleReopen(): void {
		if (this.reopenTimer || this.phase !== 'room') return;
		const delay = reopenDelay(this.attempts, this.holdUntil, Date.now());
		this.attempts += 1;
		this.reopenTimer = setTimeout(() => {
			this.reopenTimer = undefined;
			if (this.phase !== 'room' || !network.online) return;
			// A refused read may have set a longer pause while this timer ran.
			const left = holdRemaining(this.holdUntil, Date.now());
			if (left > 0) {
				this.reopenTimer = setTimeout(() => {
					this.reopenTimer = undefined;
					if (this.phase === 'room' && network.online) this.watch();
				}, left);
				return;
			}
			this.watch();
		}, delay);
	}

	/** Stop retrying after a long outage and let the guest decide. */
	private giveUp(): boolean {
		if (!outageExpired(this.outageSince, Date.now())) return false;
		this.finish('unavailable');
		return true;
	}

	private schedulePresenceRefresh(): void {
		if (this.refreshTimer || this.phase !== 'room') return;
		const wait = Math.max(0, this.lastRefresh + PRESENCE_FLOOR_MS - Date.now());
		this.refreshTimer = setTimeout(() => {
			this.refreshTimer = undefined;
			void this.refresh();
		}, wait);
	}

	/** Snapshot reads are rate limited, so bursts of wake-ups collapse. */
	private scheduleRefresh(): void {
		if (this.refreshTimer || this.phase !== 'room') return;
		const wait = Math.max(0, this.lastRefresh + REFRESH_FLOOR_MS - Date.now());
		this.refreshTimer = setTimeout(() => {
			this.refreshTimer = undefined;
			void this.refresh();
		}, wait);
	}

	async refresh(): Promise<void> {
		const id = this.roomId;
		if (!id || this.phase !== 'room') return;
		this.refreshing?.abort();
		const controller = new AbortController();
		this.refreshing = controller;
		this.lastRefresh = Date.now();
		try {
			const snapshot = await request<PartyGuestSnapshot>(guestRoomPath(id), {
				signal: controller.signal
			});
			if (controller.signal.aborted || this.phase !== 'room') return;
			this.accept(snapshot);
			this.live = this.announced === null || snapshot.revision >= this.announced;
			// A read that works while the stream has been healthy for a while
			// ends the outage. A flapping stream does not.
			if (this.live && streamStable(this.openedAt, Date.now())) this.outageSince = null;
			this.syncClock();
		} catch (cause) {
			if (controller.signal.aborted || this.phase !== 'room') return;
			this.live = false;
			this.syncClock();
			this.handleLoss(cause);
		}
	}

	private handleLoss(cause: unknown): void {
		if (this.forgetting || this.leaving) return;
		if (!(cause instanceof ApiError)) return;
		if (cause.code === 'guest_removed') {
			this.finish('removed');
			return;
		}
		if (cause.status === 401) {
			// Terminal. The server names the reason on this cookie's own 401
			// (private switch, room ended, idle, removed); a 401 with no
			// reason is an unknown or expired-ring cookie — a restart is
			// the ordinary way to get one — and reads as the session ending.
			this.finish(guestEndForReason(guestEndReason(cause.reason)));
			return;
		}
		// A 404 stays the generic dead link: it says nothing about which
		// dead it was. A 410 is a room that is gone.
		if (cause.status === 404) this.finish('invalid');
		else if (cause.status === 410) this.finish('ended');
		else {
			// The room may be fine and the network not. Keep trying, slowly, for
			// a bounded time, then say so instead of retrying for ever.
			this.outageSince ??= Date.now();
			if (this.giveUp()) return;
			if (cause.status === 429) {
				const wait = cause.retryAfterFullMs ?? 10_000;
				this.holdUntil = Math.max(this.holdUntil, Date.now() + wait);
				this.refreshLater(wait);
			} else {
				const delay = backoffDelay(this.attempts);
				this.attempts += 1;
				this.refreshLater(delay);
			}
		}
	}

	private refreshLater(delay: number): void {
		clearTimeout(this.refreshTimer);
		this.refreshTimer = setTimeout(() => {
			this.refreshTimer = undefined;
			void this.refresh();
		}, delay);
	}

	// ---- Local clock for the progress line ---------------------------------

	private syncClock(): void {
		const running = Boolean(this.room?.playback.playing && this.live);
		if (running && !this.clockTimer) {
			this.clock = performance.now();
			this.clockTimer = setInterval(() => {
				this.clock = performance.now();
			}, 1000);
		} else if (!running && this.clockTimer) {
			this.stopClock();
		}
	}

	private stopClock(): void {
		clearInterval(this.clockTimer);
		this.clockTimer = undefined;
	}

	// ---- Wake-ups ------------------------------------------------------------

	private onVisible = (): void => {
		if (document.visibilityState !== 'visible' || this.phase !== 'room') return;
		// Coming back to the tab is not a reason to read twice in a row, or to
		// reconnect faster than the backoff allows.
		this.scheduleRefresh();
		if (!this.stream || this.stream.readyState === EventSource.CLOSED) this.scheduleReopen();
	};

	private onOffline = (): void => {
		// Phone listening stops cleanly offline; coming back online does
		// not restart it (autoplay rules and the guest's own choice).
		this.stopGuestListening();
	};

	private onOnline = (): void => {
		if (this.phase !== 'room') return;
		// The network is back: that is news, so the clock and backoff start over.
		this.outageSince = null;
		this.attempts = 0;
		this.holdUntil = 0;
		this.scheduleRefresh();
		this.watch();
	};

	/**
	 * A guest link opened again in this tab (pasted into the bar, or tapped in a
	 * chat) differs from the current address only by its fragment, so the page
	 * does not reload and app.html does not run again. Read the secret here,
	 * take it out of the bar, and start over unless the guest is already in.
	 */
	private onHash = (): void => {
		const url = new URL(window.location.href);
		if (!guestInviteFromHash(url.hash)) return; // the skip link, or noise
		if (this.phase === 'room' || this.phase === 'joining' || this.busy) {
			window.history.replaceState(window.history.state, '', guestLinkWithoutSecret(url));
			return;
		}
		this.start();
	};

	private attachListeners(): void {
		if (this.listening) return;
		this.listening = true;
		document.addEventListener('visibilitychange', this.onVisible);
		window.addEventListener('online', this.onOnline);
		window.addEventListener('offline', this.onOffline);
		window.addEventListener('hashchange', this.onHash);
	}

	private detachListeners(): void {
		if (!this.listening) return;
		this.listening = false;
		document.removeEventListener('visibilitychange', this.onVisible);
		window.removeEventListener('online', this.onOnline);
		window.removeEventListener('offline', this.onOffline);
		window.removeEventListener('hashchange', this.onHash);
	}

	private reset(): void {
		this.stopGuestListening();
		this.closeStream();
		this.refreshing?.abort();
		clearTimeout(this.refreshTimer);
		this.refreshTimer = undefined;
		clearTimeout(this.retryTimer);
		this.room = null;
		this.live = false;
		this.busy = false;
		this.end = null;
		this.nameError = '';
		this.formError = '';
		this.retryUntil = 0;
		this.csrf = '';
		this.identityName = null;
		this.promptForName = false;
		this.forgetting = false;
		this.leaving = false;
		this.notice = '';
		this.writing = false;
		this.ownEntryIds = [];
		this.queuedTokens = [];
		this.addBlockedRevision = null;
		this.listenStoppedByUser = false;
		this.endedSentAnchor = null;
		this.clearEndedHint();
		this.attempts = 0;
		this.outageSince = null;
		this.openedAt = 0;
		this.holdUntil = 0;
		this.stopClock();
	}
}

function waitText(ms: number): string {
	const seconds = Math.max(1, Math.ceil(ms / 1000));
	if (seconds < 60) return `${seconds} ${seconds === 1 ? 'second' : 'seconds'}`;
	const minutes = Math.ceil(seconds / 60);
	return `${minutes} ${minutes === 1 ? 'minute' : 'minutes'}`;
}

export const partyGuest = new PartyGuestStore();
