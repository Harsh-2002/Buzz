<script lang="ts">
	import LibraryTabs from '#lib/components/LibraryTabs.svelte';
	import { goto, invalidateAll } from '$app/navigation';
	import { page } from '$app/state';
	import AlbumCard from '#lib/components/AlbumCard.svelte';
	import CardGrid from '#lib/components/CardGrid.svelte';
	import ErrorState from '#lib/components/ErrorState.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import Pager from '#lib/components/Pager.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import StatePanel from '#lib/components/StatePanel.svelte';
	import { formatCount, formatSyncedAt } from '#lib/format.ts';
	import type { PageProps } from './$types';

	let { data }: PageProps = $props();

	const PAGE_SIZE = 100;

	let albums = $derived(data.albums);
	let total = $derived(albums.state === 'ok' ? albums.value.total : 0);
	let syncedAt = $derived(albums.state === 'ok' ? formatSyncedAt(albums.value.syncedAt) : null);
	let selected = $derived(`${data.sort}:${data.order}`);
	let sortSummary = $derived(
		selected === 'title:asc'
			? 'A–Z'
			: selected === 'added:desc'
				? 'New'
				: selected === 'year:desc'
					? 'Year'
					: 'Played'
	);
	let currentPage = $derived(data.page);
	let totalPages = $derived(Math.max(1, Math.ceil(total / PAGE_SIZE)));
	let hasMore = $derived(albums.state === 'ok' ? albums.value.hasMore : false);
	let firstItem = $derived(albums.state === 'ok' ? albums.value.offset + 1 : 0);
	let lastItem = $derived(
		albums.state === 'ok' ? albums.value.offset + albums.value.items.length : 0
	);

	function changeSort(value: string): void {
		const [sort, order] = value.split(':');
		const next = new URL(page.url.href);
		next.searchParams.set('sort', sort);
		next.searchParams.set('order', order);
		next.searchParams.delete('page');
		void goto(next);
	}

	function pageHref(target: number): string {
		const next = new URL(page.url.href);
		if (target <= 1) next.searchParams.delete('page');
		else next.searchParams.set('page', String(target));
		return `${next.pathname}${next.search}${next.hash}`;
	}
</script>

<svelte:head>
	<title>Albums · Buzz</title>
</svelte:head>

<header class="page-header page-head">
	<div class="page-heading">
		<h1 class="page-header__title">Albums</h1>
		{#if albums.state === 'ok'}
			<p class="page-header__meta meta">
				{formatCount(total, 'album')}<span class="sort-summary">{' · '}{sortSummary}</span>{syncedAt
					? ` · Updated ${syncedAt}`
					: ''}
			</p>
		{/if}
	</div>
	{#if albums.state === 'ok' && total > 0}
		<div class="page-header__actions">
			<label class="sort select-pill">
				<span class="sr-only">Sort albums</span>
				<span class="sort-icon" aria-hidden="true"><Icon name="settings" size={18} /></span>
				<select value={selected} onchange={(event) => changeSort(event.currentTarget.value)}>
					<option value="title:asc">Title A–Z</option>
					<option value="added:desc">Recently added</option>
					<option value="year:desc">Newest release</option>
					<option value="played:desc">Most played</option>
				</select>
			</label>
		</div>
	{/if}
</header>

<LibraryTabs />

{#if albums.state === 'ok'}
	{#if albums.value.items.length > 0}
		<CardGrid kind="album">
			{#each albums.value.items as album (album.id)}
				<li><AlbumCard {album} /></li>
			{/each}
		</CardGrid>
		{#if currentPage <= totalPages && (currentPage > 1 || hasMore)}
			<Pager
				label="Album pages"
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
			title="No albums on this page"
			message="The library changed. Return to the first page."
			actionLabel="First page"
			actionHref={pageHref(1)}
		/>
	{:else}
		<StatePanel
			title="Your library is empty"
			message="Add music in Jellyfin, then refresh."
			actionLabel="Refresh"
			onAction={() => void invalidateAll()}
		/>
	{/if}
{:else if albums.state === 'unauthorized'}
	<SignInPanel />
{:else}
	<ErrorState message={albums.message} onRetry={() => void invalidateAll()} />
{/if}

<style>
	.sort {
		position: relative;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		flex: none;
		width: 10rem;
		min-width: var(--control);
		min-height: var(--control);
		max-width: 100%;
	}

	.sort-icon {
		display: none;
	}

	.sort-summary {
		display: none;
	}

	/* On phones the sort control collapses to one 44 px icon button. */
	@media (width < 600px) {
		.sort-summary {
			display: inline;
		}

		.sort {
			width: var(--control);
			height: var(--control);
			border: 1px solid var(--line);
			border-radius: 50%;
			background: var(--surface);
			color: var(--muted);
		}

		.sort::after {
			display: none;
		}

		.sort-icon {
			position: absolute;
			inset: 0;
			display: grid;
			place-items: center;
			pointer-events: none;
		}

		/* Cover the circle's border too, so the whole 44 px is the control. */
		.sort select {
			position: absolute;
			inset: -1px;
			width: calc(100% + 2px);
			max-width: none;
			height: calc(100% + 2px);
			padding: 0;
			font-size: 16px;
			opacity: 0;
			cursor: pointer;
		}

		.sort:has(select:focus-visible) {
			border-color: var(--accent);
			color: var(--accent);
		}
	}

	@media (forced-colors: active) {
		.sort select:focus-visible,
		.sort:has(select:focus-visible) {
			forced-color-adjust: none;
			border-color: Highlight;
			background: Canvas;
			color: CanvasText;
		}
	}
</style>
