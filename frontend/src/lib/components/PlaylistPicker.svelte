<script lang="ts">
	import { invalidateAll } from '$app/navigation';
	import { page } from '$app/state';
	import { tick } from 'svelte';
	import { scrollFade } from '#lib/actions/popover.ts';
	import { ApiError } from '#lib/api/client.ts';
	import type { PlaylistSummary } from '#lib/api/types.ts';
	import {
		playlistDialogs,
		playlistPicker,
		playlists
	} from '#lib/state/playlists.svelte.ts';
	import Icon from './Icon.svelte';

	interface Option {
		playlist: PlaylistSummary;
		recent: boolean;
	}

	let request = $derived(playlistPicker.request);
	let dialog = $state<HTMLDialogElement>();
	let query = $state('');
	let activeId = $state<string | null>(null);
	let busyId = $state<string | null>(null);
	let generation = 0;
	let error = $state<string | null>(null);
	let keyboardFocus = $state(true);
	let titleEl = $state<HTMLHeadingElement>();
	let pressedBackdrop = false;

	let all = $derived(playlists.items);
	let filtered = $derived.by(() => {
		const term = query.trim().toLocaleLowerCase();
		if (!term) return all;
		return all.filter((playlist) => playlist.name.toLocaleLowerCase().includes(term));
	});
	let options = $derived.by((): Option[] => {
		if (query.trim()) {
			return filtered.map((playlist) => ({ playlist, recent: false }));
		}
		const recent = playlists.recentIds
			.map((id) => all.find((playlist) => playlist.id === id) ?? null)
			.filter((playlist): playlist is PlaylistSummary => playlist !== null);
		const recentIds = new Set(recent.map((playlist) => playlist.id));
		return [
			...recent.map((playlist) => ({ playlist, recent: true })),
			...all
				.filter((playlist) => !recentIds.has(playlist.id))
				.map((playlist) => ({ playlist, recent: false }))
		];
	});
	let recentCount = $derived(options.filter((option) => option.recent).length);
	let trackCount = $derived(request?.tracks.length ?? 0);
	let summary = $derived(
		trackCount === 1 ? (request?.tracks[0]?.title ?? '1 song') : `${trackCount} songs`
	);

	function optionId(id: string): string {
		return `playlist-picker-option-${id}`;
	}

	/**
	 * Uses only details already read in this session (the detail route records
	 * them); never starts one request per row. A partial page cannot prove
	 * membership, so the store returns false until it has a complete read.
	 */
	function alreadyContains(playlist: PlaylistSummary): boolean {
		const tracks = request?.tracks;
		return Boolean(
			tracks?.length &&
				playlists.containsTracks(
					playlist.id,
					tracks.map((track) => track.id)
				)
		);
	}

	function close(restoreFocus = true): void {
		// Closing is immediate even while an add request is in flight.
		generation += 1;
		busyId = null;
		dialog?.close();
		playlistPicker.close(restoreFocus);
	}

	function isBackdrop(event: MouseEvent): boolean {
		if (!dialog || event.target !== dialog) return false;
		const rect = dialog.getBoundingClientRect();
		return (
			event.clientY < rect.top ||
			event.clientY >= rect.bottom ||
			event.clientX < rect.left ||
			event.clientX >= rect.right
		);
	}

	function failure(cause: unknown): string {
		if (cause instanceof ApiError) {
			if (cause.status === 409) return 'This playlist changed. Try again.';
			if (cause.status === 403) return "You don't have permission to change this playlist.";
			if (cause.status === 404) return 'This playlist no longer exists.';
			if (cause.status === 0) return 'Connect to change.';
			return cause.message;
		}
		return cause instanceof Error ? cause.message : 'Something went wrong.';
	}

	async function pick(playlist: PlaylistSummary): Promise<void> {
		const current = request;
		if (!current || busyId) return;
		error = null;
		busyId = playlist.id;
		const attempt = ++generation;
		const currentAttempt = () => attempt === generation;
		try {
			await playlists.addTracks(playlist.id, current.tracks.map((track) => track.id));
			playlists.markRecent(playlist.id);
			if (!currentAttempt()) return;
			dialog?.close();
			playlistPicker.close(false);
			playlists.notify(`Added to ${playlist.name}`, {
				label: 'Open',
				href: `/playlist/${playlist.id}`
			});
			// Only a page already showing this playlist (its detail, or the
			// playlists list with its counts) re-reads in the background;
			// every other page keeps its list exactly as it was.
			if (
				page.url.pathname === `/playlist/${playlist.id}` ||
				page.url.pathname === '/library/playlists'
			) {
				void invalidateAll();
			}
		} catch (cause) {
			if (!currentAttempt()) return;
			error = failure(cause);
			if (cause instanceof ApiError && (cause.status === 409 || cause.status === 404)) {
				playlists.refreshList();
				void invalidateAll();
			}
		} finally {
			if (currentAttempt()) busyId = null;
		}
	}

	function createNew(): void {
		const current = request;
		if (!current) return;
		playlistDialogs.openCreate({
			trackIds: current.tracks.map((track) => track.id),
			after: 'stay',
			trigger: playlistPicker.trigger
		});
		close(false);
	}

	function moveActive(step: 1 | -1): void {
		if (options.length === 0) return;
		const index = options.findIndex((option) => option.playlist.id === activeId);
		const next = index < 0 ? 0 : (index + step + options.length) % options.length;
		activeId = options[next].playlist.id;
	}

	function onSearchKeydown(event: KeyboardEvent): void {
		if (event.key === 'ArrowDown') {
			event.preventDefault();
			moveActive(1);
			return;
		}
		if (event.key === 'ArrowUp') {
			event.preventDefault();
			moveActive(-1);
			return;
		}
		if (event.key === 'Home') {
			event.preventDefault();
			activeId = options[0]?.playlist.id ?? null;
			return;
		}
		if (event.key === 'End') {
			event.preventDefault();
			activeId = options.at(-1)?.playlist.id ?? null;
			return;
		}
		if (event.key === 'Enter') {
			const active = options.find((option) => option.playlist.id === activeId);
			if (active) {
				event.preventDefault();
				void pick(active.playlist);
			}
		}
	}

	$effect(() => {
		const current = request;
		if (!current) {
			generation += 1;
			busyId = null;
			if (dialog?.open) dialog.close();
			return;
		}
		query = '';
		error = null;
		generation += 1;
		busyId = null;
		activeId = null;
		void playlists.ensureList();
		void tick().then(() => {
			if (request !== current) return;
			if (dialog && !dialog.open) dialog.showModal();
			keyboardFocus = !window.matchMedia('(hover: none), (pointer: coarse)').matches;
			// The heading takes focus, never the search field: a tap or click
			// puts the caret there, and no keyboard opens by itself.
			titleEl?.focus({ preventScroll: true });
		});
	});

	$effect(() => {
		const list = options;
		if (list.length === 0) {
			if (activeId !== null) activeId = null;
			return;
		}
		if (!activeId || !list.some((option) => option.playlist.id === activeId)) {
			activeId = list[0].playlist.id;
		}
	});
</script>

<dialog
	class="picker-dialog"
	class:pointer={!keyboardFocus}
	bind:this={dialog}
	aria-labelledby="playlist-picker-title"
	oncancel={(event) => {
		event.preventDefault();
		close(true);
	}}
	onpointerdown={(event) => {
		keyboardFocus = false;
		pressedBackdrop = isBackdrop(event);
	}}
	onkeydown={() => (keyboardFocus = true)}
	onclick={(event) => {
		if (pressedBackdrop && isBackdrop(event)) close(true);
	}}
>
	{#if request}
		<div class="picker-shell" aria-busy={busyId !== null}>
			<header class="picker-head">
				<div class="title-block">
					<h2 id="playlist-picker-title" tabindex="-1" bind:this={titleEl}>Add to playlist</h2>
					<p class="subtitle" title={summary}>{summary}</p>
				</div>
				<button
					class="icon-button close"
					type="button"
					aria-label="Close add to playlist"
					onclick={() => close(true)}
				>
					<Icon name="close" size={20} />
				</button>
			</header>

			<div class="search-row">
				<label class="sr-only" for="playlist-picker-search">Search playlists</label>
				<span class="search-icon" aria-hidden="true"><Icon name="search" size={18} /></span>
				<input
					id="playlist-picker-search"
					bind:value={query}
					type="search"
					role="combobox"
					aria-expanded="true"
					aria-haspopup="listbox"
					aria-controls="playlist-picker-list"
					aria-autocomplete="list"
					aria-activedescendant={activeId ? optionId(activeId) : undefined}
					autocomplete="off"
					autocapitalize="off"
					spellcheck="false"
					placeholder="Search playlists"
					onkeydown={onSearchKeydown}
				/>
			</div>

			<div class="list-wrap" use:scrollFade>
				{#if options.length > 0}
					<div id="playlist-picker-list" class="list" role="listbox" aria-label="Playlists">
						{#each options as option, index (option.playlist.id)}
							{#if !query.trim() && index === 0 && recentCount > 0}
								<p class="group-label" aria-hidden="true">Recent</p>
							{/if}
							{#if !query.trim() && index === recentCount && options.length > recentCount}
								<p class="group-label" aria-hidden="true">All playlists</p>
							{/if}
							<button
								id={optionId(option.playlist.id)}
								class="option"
								class:active={option.playlist.id === activeId}
								type="button"
								role="option"
								aria-selected={option.playlist.id === activeId}
								tabindex="-1"
								disabled={busyId !== null}
								onpointermove={() => (activeId = option.playlist.id)}
								onclick={() => void pick(option.playlist)}
							>
								<span class="option-copy">
									<span class="option-name">{option.playlist.name}</span>
									<span class="option-meta">
										{busyId === option.playlist.id
											? 'Adding…'
											: `${option.playlist.trackCount} ${
													option.playlist.trackCount === 1 ? 'song' : 'songs'
												}`}
									</span>
									{#if alreadyContains(option.playlist)}
										<span class="option-hint">
											Already contains {trackCount === 1 ? 'this song' : 'these songs'}
										</span>
									{/if}
								</span>
								{#if busyId === option.playlist.id}
									<span class="busy-mark" aria-hidden="true">…</span>
								{/if}
							</button>
						{/each}
					</div>
				{:else if playlists.loading}
					<div class="loading" aria-hidden="true">
						{#each Array(4) as _, index (index)}
							<span class="skeleton option-skeleton"></span>
						{/each}
					</div>
					<span class="sr-only" role="status">Loading playlists…</span>
				{:else if playlists.error}
					<div class="empty" role="alert">
						<p>Couldn't load playlists.</p>
						<button type="button" onclick={() => void playlists.ensureList(true)}>Try again</button>
					</div>
				{:else}
					<div class="empty" role="status">
						<p>No playlists yet.</p>
						<p>Create one and add this song now.</p>
					</div>
				{/if}

				{#if error}
					<p class="error" role="alert">{error}</p>
				{/if}

				{#if playlists.hasMore && !query.trim()}
					<p class="more-note">
						Showing the first {all.length}. <a href="/library/playlists">All playlists</a>
					</p>
				{/if}
			</div>

			<div class="picker-foot">
				<button class="new" type="button" disabled={busyId !== null} onclick={createNew}>
					<Icon name="plus" size={18} />
					<span>New playlist…</span>
				</button>
			</div>
		</div>
	{/if}
</dialog>

<style>
	.picker-dialog {
		position: fixed;
		inset: 0;
		width: min(400px, calc(100vw - 2 * var(--space-4)));
		max-width: min(400px, calc(100vw - 2 * var(--space-4)));
		max-height: min(85dvh, 640px);
		margin: auto;
		padding: 0;
		border: 1px solid var(--line-strong);
		border-radius: var(--radius-lg);
		background: var(--surface-raised);
		color: var(--ink);
		box-shadow: var(--shadow-2);
		overflow: hidden;
	}

	.picker-dialog::backdrop {
		background: color-mix(in oklab, var(--bg) 70%, transparent);
	}

	.picker-dialog[open] {
		display: block;
	}

	.picker-shell {
		display: grid;
		grid-template-rows: auto auto minmax(0, 1fr) auto;
		max-height: inherit;
	}

	.picker-head {
		display: grid;
		grid-template-columns: minmax(0, 1fr) var(--control);
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-3) var(--space-3) var(--space-3) var(--space-4);
		border-bottom: 1px solid var(--line);
	}

	.title-block {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	h2 {
		overflow: hidden;
		font-size: var(--text-h2);
		font-weight: 700;
		letter-spacing: -0.02em;
		line-height: 1.25;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.subtitle {
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.close {
		justify-self: end;
	}

	.search-row {
		position: relative;
		padding: var(--space-4) var(--space-4) var(--space-2);
	}

	.search-icon {
		position: absolute;
		top: calc(var(--space-4) + var(--control) / 2);
		left: calc(var(--space-4) + var(--space-3));
		display: grid;
		place-items: center;
		color: var(--muted);
		transform: translateY(-50%);
		pointer-events: none;
	}

	.search-row input {
		width: 100%;
		min-height: var(--control);
		padding: 0 var(--space-3) 0 calc(var(--space-3) + var(--icon-md) + var(--space-2));
		border: 1px solid var(--line);
		border-radius: var(--radius-sm);
		background: var(--surface);
		color: var(--ink);
		font-size: var(--text-body);
	}

	.search-row input:focus {
		outline: none;
	}

	.picker-head h2:focus {
		outline: none;
	}

	.search-row input::placeholder {
		color: var(--faint);
	}

	/* The list scrolls inside the dialog (scrollbars are hidden app-wide), so a
	   bottom fade marks rows below the fold and the bottom padding lets the
	   last one scroll fully clear of the footer. */
	.list-wrap {
		min-height: 0;
		padding: 0 var(--space-3) var(--space-4);
		overflow-y: auto;
		overscroll-behavior: contain;
		scroll-padding-block: var(--space-4);
	}

	.list {
		display: grid;
		gap: var(--space-1);
	}

	.group-label {
		padding: var(--space-3) var(--space-3) var(--space-1);
		color: var(--muted);
		font-size: var(--text-caption);
		font-weight: 700;
		letter-spacing: 0.06em;
		line-height: 1.2;
		text-transform: uppercase;
	}

	.option {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		width: 100%;
		min-height: var(--row-compact);
		padding: var(--space-2) var(--space-3);
		border-radius: var(--radius-sm);
		color: var(--ink);
		text-align: start;
	}

	.option.active {
		background: var(--surface-hover);
	}

	.option:disabled {
		opacity: 0.6;
	}

	.option-copy {
		display: grid;
		gap: var(--space-1);
		flex: 1;
		min-width: 0;
	}

	.option-name {
		overflow: hidden;
		font-size: var(--text-body);
		font-weight: 600;
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.option-meta {
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.option-hint {
		overflow: hidden;
		color: var(--accent);
		font-size: var(--text-meta);
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.busy-mark {
		flex: none;
		color: var(--muted);
	}

	.loading {
		display: grid;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-3);
	}

	.option-skeleton {
		display: block;
		width: 100%;
		height: var(--row-compact);
	}

	.empty {
		display: grid;
		gap: var(--space-1);
		padding: var(--space-4) var(--space-3);
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.45;
	}

	.empty button {
		justify-self: start;
		min-height: var(--control);
		margin-inline: calc(var(--space-2) * -1);
		padding: 0 var(--space-2);
		color: var(--accent);
		font-size: var(--text-meta);
		font-weight: 650;
	}

	.error {
		padding: var(--space-2) var(--space-3);
		color: var(--danger);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.more-note {
		padding: var(--space-3) var(--space-3) var(--space-1);
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.more-note a {
		display: inline-flex;
		align-items: center;
		min-height: var(--control);
		color: var(--accent);
	}

	.picker-foot {
		padding: var(--space-2) var(--space-3) var(--space-3);
		border-top: 1px solid var(--line);
	}

	.new {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		width: 100%;
		min-height: var(--control);
		padding: 0 var(--space-3);
		border-radius: var(--radius-sm);
		color: var(--accent);
		font-size: var(--text-body);
		font-weight: 650;
		text-align: start;
	}

	@media (hover: hover) and (pointer: fine) {
		.option:hover,
		.new:hover:not(:disabled) {
			background: var(--surface-hover);
		}
	}

	.option:active,
	.new:active:not(:disabled) {
		background: var(--surface-hover);
	}

	@media (width < 600px) {
		.picker-dialog {
			inset: auto 0 0;
			width: 100%;
			max-width: none;
			max-height: 85dvh;
			margin: 0;
			border-radius: var(--radius-lg) var(--radius-lg) 0 0;
			padding-bottom: var(--safe-bottom);
		}

		.picker-head {
			padding-inline: max(var(--space-4), var(--safe-left)) max(var(--space-3), var(--safe-right));
		}

		.search-row {
			padding-inline: max(var(--space-4), var(--safe-left)) max(var(--space-4), var(--safe-right));
		}

		.search-icon {
			left: calc(max(var(--space-4), var(--safe-left)) + var(--space-3));
		}
	}

	@media (prefers-reduced-motion: no-preference) {
		.picker-dialog[open] {
			animation: picker-in 160ms var(--ease-out);
		}

		@keyframes picker-in {
			from {
				opacity: 0;
				transform: translateY(6px) scale(0.99);
			}
			to {
				opacity: 1;
				transform: none;
			}
		}
	}
</style>
