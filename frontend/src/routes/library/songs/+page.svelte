<script lang="ts">
	import LibraryTabs from '#lib/components/LibraryTabs.svelte';
	import { invalidateAll } from '$app/navigation';
	import { page } from '$app/state';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import Pager from '#lib/components/Pager.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import TrackList from '#lib/components/TrackList.svelte';
	import TrackRow from '#lib/components/TrackRow.svelte';
	import { formatCount } from '#lib/format.ts';
	import type { Track } from '#lib/api/types.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { SONGS_PLAY_CONTEXT } from '#lib/state/queue-order.ts';
	import type { PageProps } from './$types';

	const PAGE_SIZE = 100;

	let { data }: PageProps = $props();
	let songs = $derived(data.songs);
	let total = $derived(songs.state === 'ok' ? songs.value.total : 0);
	let currentPage = $derived(data.page);
	let totalPages = $derived(Math.max(1, Math.ceil(total / PAGE_SIZE)));
	let hasMore = $derived(songs.state === 'ok' ? songs.value.hasMore : false);
	let firstItem = $derived(songs.state === 'ok' ? songs.value.offset + 1 : 0);
	let lastItem = $derived(
		songs.state === 'ok' ? songs.value.offset + songs.value.items.length : 0
	);

	function pageHref(target: number): string {
		const next = new URL(page.url.href);
		if (target <= 1) next.searchParams.delete('page');
		else next.searchParams.set('page', String(target));
		return `${next.pathname}${next.search}${next.hash}`;
	}

	function play(track: Track): void {
		if (songs.state !== 'ok') return;
		const list = songs.value.items;
		const index = list.findIndex((entry) => entry.id === track.id);
		void player.playFromTracks(list, index >= 0 ? index : 0, 'queue', 0, SONGS_PLAY_CONTEXT);
	}
</script>

<svelte:head>
	<title>Songs · Buzz</title>
</svelte:head>

<header class="page-header page-head">
	<div class="page-heading">
		<h1 class="page-header__title">Songs</h1>
		{#if songs.state === 'ok'}
			<p class="page-header__meta meta">{formatCount(total, 'song')}</p>
		{/if}
	</div>
</header>

<LibraryTabs />

{#if songs.state === 'ok'}
	{#if songs.value.items.length > 0}
		<TrackList>
			{#each songs.value.items as track, index (track.id)}
				<TrackRow {track} index={index + 1} source="queue" onplay={play} />
			{/each}
		</TrackList>
		{#if currentPage <= totalPages && (currentPage > 1 || hasMore)}
			<Pager
				label="Song pages"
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
			title="No songs on this page"
			message="The library changed. Return to the first page."
			actionLabel="First page"
			actionHref={pageHref(1)}
		/>
	{:else}
		<StatePanel
			title="No songs yet"
			message="Add music in Jellyfin, then refresh."
			actionLabel="Refresh"
			onAction={() => void invalidateAll()}
		/>
	{/if}
{:else if songs.state === 'unauthorized'}
	<SignInPanel />
{:else}
	<ErrorState message={songs.message} onRetry={() => void invalidateAll()} />
{/if}
