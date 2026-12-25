<script lang="ts">
	import { onDestroy } from 'svelte';
	import { request } from '#lib/api/client.ts';
	import type { Track } from '#lib/api/types.ts';
	import Artwork from '#lib/components/Artwork.svelte';
	import HeartButton from '#lib/components/HeartButton.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import PlaybackAlert from '#lib/components/PlaybackAlert.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import { formatDuration } from '#lib/format.ts';
	import DevicesButton from '#lib/components/DevicesButton.svelte';
	import { favorites } from '#lib/state/favorites.svelte.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { devices } from '#lib/devices/store.svelte.ts';
	import { playingOnLabel } from '#lib/devices/state.ts';
	import { playlistPicker, playlists } from '#lib/state/playlists.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import { safeInternalHref } from '#lib/url.ts';
	import NowPlayingBackdrop from './NowPlayingBackdrop.svelte';
	import NowPlayingPanel from './NowPlayingPanel.svelte';
	import type { NowPlayingTab } from './NowPlayingTabs.svelte';

	const TAB_KEY = 'music.nowPlayingTab';

	let partyQueue = $derived(partySession.room?.source === 'queue');
	let partyCanControl = $derived(partySession.canControl);
	let current = $derived(partyQueue ? partySession.currentItem : player.current);
	// Controller mode mirrors the active device; local mode is untouched.
	let ctrl = $derived(devices.remoteLive && !partySession.room);
	let remoteEntry = $derived(devices.remoteCurrent);
	// This device may have just been the player: its own copy of the same song
	// covers the moment before the full read of the remote one lands.
	let sameSongHere = $derived(
		ctrl && remoteEntry && current && current.id === remoteEntry.trackId ? current : null
	);
	let dispTrack = $derived(
		ctrl ? (devices.remoteTrack ?? sameSongHere?.track ?? null) : (current?.track ?? null)
	);
	let hasDispTrack = $derived(Boolean(current) || (ctrl && remoteEntry !== null));
	let dispPosition = $derived(
		partyQueue ? partySession.positionMs : ctrl ? devices.remotePositionMs : player.positionMs
	);
	let dispDuration = $derived(
		partyQueue
			? partySession.durationMs
			: ctrl
				? (devices.remoteTrack?.durationMs ?? remoteEntry?.durationMs ?? 0)
				: player.durationMs
	);
	let dispPlaying = $derived(
		partyQueue ? partySession.playing : ctrl ? devices.remotePlaying : player.playing
	);
	let deviceLine = $derived.by(() => {
		if (partyQueue) return partySession.live ? '' : 'Reconnecting…';
		if (!ctrl) return '';
		if (devices.connection === 'reconnecting') return 'Reconnecting…';
		if (devices.pendingTransfer?.blocked) {
			const target = devices.devices.find((d) => d.id === devices.pendingTransfer?.targetDeviceId);
			return target ? `Tap Play on ${target.name}` : 'Tap to play here';
		}
		const label = playingOnLabel(devices.activeDevice, devices.playback) ?? '';
		if (devices.activeDevice && !devices.activeDevice.online) return label ? `${label} · Away` : 'Away';
		return label;
	});
	let progress = $derived(
		dispDuration > 0 ? Math.min(100, (dispPosition / dispDuration) * 100) : 0
	);
	let title = $derived(
		ctrl && remoteEntry ? remoteEntry.title : (current?.title ?? 'Nothing playing')
	);
	let subtitle = $derived(
		ctrl && remoteEntry ? remoteEntry.subtitle || 'Song' : (current?.subtitle ?? 'Choose a track.')
	);
	let favoriteFailure = $derived(dispTrack ? favorites.failureFor(dispTrack.id) : null);
	let playContext = $derived(partyQueue ? partySession.playContext : player.playContext);
	let contextTitle = $derived(playContext?.title ?? 'Queue');
	let contextHref = $derived(
		safeInternalHref(playContext?.href ?? (playContext ? undefined : '/queue'))
	);

	let activeTab = $state<NowPlayingTab>(readTab());
	let announcement = $state('');
	let announceTimer: ReturnType<typeof setTimeout> | null = null;

	let detailsFrame = $state<HTMLDivElement>();
	let detailsContent = $state<HTMLParagraphElement>();
	let detailsOverflow = $state(false);
	let moreDetails = $state(false);
	let stageDetailsFrame = $state<HTMLDivElement | null>(null);
	let stageDetailsContent = $state<HTMLParagraphElement | null>(null);
	let stageDetailsOverflow = $state(false);

	function readTab(): NowPlayingTab {
		try {
			return localStorage.getItem(TAB_KEY) === 'related' ? 'related' : 'upnext';
		} catch {
			return 'upnext';
		}
	}

	function selectTab(tab: NowPlayingTab): void {
		activeTab = tab;
	}

	function announce(message: string): void {
		announcement = '';
		if (announceTimer) clearTimeout(announceTimer);
		announceTimer = setTimeout(() => {
			announcement = message;
			announceTimer = null;
		}, 30);
	}

	$effect(() => {
		try {
			localStorage.setItem(TAB_KEY, activeTab);
		} catch {
			// The active tab is a device convenience.
		}
	});

	onDestroy(() => {
		if (announceTimer) clearTimeout(announceTimer);
	});

	function measureDetails(): void {
		if (!detailsFrame) return;
		const overflow = detailsFrame.scrollWidth - detailsFrame.clientWidth;
		detailsOverflow = overflow > 1;
		moreDetails = overflow - detailsFrame.scrollLeft > 1;
	}

	$effect(() => {
		if (!detailsFrame || !detailsContent) return;
		measureDetails();
		const observer = new ResizeObserver(measureDetails);
		observer.observe(detailsFrame);
		observer.observe(detailsContent);
		return () => observer.disconnect();
	});

	function measureStageDetails(): void {
		const frame = stageDetailsFrame;
		const content = stageDetailsContent;
		if (!frame || !content) return;
		stageDetailsOverflow = frame.scrollWidth - frame.clientWidth > 1;
	}

	$effect(() => {
		const frame = stageDetailsFrame;
		const content = stageDetailsContent;
		current;
		if (!frame || !content) return;
		measureStageDetails();
		const observer = new ResizeObserver(measureStageDetails);
		observer.observe(frame);
		observer.observe(content);
		return () => observer.disconnect();
	});

	function close(): void {
		// The layout animates a close the person asked for here; a browser or
		// swipe back gesture already has its own animation.
		const root = document.documentElement;
		root.dataset.npClose = '1';
		setTimeout(() => delete root.dataset.npClose, 1000);
		if (history.length > 1) history.back();
		else window.location.assign('/');
	}

	function playSimilar(): void {
		if (partySession.room) return;
		if (current) void player.playSimilar(current);
	}

	function togglePlay(): void {
		if (partySession.room) {
			partySession.toggleForListener();
			return;
		}
		if (ctrl) {
			if (devices.remoteBlocked || devices.playback?.blocked) {
				devices.showNotice(
					devices.activeDevice ? `Tap Play on ${devices.activeDevice.name}` : 'Tap Play there'
				);
				return;
			}
			void devices.dispatch(dispPlaying ? 'pause' : 'play', undefined, {
				optimistic: { playing: !dispPlaying }
			});
			return;
		}
		void player.toggle();
	}

	function seekTo(positionMs: number): void {
		if (partyQueue) {
			if (partyCanControl) void partySession.seek(positionMs);
			return;
		}
		if (ctrl) {
			void devices.dispatch(
				'seek',
				{ positionMs: Math.max(0, Math.round(positionMs)) },
				{ optimistic: { positionMs: Math.max(0, Math.round(positionMs)) } }
			);
			return;
		}
		player.seek(positionMs);
	}

	function stepNext(): void {
		if (partyQueue) void partySession.next();
		else if (ctrl) void devices.dispatch('next');
		else void player.next();
	}

	function stepPrevious(): void {
		if (partyQueue) void partySession.previous();
		else if (ctrl) void devices.dispatch('previous');
		else void player.previous();
	}

	function showQueue(): void {
		selectTab('upnext');
		requestAnimationFrame(() =>
			document.getElementById('np-tab-upnext')?.focus({ preventScroll: true })
		);
	}

	async function addCurrentToPlaylist(): Promise<void> {
		const item = current;
		const accountKey = session.accountKey;
		if (!item || !accountKey || !session.canMutate) return;
		try {
			const track = item.track ?? (await request<Track>(`/tracks/${encodeURIComponent(item.id)}`));
			// A slow track lookup must not open the picker under another account.
			if (session.accountKey !== accountKey || !session.canMutate) return;
			playlistPicker.open([track]);
		} catch {
			playlists.notify("Couldn't load this song.");
		}
	}
</script>

<svelte:head>
	<title>Now Playing · Buzz</title>
</svelte:head>

<div class="now" class:idle={!hasDispTrack}>
	{#key session.accountKey}
		<NowPlayingBackdrop
			src={ctrl ? (devices.remoteArtUrl ?? sameSongHere?.artUrl ?? null) : current?.artUrl}
			accountKey={session.accountKey}
		/>
	{/key}

	<header class="top">
		<button
			class="icon-button close"
			type="button"
			aria-label="Close now playing"
			onclick={close}
		>
			<span class="mobile-only"><Icon name="chevron-down" size={22} /></span>
			<span class="desktop-only"><Icon name="chevron-left" size={22} /></span>
		</button>
		<div class="top-center">
			<!-- The page heading. With a track it is read, not shown, on phones
			     (the context line below is the visible title) and replaced by
			     the track title on desktop. -->
			<h1 class="top-title" class:sr-only={hasDispTrack}>Now Playing</h1>
			{#if hasDispTrack}
				<!-- One "Playing from": this line on phones and tablets, the panel
				     header (NowPlayingPanel) on desktop. -->
				<div class="crumb">
					<span class="crumb-label">Playing from</span>
					{#if contextHref}
						<a class="crumb-title" href={contextHref} title={contextTitle}>{contextTitle}</a>
					{:else}
						<span class="crumb-title" title={contextTitle}>{contextTitle}</span>
					{/if}
				</div>
			{/if}
		</div>
		{#if hasDispTrack}
			<div class="top-actions">
				<DevicesButton />
				<a class="icon-button mobile-only queue-link" href="/queue" aria-label="Queue">
					<Icon name="queue" size={20} />
				</a>
				<button
					class="icon-button desktop-only"
					type="button"
					aria-label="Add to playlist"
					title={session.canMutate ? 'Add to playlist' : 'Connect to change'}
					disabled={!session.canMutate}
					onclick={() => void addCurrentToPlaylist()}
				>
					<Icon name="plus" size={20} />
				</button>
				<button
					class="icon-button desktop-only"
					type="button"
					aria-label="Show Up next"
					onclick={showQueue}
				>
					<Icon name="queue" size={20} />
				</button>
			</div>
		{/if}
	</header>

	<div class="surface" class:empty={!hasDispTrack}>
		<section class="art-stage">
			<div class="art">
				<Artwork
					id={
						(ctrl ? (devices.remoteTrack?.album?.id ?? remoteEntry?.trackId) : current?.albumId) ??
						current?.id ??
						remoteEntry?.trackId ??
						'now-playing'
					}
					src={ctrl ? (devices.remoteArtUrl ?? sameSongHere?.artUrl ?? null) : current?.artUrl}
					decorative={false}
					label={`Artwork for ${title}`}
					eager
					crossfade
				/>
			</div>

			{#if hasDispTrack}
				<div class="stage-meta">
					<div class="stage-heading">
						<h1 class="stage-title" title={title}>{title}</h1>
						{#if dispTrack}
							<HeartButton item={dispTrack} />
						{/if}
					</div>
					<!-- svelte-ignore a11y_no_noninteractive_tabindex (keyboard scrolling when details overflow) -->
					<div
						class="stage-details-frame"
						class:more-details={stageDetailsOverflow}
						bind:this={stageDetailsFrame}
						role="region"
						aria-label="Track details"
						tabindex={stageDetailsOverflow ? 0 : undefined}
					>
						<p class="stage-details" bind:this={stageDetailsContent}>
							{#if dispTrack?.artist}
								<a href={`/artist/${dispTrack.artist.id}`}>{dispTrack.artist.name}</a>
								{#if dispTrack.album}
									<span aria-hidden="true">·</span>
									<a href={`/album/${dispTrack.album.id}`}>{dispTrack.album.title}</a>
								{/if}
							{:else}
								{subtitle}
							{/if}
						</p>
						<p class="device-line" aria-live="off">{deviceLine}</p>
					</div>
				</div>
			{/if}
		</section>

		<div class="panel">
			<div class="meta">
				<!-- Wraps to two lines with an ellipsis; two lines stay reserved so a
				     track change never moves the controls below. -->
				<div class="title-frame">
					<h2 title={title}>{title}</h2>
				</div>
				{#key current?.id}
					<!-- svelte-ignore a11y_no_noninteractive_tabindex (keyboard scrolling when details overflow) -->
					<div
						class="details-frame"
						class:more-details={moreDetails}
						bind:this={detailsFrame}
						role="region"
						aria-label="Track details"
						tabindex={detailsOverflow ? 0 : undefined}
						onscroll={measureDetails}
					>
						<p class="details" bind:this={detailsContent}>
							{#if dispTrack?.artist}
								<a href={`/artist/${dispTrack.artist.id}`}>{dispTrack.artist.name}</a>
								{#if dispTrack.album}
									<span aria-hidden="true">·</span>
									<a href={`/album/${dispTrack.album.id}`}>{dispTrack.album.title}</a>
								{/if}
							{:else}
								{subtitle}
							{/if}
						</p>
					</div>
				{/key}
			</div>

			<div class="seek">
				<span>{formatDuration(dispPosition)}</span>
				<input
					type="range"
					min="0"
					max={Math.max(0, dispDuration)}
					value={dispPosition}
					step="1000"
					disabled={!hasDispTrack || (partyQueue ? !partyCanControl : player.leased)}
					aria-label="Seek"
					aria-valuetext={`${formatDuration(dispPosition)} of ${formatDuration(dispDuration)}`}
					style={`--seek-progress:${progress}%`}
					oninput={(event) => seekTo(Number(event.currentTarget.value))}
				/>
				<span>{formatDuration(dispDuration)}</span>
			</div>

			<div class="transport">
				<button
					class="icon-button mobile-action"
					type="button"
					aria-label="Play similar"
					disabled={!current || ctrl || player.lockedByParty || Boolean(partySession.room)}
					onclick={playSimilar}
				>
					<Icon name="sparkle" size={20} />
				</button>
				<button
					class="icon-button"
					type="button"
					aria-label="Previous"
					disabled={!hasDispTrack || (partyQueue ? !partyCanControl : player.leased)}
					onclick={stepPrevious}
				>
					<Icon name="previous" size={24} />
				</button>
				<button
					class="play"
					type="button"
					aria-label={dispPlaying ? 'Pause' : 'Play'}
					disabled={!hasDispTrack || (!partyQueue && player.lockedByParty)}
					aria-busy={ctrl ? false : partyQueue ? partySession.audioState === 'loading' : player.buffering}
					onclick={togglePlay}
				>
					<Icon name={dispPlaying ? 'pause' : 'play'} size={26} filled />
				</button>
				<button
					class="icon-button"
					type="button"
					aria-label="Next"
					disabled={!hasDispTrack || (partyQueue ? !partyCanControl : player.leased)}
					onclick={stepNext}
				>
					<Icon name="next" size={24} />
				</button>
				{#if dispTrack}
					<div class="mobile-action">
						<HeartButton item={dispTrack} />
					</div>
				{/if}
			</div>

			{#if player.error && !partyQueue}
				<PlaybackAlert variant="panel" />
			{:else}
				<p class="status" class:error={Boolean(favoriteFailure)} aria-live="polite">
					{favoriteFailure ??
						devices.notice ??
						(partyQueue
							? (partySession.notice ||
								(!partySession.live
									? 'Reconnecting…'
									: partySession.audioProblem
										? partySession.audioProblem
										: !partySession.playing
											? 'Paused'
											: partySession.audioState === 'loading'
												? 'Connecting…'
												: 'Playing'))
							: ctrl
								? deviceLine
								: (player.notice ??
									(player.buffering
										? 'Buffering…'
										: player.playing
											? 'Playing'
											: current
												? 'Paused'
												: '')))}
				</p>
			{/if}

			<div class="secondary">
				<button class="np-pill" type="button" disabled={!current || ctrl || player.lockedByParty || Boolean(partySession.room)} onclick={playSimilar}>
					<Icon name="sparkle" size={18} />
					Play similar
				</button>
				<a class="np-pill" href="/queue">
					<Icon name="queue" size={18} />
					Queue
				</a>
				{#if dispTrack}
					<HeartButton item={dispTrack} />
				{/if}
			</div>
		</div>

		{#if hasDispTrack}
			<NowPlayingPanel active={activeTab} onselect={selectTab} onAnnounce={announce} />
		{/if}
	</div>

	{#if !hasDispTrack}
		<div class="np-empty">
			<StatePanel
				title="Nothing playing"
				message="Choose a track from your library."
				actionLabel="Browse library"
				actionHref="/library/albums"
			/>
		</div>
	{/if}

	<p class="sr-only" aria-live="polite">{announcement}</p>
</div>

<style>
	:global(#main-content:has(.now)) {
		isolation: isolate;
	}

	/* Animate the content without turning the page frame into the backdrop's containing block. */
	:global(.page-frame.route-enter:has(.now)) {
		animation: none;
	}

	.now {
		display: grid;
		gap: var(--space-4);
		max-width: 46rem;
		margin-inline: auto;
	}

	/* The right side holds two 44 px buttons (Play on, Queue), so both sides
	   get two controls of room: the centred "Playing from" line never runs
	   under a button, and stays centred on the screen. */
	.top {
		display: grid;
		grid-template-columns: calc(var(--control) * 2) minmax(0, 1fr) calc(var(--control) * 2);
		align-items: center;
		gap: var(--space-2);
	}

	.top .close {
		justify-self: start;
	}

	.top-center {
		display: grid;
		justify-items: center;
		min-width: 0;
	}

	.top-title {
		font-size: var(--text-meta);
		font-weight: 650;
		text-align: center;
		letter-spacing: 0.02em;
	}

	/* Phones and tablets: the one "Playing from" line, centered in the bar. */
	.crumb {
		display: grid;
		justify-items: center;
		gap: var(--space-1);
		min-width: 0;
		max-width: 100%;
		text-align: center;
	}

	.crumb-label {
		color: var(--muted);
		font-size: var(--text-caption);
		line-height: 1.2;
	}

	/* The line box is a full 44 px hit area; the negative margin takes the extra
	   height back so the top bar keeps its compact look. */
	.crumb-title {
		max-width: 100%;
		overflow: hidden;
		margin-block: calc((var(--control) - 1.25 * var(--text-meta)) / -2);
		color: var(--ink);
		font-size: var(--text-meta);
		font-weight: 600;
		line-height: var(--control);
		text-decoration: none;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	@media (hover: hover) and (pointer: fine) {
		a.crumb-title:hover {
			text-decoration: underline;
			text-underline-offset: 0.18em;
		}
	}

	.top-actions {
		display: flex;
		align-items: center;
		justify-content: flex-end;
	}

	.surface {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		justify-items: center;
		align-content: center;
		gap: var(--space-5);
		padding-block: var(--space-2) var(--space-3);
	}

	/* Nothing playing: no fake cover, seek bar or disabled transport at any
	   width; the empty state below carries the way back to the library. */
	.surface.empty {
		display: none;
	}

	.art-stage {
		width: 100%;
	}

	.art {
		position: relative;
		width: min(100%, 78vw, 40svh, 32rem);
		margin-inline: auto;
		border-radius: var(--radius-md);
		overflow: hidden;
		box-shadow: var(--shadow-art);
	}

	.stage-meta {
		display: none;
	}

	.np-empty {
		display: grid;
		align-content: center;
		justify-items: stretch;
		width: min(100%, 36rem);
		min-height: 50svh;
		margin-inline: auto;
	}

	.panel {
		display: grid;
		gap: var(--space-4);
		width: min(100%, 32rem);
	}

	.meta {
		--np-title-size: var(--text-h1);
		display: grid;
		align-content: center;
		gap: var(--space-2);
		min-width: 0;
		min-block-size: calc(2.4 * var(--np-title-size) + var(--control) + var(--space-2));
	}

	/* The title and credits share a reserved block so the transport stays put. */
	.title-frame {
		width: 100%;
		min-width: 0;
		font-size: var(--np-title-size);
		line-height: 1.2;
	}

	.title-frame h2 {
		display: -webkit-box;
		-webkit-box-orient: vertical;
		-webkit-line-clamp: 2;
		line-clamp: 2;
		overflow: hidden;
		font-size: inherit;
		line-height: inherit;
		overflow-wrap: break-word;
	}

	@media (prefers-reduced-motion: no-preference) {
		:global(.page-frame.route-enter) .now > :is(.top, .surface) {
			animation: now-playing-enter var(--motion-route) var(--ease-out) both;
		}
	}

	@keyframes now-playing-enter {
		from {
			transform: translateY(4px);
		}
		to {
			transform: translateY(0);
		}
	}

	.details-frame {
		min-width: 0;
		overflow-x: auto;
		overscroll-behavior-x: contain;
		scrollbar-width: none;
	}

	.details-frame::-webkit-scrollbar {
		display: none;
	}

	.details-frame.more-details:not(:focus-within) {
		mask-image: linear-gradient(to right, black calc(100% - var(--space-4)), transparent);
	}

	.details {
		display: flex;
		width: max-content;
		min-block-size: var(--control);
		align-items: center;
		gap: var(--space-2);
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.3;
		white-space: nowrap;
	}

	/* Credits are links: give them a full 44 px target. */
	.details a {
		display: inline-flex;
		align-items: center;
		min-height: var(--control);
		color: var(--muted);
		text-decoration: none;
	}

	.details a:focus-visible {
		outline-offset: -2px;
	}

	@media (hover: hover) and (pointer: fine) {
		.details a:hover {
			color: var(--ink);
			text-decoration: underline;
		}
	}

	.seek {
		display: grid;
		grid-template-columns: auto minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-2);
	}

	.seek span {
		color: var(--muted);
		font-size: var(--text-caption);
		font-variant-numeric: tabular-nums;
	}

	.seek span:last-child {
		text-align: right;
	}

	input[type='range'] {
		appearance: none;
		width: 100%;
		height: var(--control);
		background: transparent;
	}

	input[type='range']::-webkit-slider-runnable-track {
		height: 3px;
		border-radius: var(--radius-pill);
		background: linear-gradient(
			to right,
			var(--accent) var(--seek-progress),
			var(--line-strong) var(--seek-progress)
		);
	}

	input[type='range']::-webkit-slider-thumb {
		appearance: none;
		width: 14px;
		height: 14px;
		margin-top: -5.5px;
		border-radius: 50%;
		background: var(--ink);
	}

	input[type='range']::-moz-range-track {
		height: 3px;
		border-radius: var(--radius-pill);
		background: var(--line-strong);
	}

	input[type='range']::-moz-range-progress {
		height: 3px;
		border-radius: var(--radius-pill);
		background: var(--accent);
	}

	input[type='range']::-moz-range-thumb {
		width: 14px;
		height: 14px;
		border: 0;
		border-radius: 50%;
		background: var(--ink);
	}

	input[type='range']:disabled {
		opacity: 0.45;
	}

	.transport {
		display: flex;
		align-items: center;
		justify-content: center;
		gap: var(--space-4);
	}

	.transport .mobile-action {
		display: none;
	}

	.play {
		display: grid;
		place-items: center;
		width: 62px;
		height: 62px;
		border-radius: 50%;
		background: var(--accent);
		color: var(--accent-ink);
	}

	@media (hover: hover) and (pointer: fine) {
		.play:hover:not(:disabled) {
			background: var(--accent-hover);
		}
	}

	.play:active:not(:disabled) {
		background: var(--accent-hover);
	}

	.play:disabled {
		background: var(--surface);
		color: var(--faint);
	}

	.device-line {
		min-height: 1.3em;
		margin: 0;
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.status {
		min-height: 1.2em;
		color: var(--muted);
		font-size: var(--text-meta);
		text-align: center;
	}

	.status.error {
		color: var(--danger);
	}

	.secondary {
		display: flex;
		flex-wrap: wrap;
		justify-content: center;
		gap: var(--control-gap);
	}

	.np-pill {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2);
		min-height: var(--control);
		padding: 0 var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-pill);
		background: transparent;
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 600;
		text-decoration: none;
	}

	.np-pill:disabled {
		opacity: 0.55;
	}

	@media (hover: hover) and (pointer: fine) {
		a.np-pill:hover,
		.np-pill:hover:not(:disabled) {
			border-color: var(--line-strong);
			color: var(--ink);
		}
	}

	a.np-pill:active,
	.np-pill:active:not(:disabled) {
		border-color: var(--line-strong);
		color: var(--ink);
	}

	/* Phones, and landscape devices too short for the stacked layout: one
	   five-slot transport row (Play similar, Previous, Play/Pause, Next, Like). */
	@media (width < 600px),
		(orientation: landscape) and (width >= 600px) and (height <= 500px) {
		.secondary {
			display: none;
		}

		.transport {
			display: grid;
			/* Keep equal side tracks when the last track has no Like action. */
			grid-template-columns:
				repeat(2, minmax(44px, 1fr))
				clamp(44px, calc(100% - 176px), 62px)
				repeat(2, minmax(44px, 1fr));
			justify-items: center;
			justify-self: center;
			width: min(100%, 22rem);
			gap: 0;
		}

		.transport .mobile-action {
			display: grid;
		}

		.play {
			width: 100%;
			height: auto;
			aspect-ratio: 1;
		}
	}

	/* Short phones (320x568 and similar): a slightly smaller cover and tighter
	   gaps keep Play/Pause on the first screen. The two title lines stay
	   reserved; only their size follows the height. */
	@media (width < 600px) and (height < 700px) {
		.surface {
			gap: var(--space-3);
		}

		.art {
			width: min(100%, 78vw, 40svh, 32rem);
		}

		.panel {
			gap: var(--space-3);
		}

		.meta {
			--np-title-size: var(--text-h2);
		}
	}

	/* Landscape tablets under the two-pane width: a smaller cover keeps the
	   title and controls in one screen. */
	@media (width >= 600px) and (width < 1024px) and (orientation: landscape) {
		.surface {
			padding-block: var(--space-4) var(--space-3);
		}

		.art {
			width: min(100%, 44vw, 52svh, 34rem);
		}

		.panel {
			width: min(100%, 34rem);
			padding-inline: var(--space-4);
		}
	}

	@media (orientation: landscape) and (width >= 600px) and (height <= 500px) {
		.now {
			gap: var(--space-2);
		}

		.surface {
			grid-template-columns: minmax(0, 1fr) minmax(0, 1.4fr);
			align-items: center;
			gap: var(--space-5);
			padding-block: var(--space-2) var(--space-3);
		}

		.art {
			width: min(100%, 46svh, 18rem);
		}

		.panel {
			width: 100%;
			gap: var(--space-2);
			padding-inline: 0;
		}

		.meta {
			--np-title-size: var(--text-h2);
		}
	}

	@media (width < 1024px) {
		.desktop-only {
			display: none !important;
		}
	}

	/* One Queue entry point: the pill row below the transport wherever it is
	   shown (tablets), the top icon where it is not (phones, short landscape). */
	@media (width >= 600px) and (width < 1024px) and (orientation: portrait),
		(width >= 600px) and (width < 1024px) and (orientation: landscape) and (height > 500px) {
		.queue-link {
			display: none !important;
		}
	}

	@media (min-width: 1024px) {
		.mobile-only {
			display: none !important;
		}

		:global(#main-content:has(.now)) {
			display: flex;
			flex-direction: column;
			height: calc(100dvh - var(--player-height));
			min-height: 0;
			padding: 0;
			overflow: hidden;
		}

		:global(#main-content:has(.now) .page-frame) {
			flex: 1 1 auto;
			min-height: 0;
			max-width: none;
			margin: 0;
		}

		.now {
			--np-panel: 360px;
			--np-gap: var(--space-5);
			--np-panel-pad: var(--space-5);
			--np-art-max: 360px;
			/* The top bar sits --chrome-top (24 px) below the window edge, level
			   with the sidebar's "Music" header, then 8 px before the panes. */
			--np-top: calc(var(--chrome-top) + var(--control) + var(--space-2));
			height: 100%;
			max-width: none;
			margin: 0;
			padding: calc(var(--safe-top) + var(--chrome-top)) var(--space-5) 0;
			grid-template-rows: var(--control) minmax(0, 1fr);
			gap: var(--space-2);
		}

		.top {
			height: var(--control);
			grid-template-columns: var(--control) minmax(0, 1fr) auto;
			gap: var(--space-2);
		}

		.top-center {
			justify-items: start;
		}

		/* With a track, "Playing from" lives in the panel header and the title
		   under the cover, so the top bar carries only the controls. */
		.top-title,
		.crumb {
			display: none;
		}

		.now.idle .top-title {
			display: block;
		}

		.top-actions {
			gap: var(--space-1);
		}

		.surface {
			display: grid;
			grid-template-columns: minmax(0, 1fr) var(--np-panel);
			justify-items: stretch;
			align-content: stretch;
			align-items: stretch;
			gap: var(--np-gap);
			min-height: 0;
			padding-block: 0;
		}

		.art-stage {
			container-type: size;
			display: flex;
			flex-direction: column;
			align-items: center;
			justify-content: center;
			gap: var(--space-4);
			min-height: 0;
			padding-block: var(--space-1) var(--space-4);
			overflow: hidden;
			--np-art: min(
				100%,
				var(--np-art-max),
				calc(100dvh - var(--player-height) - var(--np-top) - 220px - var(--safe-top))
			);
		}

		.art {
			flex: none;
			width: var(--np-art);
			margin: 0;
		}

		/* One title line, ellipsised (the full title is the tooltip and the
		   panel's current block), so a long title never changes the height of
		   the block under the cover, which the stage centres. */
		.stage-meta {
			display: grid;
			gap: var(--space-2);
			justify-items: start;
			width: var(--np-art);
			min-width: 0;
			padding-bottom: var(--space-1);
		}

		.stage-title {
			display: -webkit-box;
			width: 100%;
			overflow: hidden;
			font-size: calc(var(--text-h1) * 0.75);
			line-height: 1.15;
			line-clamp: 1;
			-webkit-box-orient: vertical;
			-webkit-line-clamp: 1;
			overflow-wrap: break-word;
		}

		.stage-heading {
			display: grid;
			grid-template-columns: minmax(0, 1fr) auto;
			align-items: center;
			width: 100%;
			gap: var(--control-gap);
		}

		.stage-details-frame {
			width: 100%;
			min-width: 0;
			overflow-x: auto;
			overscroll-behavior-x: contain;
			scrollbar-width: none;
		}

		.stage-details-frame.more-details:not(:focus-within) {
			mask-image: linear-gradient(to right, black calc(100% - var(--space-4)), transparent);
		}

		.stage-details {
			display: flex;
			width: max-content;
			align-items: center;
			gap: var(--space-2);
			color: var(--muted);
			font-size: var(--text-body);
			line-height: 1.3;
			white-space: nowrap;
		}

		.stage-details a {
			display: inline-flex;
			align-items: center;
			min-height: var(--control);
			color: var(--muted);
			text-decoration: none;
		}

		.stage-details a:focus-visible {
			outline-offset: -2px;
		}

		@media (hover: hover) and (pointer: fine) {
			.stage-details a:hover {
				color: var(--ink);
				text-decoration: underline;
			}
		}

		.panel {
			display: none;
		}

		.np-empty {
			place-items: center;
			min-height: 0;
			height: 100%;
			width: 100%;
			justify-items: center;
		}
	}

	@media (min-width: 1280px) {
		.now {
			--np-panel: 384px;
			--np-art-max: 480px;
			padding-inline: var(--page-gutter);
		}

		.art-stage {
			--np-art: min(
				100%,
				var(--np-art-max),
				calc(100dvh - var(--player-height) - var(--np-top) - 180px - var(--safe-top))
			);
		}

		.stage-title {
			font-size: calc(var(--text-h1) * 0.75);
		}
	}

	@media (min-width: 1440px) {
		.now {
			--np-panel: 400px;
			--np-gap: var(--space-6);
			--np-art-max: 520px;
		}
	}
</style>
