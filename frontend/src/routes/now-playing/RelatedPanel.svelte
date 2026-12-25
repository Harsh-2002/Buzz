<script lang="ts">
	import { ApiError, query, request } from '#lib/api/client.ts';
	import type { RecommendationItem, RecommendationResponse, Track } from '#lib/api/types.ts';
	import { scrollFade } from '#lib/actions/popover.ts';
	import Artwork from '#lib/components/Artwork.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import { formatDuration } from '#lib/format.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { player, type QueueItem } from '#lib/state/player.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import { onDestroy, untrack } from 'svelte';

	interface Props {
		seed: QueueItem | null;
		active: boolean;
		onAnnounce?: (message: string) => void;
	}

	let { seed, active, onAnnounce = () => {} }: Props = $props();

	type RelatedState = 'idle' | 'loading' | 'ready' | 'empty' | 'error' | 'offline';

	let items = $state<RecommendationItem[]>([]);
	let status = $state<RelatedState>('idle');
	let errorMessage = $state('');
	let listEl = $state<HTMLOListElement | null>(null);
	let panelVisible = $state(false);

	// Account-scoped so recommendations never leak across a fast account switch.
	const cache = new Map<string, RecommendationItem[]>();
	let inFlight: { key: string; controller: AbortController } | null = null;

	const contextTitle = $derived(`Similar to “${seed?.title ?? 'this track'}”`);
	const trackCount = $derived(items.length);

	function cacheKey(accountKey: string, item: QueueItem): string {
		return `${accountKey}:${item.id}`;
	}

	function abortInFlight(): void {
		if (!inFlight) return;
		inFlight.controller.abort();
		inFlight = null;
	}

	function recommendationExclude(): string {
		const ids = new Set<string>();
		for (const item of player.queue) {
			ids.add(item.id);
			if (ids.size >= 100) break;
		}
		return [...ids].join(',');
	}

	async function load(
		item: QueueItem,
		accountKey: string,
		key: string,
		signal: AbortSignal
	): Promise<void> {
		status = 'loading';
		errorMessage = '';
		items = [];
		const exclude = untrack(recommendationExclude);
		const path = `/recommendations/similar${query({
			trackId: item.id,
			limit: 8,
			include: 'tracks',
			exclude
		})}`;
		try {
			const result = await request<RecommendationResponse>(path, { signal });
			if (signal.aborted || seed?.id !== item.id || session.accountKey !== accountKey) return;
			const next = result.items.filter(
				(entry): entry is RecommendationItem & { track: Track } =>
					entry.type === 'track' && Boolean(entry.track)
			);
			cache.set(key, next);
			items = next;
			status = next.length > 0 ? 'ready' : 'empty';
			queueMicrotask(() => listEl?.scrollTo({ top: 0 }));
		} catch (error) {
			if (signal.aborted || (error instanceof DOMException && error.name === 'AbortError')) return;
			if (seed?.id !== item.id || session.accountKey !== accountKey) return;
			errorMessage =
				error instanceof ApiError && (error.code === 'network' || error.status === 0)
					? 'Connect to see related tracks.'
					: "Couldn't load related tracks.";
			status = 'error';
		}
	}

	// The panel is CSS-hidden below 1024px. Do not spend a request on a tab the
	// phone cannot see, and pick the work up when the panel becomes visible.
	$effect(() => {
		const display = window.matchMedia('(min-width: 1024px)');
		const update = () => (panelVisible = display.matches);
		update();
		display.addEventListener('change', update);
		return () => display.removeEventListener('change', update);
	});

	$effect(() => {
		const item = seed;
		const accountKey = session.accountKey;
		const isActive = active && panelVisible;
		const online = network.online && !session.offline;
		if (!item || !accountKey || !isActive) {
			abortInFlight();
			return;
		}
		if (!online) {
			abortInFlight();
			status = 'offline';
			return;
		}
		const key = cacheKey(accountKey, item);
		if (inFlight?.key !== key) abortInFlight();
		const cached = cache.get(key);
		if (cached) {
			items = cached;
			status = cached.length > 0 ? 'ready' : 'empty';
			return;
		}
		if (inFlight?.key === key) return;
		const controller = new AbortController();
		inFlight = { key, controller };
		void load(item, accountKey, key, controller.signal).finally(() => {
			if (inFlight?.controller === controller) inFlight = null;
		});
	});

	onDestroy(abortInFlight);

	function retry(): void {
		const item = seed;
		const accountKey = session.accountKey;
		if (!item || !accountKey) return;
		if (!network.online || session.offline) {
			status = 'offline';
			return;
		}
		abortInFlight();
		const key = cacheKey(accountKey, item);
		const controller = new AbortController();
		inFlight = { key, controller };
		void load(item, accountKey, key, controller.signal).finally(() => {
			if (inFlight?.controller === controller) inFlight = null;
		});
	}

	function playAll(): void {
		if (items.length === 0 || player.lockedByParty || partySession.room) return;
		const tracks = items.map((entry) => entry.track).filter((track): track is Track => Boolean(track));
		if (tracks.length === 0) return;
		const context = { kind: 'similar' as const, title: contextTitle };
		if (player.current && player.current.id === seed?.id && player.leaseMode === null) {
			void player.replaceUpcoming(tracks, context);
			onAnnounce(`Playing ${tracks.length} related tracks next.`);
			return;
		}
		void player.playFromTracks(tracks, 0, 'queue', 0, context);
	}

	function playTrack(entry: RecommendationItem & { track: Track }): void {
		if (player.lockedByParty || partySession.room) return;
		// Play the full related list from the tapped row, as Play all queues
		// it, instead of truncating the queue to the tapped track alone.
		const tracks = items
			.map((item) => item.track)
			.filter((track): track is Track => Boolean(track));
		const index = tracks.findIndex((track) => track.id === entry.track.id);
		if (index < 0) return;
		void player.playFromTracks(tracks, index, 'queue', 0, {
			kind: 'similar',
			title: contextTitle
		});
	}

	function addToQueue(entry: RecommendationItem & { track: Track }): void {
		if (!player.canAddToQueue) return;
		void player.addToQueue(entry.track);
		onAnnounce(`Added ${entry.track.title} to the queue.`);
	}
</script>

<div class="related" aria-busy={status === 'loading'}>
	<header class="related-head">
		<span class="count">
			{#if status === 'ready'}
				{trackCount} {trackCount === 1 ? 'track' : 'tracks'}
			{:else if status === 'loading'}
				Finding tracks…
			{:else}
				Related tracks
			{/if}
		</span>
		{#if status === 'ready' && items.length > 0}
			<button
				class="button button--quiet play-all"
				type="button"
				disabled={player.lockedByParty || Boolean(partySession.room)}
				onclick={playAll}
			>
				<Icon name="play" size={18} filled /> Play all
			</button>
		{/if}
	</header>

	<div class="related-body">
		{#if status === 'loading'}
			<div class="skeleton-list" aria-hidden="true">
				{#each Array(5) as _, index (index)}
					<div class="skeleton-row">
						<span class="skeleton skeleton-art"></span>
						<span class="skeleton-lines">
							<span class="skeleton skeleton-line long"></span>
							<span class="skeleton skeleton-line short"></span>
						</span>
					</div>
				{/each}
			</div>
			<p class="sr-only" role="status">Loading related tracks…</p>
		{:else if status === 'error'}
			<div class="related-state" role="alert">
				<p class="state-title">Couldn't load related tracks.</p>
				<p class="state-copy">{errorMessage}</p>
				<button class="state-action" type="button" onclick={retry}>Try again</button>
			</div>
		{:else if status === 'offline'}
			<div class="related-state">
				<p class="state-title">Related tracks need a connection.</p>
				<p class="state-copy">Reconnect to find more like this track.</p>
				<button class="state-action" type="button" onclick={retry}>Try again</button>
			</div>
		{:else if status === 'empty'}
			<div class="related-state">
				<p class="state-title">No related tracks.</p>
				<p class="state-copy">
					Nothing in your library shares a genre or artist with this track.
				</p>
				<button
					class="state-action"
					type="button"
					disabled={player.lockedByParty || Boolean(partySession.room)}
					onclick={() => {
						const current = player.current;
						if (current) void player.playSimilar(current);
					}}
				>
					Play similar
				</button>
			</div>
		{:else if status === 'ready'}
			<!-- svelte-ignore a11y_no_noninteractive_tabindex (the list scrolls with the keyboard) -->
			<ol
				class="related-list"
				aria-label="Related tracks"
				tabindex="0"
				bind:this={listEl}
				use:scrollFade
			>
				{#each items as entry (entry.id)}
					{@const track = entry.track}
					{#if track}
						<li>
							<button
								class="related-row"
								type="button"
								disabled={player.lockedByParty || Boolean(partySession.room)}
								aria-label={`Play ${track.title}${track.artist ? ` by ${track.artist.name}` : ''}`}
								onclick={() => playTrack({ ...entry, track })}
							>
								<span class="thumb">
									<Artwork
										id={track.album?.id ?? track.id}
										src={entry.artUrl}
										label=""
									/>
									<span class="thumb-play" aria-hidden="true">
										<Icon name="play" size={13} filled />
									</span>
								</span>
								<span class="row-copy">
									<span class="row-title">{track.title}</span>
									<span class="row-meta">{entry.subtitle}</span>
									<span class="row-reason">{entry.signals[0] ?? entry.reason}</span>
								</span>
								<span class="duration">
									{track.durationMs ? formatDuration(track.durationMs) : ''}
								</span>
							</button>
							<button
								class="add"
								type="button"
								disabled={!player.canAddToQueue}
								title={!player.canAddToQueue ? 'Queue is paused while Radio or a party is playing.' : undefined}
								aria-label={`Add ${track.title} to queue`}
								onclick={() => addToQueue({ ...entry, track })}
							>
								<Icon name="plus" size={18} />
							</button>
						</li>
					{/if}
				{/each}
			</ol>
		{:else}
			<div class="related-state" aria-hidden="true"></div>
		{/if}
	</div>
</div>

<style>
	.related {
		display: grid;
		grid-template-rows: var(--control) minmax(0, 1fr);
		height: 100%;
		min-height: 0;
	}

	.related-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2);
		min-height: var(--control);
		padding: 0 var(--np-panel-pad, var(--space-5));
	}

	.count {
		color: var(--muted);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
	}

	.play-all {
		flex: none;
		margin-right: calc(var(--space-2) * -1);
	}

	.related-body {
		min-height: 0;
		overflow: hidden;
	}

	.related-list {
		display: grid;
		align-content: start;
		grid-auto-rows: max-content;
		gap: var(--row-gap);
		height: 100%;
		overflow-y: auto;
		overscroll-behavior: contain;
		padding: 0 var(--np-panel-pad, var(--space-5)) var(--space-5);
		scroll-padding-block: var(--space-5);
	}

	.related-list li {
		display: grid;
		grid-template-columns: minmax(0, 1fr) var(--control);
		align-items: center;
		min-height: var(--row);
		border-radius: var(--radius-sm);
	}

	@media (hover: hover) and (pointer: fine) {
		.related-list li:hover {
			background: var(--surface);
		}
	}

	.related-list li:active {
		background: var(--surface);
	}

	.related-row {
		display: grid;
		grid-template-columns: 40px minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-3);
		min-height: var(--row);
		padding: var(--row-pad-y) var(--row-pad-x);
		border-radius: var(--radius-sm);
		text-align: start;
	}

	.related-row:focus-visible {
		outline-offset: -2px;
	}

	.related-row:disabled {
		opacity: 0.6;
	}

	.thumb {
		position: relative;
		width: 40px;
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.thumb-play {
		position: absolute;
		inset: 0;
		display: grid;
		place-items: center;
		background: color-mix(in oklab, var(--bg) 55%, transparent);
		color: var(--ink);
		opacity: 0;
	}

	@media (hover: hover) and (pointer: fine) {
		.related-row:hover:not(:disabled) .thumb-play {
			opacity: 1;
		}
	}

	.related-row:focus-visible .thumb-play,
	.related-row:active:not(:disabled) .thumb-play {
		opacity: 1;
	}

	.row-copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.row-title {
		overflow: hidden;
		font-size: var(--text-body);
		font-weight: 620;
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.row-meta,
	.row-reason {
		overflow: hidden;
		font-size: var(--text-meta);
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.row-meta {
		color: var(--muted);
	}

	.row-reason {
		color: var(--faint);
		font-size: var(--text-caption);
	}

	.duration {
		color: var(--faint);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
	}

	.add {
		display: grid;
		place-items: center;
		width: var(--control);
		height: var(--control);
		border-radius: 50%;
		color: var(--muted);
	}

	@media (hover: hover) and (pointer: fine) {
		.add:hover:not(:disabled) {
			background: var(--surface-hover);
			color: var(--ink);
		}
	}

	.add:active:not(:disabled) {
		background: var(--surface-hover);
		color: var(--ink);
	}

	.add:focus-visible {
		outline-offset: -2px;
	}

	.related-state {
		display: grid;
		gap: var(--space-2);
		align-content: start;
		padding: var(--space-5) var(--np-panel-pad, var(--space-5));
	}

	.state-title {
		color: var(--ink);
		font-size: var(--text-body);
		font-weight: 650;
		line-height: 1.35;
	}

	.state-copy {
		max-width: 34ch;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.state-action {
		justify-self: start;
		min-height: var(--control);
		color: var(--accent);
		font-size: var(--text-meta);
		font-weight: 650;
	}

	@media (hover: hover) and (pointer: fine) {
		.state-action:hover:not(:disabled) {
			color: var(--accent-hover);
		}
	}

	.skeleton-list {
		display: grid;
		gap: var(--space-1);
		padding: 0 var(--np-panel-pad, var(--space-5));
	}

	.skeleton-row {
		display: grid;
		grid-template-columns: 40px minmax(0, 1fr);
		align-items: center;
		gap: var(--space-3);
		height: var(--row);
		padding-inline: var(--row-pad-x);
	}

	.skeleton-art {
		width: 40px;
		height: 40px;
		border-radius: var(--radius-sm);
	}

	.skeleton-lines {
		display: grid;
		gap: var(--space-2);
	}

	.skeleton-line {
		height: 10px;
		border-radius: var(--radius-pill);
	}

	.skeleton-line.long {
		width: 70%;
	}

	.skeleton-line.short {
		width: 46%;
	}
</style>
