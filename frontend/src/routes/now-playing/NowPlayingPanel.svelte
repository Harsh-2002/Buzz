<script lang="ts">
	import Artwork from '#lib/components/Artwork.svelte';
	import ClearQueueButton from '#lib/components/ClearQueueButton.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import { formatUpNextSummary } from '#lib/format.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { playlistDialogs } from '#lib/state/playlists.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import { safeInternalHref } from '#lib/url.ts';
	import QueueList from '#lib/components/QueueList.svelte';
	import RemoteQueueList from '#lib/components/RemoteQueueList.svelte';
	import { devices } from '#lib/devices/store.svelte.ts';
	import { playingOnLabel } from '#lib/devices/state.ts';
	import type { QueueItem } from '#lib/state/player.svelte.ts';
	import NowPlayingTabs, { type NowPlayingTab } from './NowPlayingTabs.svelte';
	import RelatedPanel from './RelatedPanel.svelte';

	interface Props {
		active: NowPlayingTab;
		onselect: (tab: NowPlayingTab) => void;
		onAnnounce: (message: string) => void;
	}

	let { active, onselect, onAnnounce }: Props = $props();

	let partyQueue = $derived(partySession.room?.source === 'queue');
	let partyCanControl = $derived(partySession.canControl);
	// Controller mode: the panel shows the active device's queue and edits it
	// by command; local mode is the player queue exactly as before.
	let ctrl = $derived(devices.remoteLive && !player.leased && !partySession.room);
	let remoteEntry = $derived(devices.remoteCurrent);
	let remoteItem = $derived.by((): QueueItem | null => {
		if (!ctrl || !remoteEntry) return null;
		return {
			entryId: remoteEntry.entryId,
			id: remoteEntry.trackId,
			title: remoteEntry.title,
			subtitle: remoteEntry.subtitle || 'Song',
			artUrl: devices.remoteArtUrl,
			durationMs: devices.remoteTrack?.durationMs ?? remoteEntry.durationMs,
			artistId: devices.remoteTrack?.artist?.id ?? null,
			albumId: devices.remoteTrack?.album?.id ?? null,
			track: devices.remoteTrack,
			source: 'queue'
		};
	});
	let remoteUpcoming = $derived.by(() => {
		const pb = devices.playback;
		if (!ctrl || !pb) return [];
		return pb.queue.slice(pb.currentIndex + 1);
	});
	let current = $derived(
		ctrl ? remoteItem : partyQueue ? partySession.currentItem : player.current
	);
	let upcoming = $derived(partyQueue ? partySession.upNextItems : player.upNext);
	let summary = $derived(
		ctrl
			? formatUpNextSummary(
					remoteUpcoming.length,
					remoteUpcoming.map((item) => item.durationMs)
				)
			: formatUpNextSummary(
					upcoming.length,
					upcoming.map((item) => item.durationMs)
				)
	);
	let context = $derived(
		ctrl
			? devices.playback?.context ?? null
			: partyQueue
				? partySession.playContext
				: player.playContext
	);
	let contextTitle = $derived(context?.title ?? 'Queue');
	let contextHref = $derived(safeInternalHref(context?.href ?? (context ? undefined : '/queue')));
	let saveTitle = $derived(context?.title ?? 'Queue');
	let queueIds = $derived(
		ctrl
			? (devices.playback?.queue ?? []).map((item) => item.trackId).slice(0, 500)
			: [current, ...upcoming]
					.filter((item): item is QueueItem => item !== null && Boolean(item.track))
					.map((item) => item.id)
					.slice(0, 500)
	);
	let canSave = $derived(queueIds.length > 0 && session.canMutate);

	function saveQueue(): void {
		if (!canSave) return;
		playlistDialogs.openSaveQueue(queueIds, saveTitle);
	}

	function clearQueue(): void {
		if (player.leased || partyQueue) return;
		player.clearUpcoming();
		onAnnounce('Cleared the queue.');
	}
</script>

<aside class="np-panel" aria-label="Now Playing panel">
	<NowPlayingTabs {active} {onselect} />

	<div class="np-context">
		<p class="context-line">
			<span class="context-label">Playing from</span>
			{#if contextHref}
				<a class="context-title" href={contextHref} title={contextTitle}>{contextTitle}</a>
			{:else}
				<span class="context-title" title={contextTitle}>{contextTitle}</span>
			{/if}
		</p>
		{#if canSave}
			<button
				class="button button--quiet save"
				type="button"
				aria-label="Save queue as playlist"
				title="Save queue as playlist"
				onclick={saveQueue}
			>
				<Icon name="plus" size={18} /> Save
			</button>
		{/if}
	</div>

	<div class="np-body">
		<div
			id="np-panel-upnext"
			class="np-tabpanel"
			role="tabpanel"
			aria-labelledby="np-tab-upnext"
			hidden={active !== 'upnext'}
		>
			{#if current}
				{#if partyQueue}
					<p class="lease-note" role="status">
						{#if partyCanControl}
							<span>Shared party queue · {partySession.room?.members.filter((member) => member.online).length ?? 0} here</span>
						{:else}
							<span>Listening only · only the host controls playback.</span>
						{/if}
						<a href="/party">Party</a>
					</p>
				{:else if player.leased}
					<p class="lease-note" role="status">
						{#if player.leaseMode === 'station'}
							<span>Radio is selected. Your queue is paused.</span>
							<a href="/radio">Open Radio</a>
						{:else}
							<span>A party is playing. Your queue is paused.</span>
							<a href="/party">Open party</a>
						{/if}
					</p>
				{/if}

				<p class="summary">
					{summary}
					{#if ctrl && playingOnLabel(devices.activeDevice, devices.playback)}
						<span class="status-text">{playingOnLabel(devices.activeDevice, devices.playback)}</span>
					{:else if ctrl && devices.connection === 'reconnecting'}
						<span class="status-text">Reconnecting…</span>
					{/if}
					{#if !partyQueue && (ctrl ? devices.playback?.shuffle : player.shuffle)}<span class="status-text">Shuffled</span>{/if}
					{#if !partyQueue && (ctrl ? devices.playback?.repeat ?? 'off' : player.repeat) !== 'off'}
						<span class="status-text">
							{(ctrl ? devices.playback?.repeat : player.repeat) === 'all' ? 'Repeat all' : 'Repeat one'}
						</span>
					{/if}
				</p>

				<div class="current-block" aria-current="true">
					<span class="thumb">
						<Artwork
							id={current.albumId ?? current.id}
							src={current.artUrl}
							label={`Artwork for ${current.title}`}
							crossfade
						/>
					</span>
					<span class="current-copy">
						<span class="sr-only">Now playing</span>
						<span class="current-title" title={current.title}>{current.title}</span>
						<span class="current-meta" title={current.subtitle}>{current.subtitle}</span>
					</span>
					<span
						class="bars"
						class:playing={partyQueue
							? partySession.playing
							: ctrl
								? devices.remotePlaying
								: player.playing && !player.buffering}
						aria-hidden="true"
					>
						<i></i><i></i><i></i>
					</span>
				</div>

				{#if ctrl ? remoteUpcoming.length > 0 : upcoming.length > 0}
					<div class="queue-wrap">
						{#if ctrl}
							<RemoteQueueList items={remoteUpcoming} {onAnnounce} />
							<ClearQueueButton count={remoteUpcoming.length} disabled={false} onconfirm={clearQueue} />
						{:else}
						<QueueList
							variant="panel"
							items={upcoming}
							actionDisabled={partyQueue ? !partyCanControl : player.leased}
							{onAnnounce}
						>
							{#snippet foot()}
								{#if !partyQueue}
									<ClearQueueButton
										count={upcoming.length}
										disabled={player.leased}
										onconfirm={clearQueue}
									/>
								{/if}
							{/snippet}
						</QueueList>
						{/if}
					</div>
				{:else}
					<div class="empty-queue">
						{#if partyQueue}
							<p class="empty-copy">Nothing queued in this party. Add songs from your library.</p>
						{:else if player.leaseMode === 'party'}
							<p class="empty-copy">The room owns playback. Your queue will wait.</p>
						{:else if player.leaseMode === 'station'}
							<p class="empty-copy">Radio is playing. Your queue will wait.</p>
						{:else if ctrl ? devices.playback?.autoplayContinuation : player.autoplayContinuation}
							<p class="empty-copy">Autoplay will add similar tracks when this ends.</p>
							<button
								class="text-action"
								type="button"
								onclick={() => player.setAutoplayContinuation(false)}
							>
								Turn off
							</button>
						{:else}
							<p class="empty-copy">Autoplay is off.</p>
							<button
								class="text-action"
								type="button"
								onclick={() => player.setAutoplayContinuation(true)}
							>
								Turn on
							</button>
						{/if}
					</div>
				{/if}
			{/if}
		</div>

		<div
			id="np-panel-related"
			class="np-tabpanel related"
			role="tabpanel"
			aria-labelledby="np-tab-related"
			hidden={active !== 'related'}
		>
			<RelatedPanel seed={current} active={active === 'related'} {onAnnounce} />
		</div>
	</div>
</aside>

<style>
	/* No outer border: the panel is the same canvas as the page, set off
	   only by its padding and the cover gradient behind the stage. */
	.np-panel {
		display: none;
		height: 100%;
		min-height: 0;
		grid-template-columns: minmax(0, 1fr);
		grid-template-rows: auto minmax(var(--control), auto) minmax(0, 1fr);
		background: var(--bg);
	}

	.np-context {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		min-height: var(--control);
		padding: 0 var(--np-panel-pad, var(--space-5));
	}

	/* One calm line: a muted label and the context name. The name keeps a
	   full 44 px hit area when it is a link. */
	.context-line {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-width: 0;
	}

	.context-label {
		flex: none;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
		white-space: nowrap;
	}

	.context-title {
		display: block;
		min-width: 0;
		min-height: var(--control);
		overflow: hidden;
		color: var(--ink);
		font-size: var(--text-meta);
		font-weight: 600;
		line-height: var(--control);
		text-decoration: none;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	@media (hover: hover) and (pointer: fine) {
		a.context-title:hover {
			text-decoration: underline;
			text-underline-offset: 0.18em;
		}
	}

	.save {
		flex: none;
		margin-right: calc(var(--space-2) * -1);
	}

	.np-body {
		position: relative;
		min-height: 0;
		overflow: hidden;
	}

	.np-tabpanel {
		height: 100%;
		min-height: 0;
	}

	.np-tabpanel[hidden] {
		display: none !important;
	}

	.np-tabpanel:not(.related) {
		display: grid;
		grid-template-rows: auto auto auto minmax(0, 1fr);
	}

	.summary {
		padding: var(--space-2) var(--np-panel-pad, var(--space-5)) 0;
		color: var(--muted);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
	}

	.status-text {
		margin-left: var(--space-2);
		color: var(--faint);
	}

	.status-text::before {
		margin-right: var(--space-2);
		content: '·';
	}

	.lease-note {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		min-height: var(--control);
		margin: var(--space-2) var(--np-panel-pad, var(--space-5)) 0;
		padding: var(--space-2) var(--space-3);
		border-radius: var(--radius-sm);
		background: var(--surface);
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
	}

	.lease-note a {
		display: inline-flex;
		align-items: center;
		flex: none;
		min-height: var(--control);
		color: var(--accent);
		font-weight: 650;
	}

	/* The current row wears only the quiet wash; the equaliser bars and the
	   ink title carry the playing state, as a TrackRow does. */
	.current-block {
		display: grid;
		grid-template-columns: 40px minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-3);
		min-height: var(--row);
		margin: var(--space-2) var(--np-panel-pad, var(--space-5)) var(--space-1);
		padding: var(--row-pad-y) var(--row-pad-x);
		border-radius: var(--radius-sm);
		background: var(--wash);
	}

	.thumb {
		width: 40px;
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.current-copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.current-title {
		overflow: hidden;
		font-size: var(--text-body);
		font-weight: 620;
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.current-meta {
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.bars {
		display: flex;
		align-items: flex-end;
		gap: 2px;
		width: 16px;
		height: 14px;
		padding-right: 2px;
		color: var(--accent);
	}

	.bars i {
		width: 2px;
		height: 6px;
		border-radius: 1px;
		background: currentColor;
	}

	.bars i:nth-child(2) {
		height: 12px;
	}

	.bars i:nth-child(3) {
		height: 9px;
	}

	@media (prefers-reduced-motion: no-preference) {
		.bars.playing i {
			animation: queue-bars 1.1s ease-in-out infinite;
		}

		.bars.playing i:nth-child(2) {
			animation-delay: 150ms;
		}

		.bars.playing i:nth-child(3) {
			animation-delay: 300ms;
		}
	}

	@keyframes queue-bars {
		0%,
		100% {
			transform: scaleY(0.55);
		}
		50% {
			transform: scaleY(1.15);
		}
	}

	.queue-wrap {
		min-height: 0;
		padding: 0 var(--np-panel-pad, var(--space-5));
	}

	.text-action {
		min-height: var(--control);
		color: var(--accent);
		font-size: var(--text-meta);
		font-weight: 600;
	}

	@media (hover: hover) and (pointer: fine) {
		.text-action:hover {
			color: var(--accent-hover);
		}
	}

	.empty-queue {
		display: grid;
		align-content: start;
		justify-items: start;
		gap: var(--space-2);
		padding: var(--space-4) var(--np-panel-pad, var(--space-5));
	}

	.empty-copy {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.text-action {
		justify-self: start;
	}

	a {
		color: inherit;
	}

	@media (min-width: 1024px) {
		.np-panel {
			display: grid;
			width: 100%;
		}
	}
</style>
