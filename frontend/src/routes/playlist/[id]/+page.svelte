<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import { untrack, tick } from 'svelte';
	import { ApiError } from '#lib/api/client.ts';
	import type { PlaylistDetail, PlaylistEntry } from '#lib/api/types.ts';
	import type { CachedLoaded } from '#lib/cache/catalog.ts';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import PlaylistHeader from '#lib/components/PlaylistHeader.svelte';
	import PlaylistSuggestions from '#lib/components/PlaylistSuggestions.svelte';
	import PlaylistTrackRow from '#lib/components/PlaylistTrackRow.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import TrackRowsSkeleton from '#lib/components/TrackRowsSkeleton.svelte';
	import { network } from '#lib/state/network.svelte.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { moveEntry, playlistDialogs, playlists, playlistReorderReason } from '#lib/state/playlists.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import type { PageProps } from './$types';

	let { data }: PageProps = $props();

	let routeId = $derived(data.id);
	let result = $derived(data.detail);
	let initial = untrack(() =>
		data.detail.state === 'ok' && data.detail.value.id === data.id ? data.detail.value : null
	);
	let local = $state<PlaylistDetail | null>(initial);
	let lastResult: typeof result | null = null;
	let seenRouteId: string | null = untrack(() => data.id);
	let routeSeq = 0;
	let actionError = $state<string | null>(null);
	let reorderNotice = $state<string | null>(null);
	let announcement = $state('');
	let loadingMore = $state(false);
	let busy = $state<'play' | 'shuffle' | 'queue' | null>(null);
	let mutable = $derived(session.canMutate);
	let offline = $derived(result.state === 'ok' ? result.offline : false);

	// A response only belongs to the page while its playlist id, navigation
	// generation, and account still match the snapshot taken when it started.
	interface RouteToken {
		id: string;
		seq: number;
		accountKey: string | null;
	}

	function tokenFor(id: string): RouteToken {
		return { id, seq: routeSeq, accountKey: session.accountKey };
	}

	function isCurrent(token: RouteToken): boolean {
		return token.id === routeId && token.seq === routeSeq && session.accountKey === token.accountKey;
	}

	let detail = $derived.by(() => {
		// Authoritative removals hide a previously rendered copy immediately,
		// even before the data effect below runs.
		if (
			result.state === 'unauthorized' ||
			(result.state === 'error' &&
				(result.code === 'not_found' || result.code === 'item_forbidden'))
		) {
			return null;
		}
		if (local && local.id === routeId) return local;
		if (result.state === 'ok' && result.value.id === routeId) return result.value;
		return null;
	});
	let failure = $derived(result.state === 'error' ? result : null);
	let reorderReason = $derived(detail ? playlistReorderReason(detail) : null);
	let reorderMessage = $derived(reorderReason ?? reorderNotice);
	let partyQueue = $derived(partySession.room?.source === 'queue');
	let currentContext = $derived(
		Boolean(
			detail &&
				(partyQueue ? partySession.playContext : player.playContext)?.kind === 'playlist' &&
				(partyQueue ? partySession.playContext : player.playContext)?.id === detail.id
		)
	);
	let activePlaying = $derived(partyQueue ? partySession.playing : player.playing);
	let activeTrackId = $derived(partyQueue ? partySession.currentTrack?.id : player.current?.id);

	$effect(() => {
		const current = result;
		if (lastResult === current) return;
		lastResult = current;
		const idChanged = seenRouteId !== routeId;
		if (idChanged) {
			seenRouteId = routeId;
			routeSeq += 1;
			actionError = null;
			reorderNotice = null;
			loadingMore = false;
			busy = null;
			announcement = '';
		}
		if (current.state === 'ok' && current.value.id === routeId) {
			if (local && local.id === routeId && local.tracks.length > current.value.tracks.length) {
				// The route reloads only the first page. Keep the pages already
				// loaded, but adopt the fresh header, revision, and totals.
				local = {
					...current.value,
					tracks: local.tracks.slice(0, current.value.total),
					hasMore: local.tracks.length < current.value.total,
					offset: 0
				};
			} else {
				applyDetail(current.value);
			}
			playlists.noteDetail(current.value);
		} else if (
			current.state === 'unauthorized' ||
			(current.state === 'error' &&
				(current.code === 'not_found' || current.code === 'item_forbidden'))
		) {
			local = null;
		}
	});

	function context(playlist: PlaylistDetail) {
		return {
			kind: 'playlist' as const,
			id: playlist.id,
			title: playlist.name,
			href: `/playlist/${playlist.id}`
		};
	}

	function applyDetail(next: PlaylistDetail): void {
		local = next;
		playlists.noteDetail(next);
	}

	function focusRowLater(position: number): void {
		const token = detail ? tokenFor(detail.id) : null;
		void tick().then(() => {
			setTimeout(() => {
				if (!token || !isCurrent(token)) return;
				const row = document.querySelector<HTMLElement>(
					`.playlist-row[data-position="${position}"]`
				);
				row?.querySelector<HTMLElement>('summary')?.focus({ preventScroll: true });
			}, 0);
		});
	}

	function messageFor(cause: unknown): string {
		if (cause instanceof ApiError) {
			if (cause.status === 401) return 'Sign in again to change playlists.';
			if (cause.status === 409) return 'This playlist changed. Review and try again.';
			if (cause.status === 403) return "You don't have permission to change this playlist.";
			if (cause.status === 404) return 'This playlist changed. Refresh it.';
			if (cause.status === 400) return cause.message;
			if (cause.status === 0) return 'Connect to change.';
			return cause.message;
		}
		return cause instanceof Error ? cause.message : 'Something went wrong.';
	}

	/**
	 * Read a contiguous extent from the first page, so a post-mutation refresh
	 * keeps the pages already loaded instead of collapsing to the first 100.
	 * The detail endpoint caps one page at 100.
	 */
	async function readExtent(
		id: string,
		count: number
	): Promise<CachedLoaded<PlaylistDetail>> {
		const target = Math.max(1, Math.min(count, 500));
		const pages: PlaylistDetail[] = [];
		let offset = 0;
		let offlineSeen = false;
		let syncedAt: string | null = null;
		while (offset < target) {
			const page = await playlists.fetchDetail(
				id,
				offset,
				Math.min(100, target - offset)
			);
			if (page.state !== 'ok') return page;
			offlineSeen = offlineSeen || page.offline;
			syncedAt = page.syncedAt;
			pages.push(page.value);
			if (!page.value.hasMore || page.value.tracks.length === 0) break;
			offset += page.value.tracks.length;
			if (offset >= page.value.total) break;
		}
		const base = pages[pages.length - 1];
		if (!base) {
			return {
				state: 'error',
				code: 'internal',
				message: "Couldn't load this playlist.",
				retryable: true
			};
		}
		const seen = new Set<string>();
		const tracks: PlaylistEntry[] = [];
		for (const page of pages) {
			for (const entry of page.tracks) {
				if (seen.has(entry.entryId)) continue;
				seen.add(entry.entryId);
				tracks.push(entry);
			}
		}
		if (tracks.length > base.total) tracks.length = base.total;
		return {
			state: 'ok',
			value: {
				...base,
				tracks,
				offset: 0,
				hasMore: tracks.length < base.total
			},
			offline: offlineSeen,
			syncedAt
		};
	}

	/** Fetch all pages up to the 500-entry cap before playing or queueing. */
	async function fullDetail(): Promise<PlaylistDetail | null> {
		const current = detail;
		if (!current) return null;
		if (!current.hasMore) return current;
		const token = tokenFor(current.id);
		const extent = await readExtent(current.id, Math.min(current.total, 500));
		if (!isCurrent(token)) return null;
		if (extent.state !== 'ok') {
			if (extent.state === 'error') actionError = extent.message;
			return null;
		}
		return extent.value;
	}

	/** Make the loaded window include `count` entries, then show them. */
	async function ensureLoaded(count: number): Promise<PlaylistDetail | null> {
		const current = detail;
		if (!current) return null;
		if (current.tracks.length >= count || !current.hasMore) return current;
		const token = tokenFor(current.id);
		const extent = await readExtent(
			current.id,
			Math.min(current.total, Math.max(count, current.tracks.length + 1))
		);
		if (!isCurrent(token)) return null;
		if (extent.state !== 'ok') {
			if (extent.state === 'error') actionError = extent.message;
			return null;
		}
		applyDetail(extent.value);
		return extent.value;
	}

	async function reload(): Promise<void> {
		const current = detail;
		if (!current) return;
		const token = tokenFor(current.id);
		const fresh = await readExtent(current.id, Math.max(1, current.tracks.length));
		if (!isCurrent(token)) return;
		if (fresh.state === 'ok') applyDetail(fresh.value);
		else if (fresh.state === 'error') actionError = fresh.message;
	}

	/** An added song lands at the end, so read one entry past the loaded window. */
	async function reloadAfterAdd(): Promise<void> {
		const current = detail;
		if (!current) return;
		const token = tokenFor(current.id);
		const count = current.hasMore ? current.tracks.length : current.tracks.length + 1;
		const fresh = await readExtent(current.id, Math.max(1, count));
		if (!isCurrent(token)) return;
		if (fresh.state === 'ok') applyDetail(fresh.value);
		else if (fresh.state === 'error') actionError = fresh.message;
	}

	/** A stale entry ID is a refresh, not an error banner (docs/API.md). */
	async function refreshAfterStale(): Promise<void> {
		const current = detail;
		if (!current) return;
		const token = tokenFor(current.id);
		const fresh = await readExtent(current.id, Math.max(1, current.tracks.length));
		if (!isCurrent(token)) return;
		if (fresh.state === 'ok') {
			applyDetail(fresh.value);
			return;
		}
		local = null;
		void invalidateAll();
	}

	async function handleFailure(cause: unknown): Promise<void> {
		if (cause instanceof ApiError && cause.status === 404) {
			void playlists.refreshList();
			await refreshAfterStale();
			return;
		}
		actionError = messageFor(cause);
		if (cause instanceof ApiError && cause.status === 409) {
			void playlists.refreshList();
			await reload();
		}
	}

	async function playAt(index: number): Promise<void> {
		const current = detail;
		if (!current || current.tracks.length === 0) return;
		if (currentContext && activeTrackId === current.tracks[index]?.id) {
			if (partyQueue) partySession.toggleForListener();
			else void player.toggle();
			return;
		}
		if (busy) return;
		busy = 'play';
		actionError = null;
		try {
			const full = await fullDetail();
			if (!full || full.tracks.length === 0) return;
			await player.playFromTracks(
				full.tracks,
				Math.min(index, full.tracks.length - 1),
				'queue',
				0,
				context(full)
			);
		} finally {
			busy = null;
		}
	}

	function playAll(): void {
		void playAt(0);
	}

	async function shuffleAll(): Promise<void> {
		const current = detail;
		if (!current || current.tracks.length === 0 || busy) return;
		busy = 'shuffle';
		actionError = null;
		try {
			const full = await fullDetail();
			if (!full || full.tracks.length === 0) return;
			// The player shuffles the upcoming slice and remembers the original
			// order, so turning shuffle off restores the playlist order.
			await player.playFromTracks(full.tracks, 0, 'queue', 0, context(full), true);
		} finally {
			busy = null;
		}
	}

	async function addAllToQueue(): Promise<void> {
		const current = detail;
		if (!current || current.tracks.length === 0 || busy) return;
		if (!partyQueue && !partySession.room && !player.hasTrack) {
			await playAt(0);
			return;
		}
		busy = 'queue';
		actionError = null;
		const token = tokenFor(current.id);
		try {
			const full = await fullDetail();
			if (!full) return;
			announcement = `Adding ${full.tracks.length} songs to the queue…`;
			if (partyQueue) {
				const ok = await partySession.appendTracks(full.tracks.map((track) => track.id));
				if (!isCurrent(token) || !ok) return;
			} else {
				for (const track of full.tracks) {
					if (!isCurrent(token)) return;
					await player.addToQueue(track);
				}
				if (!isCurrent(token)) return;
			}
			announcement = `Added ${full.tracks.length} songs to the queue.`;
		} finally {
			busy = null;
		}
	}

	async function moveTo(entry: PlaylistEntry, index: number, announce: boolean): Promise<void> {
		const source = detail;
		if (!source) return;
		reorderNotice = null;
		const token = tokenFor(source.id);
		const target = Math.max(0, Math.min(index, source.total - 1));
		let view = source;
		if (target >= view.tracks.length && view.hasMore) {
			const loaded = await ensureLoaded(target + 1);
			if (!isCurrent(token) || !loaded) return;
			view = loaded;
		}
		const nextTracks = moveEntry(view.tracks, entry.entryId, target);
		if (nextTracks === view.tracks) return;
		const previous = view;
		local = { ...view, tracks: nextTracks };
		try {
			await playlists.moveEntry(view.id, entry.entryId, target, view.revision);
			if (!isCurrent(token)) return;
			const fresh = await readExtent(view.id, Math.max(1, view.tracks.length));
			if (!isCurrent(token)) return;
			if (fresh.state === 'ok') applyDetail(fresh.value);
			if (announce) {
				announcement = `Moved ${entry.title} to position ${target + 1} of ${view.total}.`;
				focusRowLater(target);
			}
		} catch (cause) {
			if (!isCurrent(token)) return;
			local = previous;
			if (cause instanceof ApiError && cause.status === 409) {
				// A positional conflict can also appear when entries were hidden
				// after this page loaded. Refresh in place and explain the
				// reordering rule without an error banner.
				reorderNotice = 'This playlist changed, so the latest order is shown.';
				void playlists.refreshList();
				await reload();
				return;
			}
			throw cause;
		}
	}

	async function moveBy(entry: PlaylistEntry, target: number): Promise<void> {
		actionError = null;
		try {
			await moveTo(entry, target, true);
		} catch (cause) {
			await handleFailure(cause);
		}
	}

	async function removeEntry(entry: PlaylistEntry): Promise<void> {
		const current = detail;
		if (!current) return;
		actionError = null;
		const token = tokenFor(current.id);
		const previous = current;
		const optimistic = {
			...current,
			tracks: current.tracks
				.filter((item) => item.entryId !== entry.entryId)
				.map((item, position) => ({ ...item, position })),
			trackCount: Math.max(0, current.trackCount - 1),
			total: Math.max(0, current.total - 1),
			durationMs: Math.max(0, current.durationMs - entry.durationMs)
		};
		local = optimistic;
		try {
			await playlists.removeEntry(current.id, entry.entryId, current.revision);
			if (!isCurrent(token)) return;
			const fresh = await readExtent(current.id, Math.max(1, current.tracks.length));
			if (!isCurrent(token)) return;
			announcement = `Removed ${entry.title}.`;
			if (fresh.state === 'ok') {
				applyDetail(fresh.value);
				const remaining = fresh.value.tracks.length;
				if (remaining > 0) focusRowLater(Math.min(entry.position, remaining - 1));
			} else {
				local = optimistic;
				const remaining = optimistic.tracks.length;
				if (remaining > 0) focusRowLater(Math.min(entry.position, remaining - 1));
				if (fresh.state === 'error') actionError = fresh.message;
			}
		} catch (cause) {
			if (!isCurrent(token)) return;
			local = previous;
			await handleFailure(cause);
		}
	}

	function moveByDialog(entry: PlaylistEntry): void {
		const current = detail;
		if (!current) return;
		actionError = null;
		playlistDialogs.openMove({
			entryTitle: entry.title,
			currentIndex: entry.position,
			total: current.total,
			revision: current.revision,
			move: async (index) => {
				try {
					await moveTo(entry, index, true);
				} catch (cause) {
					if (cause instanceof ApiError && cause.status === 404) {
						void playlists.refreshList();
						await refreshAfterStale();
						return;
					}
					throw cause;
				}
			}
		});
	}

	async function loadMore(): Promise<void> {
		const current = detail;
		if (!current || loadingMore || busy) return;
		loadingMore = true;
		actionError = null;
		const token = tokenFor(current.id);
		try {
			const next = await playlists.fetchDetail(current.id, current.tracks.length);
			if (!isCurrent(token)) return;
			if (next.state === 'ok' && next.value.id === current.id) {
				const latest = local && local.id === current.id ? local : current;
				const seen = new Set(latest.tracks.map((entry) => entry.entryId));
				applyDetail({
					...latest,
					...next.value,
					tracks: [
						...latest.tracks,
						...next.value.tracks.filter((entry) => !seen.has(entry.entryId))
					],
					offset: 0
				});
			} else if (next.state === 'error') {
				actionError = next.message;
			}
		} finally {
			loadingMore = false;
		}
	}
</script>

<svelte:head>
	<title>{detail ? `${detail.name} · Buzz` : 'Playlist · Buzz'}</title>
</svelte:head>

<p class="sr-only" aria-live="polite" data-live="playlist">{announcement}</p>

{#if detail}
	{#if offline}
		<p class="notice">Offline · showing the saved playlist. Connect to change.</p>
	{:else if !network.online || session.offline}
		<p class="notice">Connect to change</p>
	{/if}

	<PlaylistHeader
		playlist={detail}
		canManage={(detail.canEdit || detail.canDelete) && mutable}
		busy={busy !== null}
		onplay={playAll}
		onshuffle={() => void shuffleAll()}
		onqueue={() => void addAllToQueue()}
	/>

	{#if actionError}
		<p class="action-error" role="alert">{actionError}</p>
	{/if}

	{#if reorderMessage}
		<p class="notice reorder-note" id="playlist-reorder-note" data-reorder-note role="status">
			{reorderMessage}
		</p>
	{/if}

	{#if detail.tracks.length > 0}
		<ol class="track-list" aria-label={`Songs in ${detail.name}`}>
			{#each detail.tracks as entry, index (entry.entryId)}
				<PlaylistTrackRow
					{entry}
					{index}
					current={currentContext && activeTrackId === entry.id}
					playing={activePlaying}
					canEdit={detail.canEdit && mutable}
					total={detail.total}
					reorderBlocked={reorderReason !== null}
					reorderNoteId="playlist-reorder-note"
					onplay={() => void playAt(index)}
					onadd={() => void player.addToQueue(entry)}
					onmoveup={() => void moveBy(entry, entry.position - 1)}
					onmovedown={() => void moveBy(entry, entry.position + 1)}
					onmovetop={() => void moveBy(entry, 0)}
					onmoveposition={() => moveByDialog(entry)}
					onremove={() => void removeEntry(entry)}
				/>
			{/each}
		</ol>
		{#if loadingMore}
			<div class="load-more-skeleton">
				<TrackRowsSkeleton rows={3} showIndex showArt label="Loading more songs…" />
			</div>
		{:else if detail.hasMore}
			<div class="load-more">
				<button
					class="button button--secondary"
					type="button"
					onclick={() => void loadMore()}
				>
					Load more songs ({detail.total - detail.tracks.length})
				</button>
			</div>
		{/if}
		{#if detail.canEdit && mutable}
			<PlaylistSuggestions
				playlistId={detail.id}
				playlistName={detail.name}
				onadded={() => reloadAfterAdd()}
				onannounce={(message) => (announcement = message)}
			/>
		{/if}
	{:else}
		<StatePanel
			title="This playlist is empty"
			message="Find songs in Search, then use Add to playlist from a track's menu."
			actionLabel="Search"
			actionHref="/search"
		/>
	{/if}
{:else if failure}
	{#if failure.code === 'not_found' || failure.code === 'invalid_id'}
		<StatePanel
			title="Playlist not found"
			message="It may have been deleted in Jellyfin."
			actionLabel="Back to playlists"
			actionHref="/library/playlists"
		/>
	{:else if failure.code === 'item_forbidden' || failure.code === 'forbidden'}
		<StatePanel
			title="This playlist isn't available to this account."
			message="Ask the owner to share it again in Jellyfin."
			actionLabel="Back to playlists"
			actionHref="/library/playlists"
			tone="error"
		/>
	{:else if !network.online || failure.code === 'network'}
		<StatePanel
			title="Connect to open this playlist"
			message="This playlist isn't saved on this device."
			actionLabel="Retry"
			onAction={() => void invalidateAll()}
			tone="info"
		/>
	{:else}
		<ErrorState message={failure.message} onRetry={() => void invalidateAll()} />
	{/if}
{:else if result.state === 'unauthorized'}
	<SignInPanel />
{:else}
	<div class="loading" role="status">
		<span class="sr-only">Loading playlist…</span>
		<span class="skeleton skeleton-back" aria-hidden="true"></span>
		<div class="skeleton-head" aria-hidden="true">
			<span class="skeleton art"></span>
			<div class="head-lines">
				<span class="skeleton title"></span>
				<span class="skeleton meta"></span>
				<span class="skeleton actions"></span>
			</div>
		</div>
		<ul class="skeleton-rows" aria-hidden="true">
			{#each Array(8) as _, index (index)}
				<li>
					<span class="skeleton index"></span>
					<span class="skeleton row-art"></span>
					<span class="row-lines">
						<span class="skeleton row-title"></span>
						<span class="skeleton row-meta"></span>
					</span>
					<span class="skeleton row-time"></span>
				</li>
			{/each}
		</ul>
	</div>
{/if}

<style>
	.notice {
		margin-bottom: var(--space-4);
		padding: var(--space-3) var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-sm);
		background: var(--surface);
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.action-error {
		margin-bottom: var(--space-4);
		padding: var(--space-3) var(--space-4);
		border: 1px solid color-mix(in oklab, var(--danger) 45%, transparent);
		border-radius: var(--radius-sm);
		color: var(--danger);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	/* The size container the rows query, like TrackList. */
	.track-list {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--row-gap);
		container: track-list / inline-size;
	}

	.load-more {
		display: flex;
		justify-content: center;
		margin-top: var(--space-5);
	}

	.load-more-skeleton {
		margin-top: var(--row-gap);
	}

	.loading {
		display: grid;
		gap: var(--space-5);
	}

	/* The skeleton uses the header's boxes so the page does not shift on load. */
	.skeleton-back {
		display: block;
		width: 7rem;
		height: var(--control);
	}

	.skeleton-head {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-4);
	}

	.art {
		display: block;
		width: min(60vw, 200px);
		aspect-ratio: 1;
		border-radius: var(--radius-md);
	}

	.head-lines {
		display: grid;
		gap: var(--space-3);
	}

	.title {
		width: min(60%, 22rem);
		height: var(--text-h1);
	}

	.meta {
		width: min(40%, 15rem);
		height: var(--text-meta);
	}

	.actions {
		width: 12rem;
		height: var(--control);
		border-radius: var(--radius-pill);
	}

	.skeleton-rows {
		display: grid;
		gap: var(--row-gap);
	}

	.skeleton-rows li {
		display: grid;
		grid-template-columns: 40px minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-3);
		min-height: var(--row);
		padding: var(--row-pad-y) var(--row-pad-x);
	}

	.index {
		display: none;
	}

	.row-art {
		width: 40px;
		aspect-ratio: 1;
		border-radius: var(--radius-sm);
	}

	.row-lines {
		display: grid;
		gap: var(--space-2);
	}

	.row-title {
		width: min(45%, 18rem);
		height: var(--text-meta);
	}

	.row-meta {
		width: min(30%, 11rem);
		height: var(--text-caption);
	}

	.row-time {
		width: var(--space-6);
		height: var(--text-caption);
	}

	@media (width >= 600px) {
		.skeleton-head {
			grid-template-columns: 232px minmax(0, 1fr);
			align-items: end;
			gap: var(--space-5);
		}

		.art {
			width: 232px;
		}

		.skeleton-rows li {
			grid-template-columns: var(--space-6) 40px minmax(0, 1fr) auto;
		}

		.index {
			display: block;
			width: var(--space-4);
			height: var(--text-caption);
			justify-self: center;
		}
	}
</style>
