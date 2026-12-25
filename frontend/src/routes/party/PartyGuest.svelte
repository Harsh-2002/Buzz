<script lang="ts">
	import { onMount, tick } from 'svelte';
	import Icon from '#lib/components/Icon.svelte';
	import { formatCount, formatDuration, formatTotalDuration } from '#lib/format.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { GUEST_NAME_MAX, isolateName } from '#lib/state/guest-name.ts';
	import { partyGuest, type GuestEnd } from '#lib/state/party-guest.svelte.ts';
	import type { PartyGuestSearchItem } from '#lib/state/party.ts';
	import PartyTransport from './PartyTransport.svelte';

	/**
	 * The guest seat of the same Jam room members see: a join card (a name
	 * given once), then the room itself — now playing with transport, the
	 * queue with Add songs, and People. There is no artwork and no link
	 * into the member app, and the guest never sees a library or track id:
	 * search answers with opaque tokens. Listening on this phone starts by
	 * itself when the host allows it; one tap only when the browser blocks
	 * autoplay. The page around it (the layout's guest branch) draws no
	 * navigation or member player.
	 */

	let nameInput = $state('');
	let nameField = $state<HTMLInputElement>();
	let confirmLeave = $state(false);
	let changingName = $state(false);
	let nameDraft = $state('');
	let confirmForget = $state(false);
	let wait = $state(0);
	let waitTimer: ReturnType<typeof setInterval> | undefined;
	let guestAudioEl = $state<HTMLAudioElement>();
	let addOpen = $state(false);
	let seekOpen = $state(false);
	let seekAt = $state<number | null>(null);
	let searchValue = $state('');
	let searchResults = $state<PartyGuestSearchItem[]>([]);
	let searchStatus = $state('');
	let searching = $state(false);
	let searchGeneration = 0;
	let searchTimer: ReturnType<typeof setTimeout> | undefined;
	let noticeTimer: ReturnType<typeof setTimeout> | undefined;

	let room = $derived(partyGuest.room);
	let radioSelected = $derived(room?.source === 'radio');
	let online = $derived(network.online);
	let end = $derived(partyGuest.end);
	let entry = $derived(partyGuest.currentEntry);
	let position = $derived(partyGuest.positionMs);
	let duration = $derived(entry?.durationMs ?? 0);
	let queueDuration = $derived(room?.entries.reduce((sum, item) => sum + item.durationMs, 0) ?? 0);
	let seekValue = $derived(seekAt ?? position);
	let seekProgress = $derived(duration > 0 ? Math.min(100, (seekValue / duration) * 100) : 0);
	let ownName = $derived(room?.members.find((member) => member.id === room.you)?.name ?? '');
	let rememberedJoin = $derived(Boolean(partyGuest.identityName) && !partyGuest.promptForName);
	let reconnecting = $derived(Boolean(room && online && !partyGuest.live));
	let joinBlocked = $derived(partyGuest.busy || wait > 0);
	let playState = $derived.by(() => {
		if (!room || !entry) return '';
		return room.playback.playing ? 'Playing' : 'Paused';
	});
	let listeningCount = $derived(room?.members.filter((member) => member.online).length ?? 0);
	let guestListenStatus = $derived.by(() => {
		if (!room?.guestAudio.enabled) return '';
		if (!partyGuest.listeningRequested) return 'Not listening';
		if (!room.playback.entryId) return 'Audio starts with the next song.';
		switch (partyGuest.guestAudioState) {
			case 'playing':
				return 'Listening';
			case 'loading':
				return 'Connecting…';
			case 'paused':
				return room.playback.playing ? 'Reconnecting…' : 'Paused.';
			case 'blocked':
				return 'Tap to listen';
			case 'unavailable':
				return 'This song can’t play on this phone.';
			case 'error':
				return 'Audio stopped. Try again.';
			default:
				return room.playback.playing ? 'Reconnecting…' : 'Paused.';
		}
	});
	let announcement = $derived.by(() => {
		if (!room) return '';
		if (!entry) return 'Nothing is playing.';
		const by = entry.artist ? ` by ${entry.artist}` : '';
		return `${room.playback.playing ? 'Now playing' : 'Paused'}: ${entry.title}${by}`;
	});

	const ENDS: Record<GuestEnd, { title: string; text: string; action?: string }> = {
		invalid: {
			title: 'This link isn’t working',
			text: 'It may have expired, been replaced, or been copied incompletely. Ask the host for a new link.'
		},
		reopen: {
			title: 'Open the link again',
			text: 'This link needs to be opened again from the host. Reloading this page removes the invitation, so use the host’s original message or ask them to share it again.'
		},
		private: {
			title: 'The host made this party private',
			text: 'Ask the host for an invite to join again.'
		},
		full: {
			title: 'The party is full',
			text: 'There’s no space for another guest yet. Try again in a moment, or ask the host.',
			action: 'Try again'
		},
		removed: {
			title: 'You were removed',
			text: 'The host removed you from this party. You can’t rejoin from this browser.'
		},
		ended: {
			title: 'The party has ended',
			text: 'Thanks for listening. Ask the host for a new link to join another party.'
		},
		idle: {
			title: 'You were away for a while',
			text: 'Your session ended. Open the guest link again to rejoin.'
		},
		expired: {
			title: 'Your session ended',
			text: 'Open the guest link again to rejoin.'
		},
		left: {
			title: 'You left this party',
			text: 'Open the guest link again if you want to come back.'
		},
		unavailable: {
			title: 'Can’t reach the party',
			text: 'Check your connection and try again.',
			action: 'Try again'
		}
	};

	onMount(() => {
		partyGuest.start();
		return () => {
			clearInterval(waitTimer);
			clearTimeout(searchTimer);
			clearTimeout(noticeTimer);
			partyGuest.dispose();
		};
	});

	// Move focus to the new heading when the screen changes, like every route.
	let lastScreen = '';
	$effect(() => {
		const screen = `${partyGuest.phase}:${partyGuest.end ?? ''}`;
		if (screen === lastScreen) return;
		const first = lastScreen === '';
		lastScreen = screen;
		if (first || partyGuest.phase === 'joining') return;
		void focusHeading();
	});

	$effect(() => {
		// Count a rate-limit pause down so the button wakes up on its own.
		clearInterval(waitTimer);
		const until = partyGuest.retryUntil;
		const update = () => (wait = Math.max(0, until - Date.now()));
		update();
		if (until > Date.now()) waitTimer = setInterval(update, 500);
		return () => clearInterval(waitTimer);
	});

	$effect(() => {
		if (partyGuest.nameError && partyGuest.phase === 'join') void focusName();
	});

	// The <audio> element mounts only after the tap; hand it to the store,
	// which builds the controller and starts playback inside the gesture.
	$effect(() => {
		partyGuest.attachGuestAudio(guestAudioEl ?? null);
	});

	$effect(() => {
		// “Not you? Change name”: start the field from the remembered name.
		if (partyGuest.promptForName && !nameInput && partyGuest.identityName) {
			nameInput = partyGuest.identityName;
		}
	});

	$effect(() => {
		const entryId = room?.playback.entryId;
		seekAt = null;
		seekOpen = false;
		void entryId;
	});

	$effect(() => {
		const message = partyGuest.notice;
		if (!message) return;
		clearTimeout(noticeTimer);
		noticeTimer = setTimeout(() => {
			if (partyGuest.notice === message) partyGuest.notice = '';
		}, 4000);
	});

	async function focusHeading(): Promise<void> {
		await tick();
		const heading = document.querySelector<HTMLElement>('#main-content h1');
		if (!heading) return;
		heading.setAttribute('tabindex', '-1');
		heading.focus({ preventScroll: true });
	}

	async function focusName(): Promise<void> {
		await tick();
		nameField?.focus({ preventScroll: true });
	}

	function listenOnPhone(): void {
		partyGuest.listenOnPhone();
	}

	function retryListen(): void {
		partyGuest.retryGuestListening();
	}

	function stopListening(): void {
		partyGuest.stopGuestListening();
	}

	async function submitSeek(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (!room?.playback.entryId || seekAt === null) return;
		const value = seekAt;
		await partyGuest.updatePlayback(room.playback.entryId, room.playback.playing, value);
		seekAt = null;
	}

	function scheduleSearch(): void {
		clearTimeout(searchTimer);
		const term = searchValue.trim();
		if (term.length < 2) {
			searchGeneration += 1;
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
		const generation = ++searchGeneration;
		searching = true;
		searchStatus = 'Searching…';
		try {
			const items = await partyGuest.searchSongs(term);
			if (generation !== searchGeneration) return;
			searchResults = items;
			searchStatus = items.length
				? `${items.length} ${items.length === 1 ? 'result' : 'results'} for “${term}”`
				: `No songs match “${term}”.`;
		} catch (cause) {
			if (generation !== searchGeneration) return;
			searchStatus =
				cause instanceof Error && cause.message ? cause.message : 'Could not search.';
		} finally {
			if (generation === searchGeneration) searching = false;
		}
	}

	async function addResult(item: PartyGuestSearchItem): Promise<void> {
		if (partyGuest.queuedTokens.includes(item.token)) return;
		await partyGuest.addSong(item.token, item.title);
	}

	async function openAdd(): Promise<void> {
		addOpen = true;
		await tick();
		document
			.querySelector<HTMLElement>('[data-guest-add-search]')
			?.scrollIntoView({ block: 'nearest', behavior: 'auto' });
		document.querySelector<HTMLInputElement>('[data-guest-add-search]')?.focus({ preventScroll: true });
	}

	async function toggleAdd(): Promise<void> {
		if (addOpen) {
			addOpen = false;
			await tick();
			document.querySelector<HTMLElement>('[data-focus="guest-add-toggle"]')?.focus({ preventScroll: true });
			return;
		}
		await openAdd();
	}

	function submit(event: SubmitEvent): void {
		event.preventDefault();
		if (rememberedJoin) void partyGuest.join();
		else void partyGuest.join(nameInput);
	}

	async function beginChangeName(): Promise<void> {
		nameDraft = ownName;
		changingName = true;
		await tick();
		document.querySelector<HTMLElement>('[data-focus="guest-name-draft"]')?.focus({ preventScroll: true });
	}

	async function submitChangeName(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		if (await partyGuest.changeName(nameDraft)) changingName = false;
	}

	async function askForget(): Promise<void> {
		confirmForget = true;
		await tick();
		document.querySelector<HTMLElement>('[data-focus="forget-confirm"]')?.focus({ preventScroll: true });
	}

	async function keepRemembered(): Promise<void> {
		confirmForget = false;
		await tick();
		document.querySelector<HTMLElement>('[data-focus="forget"]')?.focus({ preventScroll: true });
	}

	async function forgetMe(): Promise<void> {
		if (await partyGuest.forgetMe()) {
			confirmForget = false;
			changingName = false;
			nameInput = '';
			await tick();
			document.querySelector<HTMLElement>('#main-content h1')?.focus({ preventScroll: true });
		}
	}

	async function leave(): Promise<void> {
		const left = await partyGuest.leave();
		if (left) confirmLeave = false;
	}

	async function askLeave(): Promise<void> {
		confirmLeave = true;
		await tick();
		document.querySelector<HTMLElement>('[data-focus="leave-confirm"]')?.focus({ preventScroll: true });
	}

	async function keepStaying(): Promise<void> {
		confirmLeave = false;
		await tick();
		document.querySelector<HTMLElement>('[data-focus="leave"]')?.focus({ preventScroll: true });
	}

	function endAction(): void {
		if (end === 'unavailable') partyGuest.retry();
		else partyGuest.tryAgain();
	}

	function initials(name: string): string {
		const parts = name.trim().split(/\s+/).filter(Boolean);
		if (!parts.length) return '?';
		const first = Array.from(parts[0])[0] ?? '';
		const last = parts.length > 1 ? (Array.from(parts[parts.length - 1])[0] ?? '') : '';
		return `${first}${last}`.toUpperCase() || '?';
	}

	function joinMeta(...parts: Array<string | null | undefined | false>): string {
		return parts.filter(Boolean).join(' · ');
	}
</script>

<svelte:head>
	<title>{room ? `${isolateName(room.name)} · Buzz` : 'Join this party · Buzz'}</title>
	<!-- The page address can hold a bearer link; never leak it and never index it. -->
	<meta name="referrer" content="no-referrer" />
	<meta name="robots" content="noindex, nofollow" />
</svelte:head>

<div class="guest-page" data-guest-page data-phase={partyGuest.phase}>
	<p class="sr-only" role="status" aria-live="polite" aria-atomic="true">{announcement}</p>

	{#if partyGuest.phase === 'starting'}
		<section class="starting" aria-busy="true" aria-live="polite">
			<p class="sr-only">Opening the party…</p>
			<div class="starting-card">
				<div class="skeleton line short"></div>
				<div class="skeleton line long"></div>
				<div class="skeleton line"></div>
			</div>
		</section>
	{:else if partyGuest.phase === 'join' || partyGuest.phase === 'joining'}
		<section class="join">
			<header class="page-header">
				<h1 class="page-header__title">Join this party</h1>
				<p class="lead">
					{#if rememberedJoin}
						You’ve been invited to listen along. This device is remembered as
						<bdi>{partyGuest.identityName}</bdi>. You don’t need an account.
					{:else}
						You’ve been invited to listen along. Pick a name the others will see. You don’t need an
						account.
					{/if}
				</p>
			</header>

			<form class="join-card" onsubmit={submit} novalidate>
				{#if rememberedJoin}
					<button class="button button--primary" type="submit" disabled={joinBlocked}>
						{#if partyGuest.busy}Joining…{:else}Join as <bdi>{partyGuest.identityName}</bdi>{/if}
					</button>
					<button
						class="text-action"
						type="button"
						disabled={partyGuest.busy}
						onclick={() => partyGuest.promptName()}
					>
						Not you? Change name
					</button>
				{:else}
					<label class="field">
						<span>Your name</span>
						<input
							type="text"
							bind:this={nameField}
							bind:value={nameInput}
							maxlength={GUEST_NAME_MAX}
							autocomplete="nickname"
							autocapitalize="words"
							spellcheck="false"
							placeholder="Sam"
							aria-invalid={partyGuest.nameError ? 'true' : undefined}
							aria-describedby={partyGuest.nameError ? 'guest-name-error' : 'guest-join-hint'}
							disabled={partyGuest.busy}
						/>
					</label>
					{#if partyGuest.nameError}
						<p class="field-error" id="guest-name-error" role="alert">{partyGuest.nameError}</p>
					{/if}
					<button class="button button--primary" type="submit" disabled={joinBlocked}>
						{partyGuest.busy ? 'Joining…' : 'Join this party'}
					</button>
				{/if}
				{#if !online}
					<p class="banner" role="status">You’re offline. Connect to join.</p>
				{/if}
				{#if partyGuest.formError}
					<p class="alert" role="alert">{partyGuest.formError}</p>
				{/if}
				<p class="hint" id="guest-join-hint">
					You’ll hear the party on this phone, see the queue and who’s here, and can add songs.
				</p>
			</form>
		</section>
	{:else if partyGuest.phase === 'end' && end}
		{@const copy = ENDS[end]}
		<section class="state-card" role={end === 'left' ? 'status' : 'alert'} data-guest-end={end}>
			<span class="state-mark" aria-hidden="true">
				<Icon name={end === 'unavailable' || end === 'invalid' ? 'refresh' : 'album'} size={22} />
			</span>
			<div class="state-copy">
				<h1>{copy.title}</h1>
				{#if copy.text}<p>{copy.text}</p>{/if}
			</div>
			{#if copy.action && (end === 'unavailable' || partyGuest.canJoin)}
				<div class="actions">
					<button class="button button--secondary" type="button" onclick={endAction}>
						{copy.action}
					</button>
				</div>
			{/if}
		</section>
	{:else if room}
		<header class="page-header room-head">
			<h1 class="page-header__title">{room.name}</h1>
			<p class="page-header__meta connection" role="status">
				<span>You’re in · {listeningCount} {radioSelected ? 'here' : 'listening'}</span>{#if !online}
					<span aria-hidden="true">·</span>
					<span class="live-word offline">Offline</span>{:else if !partyGuest.live}
					<span aria-hidden="true">·</span>
					<span class="live-word reconnecting">Reconnecting</span>{/if}
			</p>
		</header>

		{#if !online}
			<p class="banner" role="status">You’re offline. The party will update when you reconnect.</p>
		{:else if reconnecting}
			<p class="banner" role="status">Reconnecting to the party…</p>
		{/if}
		{#if partyGuest.formError}<p class="alert" role="alert">{partyGuest.formError}</p>{/if}
		{#if partyGuest.notice}<p class="notice-line" role="status">{partyGuest.notice}</p>{/if}

		<div class="room-body">
			<section class="now-card" aria-labelledby="guest-now-title" data-guest-now>
				{#if radioSelected}
					<div class="now-top">
						<h2 id="guest-now-title" class="label">Live Radio</h2>
					</div>
					<p class="speaker">Only signed-in Party members can listen here. You’re still in the party.</p>
				{:else}
				<div class="now-top">
					<h2 id="guest-now-title" class="label">Now playing</h2>
					{#if playState}<span class="now-state">{playState}</span>{/if}
				</div>
				<div class="now-copy" class:now-copy--playing={Boolean(entry)}>
					{#if entry}
						<p class="track-title" data-guest-title>{entry.title}</p>
						<p class="track-meta">{entry.artist ?? 'Unknown artist'}</p>
						<div class="progress-row">
							<span class="time">{formatDuration(position)}</span>
							<span class="progress" aria-hidden="true">
								<span
									style={`transform:scaleX(${duration > 0 ? Math.min(1, position / duration) : 0})`}
								></span>
							</span>
							<span class="time">{formatDuration(duration)}</span>
						</div>
					{:else}
						<p class="track-title">Nothing playing</p>
						{#if partyGuest.canAdd}
							<p class="track-meta">Add a song to get started.</p>
							<button
								class="button button--quiet empty-add"
								type="button"
								data-focus="guest-add-empty"
								onclick={() => void openAdd()}
							>
								Add songs
							</button>
						{:else}
							<p class="track-meta">The host controls playback.</p>
						{/if}
					{/if}
				</div>
				{#if room.guestAudio.enabled}
					<div class="listen-row" data-guest-listen>
						<p class="listen-status" role="status">{guestListenStatus}</p>
						{#if !partyGuest.listeningRequested}
							<button class="button button--primary" type="button" onclick={listenOnPhone}>
								Listen on this phone
							</button>
						{:else if partyGuest.guestAudioState === 'blocked'}
							<button class="button button--primary" type="button" onclick={retryListen}>
								Listen on this phone
							</button>
						{:else if partyGuest.guestAudioState === 'error' || partyGuest.guestAudioState === 'unavailable'}
							<button class="button button--primary" type="button" onclick={retryListen}>Try again</button>
						{:else}
							<button class="button button--quiet" type="button" onclick={stopListening}>
								Stop listening
							</button>
						{/if}
					</div>
					{#if partyGuest.listeningRequested}
						<audio
							bind:this={guestAudioEl}
							data-guest-audio
							preload="auto"
							playsinline
							aria-hidden="true"
							class="sr-only"
						></audio>
					{/if}
				{:else}
					<p class="speaker">{room.guestAudio.message}</p>
				{/if}

				{#if entry}
					<PartyTransport
						playing={room.playback.playing}
						canPlay={true}
						canPrevious={Boolean(position > 3000 || partyGuest.previousEntry)}
						canNext={Boolean(partyGuest.nextEntry)}
						canWrite={partyGuest.canWrite && partyGuest.canControl}
						busy={partyGuest.writing}
						duration={duration}
						seekOpen={seekOpen}
						seekValue={seekValue}
						seekAt={seekAt}
						seekProgress={seekProgress}
						onPrevious={() => void partyGuest.previous()}
						onToggle={() => void partyGuest.togglePlayback()}
						onNext={() => void partyGuest.next()}
						onToggleSeek={() => (seekOpen = !seekOpen)}
						onSeekInput={(value) => (seekAt = value)}
						onSubmitSeek={(event) => void submitSeek(event)}
					/>
				{/if}
				{/if}
			</section>

			<section class="queue-section" aria-labelledby="guest-queue-title">
				<header class="section-head queue-head">
					<h2 id="guest-queue-title">Queue</h2>
					<span class="section-meta">
						{#if radioSelected}Paused · {/if}
						{formatCount(room.entries.length, 'song')}{queueDuration > 0
							? ` · ${formatTotalDuration(queueDuration)}`
							: ''}
					</span>
					{#if partyGuest.canAdd}
						<button
							class="button button--quiet add-toggle"
							type="button"
							data-focus="guest-add-toggle"
							aria-expanded={addOpen}
							aria-controls="guest-add-panel"
							onclick={() => void toggleAdd()}
						>
							Add songs
						</button>
					{/if}
				</header>
				{#if addOpen && partyGuest.canAdd}
					<div id="guest-add-panel" class="add-panel">
						{#if partyGuest.queueFull}
							<p class="banner" role="status">The queue is full. Remove a song to add another.</p>
						{:else}
							<form class="search" role="search" onsubmit={submitSearch}>
								<label class="field search-field">
									<span class="sr-only">Search songs</span>
									<input
										type="search"
										data-guest-add-search
										placeholder="Search songs"
										bind:value={searchValue}
										oninput={scheduleSearch}
										maxlength={80}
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
										{#each searchResults as item (item.token)}
											{@const queued = partyGuest.queuedTokens.includes(item.token)}
											<li class="result-row">
												<button
													class="result-add"
													class:added={queued}
													type="button"
													aria-label={queued ? `${item.title} is in the queue` : `Add ${item.title} to the party`}
													aria-disabled={queued ? 'true' : undefined}
													disabled={!partyGuest.canWrite || !partyGuest.canAdd || queued}
													onclick={() => void addResult(item)}
												>
													<span class="result-copy">
														<span class="result-title">{item.title}</span>
														<span class="result-meta">{joinMeta(item.artist ?? 'Unknown artist', item.album, item.durationMs ? formatDuration(item.durationMs) : null)}</span>
													</span>
													<span class="add-button" aria-hidden="true">
														{#if queued}<Icon name="check" size={15} /> In queue{:else}Add{/if}
													</span>
												</button>
											</li>
										{/each}
									</ul>
								{:else if !searching && !searchStatus}
									<p class="hint">Search for a song to add.</p>
								{/if}
							</div>
						{/if}
						<p class="hint add-cap">{room.entries.length} of {room.limits.entries} songs</p>
					</div>
				{/if}
				{#if room.entries.length}
					<ol class="queue">
						{#each room.entries as item, index (item.id)}
							{@const current = item.id === room.playback.entryId}
							<li class="queue-row" class:is-current={current} aria-current={current ? 'true' : undefined}>
								<span class="queue-index" aria-hidden="true">{index + 1}</span>
								<div class="queue-copy">
									<p class="queue-title">
										{item.title}
										{#if current && !radioSelected}<span class="now-tag">Now playing</span>{/if}
									</p>
									<p class="queue-meta">
										{joinMeta(
											item.artist ?? 'Unknown artist',
											item.durationMs ? formatDuration(item.durationMs) : null,
											item.by ? `Added by ${item.by}` : null
										)}
									</p>
								</div>
								<div class="queue-actions">
									{#if !radioSelected && !current}
										<button
											class="icon-button row-select"
											type="button"
											aria-label={`Play ${item.title}`}
											title="Play this song"
											data-focus={`guest-queue-select-${item.id}`}
											disabled={!partyGuest.canWrite || !partyGuest.canControl}
											onclick={() => void partyGuest.selectEntry(item.id)}
										>
											<Icon name="play" size={16} filled />
										</button>
									{/if}
									{#if !current && partyGuest.isOwnEntry(item.id)}
										<button
											class="icon-button row-action"
											type="button"
											aria-label={`Remove ${item.title} from the party`}
											data-focus={`guest-queue-remove-${item.id}`}
											disabled={!partyGuest.canWrite}
											onclick={() => void partyGuest.removeOwnEntry(item.id, item.title)}
										>
											<Icon name="close" size={16} />
										</button>
									{/if}
								</div>
							</li>
						{/each}
					</ol>
				{:else}
					<p class="empty-state">No songs yet.</p>
				{/if}
			</section>

			<section class="people-section" aria-labelledby="guest-people-title">
				<header class="section-head">
					<h2 id="guest-people-title">People</h2>
					<span class="section-meta" data-guest-count>
						{room.members.length} of {room.limits.members}
					</span>
				</header>
				<ul class="people">
					{#each room.members as person (person.id)}
						<li class="person">
							<span class="avatar" aria-hidden="true">{initials(person.name)}</span>
							<p class="person-name">
								<bdi class="name-text">{person.name}</bdi>
								{#if person.id === room.you}<span class="tag">You</span>{/if}
								{#if person.host}<span class="tag tag--host">Host</span>{/if}
								{#if person.kind === 'guest'}<span class="tag tag--guest">Guest</span>{/if}
							</p>
							<p class="presence" class:away={!person.online}>{person.online ? 'Here' : 'Away'}</p>
						</li>
					{/each}
				</ul>
			</section>

			<section class="leave-section">
				{#if changingName}
					<form class="rename" onsubmit={submitChangeName} novalidate>
						<label class="field">
							<span>Your name</span>
							<input
								type="text"
								data-focus="guest-name-draft"
								bind:value={nameDraft}
								maxlength={GUEST_NAME_MAX}
								autocomplete="nickname"
								autocapitalize="words"
								spellcheck="false"
								aria-invalid={partyGuest.nameError ? 'true' : undefined}
								aria-describedby={partyGuest.nameError ? 'guest-rename-error' : undefined}
								disabled={partyGuest.busy}
							/>
						</label>
						{#if partyGuest.nameError}
							<p class="field-error" id="guest-rename-error" role="alert">{partyGuest.nameError}</p>
						{/if}
						<div class="actions">
							<button class="button button--secondary" type="submit" disabled={partyGuest.busy}>
								Save name
							</button>
							<button
								class="text-action"
								type="button"
								disabled={partyGuest.busy}
								onclick={() => {
									changingName = false;
									partyGuest.nameError = '';
								}}
							>
								Cancel
							</button>
						</div>
					</form>
				{:else}
					<button class="text-action" type="button" disabled={partyGuest.busy} onclick={beginChangeName}>
						Change name
					</button>
				{/if}

				{#if confirmForget}
					<div class="confirm" role="group" aria-label="Confirm forgetting this device">
						<span>Forget you on this device? You’ll leave the party and this device won’t remember your name.</span>
						<button
							class="text-action danger"
							type="button"
							data-focus="forget-confirm"
							disabled={partyGuest.busy}
							onclick={forgetMe}
						>
							Forget me
						</button>
						<button class="text-action" type="button" onclick={keepRemembered}>Stay</button>
					</div>
				{:else}
					<button class="text-action" type="button" data-focus="forget" disabled={partyGuest.busy} onclick={askForget}>
						Forget me on this device
					</button>
				{/if}

				{#if confirmLeave}
					<div class="confirm" role="group" aria-label="Confirm leaving the party">
						<span>Leave this party?</span>
						<button
							class="text-action danger"
							type="button"
							data-focus="leave-confirm"
							disabled={partyGuest.busy}
							onclick={leave}
						>
							Leave party
						</button>
						<button class="text-action" type="button" onclick={keepStaying}>Stay</button>
					</div>
				{:else}
					<button class="text-action" type="button" data-focus="leave" onclick={askLeave}>
						Leave party
					</button>
				{/if}
			</section>
		</div>
	{/if}
</div>

<style>
	.guest-page {
		display: grid;
		gap: var(--space-5);
		align-content: start;
		width: 100%;
		max-width: 40rem;
		margin-inline: auto;
	}

	.guest-page > :global(.page-header) {
		margin-bottom: 0;
	}

	.room-body {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-6);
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
		padding: var(--space-3) var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
		background: color-mix(in oklab, var(--surface) 66%, transparent);
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.45;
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

	.field-error {
		margin-top: calc(var(--space-2) * -1);
		color: var(--danger);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	/* ---- Join ------------------------------------------------------------- */
	.join {
		display: grid;
		gap: var(--space-5);
	}

	.join-card,
	.starting-card {
		display: grid;
		gap: var(--space-4);
		padding: var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: transparent;
	}

	.join-card .button {
		justify-self: start;
	}

	.starting {
		padding-block: var(--space-4);
	}

	.starting-card {
		border-color: var(--line);
		background: none;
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

	/* ---- End states ------------------------------------------------------- */
	.state-card {
		display: grid;
		justify-items: center;
		align-content: start;
		gap: var(--space-4);
		max-width: 24rem;
		margin: clamp(var(--space-6), 14vh, 7rem) auto 0;
		text-align: center;
	}

	.state-mark {
		display: grid;
		place-items: center;
		width: calc(var(--control) + var(--space-2));
		height: calc(var(--control) + var(--space-2));
		border-radius: 50%;
		background: var(--surface);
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

	/* ---- Room ------------------------------------------------------------- */
	.connection {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-1) var(--space-2);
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

	.now-state {
		flex: none;
		padding: var(--space-1) var(--space-3);
		border: 1px solid var(--line);
		border-radius: var(--radius-pill);
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 620;
		line-height: 1.3;
	}

	/* While a song plays, reserve exactly one title line, the artist line
	   and the progress row: a change between ordinary one-line titles
	   never moves the queue, and a longer title simply grows the card
	   instead of leaving a permanent empty line under short ones. */
	.now-copy {
		display: grid;
		align-content: start;
		gap: var(--space-1);
		min-width: 0;
	}

	.now-copy--playing {
		min-height: calc(1.2 * var(--text-h2) + 1.4rem + var(--space-1) * 2 + 1.6rem);
	}

	.track-title {
		font-size: var(--text-h2);
		font-weight: 730;
		letter-spacing: -0.02em;
		line-height: 1.2;
		overflow-wrap: break-word;
		text-wrap: balance;
	}

	.track-meta {
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.4;
		overflow-wrap: break-word;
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

	.speaker {
		padding-top: var(--space-4);
		border-top: 1px solid var(--line);
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.45;
	}


	.listen-row {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-3);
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


	.listen-row .button {
		flex: none;
		min-height: var(--control);
	}

	/* Same as the host's Listen control: full width on phones. */
	@media (width < 600px) {
		.listen-row :global(.button) {
			width: 100%;
		}
	}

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

	.queue-section,
	.people-section {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
	}

	/* The row number is dropped when the queue column is narrow (a phone, or
	   large text): the title and artist keep the room. Same rule as the member
	   room's queue. */
	.queue-section {
		container: guest-queue / inline-size;
	}

	.queue {
		display: grid;
		gap: var(--space-1);
	}

	.queue-row {
		display: grid;
		grid-template-columns: 1.5rem minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-1) var(--space-3);
		min-height: var(--row);
		padding: var(--row-pad-y) var(--row-pad-x);
		border-radius: var(--radius-md);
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

	/* Keep this after the base `.queue-row` and `.queue-index` rules: at equal
	   specificity the later rule wins, and the base two-column template must
	   not outlive the hidden row number (it left the text a 24 px column). */
	@container guest-queue (width < 34rem) {
		.queue-row {
			grid-template-columns: minmax(0, 1fr) auto;
		}

		.queue-index {
			display: none;
		}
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
		overflow-wrap: break-word;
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

	.people {
		display: grid;
	}

	.person {
		display: grid;
		grid-template-columns: 40px minmax(0, 1fr);
		grid-template-areas:
			'avatar name'
			'avatar presence';
		column-gap: var(--space-3);
		row-gap: var(--space-1);
		align-items: center;
		padding: var(--space-3) 0;
		border-bottom: 1px solid var(--line);
	}

	.person:last-child {
		border-bottom: 0;
	}

	.avatar {
		display: grid;
		grid-area: avatar;
		place-items: center;
		width: 40px;
		height: 40px;
		border-radius: 50%;
		background: color-mix(in oklab, var(--accent) 16%, var(--surface));
		color: var(--accent);
		font-size: var(--text-meta);
		font-weight: 730;
		letter-spacing: 0.02em;
	}

	.person-name {
		display: flex;
		grid-area: name;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		font-size: var(--text-body);
		font-weight: 620;
		line-height: 1.3;
		min-width: 0;
	}

	/* A name is data, not copy: an unbroken name wraps inside its column. */
	.name-text {
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.tag {
		padding: 1px var(--space-2);
		border: 1px solid var(--line);
		border-radius: var(--radius-pill);
		color: var(--muted);
		font-size: var(--text-caption);
		font-weight: 650;
		line-height: 1.5;
	}

	.tag--host {
		border-color: color-mix(in oklab, var(--accent) 42%, var(--line));
		color: var(--accent);
	}

	.tag--guest {
		color: var(--ink);
	}

	.presence {
		grid-area: presence;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.presence.away {
		color: var(--faint);
	}

	.leave-section {
		display: grid;
		gap: var(--space-3);
		padding-top: var(--space-2);
		border-top: 1px solid var(--line);
	}

	.rename {
		display: grid;
		gap: var(--space-3);
		max-width: 24rem;
	}

	.leave-section > .text-action {
		margin-inline-start: calc(var(--space-2) * -1);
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
	}

	.confirm .text-action:first-of-type {
		margin-inline-start: auto;
	}


	.notice-line {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.45;
		overflow-wrap: anywhere;
	}

	.empty-add {
		justify-self: start;
		margin-top: var(--space-2);
		margin-inline-start: calc(var(--space-2) * -1);
	}

	.queue-head {
		justify-content: flex-start;
	}

	.queue-head .add-toggle {
		margin-inline-start: auto;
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

	/* Reserved, like the member room: typing never pushes the queue. */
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
		grid-template-columns: minmax(0, 1fr) auto;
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

	.queue-actions {
		display: flex;
		align-items: center;
		justify-content: flex-end;
		gap: var(--space-2);
	}

	.field {
		min-width: 0;
	}

	@media (min-width: 600px) {
		.join-card,
		.starting-card,
		.state-card,
		.now-card {
			padding: var(--space-5);
		}
	}
</style>
