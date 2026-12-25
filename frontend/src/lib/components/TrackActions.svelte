<script lang="ts">
	import Artwork from './Artwork.svelte';
	import Icon from './Icon.svelte';
	import { placePopover, scrollFade } from '#lib/actions/popover.ts';
	import { portal } from '#lib/actions/portal.ts';
	import { downloads } from '#lib/downloads/manager.svelte.ts';
	import type { Track } from '#lib/api/types.ts';
	import { favorites } from '#lib/state/favorites.svelte.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { playlistPicker } from '#lib/state/playlists.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';

	export interface PlaylistTrackMenu {
		canEdit: boolean;
		position: number;
		total: number;
		reorderBlocked?: boolean;
		reorderNoteId?: string;
		onMoveUp?: () => void;
		onMoveDown?: () => void;
		onMoveTop?: () => void;
		onMovePosition?: () => void;
		onRemove?: () => void;
	}

	interface Props {
		track: Track;
		active: boolean;
		play: () => void;
		playNext: () => void;
		add: () => void;
		similar: () => void;
		variant?: 'default' | 'playlist';
		playlist?: PlaylistTrackMenu;
	}

	let {
		track,
		active,
		play,
		playNext,
		add,
		similar,
		variant = 'default',
		playlist,
	}: Props = $props();

	const sheetViewport = '(width < 600px), (pointer: coarse) and (orientation: landscape) and (height <= 500px)';
	const menuItemSelector = '[role="menuitem"]:not([aria-disabled="true"]):not(:disabled)';

	let open = $state(false);
	let keyboardFocus = $state(true);
	let trigger = $state<HTMLElement>();
	let details = $state<HTMLDetailsElement>();
	let panel = $state<HTMLDivElement>();
	let dialog = $state<HTMLDialogElement>();
	let shell = $state<HTMLDivElement>();
	let mobile = $derived(open && window.matchMedia(sheetViewport).matches);
	let downloadState = $derived(downloads.trackState(track.id));
	let queueLocked = $derived(!player.canAddToQueue);
	// A narrow list or large text hides the row's Like button (see TrackRow and
	// PlaylistTrackRow); the menu then carries it, so the action is never lost.
	let likeHere = $derived(open && rowHidesLike());
	let liked = $derived(favorites.effectiveTrack(track));
	let likeBlocked = $derived(favorites.isPending(track.id) || !session.signedIn);
	let actionNotice = $state<string | null>(null);
	let pressedBackdrop = false;
	// Mirrors the manager's private gate so the menu can explain an unavailable
	// download instead of closing silently.
	let downloadBlocked = $derived(
		!downloads.supported
			? "Downloads aren't supported in this browser."
			: !network.online || session.offline
				? 'Connect to download.'
				: !downloads.canEnqueue
					? "Downloads aren't ready yet. Try again in a moment."
					: null
	);

	function rowHidesLike(): boolean {
		const heart = details?.closest('li')?.querySelector<HTMLElement>('.heart');
		return heart ? getComputedStyle(heart).display === 'none' : false;
	}

	function menuItems(): HTMLElement[] {
		return Array.from(panel?.querySelectorAll<HTMLElement>(menuItemSelector) ?? []);
	}

	function dismiss(restoreFocus: boolean): void {
		if (!open) return;
		dialog?.close();
		open = false;
		if (restoreFocus) trigger?.focus({ preventScroll: true });
	}

	function choose(action: () => void): void {
		dismiss(true);
		action();
	}

	async function startDownload(): Promise<void> {
		actionNotice = null;
		try {
			await downloads.enqueueTrack(track);
			dismiss(true);
		} catch (error) {
			// Keep the sheet open so the reason can be read where the action
			// was offered, and leave no failed job behind for this condition.
			actionNotice =
				error instanceof Error && error.message
					? error.message
					: "This format can't be downloaded here.";
		}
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

	function positionMenu(): void {
		if (!trigger || !shell) return;
		// Fit the menu to the viewport: below the row, or above it when there is
		// more room, never over the player bar; it scrolls inside when needed.
		placePopover(trigger, shell, {
			width: 304,
			align: 'end',
			gap: 4,
			anchor: details?.closest('li') ?? trigger
		});
	}

	function onMenuKeydown(event: KeyboardEvent): void {
		keyboardFocus = true;
		if (!open) return;
		if (event.key === 'Escape') {
			event.preventDefault();
			event.stopPropagation();
			dismiss(true);
			return;
		}
		if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;

		const items = menuItems();
		if (!items.length) return;
		event.preventDefault();
		const index = items.findIndex((item) => item === document.activeElement);
		let next: number;
		if (event.key === 'Home') next = 0;
		else if (event.key === 'End') next = items.length - 1;
		else if (event.key === 'ArrowDown') next = (index + 1) % items.length;
		else next = (index <= 0 ? items.length : index) - 1;
		items[next]?.focus();
	}

	$effect(() => {
		if (!open || !panel || (mobile && !dialog) || (!mobile && !shell)) return;
		const viewport = window.matchMedia(sheetViewport);
		const onBreakpoint = () => dismiss(true);
		viewport.addEventListener('change', onBreakpoint);

		const closeOutside = (event: Event) => {
			const target = event.target;
			if (target instanceof Node && !details?.contains(target) && !shell?.contains(target)) {
				dismiss(false);
			}
		};
		const onScroll = (event: Event) => {
			// Scrolling inside the menu must not re-measure it (that resets its scroll).
			if (event.target instanceof Node && shell?.contains(event.target)) return;
			// The row scrolled out of sight: close rather than leave the menu stranded.
			const row = details?.closest('li')?.getBoundingClientRect();
			if (row && (row.bottom < 0 || row.top > window.innerHeight)) {
				dismiss(false);
				return;
			}
			positionMenu();
		};

		if (mobile) {
			pressedBackdrop = false;
			dialog?.showModal();
		} else {
			positionMenu();
			document.addEventListener('pointerdown', closeOutside, true);
			document.addEventListener('focusin', closeOutside, true);
			window.addEventListener('resize', positionMenu);
			window.addEventListener('scroll', onScroll, true);
		}
		menuItems()[0]?.focus({ preventScroll: !mobile });

		return () => {
			viewport.removeEventListener('change', onBreakpoint);
			document.removeEventListener('pointerdown', closeOutside, true);
			document.removeEventListener('focusin', closeOutside, true);
			window.removeEventListener('resize', positionMenu);
			window.removeEventListener('scroll', onScroll, true);
		};
	});
</script>

{#snippet items()}
	<button class="menu-item" type="button" role="menuitem" onclick={() => choose(play)}>
		<Icon name={active ? 'pause' : 'play'} size={18} filled /> {active ? 'Pause' : 'Play'}
	</button>
	{#if likeHere}
		<button
			class="menu-item"
			type="button"
			role="menuitem"
			disabled={likeBlocked}
			onclick={() => choose(() => void favorites.setTrack(track))}
		>
			<Icon name="heart" size={18} filled={liked} />
			{liked ? 'Remove from Liked Songs' : 'Add to Liked Songs'}
		</button>
	{/if}
	{#if variant === 'default'}
		<button
			class="menu-item"
			type="button"
			role="menuitem"
			disabled={queueLocked}
			title={queueLocked ? 'Queue is paused while Radio or a party is playing.' : undefined}
			onclick={() => choose(playNext)}
		>
			<Icon name="next" size={18} /> Play next
		</button>
	{/if}
	<button
		class="menu-item"
		type="button"
		role="menuitem"
		disabled={queueLocked}
		title={queueLocked ? 'Queue is paused while Radio or a party is playing.' : undefined}
		onclick={() => choose(add)}
	>
		<Icon name="queue" size={18} /> Add to queue
	</button>
	<button
		class="menu-item"
		type="button"
		role="menuitem"
		disabled={!session.canMutate}
		title={session.canMutate ? undefined : 'Connect to change'}
		onclick={() => choose(() => playlistPicker.open([track]))}
	>
		<Icon name="plus" size={18} /> Add to playlist…
	</button>
	{#if variant === 'playlist' && playlist}
		{#if playlist.canEdit}
			{#if playlist.reorderBlocked}
				<span class="menu-item menu-note" role="menuitem" aria-disabled="true">
					Reordering is off while some songs are hidden or unavailable.
				</span>
			{/if}
			<button
				class="menu-item"
				type="button"
				role="menuitem"
				disabled={playlist.reorderBlocked || playlist.position <= 0}
				aria-describedby={playlist.reorderBlocked ? playlist.reorderNoteId : undefined}
				onclick={() => choose(() => playlist?.onMoveUp?.())}
			>
				<Icon name="chevron-up" size={18} /> Move up
			</button>
			<button
				class="menu-item"
				type="button"
				role="menuitem"
				disabled={playlist.reorderBlocked || playlist.position >= playlist.total - 1}
				aria-describedby={playlist.reorderBlocked ? playlist.reorderNoteId : undefined}
				onclick={() => choose(() => playlist?.onMoveDown?.())}
			>
				<Icon name="chevron-down" size={18} /> Move down
			</button>
			<button
				class="menu-item"
				type="button"
				role="menuitem"
				disabled={playlist.reorderBlocked || playlist.position <= 0}
				aria-describedby={playlist.reorderBlocked ? playlist.reorderNoteId : undefined}
				onclick={() => choose(() => playlist?.onMoveTop?.())}
			>
				<Icon name="chevron-up" size={18} /> Move to top
			</button>
			<button
				class="menu-item"
				type="button"
				role="menuitem"
				disabled={playlist.reorderBlocked || playlist.total < 2}
				aria-describedby={playlist.reorderBlocked ? playlist.reorderNoteId : undefined}
				onclick={() => choose(() => playlist?.onMovePosition?.())}
			>
				<Icon name="queue" size={18} /> Move to position…
			</button>
			<button
				class="menu-item menu-danger"
				type="button"
				role="menuitem"
				onclick={() => choose(() => playlist?.onRemove?.())}
			>
				<Icon name="close" size={18} /> Remove from playlist
			</button>
		{/if}
	{:else}
		<button class="menu-item" type="button" role="menuitem" onclick={() => choose(similar)}>
			<Icon name="sparkle" size={18} /> Play similar
		</button>
		{#if downloadState === 'downloaded'}
			<span class="menu-item menu-note" role="menuitem" aria-disabled="true">
				<Icon name="check" size={18} /> Downloaded
			</span>
		{:else if downloadState === 'downloading'}
			<span class="menu-item menu-note" role="menuitem" aria-disabled="true">
				<Icon name="download" size={18} /> Downloading…
			</span>
		{:else}
			<button
				class="menu-item"
				type="button"
				role="menuitem"
				disabled={downloadBlocked !== null}
				title={downloadBlocked ?? undefined}
				onclick={() => void startDownload()}
			>
				<Icon name="download" size={18} />
				{downloadState === 'paused' || downloadState === 'failed' ? 'Resume download' : 'Download'}
			</button>
			{#if downloadBlocked}
				<span class="menu-item menu-note menu-hint" role="menuitem" aria-disabled="true">
					{downloadBlocked}
				</span>
			{/if}
		{/if}
	{/if}
	{#if actionNotice}
		<p class="menu-note menu-error" role="status">{actionNotice}</p>
	{/if}
	{#if track.album}
		<a class="menu-item" role="menuitem" href={`/album/${track.album.id}`} onclick={() => dismiss(false)}>
			<Icon name="album" size={18} /> Go to album
		</a>
	{/if}
	{#if track.artist}
		<a class="menu-item" role="menuitem" href={`/artist/${track.artist.id}`} onclick={() => dismiss(false)}>
			<Icon name="artist" size={18} /> Go to artist
		</a>
	{/if}
{/snippet}

<details class="track-menu" class:keyboardFocus name="track-actions" bind:open bind:this={details}>
	<summary
		class="icon-button"
		bind:this={trigger}
		aria-label={`More options for ${track.title}`}
		aria-haspopup="menu"
		aria-expanded={open}
		onpointerdown={() => (keyboardFocus = false)}
		onkeydown={onMenuKeydown}
	>
		<Icon name="more" size={18} />
	</summary>
	{#if open}
		{#if mobile}
			<dialog
				class="track-action-dialog"
				bind:this={dialog}
				aria-label={`Track options for ${track.title}`}
				oncancel={(event) => {
					event.preventDefault();
					dismiss(true);
				}}
				onpointerdown={(event) => {
					keyboardFocus = false;
					pressedBackdrop = isBackdrop(event);
				}}
				onkeydown={onMenuKeydown}
				onclick={(event) => {
					if (pressedBackdrop && isBackdrop(event)) dismiss(true);
				}}
			>
				<header class="sheet-header">
					<div class="sheet-art">
						<Artwork
							id={track.album?.id ?? track.id}
							src={track.album ? `/api/v1/art/${track.album.id}?w=320` : null}
						/>
					</div>
					<div class="sheet-track">
						<p class="sheet-title">{track.title}</p>
						<p class="sheet-artist">{track.artist?.name ?? 'Unknown artist'}</p>
					</div>
					<button
						class="icon-button sheet-close"
						type="button"
						aria-label="Close track options"
						onclick={() => dismiss(true)}
					>
						<Icon name="close" size={20} />
					</button>
				</header>
				<div
					class="menu-panel sheet-actions"
					role="menu"
					aria-label={`Actions for ${track.title}`}
					tabindex="-1"
					bind:this={panel}
					use:scrollFade
				>
					{@render items()}
				</div>
			</dialog>
		{:else}
			<div class="popover-layer popover-surface" bind:this={shell} use:portal>
				<div
					class="menu-panel menu-scroll"
					class:keyboardFocus
					role="menu"
					aria-label={`Actions for ${track.title}`}
					tabindex="-1"
					bind:this={panel}
					use:scrollFade
					onpointerdown={() => (keyboardFocus = false)}
					onkeydown={onMenuKeydown}
				>
					{@render items()}
				</div>
			</div>
		{/if}
	{/if}
</details>

<style>
	.track-menu {
		grid-area: menu;
	}

	summary {
		position: relative;
		z-index: 2;
		list-style: none;
		min-width: var(--control);
		min-height: var(--control);
	}

	summary::-webkit-details-marker {
		display: none;
	}

	.menu-panel {
		display: grid;
	}

	.menu-note {
		color: var(--muted);
	}

	.menu-panel p.menu-note {
		padding: var(--space-2) var(--menu-item-pad-x);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.menu-panel .menu-error {
		color: var(--danger);
	}

	.menu-hint {
		min-height: 0;
		padding-block: var(--space-1);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.menu-panel .menu-danger {
		color: var(--danger);
	}

	summary:focus,
	.sheet-close:focus,
	.menu-panel:focus,
	.menu-panel :is(button, a):focus {
		outline: none;
	}

	summary:focus-visible {
		color: var(--accent);
	}

	.keyboardFocus .sheet-close:focus,
	.keyboardFocus .menu-panel :is(button, a):focus,
	.menu-panel.keyboardFocus :is(button, a):focus {
		background: var(--surface-hover);
		color: var(--accent);
	}

	@media (forced-colors: active) {
		summary:focus-visible,
		.keyboardFocus .sheet-close:focus,
		.keyboardFocus .menu-panel :is(button, a):focus,
		.menu-panel.keyboardFocus :is(button, a):focus {
			forced-color-adjust: none;
			background: Highlight;
			color: HighlightText;
		}
	}

	:global(html:has(.track-action-dialog[open])) {
		overflow: hidden;
	}

	.track-action-dialog {
		position: fixed;
		inset: auto 0 0;
		width: 100%;
		max-width: none;
		max-height: calc(100dvh - max(var(--space-2), var(--safe-top)));
		margin: 0;
		padding: var(--space-3) max(var(--space-4), var(--safe-right))
			calc(var(--space-2) + var(--safe-bottom)) max(var(--space-4), var(--safe-left));
		border: 0;
		border-radius: var(--radius-lg) var(--radius-lg) 0 0;
		background: var(--surface-raised);
		color: var(--ink);
		overflow: hidden;
	}

	.track-action-dialog[open] {
		display: grid;
		grid-template-rows: auto minmax(0, 1fr);
	}

	.track-action-dialog::backdrop {
		background: color-mix(in oklab, var(--bg) 55%, transparent);
	}

	.sheet-header {
		display: grid;
		grid-template-columns: var(--control) minmax(0, 1fr) var(--control);
		align-items: center;
		gap: var(--space-3);
		padding: 0 0 var(--space-3);
		border-bottom: 1px solid var(--line);
	}

	.sheet-art {
		overflow: hidden;
		border-radius: var(--radius-sm);
	}

	.sheet-track {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
		text-align: start;
	}

	.sheet-title,
	.sheet-artist {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.sheet-title {
		font-size: var(--text-body);
		font-weight: 680;
	}

	.sheet-artist {
		color: var(--muted);
		font-size: var(--text-meta);
	}

	.sheet-close {
		min-width: var(--control);
		min-height: var(--control);
	}

	/* The sheet scrolls when the actions are taller than the screen: a fade
	   marks the continuing edge and the bottom padding lets the last action
	   scroll fully into view. */
	.sheet-actions {
		align-content: start;
		grid-auto-rows: max-content;
		gap: var(--space-1);
		min-height: 0;
		padding: var(--space-2) 0 var(--space-4);
		overflow-y: auto;
		overscroll-behavior: contain;
		scroll-padding-block: var(--space-4);
	}
</style>
