<script lang="ts">
	import LibraryTabs from '#lib/components/LibraryTabs.svelte';
	import { invalidateAll } from '$app/navigation';
	import { page } from '$app/state';
	import ArtistCard from '#lib/components/ArtistCard.svelte';
	import CardGrid from '#lib/components/CardGrid.svelte';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import Pager from '#lib/components/Pager.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import { formatCount } from '#lib/format.ts';
	import type { PageProps } from './$types';

	const PAGE_SIZE = 100;

	let { data }: PageProps = $props();
	let artists = $derived(data.artists);
	let total = $derived(artists.state === 'ok' ? artists.value.total : 0);
	let currentPage = $derived(data.page);
	let totalPages = $derived(Math.max(1, Math.ceil(total / PAGE_SIZE)));
	let hasMore = $derived(artists.state === 'ok' ? artists.value.hasMore : false);
	let firstItem = $derived(artists.state === 'ok' ? artists.value.offset + 1 : 0);
	let lastItem = $derived(
		artists.state === 'ok' ? artists.value.offset + artists.value.items.length : 0
	);

	function pageHref(target: number): string {
		const next = new URL(page.url.href);
		if (target <= 1) next.searchParams.delete('page');
		else next.searchParams.set('page', String(target));
		return `${next.pathname}${next.search}${next.hash}`;
	}
</script>

<svelte:head>
	<title>Artists · Buzz</title>
</svelte:head>

<header class="page-header page-head">
	<div class="page-heading">
		<h1 class="page-header__title">Artists</h1>
		{#if artists.state === 'ok'}
			<p class="page-header__meta meta">{formatCount(total, 'artist')}</p>
		{/if}
	</div>
</header>

<LibraryTabs />

{#if artists.state === 'ok'}
	{#if artists.value.items.length > 0}
		<CardGrid kind="artist">
			{#each artists.value.items as artist (artist.id)}
				<li><ArtistCard {artist} /></li>
			{/each}
		</CardGrid>
		{#if currentPage <= totalPages && (currentPage > 1 || hasMore)}
			<Pager
				label="Artist pages"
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
			title="No artists on this page"
			message="The library changed. Return to the first page."
			actionLabel="First page"
			actionHref={pageHref(1)}
		/>
	{:else}
		<StatePanel
			title="No artists yet"
			message="Add music in Jellyfin, then refresh."
			actionLabel="Refresh"
			onAction={() => void invalidateAll()}
		/>
	{/if}
{:else if artists.state === 'unauthorized'}
	<SignInPanel />
{:else}
	<ErrorState message={artists.message} onRetry={() => void invalidateAll()} />
{/if}
