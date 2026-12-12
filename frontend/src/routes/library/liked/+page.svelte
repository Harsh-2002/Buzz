<script lang="ts">
	import LibraryTabs from '#lib/components/LibraryTabs.svelte';
	import { invalidateAll } from '$app/navigation';
	import { page } from '$app/state';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import CollectionActions from '#lib/components/CollectionActions.svelte';
	import Pager from '#lib/components/Pager.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import TrackList from '#lib/components/TrackList.svelte';
	import TrackRow from '#lib/components/TrackRow.svelte';
	import { formatCount } from '#lib/format.ts';
	import type { Track } from '#lib/api/types.ts';
	import { favorites } from '#lib/state/favorites.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { LIKED_PLAY_CONTEXT } from '#lib/state/queue-order.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import type { PageProps } from './$types';

	const PAGE_SIZE = 100;

	let { data }: PageProps = $props();
	let liked = $derived(data.liked);
	// The favorites store is the live source of truth, the page data only
	// the starting list: a heart toggled here or in another tab patches
	// this list in place (an unlike drops its row, a rollback restores it)
	// without refetching the page.
	let visibleItems = $derived(
		liked.state === 'ok'
			? liked.value.items.filter((track) => !favorites.likedRemoved(track.id))
			: []
	);
	let removedHere = $derived(
		liked.state === 'ok' ? liked.value.items.length - visibleItems.length : 0
	);
	let total = $derived(
		liked.state === 'ok' ? Math.max(0, liked.value.total - removedHere) : 0
	);
	let currentPage = $derived(data.page);
	let totalPages = $derived(Math.max(1, Math.ceil(total / PAGE_SIZE)));
	let hasMore = $derived(liked.state === 'ok' ? liked.value.hasMore : false);
	let firstItem = $derived(liked.state === 'ok' ? liked.value.offset + 1 : 0);
	let lastItem = $derived(
		liked.state === 'ok' ? liked.value.offset + visibleItems.length : 0
	);

	function pageHref(target: number): string {
		const next = new URL(page.url.href);
		if (target <= 1) next.searchParams.delete('page');
		else next.searchParams.set('page', String(target));
		return `${next.pathname}${next.search}${next.hash}`;
	}

	function play(track: Track): void {
		if (liked.state !== 'ok') return;
		const list = visibleItems;
		const index = list.findIndex((entry) => entry.id === track.id);
		void player.playFromTracks(list, index >= 0 ? index : 0, 'queue', 0, LIKED_PLAY_CONTEXT);
	}

	function playAll(): void {
		if (liked.state !== 'ok' || visibleItems.length === 0) return;
		void player.playFromTracks(visibleItems, 0, 'queue', 0, LIKED_PLAY_CONTEXT);
	}

	function shuffleAll(): void {
		if (liked.state !== 'ok' || visibleItems.length === 0) return;
		// Shuffle first: the player shuffles the upcoming slice and remembers the
		// original order so turning shuffle off restores it.
		player.setShuffle(true);
		void player.playFromTracks(visibleItems, 0, 'queue', 0, LIKED_PLAY_CONTEXT);
	}
</script>

<svelte:head>
	<title>Liked Songs · Buzz</title>
</svelte:head>

<header class="page-header page-head">
	<div class="page-heading">
		<h1 class="page-header__title">Liked Songs</h1>
		{#if liked.state === 'ok'}
			<p class="page-header__meta meta">{formatCount(total, 'song')}</p>
		{/if}
	</div>
</header>

<LibraryTabs />

{#if liked.state === 'ok' && liked.offline}
	<p class="notice">Offline · showing saved Liked Songs.</p>
{/if}

{#if liked.state === 'ok'}
	{#if visibleItems.length > 0}
		<CollectionActions
			label="Liked Songs actions"
			onplay={playAll}
			onshuffle={shuffleAll}
			shuffleDisabled={visibleItems.length < 2}
		/>
		<TrackList>
			{#each visibleItems as track, index (track.id)}
				<TrackRow {track} index={index + 1} source="queue" onplay={play} />
			{/each}
		</TrackList>
		{#if currentPage <= totalPages && (currentPage > 1 || hasMore)}
			<Pager
				label="Liked song pages"
				page={currentPage}
				{totalPages}
				{total}
				{firstItem}
				{lastItem}
				{hasMore}
				href={pageHref}
			/>
		{/if}
	{:else if currentPage > 1 && total > 0}
		<StatePanel
			title="No liked songs on this page"
			message="The library changed. Return to the first page."
			actionLabel="First page"
			actionHref={pageHref(1)}
		/>
	{:else}
		<StatePanel
			title="No liked songs yet"
			message="Songs you like in Jellyfin appear here."
			actionLabel="Browse library"
			actionHref="/library/albums"
		/>
	{/if}
{:else if liked.state === 'unauthorized'}
	<SignInPanel />
{:else}
	<ErrorState message={liked.message} onRetry={() => void invalidateAll()} />
{/if}

<style>
	.notice {
		padding: var(--space-3) var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-sm);
		background: var(--surface);
		color: var(--muted);
		font-size: var(--text-meta);
	}
</style>
