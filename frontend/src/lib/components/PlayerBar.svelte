<script lang="ts">
	import { onDestroy } from 'svelte';
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import Artwork from './Artwork.svelte';
	import HeartButton from './HeartButton.svelte';
	import Icon from './Icon.svelte';
	import PlayerMenu from './PlayerMenu.svelte';
	import VolumeControl from './VolumeControl.svelte';
	import DevicesButton from './DevicesButton.svelte';
	import { player } from '#lib/state/player.svelte.ts';
	import { devices } from '#lib/devices/store.svelte.ts';
	import { playingOnLabel } from '#lib/devices/state.ts';
	import { nextRepeatMode } from '#lib/state/queue-order.ts';
	import { formatDuration } from '#lib/format.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { hasStationOutput, radio, toggleCurrentRadioOutput } from '#lib/radio/index.ts';
	import { toggleStationOutput } from '#lib/radio/device-output.svelte.ts';
	import RadioArtwork from '#lib/radio/RadioArtwork.svelte';

	// Controller mode: another device is the active player and every control
	// here dispatches to it. Local mode reads the player exactly as before.
	let partyQueue = $derived(partySession.room?.source === 'queue');
	let partyCurrent = $derived(partyQueue ? partySession.currentItem : null);
	let partyCanControl = $derived(partySession.canControl);
	let activeCurrent = $derived(partyQueue ? partyCurrent : player.current);
	let ctrl = $derived(devices.remoteLive && !partySession.room);
	let listeningToRadio = $derived(radio.player.audioElement !== null);
	let partyRadioRoom = $derived(partySession.room?.source === 'radio');
	let stationBar = $derived(
		listeningToRadio ||
			partyRadioRoom ||
			(!partySession.room && (devices.stationNeedsGesture || devices.station !== null))
	);
	let partyRadio = $derived(Boolean(partyRadioRoom || (listeningToRadio && !hasStationOutput())));
	let stationTrack = $derived(radio.listeningSlot?.track ?? null);
	let radioPlaying = $derived(radio.player.playing || radio.player.status === 'loading' ||
		radio.player.status === 'negotiating' || radio.player.status === 'buffering' ||
		radio.player.status === 'reconnecting');
	let remoteCurrent = $derived(devices.remoteCurrent);
	let dispHasTrack = $derived(
		partyQueue ? Boolean(partyCurrent) : player.hasTrack || (ctrl && remoteCurrent !== null)
	);
	let title = $derived(
		partyQueue
			? (partyCurrent?.title ?? 'Nothing playing')
			: ctrl && remoteCurrent
				? remoteCurrent.title
				: player.displayTitle
	);
	let deviceLine = $derived.by(() => {
		if (devices.notice) return devices.notice;
		if (partyQueue) {
			if (!partySession.live) return 'Reconnecting…';
			if (partySession.audioProblem) return partySession.audioProblem;
			if (!partySession.leased && partySession.playing) return 'Tap play to listen';
			return partyCanControl ? '' : 'Listening only';
		}
		if (!ctrl) return '';
		if (devices.connection === 'reconnecting') return 'Reconnecting…';
		if (devices.pendingTransfer?.blocked) {
			const target = devices.devices.find((d) => d.id === devices.pendingTransfer?.targetDeviceId);
			return target ? `Tap Play on ${target.name}` : 'Tap to play here';
		}
		const active = devices.activeDevice;
		const label = playingOnLabel(active, devices.playback) ?? '';
		if (active && !active.online) return label ? `${label} · Away` : 'Away';
		return label;
	});
	let subtitle = $derived(
		partyQueue
			? (partyCurrent?.subtitle ?? 'Party')
			: ctrl
				? remoteCurrent?.subtitle || 'Song'
				: player.hasTrack
					? player.displaySubtitle
					: 'Choose a track'
	);
	let dispDuration = $derived(
		partyQueue
			? partySession.durationMs
			: ctrl
				? (devices.remoteTrack?.durationMs ?? remoteCurrent?.durationMs ?? 0)
				: player.durationMs
	);
	let dispPosition = $derived(
		partyQueue ? partySession.positionMs : ctrl ? devices.remotePositionMs : player.positionMs
	);
	let dispPlaying = $derived(
		partyQueue ? partySession.playing : ctrl ? devices.remotePlaying : player.playing
	);
	let dispShuffle = $derived(
		partyQueue ? false : ctrl ? (devices.playback?.shuffle ?? false) : player.shuffle
	);
	let dispRepeat = $derived(
		partyQueue ? 'off' : ctrl ? (devices.playback?.repeat ?? 'off') : player.repeat
	);
	let progress = $derived(
		dispDuration > 0 ? Math.min(100, (dispPosition / dispDuration) * 100) : 0
	);
	let buffered = $derived(Math.max(progress, ctrl || partyQueue ? 0 : player.bufferedPercent));
	let metaLabel = $derived(
		dispHasTrack ? `Open Now Playing: ${title}` : 'Open Now Playing. Nothing playing.'
	);
	let onNowPlaying = $derived(page.url.pathname === '/now-playing');
	let timeLabel = $derived(`${formatDuration(dispPosition)} of ${formatDuration(dispDuration)}`);
	let repeatLabel = $derived(
		dispRepeat === 'all' ? 'Repeat: all' : dispRepeat === 'one' ? 'Repeat: one' : 'Repeat: off'
	);
	let leaseTitle = $derived(
		partyQueue
			? partyCanControl
				? undefined
				: 'Only the host controls playback.'
			: player.leaseMode === 'party'
				? 'The party is controlling playback.'
				: player.leaseMode === 'station'
					? 'Radio is playing. Your queue is paused.'
					: undefined
	);
	let ctrlAway = $derived(Boolean(ctrl && devices.activeDevice && !devices.activeDevice.online));
	let volumeTimer: ReturnType<typeof setTimeout> | null = null;

	let announcement = $state('');
	let announceTimer: ReturnType<typeof setTimeout> | null = null;

	// The phone mini player exists only while a track is loaded. Tell the shell
	// through one root class so --mini-player, page padding, toasts and the
	// party chip all collapse together.
	$effect(() => {
		if (typeof document === 'undefined') return;
		const idle = !dispHasTrack && !stationBar;
		document.documentElement.classList.toggle('player-idle', idle);
		return () => document.documentElement.classList.remove('player-idle');
	});

	function announce(message: string): void {
		announcement = '';
		if (announceTimer) clearTimeout(announceTimer);
		announceTimer = setTimeout(() => {
			announcement = message;
			announceTimer = null;
		}, 30);
	}

	function toggleShuffle(): void {
		if (partyQueue) return;
		if (ctrl) {
			const next = !dispShuffle;
			void devices.dispatch('set_shuffle', { value: next });
			announce(next ? 'Shuffle on' : 'Shuffle off');
			return;
		}
		player.setShuffle(!player.shuffle);
		announce(player.shuffle ? 'Shuffle on' : 'Shuffle off');
	}

	function cycleRepeat(): void {
		if (partyQueue) return;
		if (ctrl) {
			const next = nextRepeatMode(dispRepeat);
			void devices.dispatch('set_repeat', { value: next });
			announce(next === 'all' ? 'Repeat all' : next === 'one' ? 'Repeat one' : 'Repeat off');
			return;
		}
		player.cycleRepeat();
		announce(
			player.repeat === 'all'
				? 'Repeat all'
				: player.repeat === 'one'
					? 'Repeat one'
					: 'Repeat off'
		);
	}

	function seekTo(positionMs: number): void {
		if (partyQueue) {
			if (partyCanControl) void partySession.seek(positionMs);
			return;
		}
		if (ctrl) {
			void devices.dispatch('seek', { positionMs: Math.max(0, Math.round(positionMs)) }, {
				optimistic: { positionMs: Math.max(0, Math.round(positionMs)) }
			});
			return;
		}
		player.seek(positionMs);
	}

	function togglePlay(): void {
		if (partyQueue || partyRadioRoom) {
			partySession.toggleForListener();
			return;
		}
		if (ctrl) {
			if (devices.remoteBlocked || devices.playback?.blocked) {
				devices.showNotice(devices.activeDevice ? `Tap Play on ${devices.activeDevice.name}` : 'Tap Play there');
				return;
			}
			void devices.dispatch(dispPlaying ? 'pause' : 'play', undefined, {
				optimistic: { playing: !dispPlaying }
			});
			return;
		}
		void player.toggle();
	}

	function remoteVolume(value: number): void {
		if (volumeTimer) clearTimeout(volumeTimer);
		volumeTimer = setTimeout(() => {
			volumeTimer = null;
			void devices.dispatch('set_volume', { value });
		}, 100);
	}

	// The empty parts of the bar open Now Playing, like the title link does.
	// Anything interactive, the seek strip, the volume and menu slots, and a
	// text selection keep their own behaviour. Keyboard users have the link.
	const OWN_CLICK =
		'a, button, input, select, textarea, summary, label, [role="menu"], [role="slider"], .progress, .volume-slot, .more-slot';

	function openNowPlaying(event: MouseEvent): void {
		if (event.defaultPrevented || event.button !== 0) return;
		if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
		if (onNowPlaying || !dispHasTrack) return;
		const target = event.target;
		if (!(target instanceof Element) || target.closest(OWN_CLICK)) return;
		if (window.getSelection()?.toString()) return;
		void goto('/now-playing');
	}

	function onSeekKeydown(event: KeyboardEvent): void {
		let delta = 0;
		if (event.key === 'ArrowLeft') delta = -5_000;
		else if (event.key === 'ArrowRight') delta = 5_000;
		else if (event.key === 'PageDown') delta = -30_000;
		else if (event.key === 'PageUp') delta = 30_000;
		else if (event.key === 'Home') {
			event.preventDefault();
			seekTo(0);
			return;
		} else if (event.key === 'End') {
			event.preventDefault();
			seekTo(dispDuration);
			return;
		}
		if (delta === 0) return;
		event.preventDefault();
		seekTo(dispPosition + delta);
	}

	$effect(() => {
		if (typeof window === 'undefined') return;
		const leased = player.leased || partyQueue;
		const onKey = (event: KeyboardEvent) => {
			if (event.repeat || event.defaultPrevented) return;
			if (event.ctrlKey || event.metaKey || event.altKey) return;
			const target = event.target;
			if (
				target instanceof HTMLElement &&
				target.closest(
					'input:not([type="range"]), textarea, select, [contenteditable="true"]'
				)
			) {
				return;
			}
			if (document.querySelector('dialog[open], details[open]')) return;
			const key = event.key.toLowerCase();
			if (key === 's' || key === 'r') {
				// Personal queue modes stay inert while a Party room owns playback.
				if (leased) return;
				event.preventDefault();
				if (key === 's') toggleShuffle();
				else cycleRepeat();
			} else if (key === 'm') {
				// Volume is local output and stays available in a room.
				event.preventDefault();
				player.toggleMute();
			}
		};
		window.addEventListener('keydown', onKey);
		return () => window.removeEventListener('keydown', onKey);
	});

	onDestroy(() => {
		if (announceTimer) clearTimeout(announceTimer);
	});
</script>

{#if stationBar}
	<div class="player station-player" role="region" aria-label="Radio player">
		<div class="inner">
			<a class="meta" href={partyRadio ? '/party' : '/radio'} aria-label={partyRadio ? 'Open Party' : 'Open Radio'}>
				<span class="art" aria-hidden="true"><RadioArtwork track={stationTrack} /></span>
				<span class="meta-text">
					<span class="title">{stationTrack?.title ?? 'Radio'}</span>
					<span class="subtitle">{partyRadioRoom && !partySession.radioListening
						? 'Tap to listen'
						: !listeningToRadio && devices.station && !devices.isStationHere
							? `${devices.station.playing ? 'Playing' : 'Paused'} on ${devices.activeDevice?.name ?? 'another device'}`
							: stationTrack?.artist || 'Live station'}</span>
				</span>
			</a>
			<div class="transport">
				{#if devices.stationNeedsGesture || listeningToRadio || devices.isStationHere || partyRadioRoom}
					<button class="icon-button play" type="button"
						aria-label={partyRadioRoom && !partySession.radioListening
							? 'Tap to listen'
							: devices.stationNeedsGesture
								? 'Tap to listen'
								: radioPlaying
									? 'Pause Radio'
									: 'Resume Radio'}
						onclick={() => {
							if (partyRadioRoom) partySession.toggleForListener();
							else if (partyRadio) toggleCurrentRadioOutput();
							else void toggleStationOutput();
						}}>
						<Icon name={radioPlaying ? 'pause' : 'play'} size={20} />
					</button>
				{/if}
				<DevicesButton />
			</div>
		</div>
	</div>
{:else}
<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
<div
	class="player"
	class:ctrl
	class:idle={!dispHasTrack}
	role="region"
	aria-label="Player"
	onclick={openNowPlaying}
>
	<div class="progress seek">
		<span style={`transform:scaleX(${progress / 100})`} aria-hidden="true"></span>
		<input
			class="strip"
			type="range"
			min="0"
			max={Math.max(0, dispDuration)}
			value={dispPosition}
			step="1000"
			disabled={!dispHasTrack || (partyQueue ? !partyCanControl : player.leased)}
			aria-label="Seek"
			aria-valuetext={timeLabel}
			style={`--seek-progress:${progress}%;--seek-buffered:${buffered}%`}
			oninput={(event) => seekTo(Number(event.currentTarget.value))}
			onkeydown={onSeekKeydown}
		/>
	</div>

	<div class="inner">
		<a
			class="meta"
			href="/now-playing"
			aria-label={metaLabel}
			aria-current={onNowPlaying ? 'page' : undefined}
		>
			<span class="art" aria-hidden="true">
				{#if ctrl && remoteCurrent}
					<Artwork
						id={devices.remoteTrack?.album?.id ?? remoteCurrent.trackId}
						src={devices.remoteArtUrl}
						eager
						crossfade
					/>
				{:else if activeCurrent}
					<Artwork
						id={activeCurrent.albumId ?? activeCurrent.id}
						src={activeCurrent.artUrl}
						eager
						crossfade
					/>
				{:else}
					<span class="art-empty"><Icon name="library" size={20} /></span>
				{/if}
			</span>
			<span class="meta-text">
				<span class="title" aria-live="polite">{title}</span>
				<span class="subtitle">{subtitle}</span>
				<span class="device-line" aria-live="off">{deviceLine}</span>
			</span>
		</a>

		<div class="transport">
			<button
				class="icon-button mode"
				type="button"
				aria-label="Shuffle"
				aria-pressed={dispShuffle}
				title={leaseTitle ?? (player.leased || partyQueue ? undefined : 'Shuffle (S)')}
				disabled={player.leased || partyQueue}
				onclick={toggleShuffle}
			>
				<Icon name="shuffle" size={18} />
			</button>
			<button
				class="icon-button step"
				type="button"
				aria-label="Previous"
				title={leaseTitle}
				disabled={!dispHasTrack || ctrlAway || (partyQueue && !partyCanControl)}
				onclick={() =>
					partyQueue ? void partySession.previous() : ctrl ? void devices.dispatch('previous') : void player.previous()}
			>
				<Icon name="previous" size={20} />
			</button>
			<button
				class="play"
				type="button"
				aria-label={dispPlaying ? 'Pause' : !ctrl && !partyQueue && player.trackEnded ? 'Replay' : dispHasTrack ? 'Play' : 'Nothing to play'}
				disabled={!dispHasTrack || ctrlAway}
				aria-busy={ctrl ? false : partyQueue ? partySession.audioState === 'loading' : player.buffering}
				title={ctrlAway ? 'Away' : leaseTitle}
				onclick={togglePlay}
			>
				<Icon name={dispPlaying ? 'pause' : 'play'} size={18} filled />
			</button>
			<span class="mini-devices"><DevicesButton /></span>
			<button
				class="icon-button step"
				type="button"
				aria-label="Next"
				title={leaseTitle}
				disabled={
					partyQueue
						? !partyCanControl || !partySession.nextEntry
						: ctrl
							? !ctrlAway && remoteCurrent !== null
							: !player.canAdvanceQueue
				}
				onclick={() =>
					partyQueue ? void partySession.next() : ctrl ? void devices.dispatch('next') : void player.next()}
			>
				<Icon name="next" size={20} />
			</button>
			<button
				class="icon-button mode repeat"
				type="button"
				aria-label={repeatLabel}
				aria-pressed={dispRepeat !== 'off'}
				title={leaseTitle ?? (player.leased || partyQueue ? undefined : `${repeatLabel} (R)`)}
				disabled={player.leased || partyQueue}
				onclick={cycleRepeat}
			>
				<Icon name="repeat" size={19} />
				{#if dispRepeat === 'one'}
					<span class="repeat-one" aria-hidden="true">1</span>
				{/if}
			</button>
		</div>

		<div class="extras">
			<span class="time">{formatDuration(dispPosition)} / {formatDuration(dispDuration)}</span>
			{#if ctrl && devices.remoteTrack}
				<HeartButton item={devices.remoteTrack} />
			{:else if activeCurrent?.track}
				<HeartButton item={activeCurrent.track} />
			{/if}
			<span class="volume-slot">
				{#if ctrl}
					{#if devices.activeSupportsVolume}
						<span class="remote-volume">
							<button
								class="icon-button"
								type="button"
								aria-label={(devices.activeVolumePercent ?? 100) === 0 ? 'Volume 0 percent' : 'Mute'}
								onclick={() => remoteVolume((devices.activeVolumePercent ?? 100) === 0 ? 80 : 0)}
							>
								<Icon name={(devices.activeVolumePercent ?? 100) === 0 ? 'mute' : 'volume'} size={18} />
							</button>
							<input
								class="remote-volume-slider"
								type="range"
								min="0"
								max="100"
								step="1"
								value={devices.activeVolumePercent ?? 100}
								aria-label="Volume"
								aria-valuetext={`${devices.activeVolumePercent ?? 100} percent`}
								oninput={(event) => remoteVolume(Number(event.currentTarget.value))}
							/>
						</span>
					{/if}
				{:else}
					<VolumeControl />
				{/if}
			</span>
			<DevicesButton />
			<a class="icon-button queue-link" href="/queue" aria-label="Queue">
				<Icon name="queue" size={20} />
			</a>
			<span class="more-slot">
				<PlayerMenu />
			</span>
		</div>
	</div>

	<p class="sr-only" aria-live="polite">{announcement}</p>
</div>
{/if}

<style>
	.player.station-player {
		grid-template-rows: minmax(0, 1fr);
	}

	.station-player .inner {
		grid-template-columns: minmax(0, 1fr) auto;
	}

	.station-player .transport {
		gap: var(--control-gap);
	}

	@media (width < 360px) {
		.station-player .inner, .station-player .meta { gap: var(--space-2); }
	}

	.player {
		position: fixed;
		z-index: var(--layer-player);
		left: var(--safe-left);
		right: var(--safe-right);
		bottom: calc(var(--tabs) + var(--safe-bottom));
		height: var(--mini-player);
		background: var(--bg);
		/* Size containment lets the bar react to its own height relative to
		   the current text size (see the compact-text query below). */
		container-type: size;
		container-name: player;
	}

	@media (width < 600px) {
		.player.idle {
			display: none;
		}
	}

	/* Only a real pointer gets the hint; the strip, volume and menu keep the
	   default cursor and the buttons their own. */
	@media (hover: hover) and (pointer: fine) {
		.player:not(.idle, .station-player) {
			cursor: pointer;
		}

		.progress,
		.volume-slot,
		.more-slot {
			cursor: default;
		}
	}

	.progress {
		position: absolute;
		inset: 0 0 auto;
		height: 2px;
		background: var(--line);
		overflow: hidden;
	}

	.progress span {
		display: block;
		width: 100%;
		height: 100%;
		background: var(--accent);
		transform-origin: left center;
	}

	.strip {
		display: none;
	}

	.inner {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-3);
		height: 100%;
		padding: 0 var(--space-4);
	}

	.meta {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		min-width: 0;
		text-decoration: none;
	}

	.art {
		display: grid;
		place-items: center;
		flex: none;
		width: var(--control);
		aspect-ratio: 1;
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.art-empty {
		display: grid;
		place-items: center;
		width: 100%;
		height: 100%;
		background: var(--surface);
		color: var(--muted);
	}

	.meta-text {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.title,
	.subtitle {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.title {
		font-size: 0.88rem;
		font-weight: 640;
		line-height: 1.3;
		min-width: 0;
	}

	.subtitle {
		color: var(--muted);
		font-size: var(--text-caption);
		line-height: 1.3;
	}

	/* The "Playing on …" line. Below desktop it takes the subtitle's slot in
	   controller mode; from 1024 px its space is always reserved so nothing
	   shifts when another device becomes the player. */
	.device-line {
		display: none;
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-caption);
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.player.ctrl .device-line {
		display: block;
	}

	.player.ctrl .subtitle {
		display: none;
	}

	.mini-devices {
		display: grid;
		place-items: center;
	}

	.remote-volume {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2);
	}

	.remote-volume-slider {
		appearance: none;
		width: 72px;
		height: 24px;
		background: transparent;
	}

	.remote-volume-slider::-webkit-slider-runnable-track {
		height: 3px;
		border-radius: 999px;
		background: var(--line-strong);
	}

	.remote-volume-slider::-webkit-slider-thumb {
		appearance: none;
		width: 10px;
		height: 10px;
		margin-top: -3.5px;
		border-radius: 50%;
		background: var(--ink);
		opacity: 0;
	}

	.remote-volume-slider:focus-visible::-webkit-slider-thumb {
		opacity: 1;
	}

	@media (hover: hover) and (pointer: fine) {
		.remote-volume-slider:hover::-webkit-slider-thumb {
			opacity: 1;
		}
	}

	.transport {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	.mode {
		display: none;
	}

	.step {
		display: none;
	}

	/* On is the accent colour; off stays the quiet default. */
	.mode[aria-pressed='true'] {
		color: var(--accent);
	}

	.repeat {
		position: relative;
	}

	.repeat-one {
		position: absolute;
		right: 5px;
		bottom: 5px;
		padding: 0 2px;
		border-radius: var(--radius-pill);
		background: inherit;
		color: var(--accent);
		font-size: 0.6rem;
		font-weight: 720;
		line-height: 1;
	}

	.play {
		display: grid;
		place-items: center;
		width: var(--control);
		height: var(--control);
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

	.extras {
		display: none;
	}

	.time {
		display: none;
		color: var(--faint);
		font-size: var(--text-caption);
		font-variant-numeric: tabular-nums;
		white-space: nowrap;
	}

	.volume-slot,
	.more-slot {
		display: none;
	}

	@media (min-width: 600px) {
		.mini-devices {
			display: none;
		}

		.player {
			left: calc(var(--rail) + var(--safe-left));
			right: var(--safe-right);
			bottom: 0;
			height: var(--player-height);
			padding-bottom: var(--safe-bottom);
		}

		.inner {
			grid-template-columns: minmax(0, 1fr) auto auto;
			padding: 0 var(--space-4);
			gap: var(--space-3);
		}

		.step {
			display: grid;
		}

		.extras {
			display: flex;
			align-items: center;
			gap: var(--space-2);
		}

		.art {
			width: 46px;
		}
	}

	@media (min-width: 1024px) {
		/* Both lines show here: the subtitle slot stays, and the device line
		   below it is reserved whether or not another device is playing. */
		.device-line {
			display: block;
			min-height: 1.3em;
		}

		.player.ctrl .subtitle {
			display: block;
		}

		.player {
			left: var(--safe-left);
			display: grid;
			grid-template-rows: 16px minmax(0, 1fr);
			padding-bottom: var(--safe-bottom);
		}

		.progress {
			position: relative;
			inset: auto;
			display: flex;
			align-items: center;
			height: 16px;
			background: transparent;
			overflow: visible;
		}

		.progress span {
			display: none;
		}

		.strip {
			display: block;
			width: 100%;
		}

		/* The row under the seek strip is 80 px: the 48 px cover keeps 16 px
		   above and below instead of touching the bar's bottom edge. */
		.inner {
			height: auto;
			min-height: 0;
			grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr);
			gap: var(--space-4);
			padding: 0 var(--space-5);
		}

		.meta {
			max-width: 100%;
		}

		.art {
			width: 48px;
		}

		.mode {
			display: grid;
		}

		.extras {
			justify-content: flex-end;
			gap: var(--space-2);
		}

		.time {
			display: inline-block;
		}

		.volume-slot,
		.more-slot {
			display: inline-flex;
		}
	}

	/* 1024–1279: drop the duplicate elapsed time so the transport, heart,
	   volume, queue and menu keep 8 px gaps without overflowing. */
	@media (min-width: 1024px) and (max-width: 1279px) {
		.inner {
			gap: var(--space-3);
			padding: 0 var(--space-4);
		}

		.time {
			display: none;
		}

		.art {
			width: 44px;
		}
	}

	@container player (width < 480px) {
		.inner {
			grid-template-columns: minmax(0, 1fr) auto;
			gap: var(--space-2);
			padding-inline: var(--space-3);
		}

		.meta {
			align-self: stretch;
		}

		.meta-text {
			flex: 1;
		}

		.step,
		.extras {
			display: none;
		}

		.play {
			width: var(--control);
			height: var(--control);
		}
	}

	/* Phone only: when the text has grown (about 160% and up) relative to the
	   fixed 64 px bar, the second line no longer fits. Keep the title and the
	   controls; drop the subtitle. */
	@container player (width < 600px) and (height < 2.5em) {
		.meta-text {
			gap: 0;
		}

		.subtitle,
		.device-line {
			display: none;
		}
	}

	input[type='range'] {
		appearance: none;
		width: 100%;
		height: 24px;
		margin: 0;
		padding: 0;
		background: transparent;
	}

	input[type='range']::-webkit-slider-runnable-track {
		height: 3px;
		border-radius: 999px;
		background: linear-gradient(
			to right,
			var(--accent) var(--seek-progress),
			var(--line-strong) var(--seek-progress),
			var(--line-strong) var(--seek-buffered),
			var(--line) var(--seek-buffered)
		);
	}

	input[type='range']::-webkit-slider-thumb {
		appearance: none;
		width: 12px;
		height: 12px;
		margin-top: -4.5px;
		border-radius: 50%;
		background: var(--ink);
		opacity: 0;
	}

	input[type='range']:focus-visible::-webkit-slider-thumb {
		opacity: 1;
	}

	@media (hover: hover) and (pointer: fine) {
		input[type='range']:hover::-webkit-slider-thumb {
			opacity: 1;
		}
	}

	input[type='range']::-moz-range-track {
		height: 3px;
		border-radius: 999px;
		background: linear-gradient(
			to right,
			var(--accent) var(--seek-progress),
			var(--line-strong) var(--seek-progress),
			var(--line-strong) var(--seek-buffered),
			var(--line) var(--seek-buffered)
		);
	}

	input[type='range']::-moz-range-thumb {
		width: 12px;
		height: 12px;
		border: 0;
		border-radius: 50%;
		background: var(--ink);
		opacity: 0;
	}

	input[type='range']:focus-visible::-moz-range-thumb {
		opacity: 1;
	}

	@media (hover: hover) and (pointer: fine) {
		input[type='range']:hover::-moz-range-thumb {
			opacity: 1;
		}
	}

	input[type='range']:disabled {
		opacity: 0.45;
	}

	input[type='range']:disabled::-webkit-slider-thumb {
		background: var(--faint);
	}

	@media (prefers-reduced-motion: no-preference) {
		input[type='range']::-webkit-slider-thumb,
		input[type='range']::-moz-range-thumb {
			transition: opacity 120ms var(--ease-soft);
		}
	}
</style>
