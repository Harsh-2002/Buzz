<script lang="ts">
	import LibraryTabs from '#lib/components/LibraryTabs.svelte';
	import { goto, invalidateAll } from '$app/navigation';
	import { page } from '$app/state';
	import Icon from '#lib/components/Icon.svelte';
	import PlaylistCard from '#lib/components/PlaylistCard.svelte';
	import SignInPanel from '#lib/components/SignInPanel.svelte';
	import { formatCount } from '#lib/format.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { playlistDialogs } from '#lib/state/playlists.svelte.ts';
	import { playLiked } from '#lib/state/quick-play.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import type { PageProps } from './$types';

	let { data }: PageProps = $props();

	const PAGE_SIZE = 60;

	let playlists = $derived(data.playlists);
	let total = $derived(playlists.state === 'ok' ? playlists.value.total : 0);
	let likedTotal = $derived(data.likedTotal);
	let currentPage = $derived(data.page);
	let totalPages = $derived(Math.max(1, Math.ceil(total / PAGE_SIZE)));
	let hasMore = $derived(playlists.state === 'ok' ? playlists.value.hasMore : false);
	let firstItem = $derived(playlists.state === 'ok' ? playlists.value.offset + 1 : 0);
	let lastItem = $derived(
		playlists.state === 'ok' ? playlists.value.offset + playlists.value.items.length : 0
	);
	let selected = $derived(`${data.sort}:${data.order}`);
	let sortSummary = $derived(data.sort === 'created' ? 'New' : 'A–Z');
	let offline = $derived(playlists.state === 'ok' ? playlists.offline : false);
	let writable = $derived(session.canMutate && network.online);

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

	function create(): void {
		playlistDialogs.openCreate();
	}

	let likedBusy = $state(false);

	/** Play Liked Songs from this card without opening the page. */
	async function playLikedSongs(): Promise<void> {
		if (likedBusy || player.leased) return;
		likedBusy = true;
		try {
			await playLiked();
		} finally {
			likedBusy = false;
		}
	}
</script>

<svelte:head>
	<title>Playlists · Buzz</title>
</svelte:head>

<header class="page-header page-head">
	<div class="page-heading">
		<h1 class="page-header__title">Playlists</h1>
		{#if playlists.state === 'ok'}
			<p class="page-header__meta meta">
				{formatCount(total, 'playlist')}<span class="sort-summary">&nbsp;· {sortSummary}</span>
			</p>
		{/if}
	</div>
	<div class="page-header__actions">
		{#if playlists.state === 'ok' && total > 0}
			<label class="sort select-pill">
				<span class="sr-only">Sort playlists</span>
				<span class="sort-icon" aria-hidden="true"><Icon name="settings" size={18} /></span>
				<select value={selected} onchange={(event) => changeSort(event.currentTarget.value)}>
					<option value="name:asc">Name A–Z</option>
					<option value="created:desc">Recently created</option>
				</select>
			</label>
		{/if}
		<button
			class="button button--secondary new"
			type="button"
			disabled={!writable}
			title={writable ? undefined : 'Connect to create'}
			onclick={create}
		>
			<Icon name="plus" size={18} />
			<span class="new-label">New playlist</span>
		</button>
	</div>
</header>

<LibraryTabs />

{#if offline}
	<p class="notice">Offline · showing saved playlists. Connect to change.</p>
{:else if !network.online || session.offline}
	<p class="notice">Connect to change</p>
{/if}

{#snippet empty(kind: 'none' | 'page' | 'error', title: string, message: string)}
	<div class="empty-state" role="status">
		<div class="empty-copy">
			<h2>{title}</h2>
			<p>{message}</p>
		</div>
		{#if kind === 'none' && writable}
			<button class="button button--secondary" type="button" onclick={create}>
				<Icon name="plus" size={18} />
				New playlist
			</button>
		{:else if kind === 'page'}
			<a class="button button--secondary" href={pageHref(1)}>First page</a>
		{:else if kind === 'error'}
			<button class="button button--secondary" type="button" onclick={() => void invalidateAll()}>
				Retry
			</button>
		{/if}
	</div>
{/snippet}

{#if playlists.state !== 'unauthorized'}
	<div class="liked-card">
		<a class="liked-main" href="/library/liked">
			<span class="liked-mark" aria-hidden="true"><Icon name="heart" size={20} /></span>
			<span class="liked-copy">
				<span class="liked-title">Liked Songs</span>
				{#if likedTotal !== null}
					<span class="liked-meta">{formatCount(likedTotal, 'song')}</span>
				{/if}
			</span>
			<Icon name="chevron-right" size={18} class="liked-arrow" />
		</a>
		{#if likedTotal !== null && likedTotal > 0}
			<button
				class="liked-play"
				type="button"
				aria-label="Play Liked Songs"
				aria-busy={likedBusy}
				disabled={player.leased}
				onclick={() => void playLikedSongs()}
			>
				<Icon name="play" size={18} />
			</button>
		{/if}
	</div>
{/if}

{#if playlists.state === 'ok'}
	{#if playlists.value.items.length > 0}
		<ul class="playlist-grid">
			{#each playlists.value.items as playlist (playlist.id)}
				<li><PlaylistCard {playlist} /></li>
			{/each}
		</ul>
		{#if currentPage <= totalPages && (currentPage > 1 || hasMore)}
			<nav class="pager" aria-label="Playlist pages">
				{#if currentPage > 1}
					<a class="pager-link" href={pageHref(currentPage - 1)} rel="prev">
						Previous<span class="sr-only"> page</span>
					</a>
				{:else}
					<span class="pager-link" aria-disabled="true">
						Previous<span class="sr-only"> page</span>
					</span>
				{/if}
				<p class="pager-status" aria-live="polite">
					Page {currentPage} of {totalPages} · {firstItem}–{lastItem} of {total}
				</p>
				{#if hasMore}
					<a class="pager-link" href={pageHref(currentPage + 1)} rel="next">
						Next<span class="sr-only"> page</span>
					</a>
				{:else}
					<span class="pager-link" aria-disabled="true">
						Next<span class="sr-only"> page</span>
					</span>
				{/if}
			</nav>
		{/if}
	{:else if currentPage > 1 && total > 0}
		{@render empty('page', 'No playlists on this page', 'The library changed. Return to the first page.')}
	{:else}
		{@render empty(
			'none',
			'No playlists yet',
			'Create one here, or save the queue from Now Playing.'
		)}
	{/if}
{:else if playlists.state === 'unauthorized'}
	<SignInPanel />
{:else}
	{@render empty('error', "Couldn't load playlists.", 'Check your connection and try again.')}
{/if}

<style>
	/* The Library layout is a grid whose gap spaces the header, tabs, notice,
	   Liked Songs card, grid and pager, so nothing here adds its own margins. */
	.new {
		gap: var(--space-2);
	}

	/* Phones: New playlist is a 44 px icon beside the sort, so the actions fit
	   beside the title exactly as on Albums (the name stays for assistive tech). */
	@media (width < 600px) {
		.new {
			width: var(--control);
			padding: 0;
			border-radius: 50%;
		}

		.new-label {
			position: absolute;
			width: 1px;
			height: 1px;
			margin: -1px;
			overflow: hidden;
			clip-path: inset(50%);
			white-space: nowrap;
		}
	}

	.notice {
		padding: var(--space-3) var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-sm);
		background: var(--surface);
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.liked-card {
		display: flex;
		align-items: stretch;
		gap: var(--space-3);
		min-height: 72px;
		padding: var(--space-3) var(--card-pad);
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
		background: var(--surface);
	}

	/* The card body navigates; the trailing button beside it plays. */
	.liked-main {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		flex: 1;
		min-width: 0;
		color: inherit;
		text-decoration: none;
	}

	.liked-play {
		display: grid;
		place-items: center;
		flex: none;
		align-self: center;
		width: var(--control);
		height: var(--control);
		border-radius: 50%;
		color: var(--ink);
	}

	@media (hover: hover) and (pointer: fine) {
		.liked-play:hover:not(:disabled) {
			background: var(--wash);
		}
	}

	.liked-play:active:not(:disabled) {
		background: var(--wash);
	}

	.liked-mark {
		display: grid;
		place-items: center;
		flex: none;
		width: var(--control);
		height: var(--control);
		border-radius: 50%;
		background: var(--bg);
		color: var(--accent);
	}

	.liked-copy {
		display: grid;
		gap: var(--space-1);
		flex: 1;
		min-width: 0;
	}

	.liked-title {
		overflow: hidden;
		font-size: var(--text-body);
		font-weight: 650;
		line-height: 1.25;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.liked-meta {
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.liked-card :global(.liked-arrow) {
		flex: none;
		color: var(--muted);
	}

	@media (hover: hover) and (pointer: fine) {
		.liked-card:hover {
			border-color: var(--line-strong);
			background: var(--surface-hover);
		}
	}

	.liked-card:active {
		background: var(--surface-hover);
	}

	.playlist-grid {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(min(100%, 150px), 1fr));
		gap: var(--space-5) var(--space-4);
		min-width: 0;
	}

	/* A playlist card must shrink to its track, never push past the
	   content frame because of an unbroken name inside it. */
	.playlist-grid > li {
		min-width: 0;
	}

	/* Phones: 140 px covers, and always two columns down to 320 px. */
	@media (width < 600px) {
		.playlist-grid {
			grid-template-columns: repeat(auto-fill, minmax(min(100%, 140px), 1fr));
		}
	}

	@media (width < 360px) {
		.playlist-grid {
			grid-template-columns: repeat(2, minmax(0, 1fr));
		}
	}

	.empty-state .empty-copy {
		display: grid;
		gap: var(--space-2);
	}

	.empty-state h2 {
		color: var(--ink);
		font-size: var(--text-h2);
	}

	.empty-state p {
		font-size: var(--text-body);
		line-height: 1.45;
	}

	.pager {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: center;
		gap: var(--space-2) var(--space-4);
		padding-top: var(--space-4);
		border-top: 1px solid var(--line);
	}

	.pager-link {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		min-height: var(--control);
		padding: 0 var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-pill);
		background: var(--surface);
		font-size: var(--text-meta);
		font-weight: 650;
		text-decoration: none;
	}

	@media (hover: hover) and (pointer: fine) {
		.pager-link:hover {
			background: var(--surface-hover);
		}
	}

	.pager-link:active {
		background: var(--surface-hover);
	}

	.pager-link[aria-disabled='true'] {
		color: var(--faint);
		opacity: 0.6;
	}

	.pager-status {
		color: var(--muted);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
		text-align: center;
	}

	.sort {
		position: relative;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		flex: none;
		width: 10.5rem;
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
