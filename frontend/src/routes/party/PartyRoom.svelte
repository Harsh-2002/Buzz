<script lang="ts">
	import { afterNavigate, goto } from '$app/navigation';
	import { onMount, tick } from 'svelte';
	import { ApiError, query, request } from '#lib/api/client.ts';
	import type { SearchResponse, Track } from '#lib/api/types.ts';
	import { albumArtUrl } from '#lib/art/url.ts';
	import Artwork from '#lib/components/Artwork.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import Switch from '#lib/components/Switch.svelte';
	import { formatCount, formatDuration, formatTotalDuration } from '#lib/format.ts';
	import {
		isPublicRoom,
		partyDestination,
		partyLink,
		type PartyEntry
	} from '#lib/state/party.ts';
	import { isolateName } from '#lib/state/guest-name.ts';
	import { partyGuest } from '#lib/state/party-guest.svelte.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import QrCode from '#lib/components/QrCode.svelte';
	import PartyGuestPanel from './PartyGuestPanel.svelte';
	import PartyJoinedList from './PartyJoinedList.svelte';
	import PartyTransport from './PartyTransport.svelte';
	import { radio } from '#lib/radio/index.ts';

	type Destination = { id: string; invite: string };
	type Screen = 'lobby' | 'invite' | 'opening' | 'room' | 'lost' | 'dead';

	let target = $state<Destination | null>(null);
	let failedId = $state<string | null>(null);
	let joinDead = $state(false);
	let deadInvite = $state('');
	let inviteError = $state('');
	let badLink = $state(false);
	let joinBusy = $state(false);
	let roomNameInput = $state('');
	/** Set when this tab just created the room: its Invite sheet opens once. */
	let inviteAfterCreate = $state(false);
	let linkInput = $state('');
	let localNotice = $state('');
	let localError = $state('');
	let shareField = $state<HTMLInputElement>();
	let showShareLink = $state(false);
	let showRoomQr = $state(false);
	let canShare = $state(false);
	let confirmRotate = $state(false);
	let confirmEnd = $state(false);
	let leaving = $state(false);
	let confirmLeave = $state(false);
	let confirmRemove = $state<string | null>(null);
	let inviteOpen = $state(false);
	let settingsOpen = $state(false);
	let inviteDialog = $state<HTMLDialogElement>();
	let settingsDialog = $state<HTMLDialogElement>();
	let inviteTitleEl = $state<HTMLHeadingElement>();
	let settingsTitleEl = $state<HTMLHeadingElement>();
	let addOpen = $state(false);
	let seekOpen = $state(false);
	let moreFor = $state<string | null>(null);
	let renaming = $state(false);
	let nameDraft = $state('');
	let renameError = $state('');
	let seekAt = $state<number | null>(null);
	let searchValue = $state('');
	let searchResults = $state.raw<Track[]>([]);
	let searchStatus = $state('');
	let searching = $state(false);
	let searchRequest: AbortController | undefined;
	let destinationRequest: AbortController | undefined;
	let searchTimer: ReturnType<typeof setTimeout> | undefined;
	let storeNoticeTimer: ReturnType<typeof setTimeout> | undefined;
	let localNoticeTimer: ReturnType<typeof setTimeout> | undefined;
	let staleTimer: ReturnType<typeof setTimeout> | undefined;
	let staleVisible = $state(false);
	let announcement = $state('');
	let pendingInvite = $state<Destination | null>(null);
	let joiningOther = $state(false);
	let focusReturn: string | null = null;
	let screenFocused = false;

	let room = $derived(partySession.room);
	let radioSelected = $derived(room?.source === 'radio');
	let radioTrack = $derived(radio.listeningSlot?.track);
	let radioNeedsPlay = $derived(
		['paused', 'blocked', 'error', 'unsupported', 'idle'].includes(radio.player.status)
	);
	let radioNeedsRetry = $derived(
		radio.gated || radio.isConnectionWarning || radio.connection === 'error' || radio.connection === 'unavailable'
	);
	/** Songs that are the current one or still waiting. A song is not queued
	 * twice; one the room has moved past can be queued again (the server
	 * enforces the same rule). */
	let queuedTrackIds = $derived.by(() => {
		const entries = room?.entries ?? [];
		const at = Math.max(
			0,
			entries.findIndex((entry) => entry.id === room?.playback.entryId)
		);
		return new Set(entries.slice(at).flatMap((entry) => (entry.track ? [entry.track.id] : [])));
	});
	let online = $derived(network.online && !session.offline);
	let host = $derived(Boolean(room?.host));
	let publicRoom = $derived(isPublicRoom(room));
	let caps = $derived(partySession.capabilities);
	let currentIndex = $derived(room?.entries.findIndex((entry) => entry.id === room?.playback.entryId) ?? -1);
	let currentEntry = $derived(room && currentIndex >= 0 ? room.entries[currentIndex] : null);
	let currentTrack = $derived(currentEntry?.track ?? null);
	let nextEntry = $derived(
		room && currentIndex >= 0
			? (room.entries.slice(currentIndex + 1).find((entry) => entry.track) ?? null)
			: null
	);
	let duration = $derived(currentTrack?.durationMs ?? 0);
	let position = $derived(partySession.positionMs);
	let seekValue = $derived(seekAt ?? position);
	let seekProgress = $derived(duration > 0 ? Math.min(100, (seekValue / duration) * 100) : 0);
	let queueDuration = $derived(room?.entries.reduce((sum, entry) => sum + (entry.track?.durationMs ?? 0), 0) ?? 0);
	let shareUrl = $derived(
		room && partySession.invite ? partyLink(window.location.origin, room.id, partySession.invite).href : ''
	);
	let screen = $derived(screenFor());
	let audioStatus = $derived(audioStatusText());
	let reconnecting = $derived(Boolean(room && online && !partySession.live && staleVisible));
	let canListen = $derived(Boolean(currentTrack && online && session.signedIn));
	let playlistEmpty = $derived(!room || room.entries.length === 0);
	let lostTitle = $derived(lostTitleText());
	let actionBusy = $derived(partySession.busy || joinBusy || leaving);
	let listeningCount = $derived(room?.members.filter((member) => member.online).length ?? 0);
	function screenFor(): Screen {
		if (room) return 'room';
		if (joinDead) return 'dead';
		if (partySession.phase === 'opening' || partySession.phase === 'joining') return 'opening';
		// A fresh invite may arrive while a previous room is in a terminal
		// state; let the invite screen take over so the listener can retry.
		if (target?.invite) return 'invite';
		if (partySession.phase === 'ended' || partySession.phase === 'unavailable') return 'lost';
		return 'lobby';
	}

	function audioStatusText(): string {
		if (!room?.playback.entryId && !partySession.listening) return 'Nothing to listen to yet.';
		if (partySession.audioState === 'blocked') return 'Tap to listen';
		if (partySession.audioState === 'error') return 'Audio stopped. Try again.';
		if (partySession.audioState === 'unavailable') return 'This song can’t play on this device.';
		if (partySession.audioState === 'missing') return 'This song isn’t available to your account.';
		if (partySession.listening) {
			if (partySession.audioState === 'loading') return 'Connecting…';
			if (partySession.audioState === 'waiting') {
				return room?.playback.playing ? 'Reconnecting…' : 'Paused.';
			}
			return 'Listening';
		}
		return partySession.leased ? 'Paused on this device.' : 'Not listening';
	}

	function lostTitleText(): string {
		if (partySession.phase === 'unavailable') return 'Party unavailable';
		return 'Party ended';
	}

	function entryTitle(entry: PartyEntry): string {
		return entry.track?.title ?? 'Unavailable song';
	}

	function addedBy(entry: PartyEntry): string {
		return entry.addedByName ? `Added by ${entry.addedByName}` : 'Added by a former member';
	}

	/** Join meta parts with a spaced middot; the spaces live in the string so
	 * Svelte's block whitespace trimming can never glue the dot to a word. */
	function joinMeta(...parts: Array<string | null | undefined | false>): string {
		return parts.filter(Boolean).join(' · ');
	}

	function trackMeta(track: Track): string {
		return joinMeta(track.artist?.name ?? 'Unknown artist', track.album?.title);
	}

	function entryMeta(entry: PartyEntry): string {
		return joinMeta(addedBy(entry), entry.track?.durationMs ? formatDuration(entry.track.durationMs) : null);
	}

	function canRemoveEntry(entry: PartyEntry): boolean {
		if (!room) return false;
		if (host) return true;
		return entry.addedBy === room.you && entry.id !== room.playback.entryId;
	}

	afterNavigate(({ to }) => {
		if (to?.url.pathname === '/party') readDestination();
	});

	onMount(() => {
		readDestination();
		void partySession.loadCapabilities();
		canShare = typeof navigator !== 'undefined' && typeof navigator.share === 'function';
		window.addEventListener('hashchange', readDestination);
		return () => {
			window.removeEventListener('hashchange', readDestination);
			// The one-time guest link is a bearer secret: it does not outlive the
			// view that showed it, even though the room itself keeps going.
			partySession.dismissGuestLink();
			destinationRequest?.abort();
			searchRequest?.abort();
			clearTimeout(searchTimer);
			clearTimeout(storeNoticeTimer);
			clearTimeout(localNoticeTimer);
			clearTimeout(staleTimer);
		};
	});

	$effect(() => {
		const current = screen;
		if (!screenFocused) {
			screenFocused = true;
			return;
		}
		void current;
		void focusScreenHeading();
	});

	$effect(() => {
		const entryId = room?.playback.entryId;
		seekAt = null;
		seekOpen = false;
		confirmRemove = null;
		void entryId;
	});

	$effect(() => {
		// A row that left the queue must not leave its action strip open.
		if (moreFor && !room?.entries.some((entry) => entry.id === moreFor)) moreFor = null;
	});

	$effect(() => {
		clearTimeout(staleTimer);
		staleVisible = false;
		if (!room || !online || partySession.live) return;
		staleTimer = setTimeout(() => (staleVisible = true), 1200);
		return () => clearTimeout(staleTimer);
	});

	$effect(() => {
		if (!room) return;
		if (room.name && !renaming) nameDraft = room.name;
	});

	$effect(() => {
		// A new party goes straight to its Invite sheet: sharing is the next step.
		if (inviteAfterCreate && screen === 'room' && host) {
			inviteAfterCreate = false;
			void openInvite();
		}
	});

	$effect(() => {
		// A lost secret must not leave an empty share field on screen.
		if (!shareUrl) {
			showShareLink = false;
			showRoomQr = false;
		}
	});

	$effect(() => {
		const message = partySession.notice;
		if (!message) return;
		clearTimeout(storeNoticeTimer);
		storeNoticeTimer = setTimeout(() => {
			if (partySession.notice === message) partySession.notice = '';
		}, 4000);
	});

	async function focusScreenHeading(): Promise<void> {
		await tick();
		const heading = document.querySelector<HTMLElement>('#main-content h1');
		if (!heading) return;
		heading.setAttribute('tabindex', '-1');
		heading.focus({ preventScroll: true });
	}

	function announce(message: string): void {
		announcement = message;
	}

	async function focusSelector(selector: string): Promise<void> {
		await tick();
		// The target can render disabled while the room write state settles
		// (a confirmation's action is disabled until the room is writable
		// again); focusing a disabled button is a no-op and focus would be
		// lost to <body> when it enables. Wait briefly for it to be focusable.
		for (let waited = 0; waited <= 2000; waited += 50) {
			const target = document.querySelector<HTMLElement>(selector);
			if (target && !(target instanceof HTMLButtonElement && target.disabled)) {
				target.focus({ preventScroll: true });
				return;
			}
			await new Promise((resolve) => setTimeout(resolve, 50));
		}
	}

	async function focusRegion(selector: string): Promise<void> {
		await tick();
		const target = document.querySelector<HTMLElement>(selector);
		if (!target) return;
		target.setAttribute('tabindex', '-1');
		target.focus({ preventScroll: true });
	}

	/** Announce a confirmation and move focus to its first action. */
	async function openConfirm(focus: string, returnTo: string, message: string): Promise<void> {
		focusReturn = returnTo;
		announce(message);
		await focusSelector(focus);
	}

	async function restoreConfirmFocus(): Promise<void> {
		const back = focusReturn;
		focusReturn = null;
		if (back) await focusSelector(back);
	}

	function setLocalNotice(message: string): void {
		localNotice = message;
		clearTimeout(localNoticeTimer);
		localNoticeTimer = setTimeout(() => {
			if (localNotice === message) localNotice = '';
		}, 4000);
	}

	function readDestination(): void {
		const url = new URL(window.location.href);
		const next = partyDestination(url);
		// A public link opened by a signed-in member: the guest page held the
		// invite in memory and handed it over here. It is never in the URL.
		if (next && !next.invite) {
			const held = partyGuest.heldInvite(next.id);
			if (held) next.invite = held;
		}
		badLink = false;
		if (!next) {
			badLink = url.searchParams.has('room') || (url.hash !== '' && url.hash !== '#main-content');
			target = null;
			joinDead = false;
			deadInvite = '';
			inviteError = '';
			pendingInvite = null;
			if (partySession.room) {
				target = { id: partySession.room.id, invite: '' };
				void goto(partyLink(window.location.origin, partySession.room.id), {
					replace: true,
					shallow: true
				});
			}
			return;
		}
		if (joinDead && next.id === target?.id && (!next.invite || next.invite === deadInvite)) {
			target = next;
			return;
		}
		if (next.invite) {
			if (partySession.room?.id === next.id && partySession.phase === 'joined') {
				target = { id: next.id, invite: '' };
				void goto(partyLink(window.location.origin, next.id), { replace: true, shallow: true });
				return;
			}
			if (partySession.room && partySession.room.id !== next.id && partySession.phase === 'joined') {
				// Another room's invite arrived while this tab is in a live room.
				// Keep the secret and the address bar on this room, then offer
				// an explicit choice instead of silently ignoring the link.
				pendingInvite = next;
				target = { id: partySession.room.id, invite: '' };
				joinDead = false;
				deadInvite = '';
				inviteError = '';
				if (url.searchParams.get('room') !== partySession.room.id) {
					void goto(partyLink(window.location.origin, partySession.room.id), {
						replace: true,
						shallow: true
					});
				}
				void focusSelector('[data-focus="invite-join"]');
				return;
			}
			if (joinDead && next.id === target?.id && target?.invite !== next.invite) {
				// A fresh secret for the same room is worth trying; a dead link
				// must not pin the screen after the host rotates it.
				joinDead = false;
				deadInvite = '';
				inviteError = '';
			}
			if (target?.id === next.id && target.invite === next.invite) return;
			target = next;
			joinDead = false;
			deadInvite = '';
			inviteError = '';
			return;
		}
		if (partySession.room?.id === next.id && partySession.phase === 'joined') {
			target = next;
			return;
		}
		if (failedId === next.id && partySession.phase !== 'joined') {
			target = next;
			return;
		}
		if (target?.id === next.id && partySession.phase === 'opening') {
			target = next;
			return;
		}
		target = next;
		joinDead = false;
		deadInvite = '';
		inviteError = '';
		void openRoom();
	}

	async function openRoom(): Promise<void> {
		const destination = target;
		if (!destination || partySession.busy) return;
		localError = '';
		const opened = await partySession.open(destination.id);
		if (!opened) {
			failedId = destination.id;
			return;
		}
		failedId = null;
		joinDead = false;
		deadInvite = '';
		await focusScreenHeading();
	}

	async function joinRoom(): Promise<void> {
		const destination = target;
		if (!destination?.invite || !online || joinBusy) return;
		joinBusy = true;
		inviteError = '';
		localError = '';
		try {
			const joined = await partySession.join(destination.id, destination.invite);
			if (joined) {
				partyGuest.consumeInvite(destination.id);
				target = { id: destination.id, invite: '' };
				joinDead = false;
				deadInvite = '';
				await goto(partyLink(window.location.origin, destination.id), {
					replace: true,
					shallow: true
				});
				await focusScreenHeading();
				return;
			}
			const status = partySession.lastStatus;
			if (status === 404 || status === 410 || status === 403) {
				partyGuest.consumeInvite(destination.id);
				joinDead = true;
				deadInvite = destination.invite;
				inviteError =
					status === 403
						? "You don’t have access to this party."
						: 'This invite is invalid or has expired. Ask the host for a new link.';
				await goto(partyLink(window.location.origin, destination.id), {
					replace: true,
					shallow: true
				});
			} else {
				inviteError = partySession.error || 'Could not join this party.';
			}
		} finally {
			joinBusy = false;
		}
	}

	async function joinOtherRoom(): Promise<void> {
		const destination = pendingInvite;
		if (!destination || joiningOther || !online || actionBusy) return;
		joiningOther = true;
		localError = '';
		try {
			// Leaving ends the room for a host; the copy already says so. Keep
			// the pending invite until the leave succeeds so a failure is
			// retryable without losing the secret.
			const left = await partySession.leave();
			if (!left) return;
			pendingInvite = null;
			target = destination;
			await goto(
				partyLink(window.location.origin, destination.id, destination.invite),
				{ replace: true, shallow: true }
			);
			await joinRoom();
		} finally {
			joiningOther = false;
		}
	}

	async function stayInRoom(): Promise<void> {
		pendingInvite = null;
		announce('Stayed in the party.');
		await focusRegion('#main-content h1');
	}

	async function createRoom(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (!online || !session.canMutate || actionBusy) return;
		localError = '';
		localNotice = '';
		// Every party starts private (Jellyfin accounts with the room link). The
		// guest link is turned on later, from the Invite sheet.
		const created = await partySession.create({ name: roomNameInput, visibility: 'private' });
		if (!created) {
			// The lobby has no other place for a refused create (cap reached,
			// guests turned off since the page loaded, a lost connection).
			localError = partySession.error || 'Could not create the party. Try again.';
			partySession.error = '';
			return;
		}
		target = { id: created.id, invite: '' };
		roomNameInput = '';
		failedId = null;
		inviteAfterCreate = true;
		await goto(partyLink(window.location.origin, created.id), { replace: true, shallow: true });
		await focusScreenHeading();
	}

	function pasteLink(event: SubmitEvent): void {
		event.preventDefault();
		localError = '';
		try {
			const url = new URL(linkInput.trim(), window.location.origin);
			// A public link pasted by a signed-in member joins as a member,
			// through the same confirm card as a member invite.
			const destination = url.origin === window.location.origin && partyDestination(url);
			if (destination && destination.invite) {
				target = destination;
				joinDead = false;
				deadInvite = '';
				inviteError = '';
				void goto(partyLink(window.location.origin, destination.id, destination.invite), {
					shallow: true
				});
				return;
			}
		} catch {
			// Malformed and off-origin links get the same message.
		}
		localError = 'Paste a complete invite link from this Buzz server.';
	}

	async function retryOpen(): Promise<void> {
		const destination = target ?? (partySession.targetId ? { id: partySession.targetId, invite: '' } : null);
		if (!destination) return;
		failedId = null;
		target = destination;
		partySession.phase = 'idle';
		await openRoom();
	}

	async function shareInvite(): Promise<void> {
		const url = shareUrl;
		if (!url) {
			showShareLink = false;
			return;
		}
		localError = '';
		if (canShare) {
			try {
				await navigator.share({ title: `Join ${room?.name ?? 'my party'} on Buzz`, url });
				return;
			} catch (cause) {
				if (cause instanceof DOMException && cause.name === 'AbortError') return;
			}
		}
		await copyInvite();
	}

	async function copyInvite(): Promise<void> {
		const url = shareUrl;
		if (!url) return;
		localError = '';
		try {
			await navigator.clipboard.writeText(url);
			if (url === shareUrl) setLocalNotice('Invite link copied.');
		} catch {
			showShareLink = true;
			await tick();
			shareField?.focus();
			shareField?.select();
		}
	}

	async function rotateInvite(): Promise<void> {
		const ok = await partySession.rotateInvite();
		if (ok) {
			confirmRotate = false;
			showShareLink = false;
			showRoomQr = false;
			await focusSelector('[data-focus="rotate"]');
		}
	}

	async function cancelRotate(): Promise<void> {
		confirmRotate = false;
		announce('Kept the current invite link.');
		await restoreConfirmFocus();
	}

	async function openEndConfirm(): Promise<void> {
		confirmEnd = true;
		await openConfirm('[data-focus="end-confirm"]', '[data-focus="end"]', 'Confirm ending the party for everyone.');
	}

	async function cancelEnd(): Promise<void> {
		confirmEnd = false;
		announce('Party kept open.');
		await restoreConfirmFocus();
	}

	async function endRoom(): Promise<void> {
		const ok = await partySession.endRoom();
		if (!ok) return;
		confirmEnd = false;
		target = null;
		await goto('/party', { replace: true, shallow: true });
		await focusScreenHeading();
	}

	async function openLeaveConfirm(): Promise<void> {
		confirmLeave = true;
		await openConfirm('[data-focus="leave-confirm"]', '[data-focus="leave"]', 'Confirm leaving the party.');
	}

	async function cancelLeave(): Promise<void> {
		confirmLeave = false;
		announce('Stayed in the party.');
		await restoreConfirmFocus();
	}

	async function leaveRoom(): Promise<void> {
		leaving = true;
		const ok = await partySession.leave();
		leaving = false;
		if (!ok) return;
		confirmLeave = false;
		target = null;
		await goto('/party', { replace: true, shallow: true });
		await focusScreenHeading();
	}

	async function saveName(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const name = nameDraft.trim();
		if (!name || Array.from(name).length > 40) {
			renameError = 'Use a name between 1 and 40 characters.';
			await focusSelector('[data-focus="rename-input"]');
			return;
		}
		renameError = '';
		if (await partySession.rename(name)) {
			renaming = false;
			await focusSelector('[data-focus="rename"]');
		}
	}

	async function submitSeek(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (!room?.playback.entryId || seekAt === null) return;
		const value = seekAt;
		await partySession.updatePlayback(room.playback.entryId, room.playback.playing, value);
		if (!partySession.error) seekAt = null;
	}

	function scheduleSearch(): void {
		clearTimeout(searchTimer);
		localError = '';
		const term = searchValue.trim();
		if (term.length < 2) {
			searchRequest?.abort();
			searchResults = [];
			searchStatus = '';
			searching = false;
			return;
		}
		searchTimer = setTimeout(() => void findSongs(term), 300);
	}

	async function submitSearch(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		clearTimeout(searchTimer);
		await findSongs(searchValue.trim());
	}

	async function findSongs(term: string): Promise<void> {
		if (!term || !room || !online) return;
		searchRequest?.abort();
		const requestController = new AbortController();
		searchRequest = requestController;
		searching = true;
		searchStatus = 'Searching…';
		try {
			const response = await request<SearchResponse>(
				`/search${query({ q: term, type: 'songs', limit: 12 })}`,
				{ signal: requestController.signal }
			);
			if (requestController.signal.aborted) return;
			searchResults = response.groups.songs;
			searchStatus = searchResults.length
				? `${formatCount(searchResults.length, 'result')} for “${term}”${response.partial ? ' · saved items only' : ''}`
				: `No songs match “${term}”.`;
		} catch (cause) {
			if (requestController.signal.aborted) return;
			if (cause instanceof ApiError && cause.status === 401) {
				void session.refresh(true);
			}
			searchStatus = cause instanceof ApiError ? cause.message : 'Could not search your library.';
		} finally {
			if (!requestController.signal.aborted) searching = false;
		}
	}

	async function addTrack(track: Track): Promise<void> {
		if (!partySession.canAdd || !online || queuedTrackIds.has(track.id)) return;
		await partySession.addTrack(track.id, track.title);
	}

	/** A write re-renders the queue, which can replace or move the control the
	 * user just activated and drop focus to <body>. Put it back on the first
	 * live candidate, unless focus is already somewhere real. The room goes
	 * stale until its next snapshot, and row controls are disabled meanwhile,
	 * so wait (briefly) for writes to be allowed again before choosing.
	 *
	 * Choosing once is not enough: a snapshot that lands just after the
	 * check can still disable or remove the focused control (moving a row
	 * to the end disables its Move-down button in the next render, and the
	 * focus the check just accepted is lost to <body> for good). So keep
	 * trying until a candidate actually holds focus across a short settle,
	 * bounded, like focusSelector, by a few seconds. A newer row action
	 * supersedes an older restore: the generation check stops a slow loop
	 * from the previous action stealing focus back from the current one. */
	let keepFocusGeneration = 0;
	async function keepFocus(...selectors: string[]): Promise<void> {
		const generation = ++keepFocusGeneration;
		const current = () => generation === keepFocusGeneration;
		const live = (element: Element | null): boolean =>
			Boolean(
				element &&
					element !== document.body &&
					element.isConnected &&
					!(element instanceof HTMLButtonElement && element.disabled)
			);
		await tick();
		for (let waited = 0; !partySession.canWrite && waited < 2000; waited += 50) {
			await new Promise((resolve) => setTimeout(resolve, 50));
			if (!current()) return;
		}
		const deadline = Date.now() + 4000;
		while (Date.now() < deadline) {
			if (!current()) return;
			await tick();
			if (!current()) return;
			if (live(document.activeElement)) {
				// Focus is on something real; confirm a late render does not
				// take it away before concluding it survived.
				await new Promise((resolve) => setTimeout(resolve, 120));
				if (!current()) return;
				if (live(document.activeElement)) return;
				continue;
			}
			for (const selector of selectors) {
				const target = document.querySelector<HTMLButtonElement>(selector);
				if (target && !target.disabled) {
					target.focus({ preventScroll: true });
					break;
				}
			}
			if (live(document.activeElement)) {
				await new Promise((resolve) => setTimeout(resolve, 120));
				if (!current()) return;
				if (live(document.activeElement)) return;
				continue;
			}
			await new Promise((resolve) => setTimeout(resolve, 50));
		}
	}

	async function selectRow(entry: PartyEntry): Promise<void> {
		// A new row action owns focus restoration from here on; a restore
		// loop still running for the previous action must not compete.
		keepFocusGeneration += 1;
		await partySession.selectEntry(entry.id);
		// Select leaves once the row is current; its More button stays.
		await keepFocus(
			`[data-focus="queue-select-${entry.id}"]`,
			`[data-focus="queue-more-${entry.id}"]`
		);
	}

	async function moveRow(entry: PartyEntry, index: number): Promise<void> {
		keepFocusGeneration += 1;
		const down = index > (room?.entries.findIndex((item) => item.id === entry.id) ?? 0);
		await partySession.moveEntry(entry.id, index);
		const up = `[data-focus="queue-up-${entry.id}"]`;
		const dn = `[data-focus="queue-down-${entry.id}"]`;
		await keepFocus(
			down ? dn : up,
			down ? up : dn,
			`[data-focus="queue-more-${entry.id}"]`
		);
	}

	function toggleMore(entry: PartyEntry): void {
		moreFor = moreFor === entry.id ? null : entry.id;
	}

	async function closeMore(entry: PartyEntry, event: KeyboardEvent): Promise<void> {
		if (event.key !== 'Escape' || moreFor !== entry.id) return;
		event.stopPropagation();
		moreFor = null;
		await focusSelector(`[data-focus="queue-more-${entry.id}"]`);
	}

	function askRemove(entry: PartyEntry): void {
		if (!room) return;
		if (entry.id === room.playback.entryId) {
			confirmRemove = entry.id;
			void openConfirm(
				`[data-focus="queue-remove-confirm-${entry.id}"]`,
				`[data-focus="queue-remove-${entry.id}"]`,
				`Confirm removing ${entryTitle(entry)}.`
			);
			return;
		}
		void partySession.removeEntry(entry.id, entryTitle(entry));
	}

	async function removeCurrent(entry: PartyEntry): Promise<void> {
		confirmRemove = null;
		await partySession.removeEntry(entry.id, entryTitle(entry));
		if (!partySession.error) await focusRegion('#party-queue');
	}

	async function cancelRemoveCurrent(): Promise<void> {
		confirmRemove = null;
		announce('Kept the song.');
		await restoreConfirmFocus();
	}

	/* The Invite and Party settings sheets: the Play on dialog pattern (a
	   bottom sheet on phones, a centred card above). Native <dialog> owns
	   Escape, the backdrop and focus return to the header button that
	   opened it; the content renders only while open so nothing hidden
	   (a second "Party settings" title, the guest link) can be matched. */
	async function openInvite(): Promise<void> {
		inviteOpen = true;
		await tick();
		if (inviteDialog && !inviteDialog.open) inviteDialog.showModal();
		inviteTitleEl?.focus({ preventScroll: true });
	}

	async function openSettings(): Promise<void> {
		settingsOpen = true;
		await tick();
		if (settingsDialog && !settingsDialog.open) settingsDialog.showModal();
		settingsTitleEl?.focus({ preventScroll: true });
	}

	function closeInvite(): void {
		confirmRotate = false;
		showRoomQr = false;
		inviteDialog?.close();
	}

	function closeSettings(): void {
		renaming = false;
		nameDraft = room?.name ?? '';
		renameError = '';
		settingsDialog?.close();
	}

	function sheetBackdrop(event: MouseEvent, dialog: HTMLDialogElement | undefined): void {
		if (event.target === dialog) dialog?.close();
	}

	/* Add songs expands inline above the queue list, in the same section. */
	async function openAdd(): Promise<void> {
		addOpen = true;
		await tick();
		document
			.querySelector<HTMLElement>('[data-add-search]')
			?.scrollIntoView({ block: 'nearest', behavior: 'auto' });
		document.querySelector<HTMLInputElement>('[data-add-search]')?.focus({ preventScroll: true });
	}

	async function toggleAdd(): Promise<void> {
		if (addOpen) {
			addOpen = false;
			await focusSelector('[data-focus="add-toggle"]');
			return;
		}
		await openAdd();
	}

	async function beginRename(): Promise<void> {
		nameDraft = room?.name ?? '';
		renameError = '';
		renaming = true;
		await openConfirm('[data-focus="rename-input"]', '[data-focus="rename"]', 'Rename the party.');
	}

	async function cancelRename(): Promise<void> {
		renaming = false;
		nameDraft = room?.name ?? '';
		renameError = '';
		announce('Party name unchanged.');
		await restoreConfirmFocus();
	}

	function startListening(): void {
		partySession.listen();
	}

	async function reconnect(): Promise<void> {
		failedId = null;
		partySession.reconnect();
	}
</script>

<svelte:head>
	<title>{room ? `${isolateName(room.name)} · Party · Buzz` : 'Party · Buzz'}</title>
	{#if screen === 'room' && room}
		<meta name="description" content={`Listen together in ${isolateName(room.name)} on Buzz.`} />
	{/if}
</svelte:head>

{#if screen === 'lobby'}
	<section class="lobby">
		<header class="page-header lobby-head">
			<h1 class="page-header__title">Party</h1>
			<p class="lead" data-lobby-lead>One queue, everyone listening together.</p>
		</header>

		{#if !online}
			<p class="banner" role="status">
				You’re offline. Connect to start or join a party.
			</p>
		{/if}
		{#if badLink}
			<p class="alert" role="alert">This invite link is incomplete. Ask the host for a new copy.</p>
		{/if}
		{#if localError}<p class="alert" role="alert">{localError}</p>{/if}
		{#if partySession.notice}<p class="notice-line" role="status">{partySession.notice}</p>{/if}
		{#if localNotice}<p class="notice-line" role="status">{localNotice}</p>{/if}

		<div class="lobby-cards">
			<form class="lobby-card create-card" onsubmit={createRoom}>
				<div class="card-head">
					<h2>Start a party</h2>
					<p class="hint">Up to 8 people · 50 songs</p>
				</div>
				<label class="field">
					<span>Party name</span>
					<input
						type="text"
						bind:value={roomNameInput}
						maxlength={40}
						placeholder="Kitchen listening"
						autocomplete="off"
					/>
				</label>
				<button
					class="button button--primary"
					type="submit"
					disabled={actionBusy || !session.canMutate || !online}
				>
					{actionBusy ? 'Starting…' : 'Start a party'}
				</button>
				{#if !session.canMutate}<p class="hint">Sign in to start a party.</p>{/if}
			</form>

			<form class="lobby-card join-card" onsubmit={pasteLink}>
				<div class="card-head">
					<h2>Join a party</h2>
					<p class="hint">Ask the host for the link.</p>
				</div>
				<label class="field">
					<span>Invite link</span>
					<input
						type="text"
						bind:value={linkInput}
						maxlength={2048}
						autocomplete="off"
						spellcheck="false"
						placeholder="https://…/party?room=…"
					/>
				</label>
				<button class="button button--secondary" type="submit" disabled={!linkInput.trim() || !online}>
					Open invite
				</button>
			</form>
		</div>
	</section>
{:else if screen === 'invite'}
	<section class="invite-screen">
		<header class="page-header">
			<h1 class="page-header__title">Join this party</h1>
		</header>
		<div class="invite-card">
			<p class="invite-name">Join this party as {session.user?.name ?? 'your Buzz account'}.</p>
			<p class="lead">You’ll share one queue and listen together.</p>
			{#if !online}
				<p class="banner" role="status">Connect to join this party.</p>
			{/if}
			{#if inviteError}<p class="alert" role="alert">{inviteError}</p>{/if}
			<div class="actions">
				<button
					class="button button--primary"
					type="button"
					disabled={joinBusy || !session.canMutate || !online}
					onclick={joinRoom}
				>
					{joinBusy ? 'Joining…' : 'Join this party'}
				</button>
				<a class="button button--quiet" href="/party">Not now</a>
			</div>
			<p class="hint">Invite-only · up to 8 people</p>
		</div>
	</section>
{:else if screen === 'dead'}
	<section class="state-card" role="alert">
		<span class="state-mark" aria-hidden="true"><Icon name="refresh" size={22} /></span>
		<div class="state-copy">
			<h1>Invite unavailable</h1>
			<p>{inviteError || 'This invite is invalid or has expired. Ask the host for a new link.'}</p>
		</div>
		<div class="actions">
			<a class="button button--secondary" href="/party">Back to Party</a>
		</div>
	</section>
{:else if screen === 'lost'}
	<section class="state-card" role="alert">
		<span class="state-mark" aria-hidden="true">
			<Icon name={partySession.phase === 'unavailable' ? 'refresh' : 'album'} size={22} />
		</span>
		<div class="state-copy">
			<h1>{lostTitle}</h1>
			<p>{partySession.error || 'This party is no longer available.'}</p>
		</div>
		<div class="actions">
			{#if partySession.retryable}
				<button class="button button--secondary" type="button" onclick={retryOpen}>
					Try again
				</button>
			{/if}
			<a class="button button--secondary" href="/party">Back to Party</a>
		</div>
	</section>
{:else if screen === 'opening'}
	<section class="opening" aria-busy="true" aria-live="polite">
		<p class="sr-only">Opening party…</p>
		<div class="opening-card">
			<div class="skeleton opening-art"></div>
			<div class="opening-lines">
				<div class="skeleton line short"></div>
				<div class="skeleton line long"></div>
				<div class="skeleton line"></div>
			</div>
		</div>
	</section>
{:else if room}
	<div class="page">
		<p class="sr-only" aria-live="polite">{announcement}</p>
		<header class="page-header room-head">
			<h1 class="page-header__title">{room.name}</h1>
			<p class="page-header__meta connection" role="status">
				You’re in · {listeningCount} {radioSelected ? 'here' : 'listening'}{#if !online}
					· <span class="live-word offline">Offline</span>{:else if !partySession.live}
					· <span class="live-word reconnecting">Reconnecting</span>{/if}
			</p>
			<div class="page-header__actions room-actions">
				<button
					class="button button--secondary"
					type="button"
					data-focus="invite-open"
					onclick={openInvite}
				>
					Invite
				</button>
				<button
					class="button button--quiet"
					type="button"
					data-focus="settings-open"
					onclick={openSettings}
				>
					Party settings
				</button>
			</div>
		</header>

		{#if !online}
			<p class="banner" role="status">
				You’re offline. The queue is read-only until you reconnect.
			</p>
		{:else if reconnecting}
			<p class="banner" role="status">
				Reconnecting to the party… Changes are paused.
				<button class="text-action" type="button" onclick={reconnect}>Reconnect</button>
			</p>
		{/if}
		{#if pendingInvite}
			<div class="banner invite-choice" role="alert">
				<span>
					Join this party instead of {host ? 'ending' : 'leaving'} <bdi>{room.name}</bdi>?
					{#if host}<span class="hint">Your party ends for everyone.</span>{/if}
				</span>
				<div class="actions">
					<button
						class="button button--secondary"
						type="button"
						data-focus="invite-join"
						disabled={!online || !session.canMutate || actionBusy}
						onclick={joinOtherRoom}
					>
						{joiningOther ? 'Joining…' : host ? 'End party & join' : 'Leave & join'}
					</button>
					<button
						class="text-action"
						type="button"
						data-focus="invite-stay"
						onclick={stayInRoom}
					>
						Stay
					</button>
				</div>
			</div>
		{/if}
		{#if localError}<p class="alert" role="alert">{localError}</p>{/if}
		{#if partySession.error}<p class="alert" role="alert">{partySession.error}</p>{/if}
		{#if partySession.notice}<p class="notice-line" role="status">{partySession.notice}</p>{/if}
		{#if localNotice}<p class="notice-line" role="status">{localNotice}</p>{/if}

		<div class="room-layout">
			<section class="now-card current" aria-labelledby="now-title">
				{#if radioSelected}
					<div class="now-top">
						<h2 id="now-title" class="label">Live Radio</h2>
					</div>
					<div class="now-copy">
						{#if room.radioListeningAllowed && radioTrack}
							<p class="track-title">{radioTrack.title}</p>
						{/if}
						<p class="track-meta">Only signed-in Party members can listen here.</p>
					</div>
					<div class="listen">
						<p class="listen-status" role="status">
							{#if !room.radioListeningAllowed}
								Live Radio is unavailable.
							{:else if radioNeedsRetry}
								{radio.connectionMessage}
							{:else if partySession.radioListening}
								{radio.player.playing ? 'Listening on this device' : radio.player.hintText}
							{:else if radio.snapshot?.current}
								Not listening
							{:else}
								Waiting for the station…
							{/if}
						</p>
						<div class="listen-actions">
							{#if room.radioListeningAllowed && (!partySession.radioListening || radioNeedsPlay)}
								<button
									class="button button--primary listen-primary"
									type="button"
									disabled={!online || !partySession.live || !radio.snapshot?.current}
									onclick={startListening}
								>
									<Icon name="play" size={16} filled />
									{radio.player.status === 'blocked' ? 'Tap to listen'
										: radio.player.status === 'paused' && partySession.radioListening ? 'Resume'
										: partySession.radioListening ? 'Retry audio' : 'Listen on this device'}
								</button>
							{/if}
							{#if partySession.radioListening && radio.player.playing}
								<button class="button button--secondary" type="button" onclick={() => radio.player.pause()}>
									<Icon name="pause" size={16} /> Pause
								</button>
							{/if}
							{#if partySession.radioListening}
								<button class="button button--quiet" type="button" onclick={() => partySession.stopListening()}>
									Stop listening
								</button>
							{/if}
							{#if room.radioListeningAllowed && radioNeedsRetry}
								<button class="button button--quiet" type="button" onclick={() => radio.retryConnection()}>
									Retry updates
								</button>
							{/if}
						</div>
					</div>
				{:else}
				<div class="now-top">
					<h2 id="now-title" class="label">Now playing</h2>
				</div>

				<div class="now-body">
					<div class="now-art">
						{#if currentTrack}
							<Artwork
								id={currentTrack.album?.id ?? currentTrack.id}
								src={albumArtUrl(currentTrack.album?.id, 320)}
								decorative={false}
								label={`Artwork for ${currentTrack.title}`}
								eager
							/>
						{:else}
							<Artwork id="party-empty" decorative={false} label="No song selected" />
						{/if}
					</div>
					<div class="now-copy">
						{#if currentTrack}
							<p class="track-title">{currentTrack.title}</p>
							<p class="track-meta">{trackMeta(currentTrack)}</p>
							{#if currentEntry?.addedByName}
								<p class="added-line">Added by {currentEntry.addedByName}</p>
							{/if}
							<div class="progress-row">
								<span class="time">{formatDuration(position)}</span>
								<span class="progress" aria-hidden="true">
									<span style={`transform:scaleX(${duration > 0 ? Math.min(1, position / duration) : 0})`}></span>
								</span>
								<span class="time">{formatDuration(duration)}</span>
							</div>
						{:else if room.playback.entryId}
							<p class="track-title">This song isn’t in your library</p>
							<p class="track-meta">Pick another song from the queue.</p>
						{:else}
							<p class="track-title">Nothing playing</p>
							{#if partySession.canAdd}
								<p class="track-meta">Add a song to get started.</p>
								<button
									class="button button--quiet empty-add"
									type="button"
									data-focus="add-empty"
									onclick={openAdd}
								>
									Add songs
								</button>
							{:else}
								<p class="track-meta">Nothing playing yet.</p>
							{/if}
						{/if}
					</div>
				</div>

				<div class="listen" data-speaker={publicRoom && host ? 'host' : undefined}>
						<p class="listen-status" role="status">{audioStatus}</p>
						<div class="listen-actions">
							{#if !partySession.leased}
								<button
									class="button button--primary listen-primary"
									type="button"
									disabled={!canListen || actionBusy}
									onclick={startListening}
								>
									<Icon name="play" size={16} filled /> Listen on this device
								</button>
							{:else if partySession.audioState === 'blocked' || partySession.audioState === 'error'}
								<button class="button button--primary" type="button" onclick={() => partySession.retryListening()}>
									{partySession.audioState === 'error' ? 'Try again' : 'Listen on this device'}
								</button>
							{:else if !partySession.listening}
								<button
									class="button button--primary"
									type="button"
									disabled={!canListen}
									onclick={() => partySession.retryListening()}
								>
									Listen on this device
								</button>
							{/if}
							{#if partySession.leased}
								<button
									class="button button--quiet"
									type="button"
									onclick={() => partySession.stopListening()}
								>
									Stop listening
								</button>
							{/if}
						</div>
					</div>

				{#if room.playback.entryId}
					<PartyTransport
						playing={room.playback.playing}
						canPlay={Boolean(currentTrack)}
						canPrevious={Boolean(currentTrack && (position > 3000 || partySession.previousEntry))}
						canNext={Boolean(nextEntry)}
						canWrite={partySession.canWrite}
						busy={actionBusy}
						duration={duration}
						seekOpen={seekOpen}
						seekValue={seekValue}
						seekAt={seekAt}
						seekProgress={seekProgress}
						onPrevious={() => void partySession.previous()}
						onToggle={() => void partySession.togglePlayback()}
						onNext={() => void partySession.next()}
						onToggleSeek={() => (seekOpen = !seekOpen)}
						onSeekInput={(value) => (seekAt = value)}
						onSubmitSeek={(event) => void submitSeek(event)}
					/>
				{/if}
				{/if}

			</section>

			<section class="queue-section" aria-labelledby="party-queue">
				<header class="section-head">
					<h2 id="party-queue">Queue</h2>
					<span class="section-meta">
						{#if radioSelected}Paused · {/if}
						{formatCount(room.entries.length, 'song')}{queueDuration > 0 ? ` · ${formatTotalDuration(queueDuration)}` : ''}
					</span>
					{#if partySession.canAdd}
						<button
							class="button button--quiet add-toggle"
							type="button"
							data-focus="add-toggle"
							aria-expanded={addOpen}
							aria-controls="party-add-panel"
							onclick={toggleAdd}
						>
							Add songs
						</button>
					{/if}
				</header>
				{#if addOpen && partySession.canAdd}
					<div id="party-add-panel" class="add-panel">
						{#if partySession.queueFull}
							<p class="banner" role="status">The queue is full. Remove a song to add another.</p>
						{:else}
							<form class="search" role="search" onsubmit={submitSearch}>
								<label class="field search-field">
									<span class="sr-only">Search your library</span>
									<input
										type="search"
										data-add-search
										placeholder="Search your library"
										bind:value={searchValue}
										oninput={scheduleSearch}
										maxlength={120}
										autocomplete="off"
										spellcheck="false"
										disabled={!online}
									/>
								</label>
								<button
									class="button button--secondary search-button"
									type="submit"
									aria-label="Search"
									disabled={!online || !searchValue.trim()}
								>
									<Icon name="search" size={17} />
								</button>
							</form>
							<div class="results" aria-busy={searching}>
								{#if searchStatus}<p class="hint" role="status">{searchStatus}</p>{/if}
								{#if searchResults.length}
									<ul class="result-list" aria-label="Search results">
										{#each searchResults as track (track.id)}
											{@const queued = queuedTrackIds.has(track.id)}
											<li class="result-row">
												<button
													class="result-add"
													class:added={queued}
													type="button"
													aria-label={queued
														? `${track.title} is in the queue`
														: `Add ${track.title} to the party`}
													aria-disabled={queued ? 'true' : undefined}
													disabled={!partySession.canWrite || actionBusy}
													onclick={() => void addTrack(track)}
												>
													<span class="result-art" aria-hidden="true">
														<Artwork
															id={track.album?.id ?? track.id}
															src={albumArtUrl(track.album?.id, 160)}
														/>
													</span>
													<span class="result-copy">
														<span class="result-title">{track.title}</span>
														<span class="result-meta">{trackMeta(track)}</span>
													</span>
													<span class="add-button" aria-hidden="true">
														{#if queued}<Icon name="check" size={15} /> In queue{:else}Add{/if}
													</span>
												</button>
											</li>
										{/each}
									</ul>
								{:else if !searching && !searchStatus}
									<p class="hint">Search your library for a song to add.</p>
								{/if}
							</div>
						{/if}
						<p class="hint add-cap">{room.entries.length} of {room.limits.entries} songs</p>
					</div>
				{/if}
				{#if room.entries.length}
					<ol class="queue">
						{#each room.entries as entry, index (entry.id)}
							{@const current = entry.id === room.playback.entryId}
							{@const title = entryTitle(entry)}
							<li
								class="queue-row"
								class:is-current={current}
								class:more-open={moreFor === entry.id}
							>
								<span class="queue-index" aria-hidden="true">{index + 1}</span>
								<span class="queue-art" aria-hidden="true">
									{#if entry.track}
										<Artwork
											id={entry.track.album?.id ?? entry.track.id}
											src={albumArtUrl(entry.track.album?.id, 160)}
										/>
									{:else}
										<Artwork id="party-missing" />
									{/if}
								</span>
								<div class="queue-copy">
									<p class="queue-title">
										{title}
										{#if current && !radioSelected}<span class="now-tag">Now playing</span>{/if}
									</p>
									<p class="queue-meta">{entryMeta(entry)}</p>
								</div>
								<div class="queue-actions">
									{#if !radioSelected && !current && entry.track}
										<button
											class="icon-button row-select"
											type="button"
											aria-label={`Select ${title}`}
											title="Play this song"
											data-focus={`queue-select-${entry.id}`}
											disabled={!partySession.canWrite}
											onclick={() => void selectRow(entry)}
										>
											<Icon name="play" size={16} filled />
										</button>
									{/if}
									{#if host}
										<button
											class="icon-button row-action"
											type="button"
											aria-label={`More actions for ${title}`}
											aria-expanded={moreFor === entry.id}
											aria-controls={`queue-more-${entry.id}`}
											data-focus={`queue-more-${entry.id}`}
											onclick={() => toggleMore(entry)}
											onkeydown={(event) => void closeMore(entry, event)}
										>
											<Icon name="more" size={18} />
										</button>
									{:else if canRemoveEntry(entry)}
										<button
											class="icon-button row-action"
											type="button"
											aria-label={`Remove ${title} from the party`}
											data-focus={`queue-remove-${entry.id}`}
											disabled={!partySession.canWrite}
											onclick={() => askRemove(entry)}
										>
											<Icon name="close" size={16} />
										</button>
									{/if}
								</div>
								{#if host && moreFor === entry.id}
									<div class="row-more" id={`queue-more-${entry.id}`} role="group" aria-label={`Actions for ${title}`}>
										<button
											class="icon-button row-action"
											type="button"
											aria-label={`Move ${title} up`}
											data-focus={`queue-up-${entry.id}`}
											disabled={index === 0 || !partySession.canWrite}
											onclick={() => void moveRow(entry, index - 1)}
											onkeydown={(event) => void closeMore(entry, event)}
										>
											<Icon name="chevron-up" size={16} />
										</button>
										<button
											class="icon-button row-action"
											type="button"
											aria-label={`Move ${title} down`}
											data-focus={`queue-down-${entry.id}`}
											disabled={index === room.entries.length - 1 || !partySession.canWrite}
											onclick={() => void moveRow(entry, index + 1)}
											onkeydown={(event) => void closeMore(entry, event)}
										>
											<Icon name="chevron-down" size={16} />
										</button>
										{#if canRemoveEntry(entry)}
											<button
												class="icon-button row-action"
												type="button"
												aria-label={`Remove ${title} from the party`}
												data-focus={`queue-remove-${entry.id}`}
												disabled={!partySession.canWrite}
												onclick={() => askRemove(entry)}
												onkeydown={(event) => void closeMore(entry, event)}
											>
												<Icon name="close" size={16} />
											</button>
										{/if}
									</div>
								{/if}
								{#if confirmRemove === entry.id}
									<div class="confirm queue-confirm" role="group" aria-label={`Confirm removing ${title}`}>
										<span>Stop playback and remove this song?</span>
										<button
											class="text-action danger"
											type="button"
											data-focus={`queue-remove-confirm-${entry.id}`}
											disabled={actionBusy}
											onclick={() => void removeCurrent(entry)}
										>
											Remove
										</button>
										<button class="text-action" type="button" onclick={cancelRemoveCurrent}>Keep</button>
									</div>
								{/if}
							</li>
						{/each}
					</ol>
				{:else}
					{#if partySession.canAdd}
						<p class="empty-state">No songs yet.</p>
					{:else}
						<p class="empty-state">No songs yet.</p>
					{/if}
				{/if}
			</section>

			<div class="people-area">
				<PartyJoinedList {room} announce={announce} />
			</div>
		</div>

		<dialog
			class="sheet-dialog"
			bind:this={inviteDialog}
			aria-labelledby="invite-title"
			onclick={(event) => sheetBackdrop(event, inviteDialog)}
			onclose={() => {
				inviteOpen = false;
				confirmRotate = false;
				showRoomQr = false;
			}}
		>
			{#if inviteOpen}
				<div class="sheet-shell">
					<header class="sheet-head">
						<h2 id="invite-title" tabindex="-1" bind:this={inviteTitleEl}>Invite</h2>
						<button class="icon-button close" type="button" aria-label="Close Invite" onclick={closeInvite}>
							<Icon name="close" size={20} />
						</button>
					</header>
					<div class="sheet-body">
						<section class="sheet-section" aria-labelledby="invite-link-title">
							<h3 id="invite-link-title" class="sheet-subhead">Party link</h3>
							{#if shareUrl}
								<p class="hint">For people with a Jellyfin account on this server.</p>
								<div class="actions">
									<button class="button button--primary" type="button" onclick={shareInvite}>
										{canShare ? 'Share' : 'Copy link'}
									</button>
									{#if canShare}
										<button class="button button--secondary" type="button" onclick={copyInvite}>
											Copy link
										</button>
									{/if}
									{#if host}
										<button
											class="button button--quiet"
											type="button"
											data-focus="rotate"
											disabled={!partySession.canWrite}
											onclick={() => (confirmRotate = true)}
										>
											New link
										</button>
									{/if}
									<button
										class="button button--quiet button--flush"
										type="button"
										aria-expanded={showRoomQr}
										aria-controls="party-room-qr"
										onclick={() => (showRoomQr = !showRoomQr)}
									>
										{showRoomQr ? 'Hide QR code' : 'Show QR code'}
									</button>
								</div>
								{#if showRoomQr}
									<div id="party-room-qr" class="qr-panel">
										<QrCode value={shareUrl} label="QR code to join this party" />
									</div>
								{/if}
							{:else if host}
								<p class="hint">Create a link to invite people to this party.</p>
								<button
									class="button button--secondary"
									type="button"
									disabled={!partySession.canWrite || actionBusy}
									onclick={rotateInvite}
								>
									Create invite link
								</button>
							{:else}
								<p class="hint">Ask the host for a new invite link.</p>
							{/if}
							{#if confirmRotate}
								<div class="confirm" role="group" aria-label="Confirm a new invite link">
									<span>Make a new link? The current one stops working.</span>
									<button
										class="text-action danger"
										type="button"
										data-focus="rotate-confirm"
										disabled={!partySession.canWrite || actionBusy}
										onclick={rotateInvite}
									>
										Make new link
									</button>
									<button class="text-action" type="button" onclick={cancelRotate}>Cancel</button>
								</div>
							{/if}
							{#if partySession.spotsLeft === 0}
								<p class="hint">The party is full. Remove someone to make space.</p>
							{/if}
							{#if showShareLink}
								<label class="field share-field">
									<span>Copy this invite link</span>
									<input type="text" readonly value={shareUrl} bind:this={shareField} />
								</label>
							{/if}
						</section>
						{#if host}
							<PartyGuestPanel embedded {room} {caps} {canShare} busy={actionBusy} />
						{/if}
					</div>
				</div>
			{/if}
		</dialog>

		<dialog
			class="sheet-dialog"
			bind:this={settingsDialog}
			aria-labelledby="settings-title"
			onclick={(event) => sheetBackdrop(event, settingsDialog)}
			onclose={() => {
				settingsOpen = false;
				renaming = false;
				nameDraft = room?.name ?? '';
				renameError = '';
			}}
		>
			{#if settingsOpen}
				<div class="sheet-shell">
					<header class="sheet-head">
						<h2 id="settings-title" tabindex="-1" bind:this={settingsTitleEl}>Party settings</h2>
						<button class="icon-button close" type="button" aria-label="Close Party settings" onclick={closeSettings}>
							<Icon name="close" size={20} />
						</button>
					</header>
					<div class="sheet-body">
						{#if host}
							<div class="settings-body">
								{#if renaming}
									<form class="rename" onsubmit={saveName}>
										<label class="field">
											<span>Party name</span>
											<input
												type="text"
												data-focus="rename-input"
												bind:value={nameDraft}
												maxlength={40}
												autocomplete="off"
											/>
										</label>
										{#if renameError}<p class="alert" role="alert">{renameError}</p>{/if}
										<div class="actions">
											<button
												class="button button--secondary"
												type="submit"
												disabled={!partySession.canWrite || actionBusy}
											>
												Save
											</button>
											<button class="button button--quiet" type="button" onclick={cancelRename}>Cancel</button>
										</div>
									</form>
								{:else}
									<div class="setting-row">
										<div>
											<p class="setting-name">{room.name}</p>
											<p class="hint">Party name</p>
										</div>
										<button class="text-action" type="button" data-focus="rename" onclick={beginRename}>Rename</button>
									</div>
								{/if}

								{#if room.radioListeningAllowed || radioSelected}
									<div class="setting-row">
										<div>
											<p class="setting-name">Listening source</p>
											<p class="hint">{radioSelected ? 'Live Radio' : 'Queue'}</p>
											{#if !radioSelected}
												<p class="hint">Party guests can’t listen to Live Radio.</p>
											{/if}
										</div>
										<button
											class="text-action"
											type="button"
											disabled={!partySession.canWrite}
											onclick={() => void partySession.setSource(radioSelected ? 'queue' : 'radio')}
										>
											{radioSelected ? 'Switch to queue' : 'Switch to Live Radio'}
										</button>
									</div>
								{/if}
								<div class="setting-row">
									<div>
										<p class="setting-name" id="members-add-label">Members can add songs</p>
										<p class="hint" id="members-add-hint">
											When off, only you can add to the queue.
										</p>
									</div>
									<Switch
										checked={room.settings.membersCanAdd}
										labelledby="members-add-label"
										describedby="members-add-hint"
										disabled={!partySession.canWrite}
										onchange={(next) => void partySession.setMembersCanAdd(next)}
									/>
								</div>

								<div class="danger-zone">
									{#if confirmEnd}
										<div class="confirm" role="group" aria-label="Confirm ending the party">
											<span>End this party for everyone?</span>
											<button
												class="text-action danger"
												type="button"
												data-focus="end-confirm"
												disabled={!partySession.canWrite || actionBusy}
												onclick={endRoom}
											>
												End party
											</button>
											<button class="text-action" type="button" onclick={cancelEnd}>Cancel</button>
										</div>
									{:else}
										<button
											class="text-action danger"
											type="button"
											data-focus="end"
											onclick={openEndConfirm}
										>
											End party
										</button>
									{/if}
								</div>
							</div>
						{:else}
							<div class="leave-section">
								{#if confirmLeave}
									<div class="confirm" role="group" aria-label="Confirm leaving the party">
										<span>Leave this party?</span>
										<button
											class="text-action danger"
											type="button"
											data-focus="leave-confirm"
											disabled={!partySession.canWrite || leaving}
											onclick={leaveRoom}
										>
											Leave party
										</button>
										<button class="text-action" type="button" onclick={cancelLeave}>Stay</button>
									</div>
								{:else}
									<button class="text-action" type="button" data-focus="leave" onclick={openLeaveConfirm}>
										Leave party
									</button>
								{/if}
							</div>
						{/if}
					</div>
				</div>
			{/if}
		</dialog>
	</div>
{/if}

<style>
	/* One shrinkable column: an implicit `auto` track grows to its widest
	   child's min-content, so a long unbroken room name would widen the whole
	   page and push the controls off screen. */
	.page,
	.lobby,
	.invite-screen {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-5);
		align-content: start;
	}

	/* The grid gap owns the space under a header. */
	.page > .page-header,
	.lobby > .page-header,
	.invite-screen > .page-header {
		margin-bottom: 0;
	}

	/* The room name is user text of up to 40 characters with no breaks: the
	   header column and its children may shrink below the name, and the name
	   breaks anywhere rather than setting the header's width. */
	.room-head {
		grid-template-columns: minmax(0, 1fr);
	}

	.room-head > * {
		min-width: 0;
	}

	.room-head .page-header__title {
		overflow-wrap: anywhere;
	}

	/* Narrow screens and large text: shrink the title so a whole word fits
	   before it ever breaks mid-word, and keep the header buttons on one line. */
	@media (width < 400px) {
		.room-head .page-header__title {
			font-size: 1.75rem;
		}
	}

	.room-head .page-header__actions .button {
		white-space: nowrap;
	}

	.lobby {
		gap: var(--space-6);
	}

	.lobby-head {
		max-width: 40rem;
	}

	/* A word only breaks when it cannot fit a whole line on its own; it never
	   shrinks the column's minimum size the way `anywhere` does. */
	.track-title,
	.queue-title,
	.setting-name {
		overflow-wrap: break-word;
	}

	.label {
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 650;
		line-height: 1.3;
	}

	h2 {
		font-size: var(--text-h2);
		letter-spacing: -0.02em;
		line-height: 1.2;
	}

	.lead {
		max-width: 46rem;
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.5;
		text-wrap: pretty;
	}

	.hint {
		color: var(--faint);
		font-size: var(--text-meta);
		line-height: 1.45;
	}

	.actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--control-gap);
	}

	.banner {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2) var(--space-4);
		padding: var(--space-3) var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
		background: color-mix(in oklab, var(--surface) 66%, transparent);
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.45;
	}

	.invite-choice {
		justify-content: space-between;
	}

	/* The prompt names the room being left; an unbroken name wraps in place. */
	.invite-choice > span {
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.invite-choice .actions {
		margin-inline-start: auto;
	}

	.alert {
		padding: var(--space-3) var(--space-4);
		border: 1px solid color-mix(in oklab, var(--danger) 45%, var(--line));
		border-radius: var(--radius-md);
		background: color-mix(in oklab, var(--danger) 8%, transparent);
		color: var(--danger);
		font-size: var(--text-body);
		line-height: 1.45;
		overflow-wrap: anywhere;
	}

	.notice-line {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.45;
		overflow-wrap: anywhere;
	}

	/* ---- Lobby, invite and terminal states ------------------------------ */
	.lobby-cards {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		align-items: start;
		gap: var(--space-4);
	}

	.lobby-card {
		display: grid;
		align-content: start;
		gap: var(--space-4);
		padding: var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: transparent;
	}

	.create-card {
		background: transparent;
	}

	.card-head {
		display: grid;
		gap: var(--space-1);
	}

	.lobby-card .button {
		justify-self: start;
	}

	.field {
		min-width: 0;
	}

	.invite-screen {
		max-width: 36rem;
		padding-block: var(--space-4);
	}

	.invite-card {
		display: grid;
		gap: var(--space-4);
		padding: var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: transparent;
	}

	.invite-name {
		font-size: var(--text-h2);
		font-weight: 700;
		letter-spacing: -0.02em;
		line-height: 1.25;
		text-wrap: balance;
	}

	.state-card {
		display: grid;
		grid-template-columns: auto minmax(0, 1fr);
		align-items: start;
		gap: var(--space-4);
		max-width: 38rem;
		padding: var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: transparent;
	}

	.state-mark {
		display: grid;
		place-items: center;
		width: var(--control);
		height: var(--control);
		border-radius: 50%;
		background: var(--bg);
		color: var(--accent);
	}

	.state-copy {
		display: grid;
		gap: var(--space-2);
		min-width: 0;
	}

	.state-copy h1 {
		font-size: var(--text-h2);
		line-height: 1.2;
		overflow-wrap: break-word;
	}

	.state-copy p {
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.5;
	}

	.state-card .actions {
		grid-column: 2;
	}

	.opening {
		padding-block: var(--space-4);
	}

	.opening-card {
		display: grid;
		grid-template-columns: minmax(0, 8rem) minmax(0, 1fr);
		align-items: center;
		gap: var(--space-4);
		max-width: 42rem;
		padding: var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
	}

	.opening-art {
		aspect-ratio: 1;
		border-radius: var(--radius-sm);
	}

	.opening-lines {
		display: grid;
		gap: var(--space-3);
	}

	.line {
		height: 0.85rem;
		max-width: 18rem;
	}

	.line.short {
		width: 35%;
	}

	.line.long {
		width: 70%;
		height: 1.4rem;
	}

	/* ---- Room header ------------------------------------------------------ */
	.connection {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-1) var(--space-2);
	}

	.page-header__actions {
		margin-top: var(--space-2);
	}

	.room-actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--control-gap);
	}

	.empty-add {
		justify-self: start;
		margin-top: var(--space-2);
		margin-inline-start: calc(var(--space-2) * -1);
	}

	.add-panel {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
		padding-top: var(--space-3);
	}

	.add-cap {
		margin: 0;
	}

	.live-word {
		color: var(--ink);
		font-weight: 620;
	}

	.live-word.reconnecting {
		color: var(--muted);
	}

	.live-word.offline {
		color: var(--danger);
	}

	/* ---- Room layout: one column below 1024, two from 1024 ----------------- */
	.room-layout {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-5);
		align-items: start;
	}

	.now-card {
		display: grid;
		gap: var(--space-4);
		padding: var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: transparent;
	}

	.now-top {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
	}

	/* Art and text sit side by side while the text keeps 11rem; a narrower
	   card (320 px, 200% text, the 1024 sidebar layout) stacks them instead of
	   squeezing the title. */
	.now-body {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-4);
	}

	.now-art {
		flex: none;
		width: 96px;
		aspect-ratio: 1;
		border-radius: var(--radius-sm);
		overflow: hidden;
		box-shadow: var(--shadow-1);
	}

	.now-copy {
		display: grid;
		flex: 1 1 11rem;
		gap: var(--space-1);
		min-width: 0;
	}

	.track-title {
		font-size: var(--text-h2);
		font-weight: 730;
		letter-spacing: -0.02em;
		line-height: 1.2;
		text-wrap: balance;
	}

	.track-meta {
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.4;
		overflow-wrap: break-word;
	}

	.added-line {
		color: var(--faint);
		font-size: var(--text-meta);
		line-height: 1.4;
		overflow-wrap: anywhere;
	}

	.progress-row {
		display: grid;
		grid-template-columns: auto minmax(2rem, 1fr) auto;
		align-items: center;
		gap: var(--space-3);
		margin-top: var(--space-2);
	}

	.time {
		color: var(--faint);
		font-size: var(--text-caption);
		font-variant-numeric: tabular-nums;
	}

	.progress {
		height: 4px;
		border-radius: var(--radius-pill);
		background: var(--line-strong);
		overflow: hidden;
	}

	.progress span {
		display: block;
		width: 100%;
		height: 100%;
		background: var(--accent);
		transform-origin: left center;
	}

	.listen {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-3) var(--space-4);
		padding-top: var(--space-4);
		border-top: 1px solid var(--line);
	}

	.listen-status {
		flex: 1 1 10rem;
		min-width: 0;
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.45;
	}

	.listen-actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		margin-inline-start: auto;
	}

	.listen-primary {
		min-height: 48px;
		padding-inline: var(--space-5);
	}

	/* ---- Sections ---------------------------------------------------------- */
	.section-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		justify-content: space-between;
		gap: var(--space-1) var(--space-3);
		padding-bottom: var(--space-3);
		border-bottom: 1px solid var(--line);
	}

	.section-meta {
		flex: none;
		color: var(--faint);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
	}

	/* Queue: 'Queue  3 songs · 10 min' on the leading side, Add songs trailing. */
	.queue-section .section-head {
		justify-content: flex-start;
		align-items: baseline;
		column-gap: var(--space-3);
	}

	.queue-section .section-head .add-toggle {
		margin-inline-start: auto;
	}

	.queue-section {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
	}

	.text-action {
		min-height: var(--control);
		padding: 0 var(--space-2);
		color: var(--muted);
		font-size: 0.92rem;
		font-weight: 620;
		text-align: start;
	}

	@media (hover: hover) and (pointer: fine) {
		.text-action:hover:not(:disabled) {
			color: var(--ink);
			text-decoration: underline;
			text-underline-offset: 0.2em;
		}
	}

	.text-action:active:not(:disabled) {
		color: var(--ink);
	}

	.text-action.danger {
		color: var(--danger);
	}

	.text-action:disabled {
		opacity: 0.55;
	}

	.confirm {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-1) var(--space-4);
		grid-column: 1 / -1;
		padding: var(--space-2) var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
		background: color-mix(in oklab, var(--surface) 72%, transparent);
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.45;
	}

	.confirm > span {
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.confirm .text-action:first-of-type {
		margin-inline-start: auto;
	}

	/* ---- Queue ----------------------------------------------------------- */
	.queue {
		display: grid;
		gap: var(--space-1);
	}

	.queue-row {
		display: grid;
		grid-template-columns: 1.5rem 48px minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-1) var(--space-3);
		min-height: var(--row);
		padding: var(--row-pad-y) var(--row-pad-x);
		border-radius: var(--radius-md);
	}

	@media (hover: hover) and (pointer: fine) {
		.queue-row:hover {
			background: var(--surface);
		}
	}

	.queue-row:active,
	.queue-row.more-open {
		background: var(--surface);
	}

	.queue-row.is-current {
		background: color-mix(in oklab, var(--accent) 8%, transparent);
	}

	.queue-index {
		color: var(--faint);
		font-size: var(--text-caption);
		font-variant-numeric: tabular-nums;
		text-align: right;
	}

	.queue-art {
		width: 48px;
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.queue-copy {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-1);
		min-width: 0;
	}

	.queue-title {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		gap: var(--space-1) var(--space-2);
		font-size: var(--text-body);
		font-weight: 620;
		line-height: 1.3;
	}

	.now-tag {
		color: var(--accent);
		font-size: var(--text-caption);
		font-weight: 700;
		letter-spacing: 0.04em;
		text-transform: uppercase;
	}

	.queue-meta {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
		overflow-wrap: anywhere;
	}

	.queue-actions {
		display: flex;
		align-items: center;
		justify-content: flex-end;
		gap: var(--space-2);
	}

	/* The row number is dropped when the queue column is narrow (a phone, or
	   the 1024 px two-column layout): the title and meta keep the room. */
	.queue-section {
		container: party-queue / inline-size;
	}

	@container party-queue (width < 34rem) {
		.queue-row {
			grid-template-columns: 48px minmax(0, 1fr) auto;
		}

		.queue-index {
			display: none;
		}
	}

	/* Move and remove live in the row's More strip so a row stays one line. */
	.row-more {
		display: flex;
		grid-column: 1 / -1;
		justify-content: flex-end;
		gap: var(--space-2);
		padding-top: var(--space-1);
	}

	.queue-confirm {
		margin-top: var(--space-1);
	}

	/* ---- Add songs --------------------------------------------------------- */
	.search {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	.search-field {
		flex: 1;
		min-width: 0;
	}

	.search-button {
		flex: none;
		min-width: var(--control);
		padding-inline: var(--space-3);
	}

	/* Reserved: a search fills this area with up to twelve rows. A fixed height
	   with an inner scroll keeps typing from pushing the queue below it when
	   the panel is open, whatever the result count. */
	.results {
		display: grid;
		align-content: start;
		gap: var(--space-3);
		min-width: 0;
		height: calc(4.5 * (var(--row-compact) + var(--space-1)));
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	.result-list {
		display: grid;
		gap: var(--space-1);
	}

	/* The whole result row is the Add action: one button, one target. It
	   only ever queues the song; it never starts local playback. */
	.result-add {
		display: grid;
		grid-template-columns: var(--control) minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-3);
		width: 100%;
		min-height: var(--row-compact);
		padding: var(--row-pad-y) var(--row-pad-x);
		border: 0;
		border-radius: var(--radius-md);
		background: transparent;
		color: inherit;
		font: inherit;
		text-align: left;
		cursor: pointer;
	}

	.result-add:focus-visible {
		outline: 2px solid var(--accent);
		outline-offset: -2px;
	}

	@media (hover: hover) and (pointer: fine) {
		.result-add:hover:not(:disabled) {
			background: var(--surface);
		}
	}

	.result-add:active:not(:disabled) {
		background: var(--surface);
	}

	.result-add:disabled {
		cursor: default;
	}

	.result-art {
		width: var(--control);
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.result-copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.result-title {
		overflow: hidden;
		font-size: var(--text-body);
		font-weight: 620;
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.result-meta {
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.35;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	/* The pill is visual only now: the row button around it carries the
	   action and the accessible name. */
	.add-button {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		gap: var(--space-1);
		min-height: var(--control);
		min-width: 4.5rem;
		padding: 0 var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-pill);
		color: var(--muted);
		font-weight: 650;
		pointer-events: none;
	}

	@media (hover: hover) and (pointer: fine) {
		.result-add:hover:not(:disabled) .add-button {
			border-color: var(--line-strong);
			color: var(--ink);
		}
	}

	.result-add:active:not(:disabled) .add-button {
		border-color: var(--line-strong);
		color: var(--ink);
	}

	.result-add.added .add-button {
		border-color: color-mix(in oklab, var(--accent) 42%, var(--line));
		color: var(--accent);
	}

	.share-field {
		margin-top: var(--space-2);
	}

	.settings-body {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-4);
	}

	.setting-row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2) var(--space-4);
	}

	/* A flex item defaults to its min-content width, which for an unbroken
	   room name is the whole name. */
	.setting-row > div {
		min-width: 0;
	}

	.setting-name {
		font-size: var(--text-body);
		font-weight: 620;
		line-height: 1.35;
	}

	.rename {
		display: grid;
		gap: var(--space-3);
	}

	.danger-zone {
		padding-top: var(--space-3);
		border-top: 1px solid var(--line);
	}

	/* A lone text action lines up with the sheet edge, not its own padding. */
	.leave-section > .text-action,
	.danger-zone > .text-action {
		margin-inline-start: calc(var(--space-2) * -1);
	}

	/* ---- Invite and Party settings sheets (the Play on dialog pattern) ------ */
	.sheet-dialog {
		position: fixed;
		inset: 0;
		width: min(28rem, calc(100vw - 2 * var(--space-4)));
		max-width: min(28rem, calc(100vw - 2 * var(--space-4)));
		max-height: min(85dvh, 44rem);
		margin: auto;
		padding: 0;
		border: 1px solid var(--line-strong);
		border-radius: var(--radius-lg);
		background: var(--surface-raised);
		color: var(--ink);
		box-shadow: var(--shadow-2);
		overflow: hidden;
	}

	.sheet-dialog::backdrop {
		background: color-mix(in oklab, var(--bg) 70%, transparent);
	}

	@media (prefers-reduced-motion: no-preference) {
		.sheet-dialog[open] {
			animation: sheet-enter 160ms var(--ease-out) both;
		}
	}

	@keyframes sheet-enter {
		from {
			opacity: 0;
			transform: translateY(6px);
		}
		to {
			opacity: 1;
			transform: none;
		}
	}

	.sheet-shell {
		display: grid;
		gap: var(--space-3);
		padding: var(--space-4);
		max-height: inherit;
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	.sheet-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		min-height: var(--control);
	}

	.sheet-head h2 {
		font-size: var(--text-h2);
		letter-spacing: -0.02em;
	}

	.sheet-head h2:focus {
		outline: none;
	}

	.sheet-body {
		display: grid;
		gap: var(--space-5);
		grid-auto-rows: max-content;
		min-width: 0;
	}

	.sheet-section {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
	}

	.sheet-subhead {
		font-size: var(--text-body);
		font-weight: 650;
		line-height: 1.3;
	}

	/* One button width in the sheets: compact, on the leading edge. */
	.sheet-section > .button,
	.sheet-section > .actions {
		justify-self: start;
	}

	.qr-panel {
		display: grid;
		min-width: 0;
		padding-top: var(--space-2);
	}

	/* ---- Breakpoints: < 600, 600-1023, >= 1024 ----------------------------- */
	@media (width < 600px) {
		.listen-actions {
			margin-inline-start: 0;
			width: 100%;
		}

		.listen-primary {
			flex: 1;
		}
	}

	@media (min-width: 600px) {
		.now-card,
		.lobby-card,
		.invite-card,
		.state-card,
		.opening-card {
			padding: var(--space-5);
		}

		.now-art {
			width: 128px;
		}
	}

	@media (min-width: 1024px) {
		.lobby-cards {
			grid-template-columns: minmax(0, 1.12fr) minmax(0, 0.88fr);
			gap: var(--space-5);
		}

		/* Two columns, each its own stack: Now playing then Queue on the
		   left, People alone on the right. Rows are intrinsic heights, so
		   nothing stretches and no void opens under the shorter column. */
		.room-layout {
			grid-template-columns: minmax(24rem, 1fr) minmax(18rem, 22rem);
			grid-template-areas:
				'now people'
				'queue people';
		}

		.now-card {
			grid-area: now;
			min-width: 0;
		}

		.queue-section {
			grid-area: queue;
		}

		.people-area {
			grid-area: people;
			min-width: 0;
		}
	}

	@media (min-width: 1280px) {
		.now-art {
			width: 152px;
		}
	}
</style>
