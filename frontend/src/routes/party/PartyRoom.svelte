<script lang="ts">
	import { afterNavigate, goto } from '$app/navigation';
	import { page } from '$app/state';
	import { onMount, tick } from 'svelte';
	import Icon from '#lib/components/Icon.svelte';
	import QrCode from '#lib/components/QrCode.svelte';
	import Switch from '#lib/components/Switch.svelte';
	import { network } from '#lib/state/network.svelte.ts';
	import { partyGuest } from '#lib/state/party-guest.svelte.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { startPartyFromCurrentPlayer } from '#lib/state/party-start.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import { stationAvailability } from '#lib/state/station-availability.svelte.ts';
	import { isolateName } from '#lib/state/guest-name.ts';
	import {
		isPublicRoom,
		partyDestination,
		partyLink,
		type PartySnapshot
	} from '#lib/state/party.ts';
	import PartyGuestPanel from './PartyGuestPanel.svelte';
	import PartyJoinedList from './PartyJoinedList.svelte';

	type Destination = { id: string; invite: string };
	type Screen = 'lobby' | 'invite' | 'opening' | 'hub' | 'lost' | 'dead';

	// Start in the opening skeleton for a room URL instead of flashing the
	// lobby shell before the room snapshot arrives (and shifting layout).
	const initialRoomId = page.url.pathname === '/party' ? page.url.searchParams.get('room') : null;
	let target = $state<Destination | null>(
		initialRoomId && /^[A-Za-z0-9_-]{1,128}$/.test(initialRoomId)
			? { id: initialRoomId, invite: '' }
			: null
	);
	let failedId = $state<string | null>(null);
	let joinDead = $state(false);
	let deadInvite = $state('');
	let inviteError = $state('');
	let badLink = $state(false);
	let joinBusy = $state(false);
	let roomNameInput = $state('');
	let linkInput = $state('');
	let localNotice = $state('');
	let localError = $state('');
	let shareField = $state<HTMLInputElement>();
	let showShareLink = $state(false);
	let showQr = $state(false);
	let canShare = $state(false);
	let confirmRotate = $state(false);
	let confirmEnd = $state(false);
	let confirmLeave = $state(false);
	let renaming = $state(false);
	let nameDraft = $state('');
	let nameError = $state('');
	let announcement = $state('');
	let pendingInvite = $state<Destination | null>(null);
	let joiningOther = $state(false);
	let showReconnectBanner = $state(false);
	let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
	let localNoticeTimer: ReturnType<typeof setTimeout> | null = null;

	let room = $derived(partySession.room);
	let online = $derived(network.online && !session.offline);
	let host = $derived(Boolean(room?.host));
	let radioSelected = $derived(room?.source === 'radio');
	let radioAvailable = $derived(stationAvailability.enabled || radioSelected);
	let shareUrl = $derived(
		room && partySession.invite
			? partyLink(window.location.origin, room.id, partySession.invite).href
			: ''
	);
	let screen = $derived.by((): Screen => {
		if (room) return 'hub';
		if (joinDead) return 'dead';
		if (partySession.phase === 'opening' || partySession.phase === 'joining') return 'opening';
		if (target?.invite) return 'invite';
		if (partySession.phase === 'ended' || partySession.phase === 'unavailable') return 'lost';
		return 'lobby';
	});
	let listeningCount = $derived(room?.members.filter((member) => member.online).length ?? 0);
	let actionBusy = $derived(partySession.busy || joinBusy);
	let currentSummary = $derived.by(() => {
		const item = player.current;
		if (radioSelected) return 'Live Radio is playing';
		if (item) return `Starting with ${item.title} and your queue`;
		return 'Your player is ready to share';
	});
	// The first event-stream connect takes a moment after a snapshot. Wait
	// before showing the reconnect banner so a normal load does not flash a
	// banner and shift the hub down (and back up when live arrives).
	$effect(() => {
		const waiting = Boolean(room && online && !partySession.live);
		if (!waiting) {
			showReconnectBanner = false;
			if (reconnectTimer) {
				clearTimeout(reconnectTimer);
				reconnectTimer = null;
			}
			return;
		}
		if (!reconnectTimer && !showReconnectBanner) {
			reconnectTimer = setTimeout(() => {
				reconnectTimer = null;
				if (room && online && !partySession.live) showReconnectBanner = true;
			}, 1200);
		}
		return () => {
			if (reconnectTimer) {
				clearTimeout(reconnectTimer);
				reconnectTimer = null;
			}
		};
	});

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
			partySession.dismissGuestLink();
			clearTimeout(localNoticeTimer ?? undefined);
		};
	});

	function announce(message: string): void {
		announcement = message;
	}

	function setLocalNotice(message: string): void {
		localNotice = message;
		clearTimeout(localNoticeTimer ?? undefined);
		localNoticeTimer = setTimeout(() => {
			if (localNotice === message) localNotice = '';
		}, 4000);
	}

	async function focusSelector(selector: string): Promise<void> {
		await tick();
		for (let waited = 0; waited <= 2000; waited += 50) {
			const el = document.querySelector<HTMLElement>(selector);
			if (el && !(el instanceof HTMLButtonElement && el.disabled)) {
				el.focus({ preventScroll: true });
				return;
			}
			await new Promise((resolve) => setTimeout(resolve, 50));
		}
	}

	function readDestination(): void {
		const url = new URL(window.location.href);
		const next = partyDestination(url);
		if (next && !next.invite) {
			const held = partyGuest.heldInvite(next.id);
			if (held) next.invite = held;
		}
		badLink = false;
		// A dead-invite state belongs to the destination that failed. Moving to
		// a different invite (or a fresh invite link) clears it; dropping the
		// hash from that same failed URL after sign-in must keep it on screen.
		if (next && next.invite && (target?.id !== next.id || target.invite !== next.invite)) {
			inviteError = '';
			joinDead = false;
			deadInvite = '';
		}
		if (!next) {
			pendingInvite = null;
			if (partySession.room) {
				target = { id: partySession.room.id, invite: '' };
				if (url.searchParams.has('room')) {
					void goto(partyLink(window.location.origin, partySession.room.id), {
						replace: true,
						shallow: true
					});
				}
			} else {
				target = null;
			}
			return;
		}
		if (next.invite) {
			if (partySession.room?.id === next.id && partySession.phase === 'joined') {
				target = { id: next.id, invite: '' };
				void goto(partyLink(window.location.origin, next.id), { replace: true, shallow: true });
				return;
			}
			if (partySession.room && partySession.room.id !== next.id && partySession.phase === 'joined') {
				pendingInvite = next;
				target = { id: partySession.room.id, invite: '' };
				if (url.searchParams.get('room') !== partySession.room.id) {
					void goto(partyLink(window.location.origin, partySession.room.id), {
						replace: true,
						shallow: true
					});
				}
				return;
			}
			if (target?.id === next.id && target.invite === next.invite) return;
			target = next;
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
		target = { id: destination.id, invite: '' };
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
				failedId = null;
				target = { id: destination.id, invite: '' };
				joinDead = false;
				deadInvite = '';
				// Joining is the user gesture: begin listening on this device and
				// land in the real shared player instead of a Party page.
				partySession.listen();
				const route = partySession.currentIndex >= 0 ? '/now-playing' : partyLink(window.location.origin, destination.id);
				await goto(route, { replace: true });
				return;
			}
			const status = partySession.lastStatus;
			if (status === 404 || status === 410 || status === 403) {
				partyGuest.consumeInvite(destination.id);
				failedId = destination.id;
				target = { id: destination.id, invite: '' };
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
			const left = await partySession.leave();
			if (!left) return;
			pendingInvite = null;
			target = destination;
			await goto(partyLink(window.location.origin, destination.id, destination.invite), {
				replace: true,
				shallow: true
			});
			await joinRoom();
		} finally {
			joiningOther = false;
		}
	}

	async function stayInRoom(): Promise<void> {
		pendingInvite = null;
		announce('Stayed in the party.');
	}

	async function createRoom(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		localError = '';
		if (!online || actionBusy) return;
		const created = await startPartyFromCurrentPlayer({ name: roomNameInput });
		if (created) {
			target = { id: created.id, invite: '' };
			roomNameInput = '';
			await goto(partyLink(window.location.origin, created.id), { replace: true });
		} else {
			localError = partySession.error || 'Could not start a party. Try again.';
		}
	}

	async function pasteLink(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		localError = '';
		badLink = false;
		let url: URL;
		try {
			url = new URL(linkInput.trim());
		} catch {
			badLink = true;
			localError = 'Paste a full Buzz party link.';
			return;
		}
		if (url.origin !== window.location.origin) {
			localError = 'That link is for another server.';
			return;
		}
		const destination = partyDestination(url);
		if (!destination) {
			badLink = true;
			localError = 'This invite link is incomplete. Ask the host for a new copy.';
			return;
		}
		linkInput = '';
		if (destination.invite) {
			if (partySession.room && partySession.room.id !== destination.id) {
				pendingInvite = destination;
				return;
			}
			target = destination;
			await goto(partyLink(window.location.origin, destination.id, destination.invite), {
				replace: true,
				shallow: true
			});
			return;
		}
		if (partySession.room?.id === destination.id) {
			target = { id: destination.id, invite: '' };
			return;
		}
		await goto(partyLink(window.location.origin, destination.id), { replace: true, shallow: true });
	}

	async function copyInvite(): Promise<void> {
		if (!shareUrl) return;
		try {
			await navigator.clipboard.writeText(shareUrl);
			setLocalNotice('Invite link copied.');
		} catch {
			showShareLink = true;
			await tick();
			shareField?.focus();
			shareField?.select();
			setLocalNotice('Select the link and copy it.');
		}
	}

	async function shareInvite(): Promise<void> {
		if (!shareUrl) return;
		try {
			await navigator.share({ title: `Listen with me on Buzz`, url: shareUrl });
		} catch (cause) {
			if (cause instanceof DOMException && cause.name === 'AbortError') return;
			await copyInvite();
		}
	}

	async function rotateInvite(): Promise<void> {
		if (!host || !partySession.canWrite) return;
		if (!partySession.invite) {
			const ok = await partySession.rotateInvite();
			if (ok) {
				confirmRotate = false;
				setLocalNotice('New party link ready.');
			}
			return;
		}
		if (!confirmRotate) {
			confirmRotate = true;
			return;
		}
		const ok = await partySession.rotateInvite();
		confirmRotate = false;
		if (ok) {
			showShareLink = false;
			showQr = false;
			setLocalNotice('New party link ready. The old link no longer works.');
		}
	}

	async function startRename(): Promise<void> {
		if (!room || !host) return;
		nameDraft = room.name;
		nameError = '';
		renaming = true;
		await focusSelector('[data-focus="party-name-input"]');
	}

	async function saveRename(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		nameError = '';
		const name = nameDraft.trim();
		if (!name) {
			nameError = 'Give the party a name.';
			return;
		}
		const ok = await partySession.rename(name);
		if (ok) {
			renaming = false;
			announce('Party renamed.');
		} else {
			nameError = partySession.error || 'Could not rename the party.';
		}
	}

	async function toggleSource(): Promise<void> {
		if (!host || !partySession.canWrite) return;
		await partySession.setSource(radioSelected ? 'queue' : 'radio');
	}

	async function leaveParty(): Promise<void> {
		if (!confirmLeave) {
			confirmLeave = true;
			return;
		}
		const done = await partySession.leave();
		confirmLeave = false;
		if (done) await goto('/', { replace: true });
	}

	async function endParty(): Promise<void> {
		if (!host) return;
		if (!confirmEnd) {
			confirmEnd = true;
			return;
		}
		const done = await partySession.endRoom();
		confirmEnd = false;
		if (!done) return;
		await goto('/', { replace: true });
	}
</script>

<svelte:head>
	<title>{room ? `${isolateName(room.name)} · Party · Buzz` : 'Party · Buzz'}</title>
	{#if room && screen === 'hub'}
		<meta name="description" content={`Listen together in ${isolateName(room.name)} on Buzz.`} />
	{/if}
</svelte:head>

{#if screen === 'lobby'}
	<section class="party-lobby">
		<header class="page-header">
			<h1 class="page-header__title">Party</h1>
			<p class="lead">Invite people into your player and listen together.</p>
		</header>
		{#if !online}
			<p class="banner" role="status">You’re offline. Connect to start or join a party.</p>
		{/if}
		{#if badLink}
			<p class="alert" role="alert">This invite link is incomplete. Ask the host for a new copy.</p>
		{/if}
		{#if localError}<p class="alert" role="alert">{localError}</p>{/if}
		{#if partySession.notice}<p class="notice-line" role="status">{partySession.notice}</p>{/if}

		<div class="lobby-cards">
			<form class="lobby-card" onsubmit={createRoom}>
				<div class="card-head">
					<h2>Start a party</h2>
					<p class="hint">{currentSummary}</p>
				</div>
				<label class="field">
					<span>Party name (optional)</span>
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
				<p class="hint">Your current song and queue carry over. Everyone uses the normal player and library.</p>
			</form>

			<form class="lobby-card" onsubmit={pasteLink}>
				<div class="card-head">
					<h2>Join a party</h2>
					<p class="hint">Paste the link the host sent you.</p>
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
			<p class="lead">You’ll share one player and queue, and listen on your own device.</p>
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
			<h1>{partySession.phase === 'unavailable' ? 'Party unavailable' : 'Party ended'}</h1>
			<p>{partySession.error || 'This party is no longer available.'}</p>
		</div>
		<div class="actions">
			{#if partySession.retryable}
				<button class="button button--secondary" type="button" onclick={() => void openRoom()}>Try again</button>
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
			</div>
		</div>
	</section>
{:else if room}
	<div class="party-hub">
		<p class="sr-only" aria-live="polite">{announcement}</p>
		<header class="page-header hub-head">
			<div class="heading">
				<h1 class="page-header__title">{room.name}</h1>
				<p class="page-header__meta" role="status">
					You’re in · {listeningCount} {listeningCount === 1 ? 'person' : 'people'} here
					{#if !online} · Offline{:else if !partySession.live} · Reconnecting{/if}
				</p>
			</div>
			<div class="page-header__actions">
				<a class="button button--secondary" href="/now-playing">Shared player</a>
				<a class="button button--quiet" href="/queue">Queue</a>
			</div>
		</header>

		{#if !online}
			<p class="banner" role="status">You’re offline. Playback and edits are paused until you reconnect.</p>
		{:else if showReconnectBanner}
			<p class="banner" role="status">
				Reconnecting to the party… Changes are paused.
				<button class="text-action" type="button" onclick={() => partySession.reconnect()}>Reconnect</button>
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
						disabled={!online || !session.canMutate || actionBusy}
						onclick={joinOtherRoom}
					>
						{joiningOther ? 'Joining…' : host ? 'End party & join' : 'Leave & join'}
					</button>
					<button class="text-action" type="button" onclick={stayInRoom}>Stay</button>
				</div>
			</div>
		{/if}
		{#if localError}<p class="alert" role="alert">{localError}</p>{/if}
		{#if partySession.error}<p class="alert" role="alert">{partySession.error}</p>{/if}
		{#if partySession.notice}<p class="notice-line" role="status">{partySession.notice}</p>{/if}
		{#if localNotice}<p class="notice-line" role="status">{localNotice}</p>{/if}

		<div class="hub-grid">
			<section class="hub-card invite-card" aria-labelledby="invite-title">
				<header class="card-head">
					<h2 id="invite-title">Invite</h2>
					{#if host}<p class="hint">People who open this link join your player and queue.</p>{/if}
				</header>
				{#if host}
					<div class="party-link-block">
						<h3 id="party-link-title">Party link</h3>
						{#if partySession.invite}
							<p class="hint">Party link for Jellyfin accounts. It is shown only until you rotate it.</p>
						<div class="actions">
							{#if canShare}
								<button class="button button--primary" type="button" onclick={shareInvite}>Share</button>
							{/if}
							<button class="button button--secondary" type="button" onclick={copyInvite}>Copy link</button>
							<button
								class="button button--quiet qr-toggle"
								type="button"
								aria-expanded={showQr}
								aria-controls="party-room-qr"
								onclick={() => (showQr = !showQr)}
							>
								{showQr ? 'Hide QR code' : 'Show QR code'}
							</button>
						</div>
						{#if showShareLink}
							<input
								class="share-field"
								type="text"
								readonly
								value={shareUrl}
								bind:this={shareField}
								aria-label="Party link"
								onfocus={(event) => event.currentTarget.select()}
							/>
						{/if}
						{#if showQr}
							<div class="qr-wrap" id="party-room-qr">
								<QrCode value={shareUrl} label="QR code to join this party" />
							</div>
						{/if}
						<div class="actions secondary-actions">
							{#if !confirmRotate}
								<button class="button button--quiet" type="button" onclick={rotateInvite} disabled={!partySession.canWrite}>
									New link
								</button>
							{:else}
								<span class="hint">The old link stops working.</span>
								<button class="button button--danger" type="button" onclick={rotateInvite} disabled={!partySession.canWrite}>
									Create new link
								</button>
								<button class="button button--quiet" type="button" onclick={() => (confirmRotate = false)}>
									Cancel
								</button>
							{/if}
						</div>
						{:else}
							<p class="hint">The invite link was shown once and is not stored. Create a fresh link to invite someone.</p>
							<button class="button button--secondary" type="button" onclick={rotateInvite} disabled={!partySession.canWrite}>
								Create invite link
							</button>
						{/if}
					</div>
					<PartyGuestPanel
						{room}
						caps={partySession.capabilities}
						{canShare}
						busy={actionBusy}
						embedded
					/>
				{:else}
					<p class="hint">Ask the host for an invite if you want someone else to join.</p>
				{/if}
			</section>

			<section class="hub-card" aria-labelledby="permissions-title">
				<header class="card-head">
					<h2 id="permissions-title">What everyone can do</h2>
				</header>
				{#if host}
					<div class="setting-row">
						<div>
							<p class="setting-name" id="members-control-label">Members can control playback</p>
							<p class="hint" id="members-control-hint">Play, pause, seek, skip and start music from their library.</p>
						</div>
						<Switch
							checked={room.settings.membersCanControl}
							labelledby="members-control-label"
							describedby="members-control-hint"
							disabled={!partySession.canWrite}
							onchange={(next) => void partySession.setMembersCanControl(next)}
						/>
					</div>
					<div class="setting-row">
						<div>
							<p class="setting-name" id="members-add-label">Members can add songs</p>
							<p class="hint" id="members-add-hint">Add songs and playlists to the shared queue.</p>
						</div>
						<Switch
							checked={room.settings.membersCanAdd}
							labelledby="members-add-label"
							describedby="members-add-hint"
							disabled={!partySession.canWrite}
							onchange={(next) => void partySession.setMembersCanAdd(next)}
						/>
					</div>
				{:else}
					<p class="hint">
						{room.settings.membersCanControl ? 'You can control playback.' : 'Only the host controls playback.'}
						{' '}
						{room.settings.membersCanAdd ? 'You can add songs.' : 'Only the host can add songs.'}
					</p>
				{/if}
				{#if host && radioAvailable}
					<div class="setting-row">
						<div>
							<p class="setting-name">Listening source</p>
							<p class="hint">{radioSelected ? 'Live Radio' : 'Shared queue'}</p>
							{#if radioSelected}<p class="hint">Guests can’t listen to Live Radio.</p>{/if}
						</div>
						<button
							class="button button--secondary"
							type="button"
							disabled={!partySession.canWrite}
							onclick={toggleSource}
						>
							{radioSelected ? 'Switch to queue' : 'Switch to Live Radio'}
						</button>
					</div>
				{/if}
			</section>

			<div class="hub-card people-card">
				<PartyJoinedList {room} announce={announce} />
			</div>

			<section class="hub-card" aria-labelledby="settings-title">
				<header class="card-head">
					<h2 id="settings-title">Party settings</h2>
				</header>
				{#if host}
					{#if renaming}
						<form class="rename" onsubmit={saveRename} novalidate>
							<label class="field">
								<span>Party name</span>
								<input
									type="text"
									data-focus="party-name-input"
									bind:value={nameDraft}
									maxlength={40}
									autocomplete="off"
								/>
							</label>
							{#if nameError}<p class="alert" role="alert">{nameError}</p>{/if}
							<div class="actions">
								<button class="button button--primary" type="submit" disabled={actionBusy}>Save name</button>
								<button
									class="button button--quiet"
									type="button"
									onclick={() => {
										renaming = false;
										nameError = '';
									}}
								>
									Cancel
								</button>
							</div>
						</form>
					{:else}
						<div class="setting-row">
							<div>
								<p class="setting-name">Party name</p>
								<p class="hint">{room.name}</p>
							</div>
							<button class="button button--secondary" type="button" onclick={startRename}>Rename</button>
						</div>
					{/if}
					<div class="danger-zone">
						{#if !confirmEnd}
							<button class="button button--danger" type="button" onclick={endParty}>End party</button>
						{:else}
							<p class="hint">This ends the party for everyone, including guests.</p>
							<div class="actions">
								<button class="button button--danger" type="button" disabled={actionBusy} onclick={endParty}>
									End party for everyone
								</button>
								<button class="button button--quiet" type="button" onclick={() => (confirmEnd = false)}>
									Cancel
								</button>
							</div>
						{/if}
					</div>
				{:else}
					<div class="danger-zone">
						{#if !confirmLeave}
							<button class="button button--danger" type="button" onclick={leaveParty}>Leave party</button>
						{:else}
							<p class="hint">You’ll stop hearing the party and return to your own player.</p>
							<div class="actions">
								<button class="button button--danger" type="button" disabled={actionBusy} onclick={leaveParty}>
									Leave party
								</button>
								<button class="button button--quiet" type="button" onclick={() => (confirmLeave = false)}>
									Cancel
								</button>
							</div>
						{/if}
					</div>
				{/if}
			</section>
		</div>
	</div>
{/if}

<style>
	.party-lobby,
	.party-hub {
		display: grid;
		gap: var(--space-5);
		max-width: 64rem;
		margin-inline: auto;
		min-width: 0;
	}
	.lead { color: var(--muted); max-width: 44rem; }
	.hint {
		color: var(--muted);
		font-size: 0.9rem;
		line-height: 1.45;
		margin: 0;
		overflow-wrap: anywhere;
	}
	.lobby-cards {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(min(100%, 20rem), 1fr));
		gap: var(--space-4);
	}
	.lobby-card, .hub-card, .invite-card, .state-card, .opening-card {
		display: grid;
		align-content: start;
		gap: var(--space-3);
		min-width: 0;
		padding: var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
		background: var(--surface);
	}
	.card-head { display: grid; gap: var(--space-1); }
	.card-head h2 { margin: 0; font-size: 1.05rem; }
	.hub-grid {
		display: grid;
		grid-template-columns: repeat(auto-fit, minmax(min(100%, 22rem), 1fr));
		gap: var(--space-4);
		align-items: start;
	}
	.hub-head {
		display: flex;
		flex-wrap: wrap;
		align-items: flex-end;
		justify-content: space-between;
		gap: var(--space-3);
	}
	.heading { min-width: 0; }
	.page-header__title { overflow-wrap: anywhere; }
	.actions { display: flex; flex-wrap: wrap; align-items: center; gap: var(--space-2); }
	.secondary-actions { margin-top: var(--space-1); }
	.party-link-block { display: grid; gap: var(--space-2); min-width: 0; }
	.party-link-block h3 { margin: 0; font-size: var(--text-body); font-weight: 650; line-height: 1.3; }
	.qr-toggle {
		flex-basis: 100%;
		justify-content: flex-start;
		padding-inline: 0;
		text-align: start;
	}
	.setting-row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		padding-block: var(--space-2);
		border-top: 1px solid var(--line);
	}
	.setting-row:first-of-type { border-top: 0; }
	.setting-row > div { min-width: 0; flex: 1 1 12rem; }
	.setting-name { margin: 0 0 var(--space-1); font-weight: 650; }
	.share-field {
		width: 100%;
		min-height: var(--control);
		padding: 0 var(--space-3);
		border: 1px solid var(--line);
		border-radius: var(--radius-sm);
		background: var(--bg);
		color: var(--ink);
		font: inherit;
	}
	.qr-wrap { max-width: 16rem; }
	.banner, .alert, .notice-line {
		margin: 0;
		padding: var(--space-3);
		border-radius: var(--radius-sm);
		background: var(--surface);
		min-width: 0;
		overflow-wrap: anywhere;
	}
	.alert { color: var(--danger); }
	.invite-choice { display: grid; gap: var(--space-2); min-width: 0; }
	.invite-choice bdi { overflow-wrap: anywhere; }
	.rename { display: grid; gap: var(--space-3); }
	.danger-zone {
		display: grid;
		gap: var(--space-2);
		margin-top: var(--space-3);
		padding-top: var(--space-3);
		border-top: 1px solid var(--line);
	}
	.invite-screen, .state-card { max-width: 32rem; margin-inline: auto; }
	.state-card { grid-template-columns: auto minmax(0, 1fr); align-items: start; }
	.state-card .actions { grid-column: 1 / -1; }
	.state-mark { display: grid; place-items: center; width: var(--control); height: var(--control); border-radius: 50%; background: var(--surface-raised); }
	.state-copy h1 { margin: 0 0 var(--space-2); font-size: 1.2rem; }
	.opening-card { grid-template-columns: 4.5rem minmax(0, 1fr); align-items: center; }
	.opening-art { aspect-ratio: 1; border-radius: var(--radius-sm); }
	.opening-lines { display: grid; gap: var(--space-2); }
	.skeleton { background: var(--surface-raised); border-radius: var(--radius-sm); }
	.line { height: 0.9rem; }
	.line.short { width: 45%; }
	.people-card :global(.people-section) { padding: 0; border: 0; background: transparent; }
	@media (width < 600px) {
		.lobby-card, .hub-card { padding: var(--space-3); }
	}
</style>
