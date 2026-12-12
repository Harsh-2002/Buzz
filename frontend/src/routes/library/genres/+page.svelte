<script lang="ts">
	import LibraryTabs from '#lib/components/LibraryTabs.svelte';
	import { invalidateAll } from '$app/navigation';
	import { page } from '$app/state';
	import CardGrid from '#lib/components/CardGrid.svelte';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import GenreCard from '#lib/components/GenreCard.svelte';
	import Pager from '#lib/components/Pager.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import { formatCount } from '#lib/format.ts';
	import type { PageProps } from './$types';

	const PAGE_SIZE = 100;

	let { data }: PageProps = $props();
	let genres = $derived(data.genres);
	let total = $derived(genres.state === 'ok' ? genres.value.total : 0);
	let currentPage = $derived(data.page);
	let totalPages = $derived(Math.max(1, Math.ceil(total / PAGE_SIZE)));
	let hasMore = $derived(genres.state === 'ok' ? genres.value.hasMore : false);
	let firstItem = $derived(genres.state === 'ok' ? genres.value.offset + 1 : 0);
	let lastItem = $derived(
		genres.state === 'ok' ? genres.value.offset + genres.value.items.length : 0
	);

	function pageHref(target: number): string {
		const next = new URL(page.url.href);
		if (target <= 1) next.searchParams.delete('page');
		else next.searchParams.set('page', String(target));
		return `${next.pathname}${next.search}${next.hash}`;
	}
</script>

<svelte:head>
	<title>Genres · Buzz</title>
</svelte:head>

<header class="page-header page-head">
	<div class="page-heading">
		<h1 class="page-header__title">Genres</h1>
		{#if genres.state === 'ok'}
			<p class="page-header__meta meta">{formatCount(total, 'genre')}</p>
		{/if}
	</div>
</header>

<LibraryTabs />

{#if genres.state === 'ok'}
	{#if genres.value.items.length > 0}
		<CardGrid kind="genre">
			{#each genres.value.items as genre (genre.id)}
				<li><GenreCard {genre} /></li>
			{/each}
		</CardGrid>
		{#if currentPage <= totalPages && (currentPage > 1 || hasMore)}
			<Pager
				label="Genre pages"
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
			title="No genres on this page"
			message="The library changed. Return to the first page."
			actionLabel="First page"
			actionHref={pageHref(1)}
		/>
	{:else}
		<StatePanel
			title="No genres yet"
			message="Add music in Jellyfin, then refresh."
			actionLabel="Refresh"
			onAction={() => void invalidateAll()}
		/>
	{/if}
{:else if genres.state === 'unauthorized'}
	<SignInPanel />
{:else}
	<ErrorState message={genres.message} onRetry={() => void invalidateAll()} />
{/if}
