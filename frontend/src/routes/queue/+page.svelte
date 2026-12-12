<script lang="ts">
	import Artwork from '#lib/components/Artwork.svelte';
	import ClearQueueButton from '#lib/components/ClearQueueButton.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import QueueList from '#lib/components/QueueList.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import { formatDuration, formatUpNextSummary } from '#lib/format.ts';
	import RemoteQueueList from '#lib/components/RemoteQueueList.svelte';
	import { player } from '#lib/state/player.svelte.ts';
	import { devices } from '#lib/devices/store.svelte.ts';
	import { playingOnLabel } from '#lib/devices/state.ts';
	import { playlistDialogs } from '#lib/state/playlists.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';

	let current = $derived(player.current);
	let upcoming = $derived(player.upNext);
	// Controller mode: the queue belongs to the active device.
	let ctrl = $derived(devices.remoteLive && !player.leased);
	let remoteEntry = $derived(devices.remoteCurrent);
	let remoteUpcoming = $derived.by(() => {
		const pb = devices.playback;
		if (!ctrl || !pb) return [];
		return pb.queue.slice(pb.currentIndex + 1);
	});
	let remoteDuration = $derived(
		devices.remoteTrack?.durationMs ?? remoteEntry?.durationMs ?? 0
	);
	let remoteProgress = $derived(
		remoteDuration > 0 ? Math.min(100, (devices.remotePositionMs / remoteDuration) * 100) : 0
	);
	let remoteSummary = $derived(
		formatUpNextSummary(
			remoteUpcoming.length,
			remoteUpcoming.map((item) => item.durationMs)
		)
	);
	let progress = $derived(
		player.durationMs > 0 ? Math.min(100, (player.positionMs / player.durationMs) * 100) : 0
	);
	let summary = $derived(
		formatUpNextSummary(
			upcoming.length,
			upcoming.map((item) => item.durationMs)
		)
	);
	let hasPlayableUpcoming = $derived(upcoming.some((item) => player.isQueueItemAvailable(item)));
	let announcement = $state('');
	let announceTimer: ReturnType<typeof setTimeout> | null = null;

	function announce(message: string): void {
		announcement = '';
		if (announceTimer) clearTimeout(announceTimer);
		announceTimer = setTimeout(() => {
			announcement = message;
			announceTimer = null;
		}, 30);
	}

	function saveQueue(): void {
		if (ctrl) {
			if (!session.canMutate) return;
			const ids = (devices.playback?.queue ?? []).map((item) => item.trackId).slice(0, 500);
			playlistDialogs.openSaveQueue(ids, devices.playback?.context?.title ?? 'Queue');
			return;
		}
		if (!current || !session.canMutate) return;
		const ids = [current, ...upcoming].map((item) => item.id).slice(0, 500);
		playlistDialogs.openSaveQueue(ids, player.playContext?.title ?? 'Queue');
	}

	function toggleRemote(): void {
		if (devices.remoteBlocked || devices.playback?.blocked) {
			devices.showNotice(
				devices.activeDevice ? `Tap Play on ${devices.activeDevice.name}` : 'Tap Play there'
			);
			return;
		}
		void devices.dispatch(devices.remotePlaying ? 'pause' : 'play', undefined, {
			optimistic: { playing: !devices.remotePlaying }
		});
	}
</script>

<svelte:head>
	<title>Queue · Buzz</title>
</svelte:head>

<header class="page-header queue-header">
	<div class="heading">
		<h1 class="page-header__title">Queue</h1>
		{#if ctrl ? remoteUpcoming.length > 0 : upcoming.length > 0}
			<p class="page-header__meta">{ctrl ? remoteSummary : summary}</p>
		{/if}
	</div>
	<a class="button button--secondary party-link" href="/party">Party</a>
</header>

{#if ctrl && remoteEntry}
	<section class="current" aria-labelledby="current-title">
		<div class="art">
			<Artwork
				id={devices.remoteTrack?.album?.id ?? remoteEntry.trackId}
				src={devices.remoteArtUrl}
				crossfade
			/>
		</div>
		<div class="copy">
			<h2 id="current-title">{remoteEntry.title}</h2>
			<p>{remoteEntry.subtitle}</p>
			<div class="progress" aria-hidden="true"><span style={`transform:scaleX(${remoteProgress / 100})`}></span></div>
			<p class="time">
				{formatDuration(devices.remotePositionMs)} / {formatDuration(remoteDuration)}
				{#if playingOnLabel(devices.activeDevice, devices.playback)}
					· {playingOnLabel(devices.activeDevice, devices.playback)}
				{:else if devices.connection === 'reconnecting'}
					· Reconnecting…
				{/if}
			</p>
		</div>
		<button
			class="play"
			type="button"
			aria-label={devices.remotePlaying ? 'Pause' : 'Play'}
			onclick={toggleRemote}
		>
			<Icon name={devices.remotePlaying ? 'pause' : 'play'} size={20} filled />
		</button>
	</section>

	{#if remoteUpcoming.length > 0}
		<div class="queue-actions">
			<button
				class="button button--secondary"
				type="button"
				aria-label="Save queue as playlist"
				disabled={!session.canMutate}
				title={session.canMutate ? 'Save queue as playlist' : 'Connect to save your queue'}
				onclick={saveQueue}
			>
				Save queue
			</button>
			<ClearQueueButton
				count={remoteUpcoming.length}
				onconfirm={() => {
					void devices.dispatch('queue_clear_upcoming');
					announce('Cleared the queue.');
				}}
			/>
		</div>
		<RemoteQueueList items={remoteUpcoming} onAnnounce={announce} />
	{/if}
{:else if current}
	<section class="current" aria-labelledby="current-title">
		<div class="art">
			<Artwork id={current.albumId ?? current.id} src={current.artUrl} crossfade />
		</div>
		<div class="copy">
			<h2 id="current-title">{current.title}</h2>
			<p>{current.subtitle}</p>
			<div class="progress" aria-hidden="true"><span style={`transform:scaleX(${progress / 100})`}></span></div>
			<p class="time">
				{formatDuration(player.positionMs)} / {formatDuration(player.durationMs)}
				{#if player.buffering} · Buffering…{/if}
			</p>
		</div>
		<button
			class="play"
			type="button"
			aria-label={player.playing ? 'Pause' : player.trackEnded ? 'Replay' : 'Play'}
			aria-busy={player.buffering}
			onclick={() => void player.toggle()}
		>
			<Icon name={player.playing ? 'pause' : 'play'} size={20} filled />
		</button>
	</section>

	{#if upcoming.length > 0}
		<div class="queue-actions">
			<button
				class="button button--secondary"
				type="button"
				aria-label="Save queue as playlist"
				disabled={!session.canMutate}
				title={session.canMutate ? 'Save queue as playlist' : 'Connect to save your queue'}
				onclick={saveQueue}
			>
				Save queue
			</button>
			<ClearQueueButton
				count={upcoming.length}
				disabled={player.leased}
				onconfirm={() => {
					player.clearUpcoming();
					announce('Cleared the queue.');
				}}
			/>
		</div>
		<QueueList
			items={upcoming}
			variant="page"
			actionDisabled={player.leased}
			onAnnounce={announce}
		/>
	{/if}
	{#if upcoming.length === 0 || (player.trackEnded && !hasPlayableUpcoming)}
		<p class="end" role="status">{player.queueEndText}</p>
	{/if}
{:else}
	<StatePanel
		title="Queue is empty"
		message="Pick an album or song to start listening."
		actionLabel="Browse library"
		actionHref="/library/albums"
	/>
{/if}

<p class="sr-only" aria-live="polite">{announcement}</p>

<style>
	.queue-header {
		display: flex;
		flex-wrap: wrap;
		align-items: flex-end;
		justify-content: space-between;
		gap: var(--space-3) var(--space-4);
	}

	.heading {
		display: grid;
		gap: var(--space-2);
		min-width: 0;
	}

	.current {
		display: grid;
		grid-template-columns: auto minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-4);
		padding-bottom: var(--space-4);
		border-bottom: 1px solid var(--line);
	}

	.art {
		width: var(--row);
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	h2 {
		overflow: hidden;
		font-size: var(--text-body);
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.copy p {
		color: var(--muted);
		font-size: var(--text-meta);
	}

	.progress {
		height: 3px;
		margin-top: var(--space-1);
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

	.time {
		color: var(--faint) !important;
		font-variant-numeric: tabular-nums;
	}

	.play {
		display: grid;
		place-items: center;
		width: 48px;
		height: 48px;
		border-radius: 50%;
		background: var(--accent);
		color: var(--accent-ink);
	}

	.queue-actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: flex-end;
		gap: var(--control-gap);
		margin-top: var(--space-4);
	}

	:global(.queue-root.page) {
		margin-top: var(--space-3);
	}

	.end {
		margin-top: var(--space-5);
		color: var(--muted);
		font-size: var(--text-meta);
	}
</style>
