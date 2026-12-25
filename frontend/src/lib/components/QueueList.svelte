<script lang="ts">
	import { placePopover, scrollFade } from '#lib/actions/popover.ts';
	import { portal } from '#lib/actions/portal.ts';
	import { request } from '#lib/api/client.ts';
	import type { Track } from '#lib/api/types.ts';
	import Artwork from './Artwork.svelte';
	import Icon from './Icon.svelte';
	import { formatDuration } from '#lib/format.ts';
	import { playlistPicker, playlists } from '#lib/state/playlists.svelte.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { player, type QueueItem } from '#lib/state/player.svelte.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';
	import { tick, type Snippet } from 'svelte';

	interface Props {
		/** The items after the current track. */
		items: QueueItem[];
		variant?: 'page' | 'panel';
		/** The Party room owns audio: queue mutations are read-only. */
		actionDisabled?: boolean;
		onAnnounce?: (message: string) => void;
		/** Panel only: rendered as the last row of the scrolling list. */
		foot?: Snippet;
	}

	let {
		items,
		variant = 'page',
		actionDisabled = false,
		onAnnounce = () => {},
		foot
	}: Props = $props();

	let openFor = $state<QueueItem | null>(null);
	let triggerEl = $state<HTMLElement | null>(null);
	let menuEl = $state<HTMLElement | null>(null);
	let menuShell = $state<HTMLElement | null>(null);
	let rootEl = $state<HTMLDivElement | null>(null);
	let menuOpen = $derived(openFor !== null);
	// Snapshot the queue and current index when the menu opens. The queue array
	// is replaced on every mutation, so a later mismatch means the menu's row
	// may have moved or the current track advanced.
	let menuQueue: QueueItem[] | null = null;
	let menuIndex = -1;
	let partyQueue = $derived(partySession.room?.source === 'queue');
	let partyHost = $derived(Boolean(partySession.room?.host));
	let partyOnline = $derived(network.online && !session.offline);
	let queueItems = $derived(partyQueue ? partySession.queueItems : player.queue);
	let queueIndex = $derived(partyQueue ? partySession.currentIndex : player.index);
	let personalDisabled = $derived(!partyQueue && actionDisabled);

	// Resolve the menu's entry against the live queue instead of trusting the
	// offset captured when the menu opened. `-1` means it is gone or is no
	// longer an upcoming track.
	let openAt = $derived(openFor ? queueItems.indexOf(openFor) : -1);
	let openOffset = $derived(openAt > queueIndex ? openAt - queueIndex - 1 : -1);

	const panel = $derived(variant === 'panel');

	function isUnavailable(item: QueueItem): boolean {
		if (partyQueue) return !item.track || Boolean(item.unavailable) || !partyOnline;
		return !player.isQueueItemAvailable(item);
	}

	function unavailableLabel(item: QueueItem): string {
		if (partyQueue) {
			return !partyOnline ? 'Connect to play' : 'Not available to your library';
		}
		return 'Not downloaded';
	}

	function canRemove(item: QueueItem): boolean {
		if (!partyQueue) return !personalDisabled;
		const room = partySession.room;
		if (!room) return false;
		if (room.host) return true;
		const entry = room.entries.find((candidate) => candidate.id === item.entryId);
		return Boolean(entry && entry.addedBy === room.you && entry.id !== room.playback.entryId);
	}

	function queueLen(): number {
		return queueItems.length;
	}

	/** Fit the menu to the viewport, clear of the player bar; it scrolls inside. */
	function positionMenu(): void {
		if (triggerEl && menuShell) placePopover(triggerEl, menuShell, { width: 304, align: 'end', gap: 4 });
	}

	async function openMenu(event: MouseEvent | KeyboardEvent, item: QueueItem): Promise<void> {
		const trigger = event.currentTarget as HTMLElement;
		if (openFor === item) {
			closeMenu(true);
			return;
		}
		triggerEl = trigger;
		menuQueue = queueItems;
		menuIndex = queueIndex;
		openFor = item;
		await tick();
		positionMenu();
		menuEl?.querySelector<HTMLElement>('[role="menuitem"]:not(:disabled)')?.focus({ preventScroll: true });
	}

	function triggerMenu(event: KeyboardEvent, item: QueueItem): void {
		if (event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
		event.preventDefault();
		void openMenu(event, item);
	}

	function closeMenu(restoreFocus: boolean): void {
		if (!menuOpen) return;
		openFor = null;
		menuQueue = null;
		menuIndex = -1;
		if (restoreFocus) triggerEl?.focus({ preventScroll: true });
		triggerEl = null;
	}

	function itemsInMenu(): HTMLElement[] {
		return Array.from(
			menuEl?.querySelectorAll<HTMLElement>('[role="menuitem"]:not(:disabled)') ?? []
		);
	}

	function onMenuKeydown(event: KeyboardEvent): void {
		if (event.key === 'Escape') {
			event.preventDefault();
			event.stopPropagation();
			closeMenu(true);
			return;
		}
		if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;
		const list = itemsInMenu();
		if (list.length === 0) return;
		event.preventDefault();
		const index = list.findIndex((item) => item === document.activeElement);
		let next: number;
		if (event.key === 'Home') next = 0;
		else if (event.key === 'End') next = list.length - 1;
		else if (event.key === 'ArrowDown') next = (index + 1) % list.length;
		else next = (index <= 0 ? list.length : index) - 1;
		list[next]?.focus();
	}

	$effect(() => {
		if (!menuOpen) return;
		const closeOutside = (event: Event) => {
			const target = event.target;
			if (!(target instanceof Node)) return;
			if (menuShell?.contains(target) || triggerEl?.contains(target)) return;
			closeMenu(false);
		};
		const closeOnMove = () => closeMenu(false);
		const closeOnScroll = (event: Event) => {
			if (event.target instanceof Node && menuShell?.contains(event.target)) return;
			// Focusing a row's More button can nudge the list by a few pixels
			// (browsers scroll a partly clipped focus target into view), and that
			// scroll arrives after the menu opened. While the button is still
			// fully visible in its list, keep the menu and re-fit it to the
			// button's new position; otherwise close as before.
			const list = triggerEl?.closest('.queue-list');
			if (triggerEl && list && event.target === list) {
				const button = triggerEl.getBoundingClientRect();
				const frame = list.getBoundingClientRect();
				if (button.top >= frame.top && button.bottom <= frame.bottom) {
					positionMenu();
					return;
				}
			}
			closeMenu(false);
		};
		document.addEventListener('pointerdown', closeOutside, true);
		document.addEventListener('focusin', closeOutside, true);
		window.addEventListener('resize', closeOnMove);
		window.addEventListener('scroll', closeOnScroll, true);
		return () => {
			document.removeEventListener('pointerdown', closeOutside, true);
			document.removeEventListener('focusin', closeOutside, true);
			window.removeEventListener('resize', closeOnMove);
			window.removeEventListener('scroll', closeOnScroll, true);
		};
	});

	// A queue mutation or an advance moves the rows the menu is anchored to, so
	// close it rather than leave the actions pointing at a different track.
	// Compare the rows themselves, not the array reference: the player also
	// replaces the array when a start finishes, which must not close a menu
	// that still points at the same entry.
	function sameQueueOrder(
		queue: readonly QueueItem[],
		snapshot: readonly QueueItem[] | null
	): boolean {
		if (!snapshot || queue.length !== snapshot.length) return false;
		// Compare entry identity, not object identity: a server snapshot
		// adoption may recreate item objects for the same entries, and the
		// menu (anchored to an entry, resolved live at click time) must
		// survive that churn.
		for (let at = 0; at < queue.length; at += 1) {
			const current = queue[at];
			const prior = snapshot[at];
			if (current === prior) continue;
			if ((current.entryId ?? current.id) !== (prior.entryId ?? prior.id)) return false;
			if (current.id !== prior.id) return false;
		}
		return true;
	}

	$effect(() => {
		if (!openFor) return;
		const queue = queueItems;
		const index = queueIndex;
		if (index !== menuIndex || !sameQueueOrder(queue, menuQueue)) closeMenu(false);
	});

	function focusAfterRemove(offset: number): void {
		queueMicrotask(() => {
			const buttons = Array.from(
				rootEl?.querySelectorAll<HTMLElement>('.row-more, .row-actions .remove') ?? []
			);
			if (buttons.length === 0) return;
			buttons[Math.min(offset, buttons.length - 1)]?.focus({ preventScroll: true });
		});
	}

	function playItem(item: QueueItem): void {
		if (partyQueue) {
			if (!partySession.canControl || isUnavailable(item) || !item.entryId) return;
			void partySession.playEntry(item.entryId);
			return;
		}
		if (actionDisabled || !player.isQueueItemAvailable(item)) return;
		void player.playUpcoming(item);
	}

	/** Live absolute index of an entry that is still after the current track. */
	function upcomingAt(item: QueueItem): number | null {
		const at = queueItems.indexOf(item);
		return at > queueIndex ? at : null;
	}

	function moveItem(item: QueueItem, direction: -1 | 1): void {
		const at = upcomingAt(item);
		if (at === null) return;
		const target = at + direction;
		if (target <= queueIndex || target >= queueLen()) return;
		if (partyQueue) {
			if (!partyHost) return;
			void partySession.moveAt(at, direction);
		} else {
			if (personalDisabled) return;
			player.move(at, direction);
		}
		onAnnounce(`Moved ${item.title} to position ${target + 1} of ${queueLen()}.`);
	}

	function moveToTop(item: QueueItem): void {
		const at = upcomingAt(item);
		if (at === null || at === queueIndex + 1) return;
		if (partyQueue) {
			if (!partyHost || !item.entryId) return;
			void partySession.moveEntry(item.entryId, queueIndex + 1);
		} else {
			if (personalDisabled) return;
			for (let from = at; from > queueIndex + 1; from -= 1) {
				player.move(from, -1);
			}
		}
		onAnnounce(`Moved ${item.title} to position ${queueIndex + 2} of ${queueLen()}.`);
	}

	function removeItem(item: QueueItem): void {
		const at = upcomingAt(item);
		if (at === null) return;
		const offset = at - queueIndex - 1;
		if (partyQueue) {
			if (!canRemove(item) || !item.entryId) return;
			void partySession.removeEntry(item.entryId, item.title);
		} else {
			if (personalDisabled) return;
			player.removeAt(at);
		}
		focusAfterRemove(offset);
		onAnnounce(`Removed ${item.title} from the queue.`);
	}

	async function addToPlaylist(item: QueueItem): Promise<void> {
		if (!session.canMutate) {
			playlists.notify('Connect to change playlists.');
			return;
		}
		const accountKey = session.accountKey;
		if (!accountKey) {
			playlists.notify('Connect to change playlists.');
			return;
		}
		try {
			const track = item.track ?? (await request<Track>(`/tracks/${encodeURIComponent(item.id)}`));
			// A slow track lookup must not open the picker under another account.
			if (session.accountKey !== accountKey || !session.canMutate) return;
			playlistPicker.open([track]);
		} catch {
			playlists.notify("Couldn't load this song.");
		}
	}

	function choose(item: QueueItem, action: (item: QueueItem) => void, restore: boolean): void {
		const trigger = triggerEl;
		closeMenu(false);
		action(item);
		if (restore) queueMicrotask(() => trigger?.focus({ preventScroll: true }));
	}
</script>

<div
	class="queue-root"
	class:queue-panel={panel}
	class:page={!panel}
	bind:this={rootEl}
>
	<!-- svelte-ignore a11y_no_noninteractive_tabindex (the panel list scrolls with the keyboard) -->
	<ol
		class="queue-list"
		aria-label={panel ? 'Up next' : 'Queue'}
		tabindex={panel ? 0 : undefined}
		use:scrollFade
	>
		{#each items as item, offset (item)}
			{@const unavailable = isUnavailable(item)}
			<li class:unavailable>
				<button
					class="play-row"
					type="button"
					aria-label={unavailable
						? `${item.title}, ${unavailableLabel(item).toLowerCase()}`
						: panel && item.subtitle
							? `Play ${item.title} by ${item.subtitle}`
							: `Play ${item.title}`}
					disabled={unavailable || (partyQueue ? !partySession.canControl : actionDisabled)}
					onclick={() => playItem(item)}
				>
					{#if !panel}
						<span class="row-play-icon" aria-hidden="true"><Icon name="play" size={16} filled /></span>
					{/if}
					<span class="thumb">
						<Artwork id={item.albumId ?? item.id} src={item.artUrl} />
						{#if panel}
							<span class="thumb-play" aria-hidden="true"><Icon name="play" size={16} filled /></span>
						{/if}
					</span>
					<span class="main">
						<span class="title">{item.title}</span>
						<span class="meta">{unavailable ? unavailableLabel(item) : item.subtitle}</span>
					</span>
					<span class="duration">{item.durationMs ? formatDuration(item.durationMs) : ''}</span>
				</button>
				{#if panel}
					<button
						class="row-more"
						type="button"
						aria-haspopup="menu"
						aria-expanded={openFor === item}
						aria-label={`More options for ${item.title}`}
						disabled={partyQueue && !partySession.canControl && !partyHost && !canRemove(item)}
						onclick={(event) => void openMenu(event, item)}
						onkeydown={(event) => triggerMenu(event, item)}
					>
						<Icon name="more" size={18} />
					</button>
				{:else}
					<span class="row-actions">
						{#if !partyQueue || partyHost}
							<button
								class="icon-button move"
								type="button"
								aria-label={`Move ${item.title} up`}
								disabled={offset === 0 || personalDisabled || (partyQueue && !partyHost)}
								onclick={() => moveItem(item, -1)}
							>
								<Icon name="chevron-up" size={18} />
							</button>
							<button
								class="icon-button move"
								type="button"
								aria-label={`Move ${item.title} down`}
								disabled={offset === items.length - 1 || personalDisabled || (partyQueue && !partyHost)}
								onclick={() => moveItem(item, 1)}
							>
								<Icon name="chevron-down" size={18} />
							</button>
						{/if}
						<button
							class="icon-button remove"
							type="button"
							aria-label={`Remove ${item.title} from queue`}
							disabled={!canRemove(item)}
							onclick={() => removeItem(item)}
						>
							<Icon name="close" size={18} />
						</button>
					</span>
				{/if}
			</li>
		{/each}
		{#if panel && foot}
			<li class="queue-foot">
				{@render foot()}
			</li>
		{/if}
	</ol>

	{#if openFor}
		{@const menuItem = openFor}
		<div
			class="popover-layer popover-surface"
			role="presentation"
			bind:this={menuShell}
			use:portal
			onpointerdown={(event) => event.stopPropagation()}
		>
			<div
				class="row-menu menu-scroll"
				role="menu"
				aria-label={`Queue options for ${menuItem.title}`}
				tabindex="-1"
				bind:this={menuEl}
				use:scrollFade
				onkeydown={onMenuKeydown}
			>
				<button
					class="menu-item"
					type="button"
					role="menuitem"
					disabled={partyQueue
						? !partySession.canControl || isUnavailable(menuItem)
						: actionDisabled || openAt < 0 || !player.isQueueItemAvailable(menuItem)}
					onclick={() => choose(menuItem, playItem, true)}
				>
					<Icon name="play" size={18} filled /> Play
				</button>
				{#if !partyQueue || partyHost}
					<button
						class="menu-item"
						type="button"
						role="menuitem"
						disabled={openOffset <= 0 || personalDisabled}
						onclick={() => choose(menuItem, (item) => moveItem(item, -1), true)}
					>
						<Icon name="chevron-up" size={18} /> Move up
					</button>
					<button
						class="menu-item"
						type="button"
						role="menuitem"
						disabled={openOffset < 0 || openAt >= queueLen() - 1 || personalDisabled}
						onclick={() => choose(menuItem, (item) => moveItem(item, 1), true)}
					>
						<Icon name="chevron-down" size={18} /> Move down
					</button>
					<button
						class="menu-item"
						type="button"
						role="menuitem"
						disabled={openOffset <= 0 || personalDisabled}
						onclick={() => choose(menuItem, moveToTop, true)}
					>
						<Icon name="chevron-up" size={18} /> Move to top
					</button>
				{/if}
				<button
					class="menu-item"
					type="button"
					role="menuitem"
					disabled={partyQueue ? !canRemove(menuItem) : actionDisabled || openAt < 0}
					onclick={() => choose(menuItem, removeItem, false)}
				>
					<Icon name="close" size={18} /> Remove from queue
				</button>
				<hr class="menu-sep" />
				<button
					class="menu-item"
					type="button"
					role="menuitem"
					disabled={!session.canMutate}
					onclick={() => choose(menuItem, (item) => void addToPlaylist(item), true)}
				>
					<Icon name="plus" size={18} /> Add to playlist…
				</button>
			</div>
		</div>
	{/if}
</div>

<style>
	.queue-root {
		min-width: 0;
	}

	.queue-root.queue-panel {
		display: flex;
		flex-direction: column;
		height: 100%;
		min-height: 0;
	}

	.queue-list {
		display: grid;
		gap: var(--row-gap);
		min-width: 0;
	}

	/* The page list is the size container its rows query (the panel list
	   scrolls inside Now Playing and keeps its own geometry). */
	.queue-root.page .queue-list {
		container: queue-list / inline-size;
	}

	/* The panel list scrolls inside the Now Playing panel: a bottom fade marks
	   the continuing rows, and the padding lets the last row scroll fully
	   clear of the panel's end. Panel rows share the TrackRow geometry. */
	.queue-root.queue-panel .queue-list {
		flex: 1;
		min-height: 0;
		gap: var(--row-gap);
		align-content: start;
		grid-auto-rows: max-content;
		overflow-y: auto;
		overscroll-behavior: contain;
		padding-block: var(--space-1) var(--space-4);
		scroll-padding-block: var(--space-2) var(--space-5);
	}

	.queue-list li {
		display: grid;
		grid-template-columns: minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--control-gap);
		min-height: var(--row);
		padding: var(--row-pad-y) var(--row-pad-x);
		border-radius: var(--radius-sm);
	}

	.queue-root.queue-panel .queue-list li {
		grid-template-columns: minmax(0, 1fr) var(--control);
		gap: 0;
		min-height: var(--row);
		padding: var(--row-pad-y) var(--row-pad-x);
	}

	/* The trailing action row (Clear queue in the panel): no row box, no
	   hover fill — it is the end of the list, not a footer. */
	.queue-root.queue-panel .queue-list li.queue-foot {
		display: flex;
		justify-content: flex-end;
		min-height: 0;
		padding: var(--space-1) 0 0;
	}

	@media (hover: hover) and (pointer: fine) {
		.queue-list li.queue-foot:hover {
			background: transparent;
		}
	}

	@media (hover: hover) and (pointer: fine) {
		.queue-list li:hover {
			background: var(--surface);
		}
	}

	.queue-list li:active {
		background: var(--surface);
	}

	.queue-list li.unavailable {
		opacity: 0.55;
	}

	.queue-list li.unavailable .title {
		text-decoration: line-through;
	}

	.play-row {
		display: grid;
		grid-template-columns: auto auto minmax(0, 1fr) auto;
		align-items: center;
		gap: var(--space-3);
		min-height: var(--control);
		padding-inline: 0;
		border-radius: var(--radius-sm);
		text-align: start;
	}

	.queue-root.queue-panel .play-row {
		grid-template-columns: 40px minmax(0, 1fr) auto;
		min-height: var(--control);
		padding: 0;
	}

	.play-row:focus-visible {
		outline-offset: -2px;
	}

	.row-play-icon {
		display: grid;
		place-items: center;
		width: var(--space-5);
		color: var(--muted);
	}

	@media (hover: hover) and (pointer: fine) {
		.play-row:hover:not(:disabled) .row-play-icon {
			color: var(--accent);
		}
	}

	.play-row:active:not(:disabled) .row-play-icon,
	.play-row:focus-visible .row-play-icon {
		color: var(--accent);
	}

	.thumb {
		position: relative;
		width: 40px;
		border-radius: var(--radius-sm);
		overflow: hidden;
		flex: none;
	}

	.thumb-play {
		position: absolute;
		inset: 0;
		display: grid;
		place-items: center;
		background: color-mix(in oklab, var(--bg) 55%, transparent);
		color: var(--ink);
		opacity: 0;
	}

	@media (hover: hover) and (pointer: fine) {
		.play-row:hover:not(:disabled) .thumb-play {
			opacity: 1;
		}
	}

	.play-row:focus-visible .thumb-play,
	.play-row:active:not(:disabled) .thumb-play {
		opacity: 1;
	}

	.main {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.title {
		overflow: hidden;
		font-size: var(--text-body);
		font-weight: 620;
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.meta {
		overflow: hidden;
		font-size: var(--text-meta);
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.queue-list .meta {
		color: var(--muted);
	}

	.duration {
		color: var(--faint);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
	}

	.row-actions {
		display: flex;
		align-items: center;
		gap: var(--control-gap);
	}

	.row-actions .icon-button {
		min-width: var(--control);
		min-height: var(--control);
	}

	.row-more {
		display: grid;
		place-items: center;
		width: var(--control);
		height: var(--control);
		border-radius: 50%;
		color: var(--muted);
	}

	/* Fine pointers reveal the menu on row hover or focus; touch always
	   shows it (the default above). Opacity keeps it tabbable throughout. */
	@media (hover: hover) and (pointer: fine) {
		.queue-root.queue-panel .row-more {
			opacity: 0;
		}

		.queue-list li:hover .row-more,
		.queue-list li:focus-within .row-more,
		.row-more[aria-expanded='true'] {
			opacity: 1;
		}
	}

	@media (prefers-reduced-motion: no-preference) {
		.row-more {
			transition: opacity 120ms var(--ease-soft);
		}
	}

	@media (hover: hover) and (pointer: fine) {
		.row-more:hover {
			background: var(--surface-hover);
			color: var(--ink);
		}
	}

	.row-more:active {
		background: var(--surface-hover);
		color: var(--ink);
	}

	.row-more:focus-visible {
		outline-offset: -2px;
	}

	.row-menu:focus {
		outline: none;
	}

	.row-menu :is(button):focus-visible {
		outline: none;
		background: var(--surface-hover);
	}

	@media (width < 600px) {
		.play-row {
			grid-template-columns: auto minmax(0, 1fr) auto;
		}

		.queue-list .duration {
			display: none;
		}

		.row-play-icon {
			grid-column: 3;
			grid-row: 1;
		}

		.thumb {
			grid-column: 1;
			grid-row: 1;
		}

		.main {
			grid-column: 2;
			grid-row: 1;
		}

		/* Phones hide reordering, but Remove stays visible even when it is
		   the only action a member has (their own song). */
		.row-actions .icon-button.move {
			display: none;
		}
	}

	/* Wide Queue page: the credits ("Artist · Album") become their own column
	   beside the title instead of sitting under it, so the row fills its width. */
	@container queue-list (min-width: 56rem) {
		.queue-root.page .main {
			grid-template-columns: minmax(0, 3fr) minmax(0, 2fr);
			align-items: center;
			column-gap: var(--space-5);
		}
	}

	/* The narrowest phones drop the play glyph, so the title gets its width back. */
	@media (width < 360px) {
		.queue-root.page .row-play-icon {
			display: none;
		}

		.queue-root.page .play-row {
			grid-template-columns: auto minmax(0, 1fr);
		}
	}

	/* Page rows follow the Songs rows' narrow steps (the list is a size
	   container; thresholds are in rem, so large text follows): 32 px art with
	   a two-line title, then the art and the play glyph go and the title takes
	   the width. The row stays the play target; Remove keeps its 44 px target. */
	@media (width < 600px) {
		@container queue-list (width < 22rem) {
			.thumb {
				width: 32px;
			}

			.title {
				display: -webkit-box;
				-webkit-box-orient: vertical;
				-webkit-line-clamp: 2;
				line-clamp: 2;
				overflow-wrap: anywhere;
				white-space: normal;
			}
		}

		@container queue-list (width < 14rem) {
			.queue-root.page .play-row {
				grid-template-columns: minmax(0, 1fr);
			}

			.queue-root.page .thumb,
			.queue-root.page .row-play-icon {
				display: none;
			}

			.queue-root.page .main {
				grid-column: 1;
			}
		}
	}
</style>
