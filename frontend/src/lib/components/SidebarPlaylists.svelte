<script lang="ts">
	import { page } from '$app/state';
	import { tick } from 'svelte';
	import type { PlaylistSummary } from '#lib/api/types.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { playlistDialogs, playlists } from '#lib/state/playlists.svelte.ts';
	import { playPlaylistById } from '#lib/state/quick-play.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import Icon from './Icon.svelte';
	import PlaylistMoreMenu from './PlaylistMoreMenu.svelte';

	interface Props {
		collapsed?: boolean;
	}

	let { collapsed = false }: Props = $props();

	let list = $state<HTMLElement>();

	let items = $derived(playlists.items);
	let activeId = $derived.by(() => {
		const match = /^\/playlist\/(pl-[0-9a-f]{12})$/.exec(page.url.pathname);
		return match?.[1] ?? null;
	});
	let loading = $derived(playlists.loading && items.length === 0);
	let writable = $derived(session.canMutate);

	$effect(() => {
		if (session.accountKey) void playlists.ensureList();
	});

	$effect(() => {
		const id = activeId;
		if (!id || collapsed) return;
		void tick().then(() => {
			const row = list?.querySelector<HTMLElement>(`[data-playlist-id="${id}"]`);
			row?.scrollIntoView({ block: 'nearest' });
		});
	});

	function subtitle(item: PlaylistSummary): string {
		const count = `${item.trackCount} ${item.trackCount === 1 ? 'song' : 'songs'}`;
		return item.owner === 'shared' ? `Shared · ${count}` : count;
	}

	function create(): void {
		playlistDialogs.openCreate();
	}

	let playingId = $state<string | null>(null);

	/** Play the row's playlist without opening it. */
	async function playRow(item: PlaylistSummary): Promise<void> {
		if (playingId || player.lockedByParty) return;
		playingId = item.id;
		try {
			await playPlaylistById(item.id, item.name);
		} finally {
			playingId = null;
		}
	}
</script>

{#if collapsed}
	<a
		class="rail-link"
		href="/library/playlists"
		aria-label="Playlists"
		aria-current={page.url.pathname.startsWith('/library/playlists') ||
		page.url.pathname.startsWith('/playlist/')
			? 'page'
			: undefined}
	>
		<Icon name="library" size={20} />
	</a>
{:else}
	<nav class="playlists" aria-label="Playlists" bind:this={list}>
		{#if loading}
			<ul class="skeletons" aria-hidden="true">
				{#each Array(6) as _, index (index)}
					<li class="skeleton-row">
						<span class="skeleton title-bar"></span>
						<span class="skeleton subtitle-bar"></span>
					</li>
				{/each}
			</ul>
			<span class="sr-only" role="status">Loading playlists…</span>
		{:else if playlists.error && items.length === 0}
			<div class="state">
				<p>Couldn't load playlists.</p>
				<button type="button" onclick={() => void playlists.ensureList(true)}>Try again</button>
			</div>
		{:else if items.length === 0}
			<div class="state">
				<p>No playlists yet</p>
				<button
					type="button"
					disabled={!writable}
					title={writable ? undefined : 'Connect to create'}
					onclick={create}
				>
					{writable ? 'Create one' : 'Connect to create'}
				</button>
			</div>
		{:else}
			<ul>
				{#each items as item (item.id)}
					{@const active = item.id === activeId}
					<li
						class="row"
						class:active
						class:with-actions={item.canEdit || item.canDelete}
						data-playlist-id={item.id}
					>
						<a
							class="row-link"
							href={`/playlist/${item.id}`}
							aria-current={active ? 'page' : undefined}
							title={item.name}
						>
							<span class="name">{item.name}</span>
							<span class="sub">{subtitle(item)}</span>
						</a>
						{#if item.trackCount > 0}
							<button
								class="row-play-button"
								type="button"
								aria-label={`Play ${item.name}`}
								aria-busy={playingId === item.id}
								disabled={player.lockedByParty}
								onclick={() => void playRow(item)}
							>
								<Icon name="play" size={18} />
							</button>
						{/if}
						{#if item.canEdit || item.canDelete}
							<span class="actions">
								<PlaylistMoreMenu
									playlist={item}
									disabled={!writable}
									label={`More options for ${item.name}`}
								/>
							</span>
						{/if}
					</li>
				{/each}
			</ul>
			{#if playlists.hasMore}
				<a class="all" href="/library/playlists">All playlists</a>
			{/if}
			{#if playlists.error}
				<p class="refresh-error">
					Couldn't refresh. <button type="button" onclick={() => void playlists.ensureList(true)}
						>Retry</button
					>
				</p>
			{/if}
		{/if}
	</nav>
{/if}

<style>
	.playlists {
		min-width: 0;
	}

	ul {
		display: grid;
		gap: var(--space-1);
	}

	.row {
		position: relative;
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		align-items: center;
		min-height: 52px;
		border-radius: var(--radius-md);
	}

	/* The wash and the selected fill cover the whole row, including the
	   More button, so the fill never stops mid-row. */
	.row.with-actions {
		grid-template-columns: minmax(0, 1fr) var(--control);
	}

	.row-link {
		position: relative;
		display: grid;
		align-content: center;
		gap: var(--space-1);
		min-width: 0;
		min-height: 52px;
		padding: var(--space-1) var(--space-3);
		border-radius: var(--radius-md);
		color: var(--ink);
		text-decoration: none;
	}

	.name {
		overflow: hidden;
		font-size: 0.84rem;
		font-weight: 600;
		line-height: 1.25;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.sub {
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-caption);
		font-weight: 500;
		line-height: 1.25;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.actions {
		display: grid;
		place-items: center;
		width: var(--control);
	}

	.actions :global(.more-trigger) {
		width: var(--control);
		min-width: var(--control);
		min-height: var(--control);
		color: var(--muted);
		opacity: 0.55;
	}

	/* Tap to play without opening the playlist: a 44 px target at the row
	   end, beside More when the row has actions. It overlays the row end, so
	   the row geometry never moves; it is revealed on hover (fine pointers)
	   or keyboard focus and stays tabbable at all times. */
	.row-play-button {
		position: absolute;
		top: 50%;
		right: 0;
		translate: 0 -50%;
		display: grid;
		place-items: center;
		width: var(--control);
		height: var(--control);
		border-radius: var(--radius-md);
		color: var(--ink);
		opacity: 0;
	}

	.row.with-actions .row-play-button {
		right: var(--control);
	}

	.row-play-button:active {
		background: var(--wash);
	}

	.row:focus-within .row-play-button,
	.row-play-button:focus-visible {
		opacity: 1;
	}

	@media (hover: hover) and (pointer: fine) {
		.row:hover .row-play-button {
			opacity: 1;
		}

		.row-play-button:hover {
			background: var(--wash);
		}
	}

	/* No hover to reveal them on touch-only screens (a tablet at desktop
	   width included): show the play target quietly in the muted colour.
	   Fine pointers keep the hover/focus reveal above. */
	@media (hover: none), (pointer: coarse) {
		.actions :global(.more-trigger) {
			opacity: 1;
		}

		.row-play-button {
			opacity: 1;
			color: var(--muted);
		}
	}

	@media (hover: hover) and (pointer: fine) {
		.row:hover {
			background: var(--wash);
		}

		.row:hover .actions :global(.more-trigger),
		.actions :global(.more-trigger:focus-visible),
		.actions :global(.more-trigger[aria-expanded='true']) {
			opacity: 1;
		}
	}

	.row:has(.row-link:active) {
		background: var(--wash);
	}

	.row.active {
		background: color-mix(in oklab, var(--accent) 9%, transparent);
	}

	.row.active .row-link {
		color: var(--accent);
	}

	.row.active .sub {
		color: color-mix(in oklab, var(--accent) 68%, var(--muted));
	}

	.row-link:focus-visible {
		outline-offset: -2px;
	}

	.all {
		display: flex;
		align-items: center;
		min-height: var(--control);
		margin-top: var(--space-1);
		padding: 0 var(--space-3);
		border-radius: var(--radius-md);
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 600;
		text-decoration: none;
	}

	@media (hover: hover) and (pointer: fine) {
		.all:hover {
			color: var(--ink);
			background: var(--wash);
		}
	}

	.all:active {
		color: var(--ink);
		background: var(--wash);
	}

	.skeletons {
		display: grid;
		gap: var(--space-1);
	}

	.skeleton-row {
		display: grid;
		align-content: center;
		gap: var(--space-2);
		height: 52px;
		padding: var(--space-2) var(--space-3);
	}

	.title-bar {
		width: 60%;
		height: 0.7rem;
	}

	.subtitle-bar {
		width: 40%;
		height: 0.55rem;
		opacity: 0.7;
	}

	.state {
		display: grid;
		gap: var(--space-1);
		padding: var(--space-3) var(--space-3) var(--space-2);
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.35;
	}

	.state button,
	.refresh-error button {
		justify-self: start;
		min-height: var(--control);
		margin-inline: calc(var(--space-3) * -1);
		padding: 0 var(--space-3);
		border-radius: var(--radius-md);
		color: var(--accent);
		font-size: var(--text-meta);
		font-weight: 650;
		text-align: start;
	}

	@media (hover: hover) and (pointer: fine) {
		.state button:hover:not(:disabled),
		.refresh-error button:hover {
			background: var(--wash);
		}
	}

	.state button:disabled {
		color: var(--faint);
	}

	.refresh-error {
		padding: var(--space-2) var(--space-3);
		color: var(--danger);
		font-size: 0.74rem;
		line-height: 1.4;
	}

	.rail-link {
		display: grid;
		place-items: center;
		width: 44px;
		height: 44px;
		margin: 0 auto;
		border-radius: var(--radius-md);
		color: var(--muted);
	}

	@media (hover: hover) and (pointer: fine) {
		.rail-link:hover {
			background: var(--wash);
			color: var(--ink);
		}
	}

	.rail-link:active {
		background: var(--wash);
		color: var(--ink);
	}

	.rail-link[aria-current='page'] {
		background: color-mix(in oklab, var(--accent) 9%, transparent);
		color: var(--accent);
	}
</style>
