<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { ApiError, query, request } from '#lib/api/client.ts';
	import type { RecommendationItem, RecommendationResponse, Track } from '#lib/api/types.ts';
	import Artwork from '#lib/components/Artwork.svelte';
	import Icon from '#lib/components/Icon.svelte';
	import { network } from '#lib/state/network.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { playlists } from '#lib/state/playlists.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';

	interface Props {
		playlistId: string;
		playlistName: string;
		/** Called once a song was added, so the page can refresh the track list. */
		onadded?: (track: Track) => void | Promise<void>;
		onannounce?: (message: string) => void;
	}

	let { playlistId, playlistName, onadded, onannounce }: Props = $props();

	type Status = 'idle' | 'loading' | 'ready' | 'empty' | 'error' | 'offline';
	type Suggestion = RecommendationItem & { track: Track };

	const LIMIT = 12;
	const MAX_EXCLUDE = 100;

	let open = $state(false);
	let status = $state<Status>('idle');
	let items = $state<Suggestion[]>([]);
	let errorMessage = $state('');
	let addError = $state('');
	// Rows stay in place after an add (shown as Added), so the list never
	// reflows under the pointer. Refresh replaces them.
	let added = $state<Set<string>>(new Set());
	let pending = $state<Set<string>>(new Set());

	// Everything shown since the section was opened; Refresh asks the server for
	// songs that are not in this set, so it never repeats itself.
	let shown: string[] = [];
	let controller: AbortController | null = null;
	let scope = '';

	const bodyId = $derived(`suggestions-${playlistId}`);

	function abort(): void {
		controller?.abort();
		controller = null;
	}

	function reset(): void {
		abort();
		open = false;
		status = 'idle';
		items = [];
		errorMessage = '';
		addError = '';
		added = new Set();
		pending = new Set();
		shown = [];
	}

	// A different playlist or account is a different section: never carry
	// another playlist's suggestions across a route or account change.
	$effect(() => {
		const next = `${session.accountKey ?? ''}\u0000${playlistId}`;
		if (next === scope) return;
		scope = next;
		untrack(reset);
	});

	onDestroy(abort);

	async function load(refresh: boolean): Promise<void> {
		const accountKey = session.accountKey;
		if (!accountKey) return;
		if (!network.online || session.offline) {
			abort();
			status = 'offline';
			return;
		}
		abort();
		const mine = new AbortController();
		controller = mine;
		const keep = status === 'ready' && refresh;
		if (!keep) status = 'loading';
		errorMessage = '';
		addError = '';
		try {
			let exclude = refresh ? shown.slice(-MAX_EXCLUDE).join(',') : '';
			let result = await fetchPage(exclude, mine.signal);
			if (mine.signal.aborted) return;
			if (refresh && result.length === 0 && shown.length > 0) {
				// Everything that fits has been shown: start over from the top.
				shown = [];
				exclude = '';
				result = await fetchPage('', mine.signal);
				if (mine.signal.aborted) return;
			}
			if (session.accountKey !== accountKey || scope !== `${accountKey}\u0000${playlistId}`) return;
			items = result;
			added = new Set();
			pending = new Set();
			shown = [...shown, ...result.map((entry) => entry.id)].slice(-MAX_EXCLUDE * 2);
			status = result.length > 0 ? 'ready' : 'empty';
		} catch (cause) {
			if (mine.signal.aborted || (cause instanceof DOMException && cause.name === 'AbortError')) return;
			if (session.accountKey !== accountKey) return;
			errorMessage =
				cause instanceof ApiError && (cause.code === 'network' || cause.status === 0)
					? 'Connect to see suggestions.'
					: "Couldn't load suggestions.";
			status = 'error';
		} finally {
			if (controller === mine) controller = null;
		}
	}

	async function fetchPage(exclude: string, signal: AbortSignal): Promise<Suggestion[]> {
		const response = await request<RecommendationResponse>(
			`/playlists/${encodeURIComponent(playlistId)}/suggestions${query({ limit: LIMIT, exclude })}`,
			{ signal }
		);
		return response.items.filter(
			(entry): entry is Suggestion => entry.type === 'track' && Boolean(entry.track)
		);
	}

	function toggle(): void {
		open = !open;
		// One request the first time the section opens; nothing while collapsed.
		if (open && status === 'idle') void load(false);
	}

	function refresh(): void {
		if (status === 'loading') return;
		void load(true);
	}

	function messageFor(cause: unknown): string {
		if (cause instanceof ApiError) {
			if (cause.status === 401) return 'Sign in again to change playlists.';
			if (cause.status === 403) return "You don't have permission to change this playlist.";
			if (cause.status === 404) return 'This playlist changed. Refresh it.';
			if (cause.status === 0) return 'Connect to change.';
			return cause.message;
		}
		return cause instanceof Error ? cause.message : 'Something went wrong.';
	}

	// Preview-play the suggestions as a queue from the tapped row; Add below
	// stays the explicit commit to the playlist.
	function playSuggestion(entry: Suggestion): void {
		if (player.lockedByParty) return;
		const tracks = items.map((item) => item.track);
		const index = tracks.findIndex((track) => track.id === entry.track.id);
		if (index < 0) return;
		void player.playFromTracks(tracks, index, 'queue', 0, {
			kind: 'shelf',
			title: 'Suggested songs',
			href: `/playlist/${playlistId}`
		});
	}

	async function add(entry: Suggestion): Promise<void> {
		const id = entry.id;
		if (pending.has(id) || added.has(id)) return;
		addError = '';
		const token = scope;
		// Optimistic: the row reads Added at once and is put back on failure.
		added = new Set(added).add(id);
		pending = new Set(pending).add(id);
		try {
			await playlists.addTracks(playlistId, [id]);
			if (scope !== token) return;
			onannounce?.(`Added ${entry.track.title} to ${playlistName}.`);
			await onadded?.(entry.track);
		} catch (cause) {
			if (scope !== token) return;
			const next = new Set(added);
			next.delete(id);
			added = next;
			addError = messageFor(cause);
		} finally {
			if (scope === token) {
				const next = new Set(pending);
				next.delete(id);
				pending = next;
			}
		}
	}
</script>

<section class="suggestions" aria-label="Suggested songs">
	<header class="head">
		<button
			class="toggle"
			type="button"
			aria-expanded={open}
			aria-controls={bodyId}
			onclick={toggle}
		>
			<span class="toggle-label">Suggested songs</span>
			<span class="chevron" class:open aria-hidden="true">
				<Icon name="chevron-down" size={18} />
			</span>
		</button>
		{#if open && status !== 'idle' && status !== 'offline'}
			<button
				class="refresh"
				type="button"
				disabled={status === 'loading'}
				onclick={refresh}
			>
				<Icon name="refresh" size={16} />
				<span>Refresh</span>
			</button>
		{/if}
	</header>

	{#if open}
		<div class="body" id={bodyId} aria-busy={status === 'loading'}>
			{#if addError}
				<p class="add-error" role="alert">{addError}</p>
			{/if}
			{#if status === 'loading'}
				<ul class="skeleton-list" aria-hidden="true">
					{#each Array(4) as _, index (index)}
						<li class="skeleton-row">
							<span class="skeleton skeleton-art"></span>
							<span class="skeleton-lines">
								<span class="skeleton skeleton-line long"></span>
								<span class="skeleton skeleton-line short"></span>
							</span>
						</li>
					{/each}
				</ul>
				<p class="sr-only" role="status">Finding songs…</p>
			{:else if status === 'ready'}
				<ol class="list" aria-label="Suggested songs">
					{#each items as entry (entry.id)}
						{@const isAdded = added.has(entry.id)}
						<li class="item" data-suggestion={entry.id}>
							<button
								class="row-hit"
								type="button"
								disabled={player.lockedByParty}
								aria-label={`Play ${entry.track.title}`}
								onclick={() => playSuggestion(entry)}
							></button>
							<span class="thumb">
								<Artwork id={entry.track.album?.id ?? entry.track.id} src={entry.artUrl} label="" />
							</span>
							<span class="copy">
								<span class="title">{entry.track.title}</span>
								<span class="meta">{entry.subtitle}</span>
								<span class="reason">{entry.signals[0] ?? entry.reason}</span>
							</span>
							<button
								class="add"
								class:added={isAdded}
								type="button"
								disabled={isAdded}
								aria-label={isAdded
									? `${entry.track.title} added`
									: `Add ${entry.track.title} to ${playlistName}`}
								onclick={() => void add(entry)}
							>
								<Icon name={isAdded ? 'check' : 'plus'} size={18} />
							</button>
						</li>
					{/each}
				</ol>
			{:else if status === 'empty'}
				<div class="empty-state" role="status">
					<p class="state-title">No suggestions yet</p>
					<p class="state-copy">Add a few more songs and we'll find ones that fit.</p>
				</div>
			{:else if status === 'error'}
				<div class="empty-state" role="alert">
					<p class="state-title">{errorMessage}</p>
					<button class="button button--secondary" type="button" onclick={() => void load(false)}>
						Try again
					</button>
				</div>
			{:else if status === 'offline'}
				<div class="empty-state" role="status">
					<p class="state-title">Suggestions need a connection</p>
					<button class="button button--secondary" type="button" onclick={() => void load(false)}>
						Try again
					</button>
				</div>
			{/if}
		</div>
	{/if}
</section>

<style>
	.suggestions {
		display: grid;
		gap: var(--space-2);
		margin-top: var(--section-gap);
	}

	.head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
		min-height: var(--control);
	}

	.toggle {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2);
		min-height: var(--control);
		padding-inline: var(--space-2);
		margin-inline-start: calc(var(--space-2) * -1);
		border-radius: var(--radius-sm);
		color: var(--ink);
		font-size: var(--text-body);
		font-weight: 650;
	}

	.chevron {
		display: grid;
		place-items: center;
		color: var(--muted);
		transition: transform 160ms ease;
	}

	.chevron.open {
		transform: rotate(180deg);
	}

	@media (prefers-reduced-motion: reduce) {
		.chevron {
			transition: none;
		}
	}

	.refresh {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2);
		min-height: var(--control);
		padding-inline: var(--space-3);
		border-radius: var(--radius-pill);
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 650;
	}

	@media (hover: hover) and (pointer: fine) {
		.refresh:hover:not(:disabled) {
			background: var(--surface-hover);
			color: var(--ink);
		}
	}

	.refresh:disabled {
		opacity: 0.6;
	}

	/* Reserve four rows while the first answer loads, so the answer replaces
	   the placeholder instead of pushing anything. */
	.body {
		display: grid;
		gap: var(--space-2);
		min-height: calc(var(--row) * 4 + var(--space-1) * 3);
		align-content: start;
	}

	.list,
	.skeleton-list {
		display: grid;
		gap: var(--space-1);
	}

	.item {
		position: relative;
		display: grid;
		grid-template-columns: 40px minmax(0, 1fr) var(--control);
		align-items: center;
		gap: var(--space-3);
		min-height: var(--row);
		padding: var(--space-2) var(--space-1) var(--space-2) var(--space-3);
		border-radius: var(--radius-sm);
	}

	/* Tapping the row previews the song; the button sits behind the copy
	   (which passes clicks through) and under Add. */
	.row-hit {
		position: absolute;
		inset: 0;
		z-index: 0;
		width: 100%;
		border-radius: var(--radius-sm);
	}

	.row-hit:focus-visible {
		outline: 2px solid var(--accent);
		outline-offset: -2px;
	}

	.thumb,
	.copy {
		position: relative;
		z-index: 1;
		pointer-events: none;
	}

	.add {
		position: relative;
		z-index: 1;
	}

	@media (hover: hover) and (pointer: fine) {
		.item:hover {
			background: var(--surface);
		}
	}

	.thumb {
		width: 40px;
		border-radius: var(--radius-sm);
		overflow: hidden;
	}

	.copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.title,
	.meta,
	.reason {
		overflow: hidden;
		line-height: 1.25;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.title {
		font-size: var(--text-body);
		font-weight: 600;
	}

	.meta {
		color: var(--muted);
		font-size: var(--text-meta);
	}

	.reason {
		color: var(--faint);
		font-size: var(--text-caption);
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

	.add.added {
		color: var(--accent);
	}

	.add:disabled {
		cursor: default;
	}

	.add-error {
		padding: var(--space-3) var(--space-4);
		border: 1px solid color-mix(in oklab, var(--danger) 45%, transparent);
		border-radius: var(--radius-sm);
		color: var(--danger);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.state-title {
		color: var(--ink);
		font-size: var(--text-body);
		font-weight: 650;
		line-height: 1.35;
	}

	.state-copy {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.skeleton-row {
		display: grid;
		grid-template-columns: 40px minmax(0, 1fr);
		align-items: center;
		gap: var(--space-3);
		height: var(--row);
		padding-inline: var(--space-3);
	}

	.skeleton-art {
		display: block;
		width: 40px;
		aspect-ratio: 1;
		border-radius: var(--radius-sm);
	}

	.skeleton-lines {
		display: grid;
		gap: var(--space-2);
	}

	.skeleton-line {
		display: block;
		height: var(--text-meta);
	}

	.skeleton-line.long {
		width: min(60%, 16rem);
	}

	.skeleton-line.short {
		width: min(35%, 9rem);
		height: var(--text-caption);
	}
</style>
