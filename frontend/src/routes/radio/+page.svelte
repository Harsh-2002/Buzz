<script lang="ts">
	import { onMount } from 'svelte';
	import Icon from '#lib/components/Icon.svelte';
	import { formatDuration } from '#lib/format.ts';
	import { radio, retainRadio } from '#lib/radio/index.ts';
	import { stopStationOutput, toggleStationOutput } from '#lib/radio/device-output.svelte.ts';
	import { devices } from '#lib/devices/store.svelte.ts';
	import { player as musicPlayer } from '#lib/state/player.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import RadioArtwork from '#lib/radio/RadioArtwork.svelte';
	import { RadioVisualizer } from '#lib/radio/player/visualizer.svelte.ts';
	import { stationAvailability } from '#lib/state/station-availability.svelte.ts';

	const player = radio.player;
	const visualizer = new RadioVisualizer();
	let waveform = $state<HTMLCanvasElement>();
	let shareInput = $state<HTMLInputElement>();
	let shareUrl = $state('');
	let shareBusy = $state(false);
	let shareStatus = $state('');
	let playbackNotice = $state('');
	let expanded = $state(false);
	let standalone = $derived(!session.signedIn);
	let partyOwnsAudio = $derived(musicPlayer.leaseMode === 'party');
	let slot = $derived(radio.listeningSlot);
	let track = $derived(slot?.track ?? null);
	let station = $derived(radio.snapshot?.station);
	let next = $derived(radio.nextListeningSlot?.track ?? null);
	let recent = $derived(radio.snapshot?.recent
		.filter((item) => item.state !== 'aborted' && (!slot || item.startAtMs < slot.startAtMs))
		.slice(0, 5) ?? []);
	let round = $derived(radio.snapshot?.round);
	let queue = $derived(round?.entries.filter((entry) =>
		entry.trackId !== radio.snapshot?.next?.trackId && entry.trackId !== next?.id) ?? []);
	let visibleQueue = $derived(expanded ? queue : queue.slice(0, 3));
	let remaining = $derived(Math.max(0, radio.voteCap - radio.votesUsed));
	// Once Next is confirmed, ballots for the eligible waiting tracks carry
	// forward rather than reopening that selection.
	let votingClosed = $derived(!round || (!radio.snapshot?.next && round.cutoffAtMs <= radio.nowMs));
	let duration = $derived(slot ? Math.max(0, slot.endAtMs - slot.startAtMs) || slot.track.durationMs : 0);
	let position = $derived(slot
		? Math.max(0, Math.min(duration, (player.playheadTimeMs ?? radio.nowMs - player.joinDelayMs) - slot.startAtMs))
		: 0);
	let percent = $derived(duration > 0 ? (position / duration) * 100 : 0);
	let joining = $derived(['negotiating', 'loading', 'buffering', 'reconnecting'].includes(player.status));
	let playbackLabel = $derived.by(() => {
		if (devices.stationNeedsGesture) return 'Tap to listen';
		if (player.playing) return 'Pause';
		if (joining) return 'Cancel';
		if (player.status === 'blocked') return 'Tap to listen';
		if (player.status === 'error' || player.status === 'unsupported') return 'Retry audio';
		if (player.status === 'paused') return 'Resume';
		return 'Listen live';
	});
	let stationLabel = $derived(station?.status === 'on_air' ? 'On air'
		: station?.status === 'degraded' ? 'Interrupted' : station?.status === 'bed' ? 'Between tracks' : 'Starting up');
	let detail = $derived(player.status === 'idle' || player.status === 'playing'
		? '' : player.status === 'paused' ? 'Paused on this device' : player.hintText);

	onMount(() => {
		const release = retainRadio();
		return () => {
			visualizer.destroy();
			release();
		};
	});

	$effect(() => {
		if (waveform) return visualizer.attach(waveform);
	});

	$effect(() => {
		const audio = player.audioElement;
		const active = player.playing && player.status === 'playing';
		if (audio && waveform && active) visualizer.activate(audio);
		visualizer.setPlaying(active);
	});

	$effect(() => {
		const playback = player.session;
		visualizer.setHlsSource(player.audioElement ?? undefined,
			playback && playback.transport !== 'mp3' ? playback.url : null, () => player.audibleDateMs);
	});

	$effect(() => {
		if (shareInput) {
			shareInput.focus();
			shareInput.select();
		}
	});

	async function togglePlay(): Promise<void> {
		playbackNotice = await toggleStationOutput() ? '' : 'Couldn’t switch to Radio. Try again.';
		if (player.audioElement && !player.playing) visualizer.activate(player.audioElement);
	}

	async function share(): Promise<void> {
		const url = new URL('/radio', window.location.origin).href;
		shareBusy = true;
		shareUrl = '';
		shareStatus = '';
		try {
			if (navigator.share) {
				try {
					await navigator.share({ title: 'Radio', url });
					return;
				} catch (error) {
					if (error instanceof DOMException && error.name === 'AbortError') return;
				}
			}
			try {
				await navigator.clipboard.writeText(url);
				shareStatus = 'Radio link copied.';
			} catch {
				shareUrl = url;
			}
		} finally {
			shareBusy = false;
		}
	}
</script>

<svelte:head>
	<title>Radio · Buzz</title>
	<meta name="description" content="Listen to the live station and vote for what plays next." />
</svelte:head>

<div class="radio" class:standalone>
	<header class="station-heading">
		<h1 class="page-header__title">Radio</h1>
		{#if station}
			<div class="station-status">
				<span class="signal" class:on-air={station.status === 'on_air'}>{stationLabel}</span>
				<span>{station.listeners} {station.listeners === 1 ? 'listener' : 'listeners'}</span>
			</div>
		{/if}
	</header>

	{#if radio.connection === 'signed_out'}
		<section class="empty" aria-labelledby="station-access">
			<h2 id="station-access">Sign in to listen</h2>
			<p>This station is available to Buzz members.</p>
			<a class="button button--primary" href="/setup?from=radio">Sign in</a>
		</section>
	{:else if radio.gated || radio.connection === 'error' || radio.connection === 'unavailable'}
		<section class="empty" aria-labelledby="station-access">
			<h2 id="station-access">Radio unavailable</h2>
			{#if radio.connection !== 'unavailable'}<p>{radio.connectionMessage}</p>{/if}
			{#if radio.connection !== 'unavailable'}
				<button type="button" class="button button--secondary" onclick={() => radio.retryConnection()}>Retry</button>
			{/if}
		</section>
	{:else if !radio.snapshot}
		<p class="empty muted" role="status">Connecting to Radio…</p>
	{:else}
		<div class="station">
			<section class="stage" aria-labelledby="radio-track">
				<div class="cover"><RadioArtwork {track} eager /></div>
				<div class="player-copy">
					<div class="track-heading" dir="auto">
						<h2 id="radio-track">{track?.title ?? 'Waiting for a song'}</h2>
						<p class="artist">
							{track?.artist || (track ? 'Unknown artist' : 'Listen live when the next song starts.')}
							{#if track?.album}<span> · {track.album}</span>{/if}
						</p>
					</div>
					{#if track && duration > 0}
						<div class="timeline">
							<canvas bind:this={waveform} aria-hidden="true"></canvas>
							<div class="progress" role="progressbar" aria-label="Radio track progress"
								aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(percent)}
								aria-valuetext={`${formatDuration(position)} of ${formatDuration(duration)}`}>
								<div style:width={`${percent}%`}></div>
							</div>
							<div class="times" aria-hidden="true">
								<span>{formatDuration(position)}</span>
								<span>{formatDuration(duration)}</span>
							</div>
						</div>
					{/if}
					<div class="controls">
						<button type="button" class="button button--primary listen"
							disabled={!radio.snapshot.current || partyOwnsAudio} onclick={togglePlay}>
							<Icon name={joining ? 'close' : player.playing ? 'pause' : 'play'} size={20} />
							{playbackLabel}
						</button>
						<button type="button" class="button button--secondary icon-button"
							aria-label="Like on Radio" title="Like on Radio" aria-pressed={radio.isLiked}
							disabled={!track} onclick={() => radio.toggleLike()}>
							<Icon name="heart" size={20} filled={radio.isLiked} />
						</button>
						{#if stationAvailability.public}
							<button type="button" class="button button--secondary icon-button" aria-label="Share Radio"
								title="Share Radio" disabled={shareBusy} onclick={share}>
								<svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor"
									stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
									<path d="M12 15V3m-4 4 4-4 4 4M6 11H4v10h16V11h-2" />
								</svg>
							</button>
						{/if}
						{#if player.audioElement && !partyOwnsAudio && !joining}
							<button type="button" class="button button--secondary icon-button"
								aria-label="Stop listening" title="Stop listening" onclick={stopStationOutput}>
								<Icon name="close" size={18} />
							</button>
						{/if}
					</div>
					<div class="connection">
						{#if partyOwnsAudio}
							<p>Party is using this player. <a href="/party">Open Party</a></p>
						{/if}
						<span role="status">{playbackNotice || shareStatus || (radio.isConnectionWarning ? radio.connectionMessage : partyOwnsAudio ? '' : detail)}</span>
						{#if radio.isConnectionWarning}
							<button type="button" class="button button--quiet" onclick={() => radio.retryConnection()}>Retry updates</button>
						{/if}
					</div>
					{#if shareUrl}
						<label class="share-copy">Radio link <input bind:this={shareInput} readonly value={shareUrl} /></label>
					{/if}
				</div>
			</section>

			<div class="schedule">
				<section aria-labelledby="radio-next">
					<h2 id="radio-next">Next</h2>
					{#if next}
						<div class="entry">
							<div class="thumb"><RadioArtwork track={next} /></div>
							<div class="entry-copy" dir="auto">
								<p>{next.title}</p>
								<span>{next.artist}</span>
							</div>
						</div>
					{:else}
						<p class="muted">No track confirmed yet.</p>
					{/if}
				</section>

				<section aria-labelledby="radio-queue">
					<div class="section-heading">
						<h2 id="radio-queue">Queue</h2>
						{#if round}<span>{votingClosed ? 'Picking next…' : `${remaining} ${remaining === 1 ? 'vote' : 'votes'} left`}</span>{/if}
					</div>
					{#if queue.length}
						<ol class="queue" id="radio-queue-tracks">
							{#each visibleQueue as entry (entry.id)}
								<li class="entry">
									<div class="thumb"><RadioArtwork track={entry.track} /></div>
								<div class="entry-copy" dir="auto">
										<p>{entry.track.title}</p>
										<span>{entry.track.artist}</span>
									</div>
									<button type="button" class="button button--secondary vote" aria-pressed={entry.votedByMe}
										aria-label={`Vote for ${entry.track.title}, ${entry.voteCount} ${entry.voteCount === 1 ? 'vote' : 'votes'}`}
										disabled={entry.locked || votingClosed || (!remaining && !entry.votedByMe)}
										onclick={() => radio.toggleVote(entry.id)}>
										Vote <span aria-hidden="true">{entry.voteCount}</span>
									</button>
								</li>
							{/each}
						</ol>
						{#if queue.length > 3}
							<button type="button" class="button button--quiet button--flush" aria-expanded={expanded}
								aria-controls="radio-queue-tracks" onclick={() => (expanded = !expanded)}>
								{expanded ? 'Show fewer' : `Show all ${queue.length}`}
								<Icon name={expanded ? 'chevron-up' : 'chevron-down'} size={16} />
							</button>
						{/if}
					{:else}
						<p class="muted">No songs to vote on.</p>
					{/if}
				</section>
				{#if recent.length}
					<section aria-labelledby="radio-recent">
						<h2 id="radio-recent">Recently played</h2>
						<ol class="queue">
							{#each recent as item (item.id)}
								<li class="entry">
									<div class="thumb"><RadioArtwork track={item.track} /></div>
									<div class="entry-copy" dir="auto">
										<p>{item.track.title}</p>
										<span>{item.track.artist}</span>
									</div>
								</li>
							{/each}
						</ol>
					</section>
				{/if}
				<p class="detail" role="status">{radio.notice}</p>
			</div>
		</div>
	{/if}
</div>

<style>
	.radio { max-width: 70rem; margin-inline: auto; }
	.station-heading, .section-heading {
		display: flex;
		align-items: baseline;
		flex-wrap: wrap;
		justify-content: space-between;
		gap: var(--space-2) var(--space-4);
	}
	.station-heading { margin-block-end: var(--space-5); }
	.station-status { display: flex; align-items: baseline; gap: var(--space-1) var(--space-3); flex-wrap: wrap; }
	.standalone .station-heading { padding-block-end: var(--space-4); border-block-end: 1px solid var(--line); }
	.station-status, .section-heading > span, .times, .detail, .artist, .entry-copy span {
		color: var(--muted);
		font-size: var(--text-meta);
	}
	.signal {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2);
		font-weight: 650;
	}
	.signal::before {
		content: '';
		inline-size: 0.5em;
		block-size: 0.5em;
		border-radius: 50%;
		background: var(--faint);
	}
	.signal.on-air { color: var(--ink); }
	.signal.on-air::before { background: var(--accent); }
	.empty { padding-block: var(--space-6); text-align: center; }
	.empty h2 { margin-block-end: var(--space-2); }
	.empty p { margin-block-end: var(--space-4); }
	.connection {
		display: flex;
		align-items: center;
		flex-wrap: wrap;
		justify-content: space-between;
		min-height: 1.4em;
		margin-block-start: var(--space-2);
		gap: var(--space-2);
		color: var(--muted);
		font-size: var(--text-meta);
	}
	.connection > span { flex: 1 1 10ch; min-width: 0; overflow-wrap: anywhere; }
	.connection > button { padding-inline: var(--space-2); }
	.connection > p { margin: 0; }
	.connection a { text-decoration: underline; }
	.station { display: grid; gap: var(--space-6); }
	.stage, .player-copy { min-width: 0; }
	.cover {
		width: min(60%, 31svh, 13rem);
		aspect-ratio: 1;
		margin: 0 auto var(--space-4);
		border-radius: var(--radius-lg);
		box-shadow: var(--shadow-art);
	}
	.track-heading h2 {
		font-size: clamp(var(--text-h2), 4vw, 2rem);
		letter-spacing: -0.025em;
		line-height: 1.15;
		overflow-wrap: anywhere;
	}
	.artist { margin: var(--space-1) 0 0; overflow-wrap: anywhere; }
	.artist > span { color: var(--muted); }
	.timeline { margin-block: var(--space-3); }
	canvas { display: block; width: 100%; height: 2rem; color: var(--ink); }
	.progress { height: 3px; overflow: hidden; border-radius: var(--radius-pill); background: var(--line-strong); }
	.progress > div { height: 100%; background: var(--accent); }
	.times {
		display: flex;
		justify-content: space-between;
		margin-block-start: var(--space-1);
		font-variant-numeric: tabular-nums;
	}
	.controls { display: flex; gap: var(--control-gap); flex-wrap: wrap; align-items: center; margin-block-start: var(--space-4); }
	.listen { min-inline-size: min(9rem, 100%); overflow-wrap: anywhere; }
	.icon-button { flex: 0 0 var(--control); padding-inline: 0; }
	.icon-button[aria-pressed='true'] { background: var(--accent); color: var(--accent-ink); }
	.detail { margin: var(--space-2) 0 0; }
	.detail:empty { margin: 0; }
	.share-copy { display: grid; gap: var(--space-1); margin-block-start: var(--space-2); }
	.share-copy input { width: 100%; }
	.schedule { min-width: 0; }
	.schedule > section + section { margin-block-start: var(--space-5); padding-block-start: var(--space-5); border-block-start: 1px solid var(--line); }
	.schedule h2, .empty h2 { font-size: var(--text-h2); }
	.schedule .muted { margin-block-start: var(--space-2); }
	.schedule > section > .entry { margin-block-start: var(--space-2); }
	.queue { padding: 0; margin: var(--space-2) 0 0; list-style: none; }
	.entry {
		display: flex;
		gap: var(--control-gap);
		align-items: center;
		min-height: var(--row);
		padding-block: var(--space-2);
	}
	.entry + .entry { border-block-start: 1px solid var(--line); }
	.entry-copy { flex: 1; min-width: 0; }
	.entry-copy p, .entry-copy span {
		display: block;
		overflow-wrap: anywhere;
		margin: 0;
	}
	.entry-copy p { font-weight: 600; }
	.thumb {
		flex: 0 0 var(--control);
		height: var(--control);
		border-radius: var(--radius-sm);
	}
	.vote {
		flex: 0 0 auto;
		min-inline-size: max(var(--control), min(5rem, 30%));
		max-inline-size: 42%;
		flex-wrap: wrap;
		gap: var(--space-1);
		padding-inline: var(--space-2);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
	}
	.vote[aria-pressed='true'] { background: var(--accent); color: var(--accent-ink); }

	@media (min-width: 480px) and (width < 600px) and (orientation: landscape) {
		.stage { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 2fr); align-items: center; gap: var(--space-4); }
		.cover { width: min(100%, 50svh); margin: 0; }
	}

	@media (min-width: 600px) {
		.stage { max-width: 34rem; width: 100%; margin-inline: auto; }
		.cover { width: min(68%, 20rem); }
		.standalone .stage {
			max-width: none;
			display: grid;
			grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
			align-items: center;
			gap: clamp(var(--space-4), 5vw, var(--space-7));
		}
		.standalone .cover { width: min(100%, 23rem); margin-block-end: 0; }
	}

	@media (min-width: 1024px) {
		.station { grid-template-columns: minmax(0, 1.15fr) minmax(0, 1fr); gap: var(--space-7); }
		.stage { margin: 0; }
		.cover { width: min(100%, 22rem); margin-inline: 0; margin-block-end: var(--space-5); }
		.schedule { padding-inline-start: var(--space-5); border-inline-start: 1px solid var(--line); }
		.standalone .station { grid-template-columns: minmax(0, 1fr); }
		.standalone .cover { margin-inline: auto; }
		.standalone .schedule { width: min(100%, 48rem); margin-inline: auto; padding-inline-start: 0; border-inline-start: 0; }
	}
</style>
