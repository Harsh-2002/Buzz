<script lang="ts">
	import { goto } from '$app/navigation';
	import Icon from './Icon.svelte';
	import { placePopover, scrollFade } from '#lib/actions/popover.ts';
	import { portal } from '#lib/actions/portal.ts';
	import { request } from '#lib/api/client.ts';
	import type { Track } from '#lib/api/types.ts';
	import { downloads } from '#lib/downloads/manager.svelte.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { partyLink } from '#lib/state/party.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { startPartyFromCurrentPlayer } from '#lib/state/party-start.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { playlistDialogs, playlistPicker } from '#lib/state/playlists.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';

	let open = $state(false);
	let keyboardFocus = $state(true);
	let trigger = $state<HTMLElement>();
	let details = $state<HTMLDetailsElement>();
	let panel = $state<HTMLDivElement>();
	let shell = $state<HTMLDivElement>();
	let actionNotice = $state<string | null>(null);
	let busyPlaylist = $state(false);

	let partyQueue = $derived(partySession.room?.source === 'queue');
	let current = $derived(partyQueue ? partySession.currentItem : player.current);
	let track = $derived(current?.track ?? null);
	let downloadState = $derived(track ? downloads.trackState(track.id) : 'none');
	let leased = $derived(player.leased);
	let lockedByParty = $derived(player.lockedByParty);

	const itemSelector =
		'[role="menuitem"]:not([aria-disabled="true"]):not(:disabled), [role="menuitemcheckbox"]:not([aria-disabled="true"]):not(:disabled)';

	function items(): HTMLElement[] {
		return Array.from(panel?.querySelectorAll<HTMLElement>(itemSelector) ?? []);
	}

	function dismiss(restoreFocus: boolean): void {
		if (!open) return;
		open = false;
		actionNotice = null;
		if (restoreFocus) trigger?.focus({ preventScroll: true });
	}

	function choose(action: () => void): void {
		dismiss(true);
		action();
	}

	async function startDownload(): Promise<void> {
		if (!track) return;
		actionNotice = null;
		try {
			await downloads.enqueueTrack(track);
			dismiss(true);
		} catch (error) {
			actionNotice =
				error instanceof Error && error.message
					? error.message
					: "This format can't be downloaded here.";
		}
	}

	async function addToPlaylist(): Promise<void> {
		const item = partyQueue ? partySession.currentItem : player.current;
		const accountKey = session.accountKey;
		if (!item || !accountKey || !session.canMutate || busyPlaylist) return;
		if (partyQueue && !item.track) return;
		actionNotice = null;
		busyPlaylist = true;
		try {
			const selected = item.track ?? (await request<Track>(`/tracks/${encodeURIComponent(item.id)}`));
			// A slow track lookup must not open the picker under another account.
			if (session.accountKey !== accountKey || !session.canMutate) return;
			dismiss(true);
			playlistPicker.open([selected]);
		} catch {
			actionNotice = "Couldn't load this song.";
		} finally {
			busyPlaylist = false;
		}
	}

	async function startParty(): Promise<void> {
		if (partySession.room || !session.canMutate || !network.online) return;
		dismiss(true);
		const created = await startPartyFromCurrentPlayer();
		if (created) {
			await goto(partyLink(window.location.origin, created.id).href);
		} else {
			await goto('/party');
		}
	}
	function saveQueueAsPlaylist(): void {
		const item = partyQueue ? partySession.currentItem : player.current;
		if (!item || !session.canMutate) return;
		const upcoming = partyQueue ? partySession.upNextItems : player.upNext;
		const ids = [item, ...upcoming]
			.filter((entry) => !partyQueue || Boolean(entry.track))
			.map((entry) => entry.id)
			.slice(0, 500);
		if (ids.length === 0) return;
		const sourceTitle = (partyQueue ? partySession.playContext?.title : player.playContext?.title) ?? 'Queue';
		dismiss(true);
		playlistDialogs.openSaveQueue(ids, sourceTitle);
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
		const list = items();
		if (!list.length) return;
		event.preventDefault();
		const index = list.findIndex((item) => item === document.activeElement);
		let next: number;
		if (event.key === 'Home') next = 0;
		else if (event.key === 'End') next = list.length - 1;
		else if (event.key === 'ArrowDown') next = (index + 1) % list.length;
		else next = (index <= 0 ? list.length : index) - 1;
		list[next]?.focus();
	}

	function place(): void {
		// The bar sits at the bottom of the screen: open upward, above its seek strip.
		if (trigger && shell) placePopover(trigger, shell, { width: 320, align: 'end', prefer: 'up', gap: 12 });
	}

	$effect(() => {
		if (!open || !panel || !shell) return;
		place();
		const closeOutside = (event: Event) => {
			const target = event.target;
			if (target instanceof Node && !details?.contains(target) && !shell?.contains(target)) {
				dismiss(false);
			}
		};
		const onScroll = (event: Event) => {
			// Scrolling inside the menu must not re-measure it (that resets its scroll).
			if (event.target instanceof Node && shell?.contains(event.target)) return;
			place();
		};
		document.addEventListener('pointerdown', closeOutside, true);
		document.addEventListener('focusin', closeOutside, true);
		window.addEventListener('resize', place);
		window.addEventListener('scroll', onScroll, true);
		queueMicrotask(() => items()[0]?.focus({ preventScroll: true }));
		return () => {
			document.removeEventListener('pointerdown', closeOutside, true);
			document.removeEventListener('focusin', closeOutside, true);
			window.removeEventListener('resize', place);
			window.removeEventListener('scroll', onScroll, true);
		};
	});
</script>

<details
	class="player-menu"
	class:keyboard-focus={keyboardFocus}
	name="player-menu"
	bind:open
	bind:this={details}
>
	<summary
		class="icon-button"
		bind:this={trigger}
		aria-label="More player options"
		aria-haspopup="menu"
		aria-expanded={open}
		onpointerdown={() => (keyboardFocus = false)}
		onkeydown={onMenuKeydown}
	>
		<Icon name="more" size={20} />
	</summary>
	{#if open}
		<div class="popover-layer popover-surface player-popover" bind:this={shell} use:portal>
			<div
				class="menu-panel menu-scroll"
				class:keyboard-focus={keyboardFocus}
				role="menu"
				aria-label="Player options"
				tabindex="-1"
				bind:this={panel}
				use:scrollFade
				onpointerdown={() => (keyboardFocus = false)}
				onkeydown={onMenuKeydown}
			>
				<button
					class="menu-item"
					type="button"
					role="menuitem"
					disabled={!current || lockedByParty || Boolean(partySession.room) || !network.online}
					onclick={() => {
						if (current) choose(() => void player.playSimilar(current));
					}}
				>
					<Icon name="sparkle" size={18} /> Play similar
				</button>
				{#if current?.albumId}
					<a class="menu-item" role="menuitem" href={`/album/${current.albumId}`} onclick={() => dismiss(false)}>
						<Icon name="album" size={18} /> Go to album
					</a>
				{:else}
					<span class="menu-item" role="menuitem" aria-disabled="true" tabindex="-1">
						<Icon name="album" size={18} /> Go to album
					</span>
				{/if}
				{#if current?.artistId}
					<a
						class="menu-item"
						role="menuitem"
						href={`/artist/${current.artistId}`}
						onclick={() => dismiss(false)}
					>
						<Icon name="artist" size={18} /> Go to artist
					</a>
				{:else}
					<span class="menu-item" role="menuitem" aria-disabled="true" tabindex="-1">
						<Icon name="artist" size={18} /> Go to artist
					</span>
				{/if}
				{#if track}
					{#if downloadState === 'downloaded'}
						<span class="menu-item" role="menuitem" aria-disabled="true" tabindex="-1">
							<Icon name="check" size={18} /> Downloaded
						</span>
					{:else if downloadState === 'downloading'}
						<span class="menu-item" role="menuitem" aria-disabled="true" tabindex="-1">
							<Icon name="download" size={18} /> Downloading…
						</span>
					{:else}
						<button
							class="menu-item"
							type="button"
							role="menuitem"
							disabled={!network.online}
							onclick={() => void startDownload()}
						>
							<Icon name="download" size={18} />
							{downloadState === 'paused' || downloadState === 'failed'
								? 'Resume download'
								: 'Download'}
						</button>
					{/if}
				{/if}
				<button
					class="menu-item"
					type="button"
					role="menuitem"
					disabled={!current || (Boolean(partyQueue) && !current?.track) || !session.canMutate || busyPlaylist}
					title={session.canMutate ? undefined : 'Connect to change'}
					onclick={() => void addToPlaylist()}
				>
					<Icon name="plus" size={18} /> Add to playlist…
				</button>
				<button
					class="menu-item"
					type="button"
					role="menuitem"
					disabled={!current || !session.canMutate}
					title={session.canMutate ? undefined : 'Connect to change'}
					onclick={saveQueueAsPlaylist}
				>
					<Icon name="queue" size={18} /> Save queue as playlist…
				</button>
				<hr class="menu-sep" />
				<button
					class="menu-item"
					type="button"
					role="menuitemcheckbox"
					aria-checked={player.autoplayContinuation}
					disabled={leased || Boolean(partySession.room)}
					onclick={() => player.setAutoplayContinuation(!player.autoplayContinuation)}
				>
					<Icon
						name="check"
						size={18}
						class={player.autoplayContinuation ? 'pm-check checked' : 'pm-check'}
					/>
					Autoplay continuation
				</button>
				<a class="menu-item" role="menuitem" href="/queue" onclick={() => dismiss(false)}>
					<Icon name="queue" size={18} /> Open queue
				</a>
				{#if partySession.room}
					<a class="menu-item" role="menuitem" href="/party" onclick={() => dismiss(false)}>
						<Icon name="devices" size={18} /> Party room
					</a>
				{:else}
					<button
						class="menu-item"
						type="button"
						role="menuitem"
						disabled={!session.canMutate || !network.online}
						onclick={() => void startParty()}
					>
						<Icon name="devices" size={18} /> Start a party
					</button>
				{/if}
				{#if actionNotice}
					<p class="menu-note" role="status">{actionNotice}</p>
				{/if}
			</div>
		</div>
	{/if}
</details>

<style>
	.player-menu {
		position: relative;
	}

	summary {
		position: relative;
		z-index: 2;
		list-style: none;
	}

	summary::-webkit-details-marker {
		display: none;
	}

	.menu-panel:focus {
		outline: none;
	}

	.menu-panel :global(.pm-check) {
		opacity: 0;
	}

	.menu-panel :global(.pm-check.checked) {
		opacity: 1;
		color: var(--accent);
	}

	.menu-panel :is(button, a):focus {
		outline: none;
	}

	.menu-panel.keyboard-focus :is(button, a):focus {
		background: var(--surface-hover);
	}

	.menu-note {
		padding: var(--space-2) var(--menu-item-pad-x);
		color: var(--danger);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	@media (forced-colors: active) {
		.menu-panel.keyboard-focus :is(button, a):focus {
			forced-color-adjust: none;
			background: Highlight;
			color: HighlightText;
		}
	}
</style>
