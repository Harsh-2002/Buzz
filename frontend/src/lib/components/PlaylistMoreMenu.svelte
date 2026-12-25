<script lang="ts">
	import { tick } from 'svelte';
	import { placePopover, scrollFade } from '#lib/actions/popover.ts';
	import { portal } from '#lib/actions/portal.ts';
	import type { PlaylistDetail, PlaylistSummary } from '#lib/api/types.ts';
	import { player } from '#lib/state/player.svelte.ts';
	import { playlistDialogs, playlists } from '#lib/state/playlists.svelte.ts';
	import { playPlaylistById } from '#lib/state/quick-play.ts';
	import Icon from './Icon.svelte';

	interface Props {
		playlist: PlaylistSummary;
		label?: string;
		class?: string;
		disabled?: boolean;
	}

	let {
		playlist,
		label = `More options for ${playlist.name}`,
		class: className = '',
		disabled = false
	}: Props = $props();

	let open = $state(false);
	let trigger = $state<HTMLButtonElement>();
	let menu = $state<HTMLDivElement>();
	let shell = $state<HTMLDivElement>();

	const ITEM = '[role="menuitem"]:not(:disabled)';

	function items(): HTMLElement[] {
		return Array.from(menu?.querySelectorAll<HTMLElement>(ITEM) ?? []);
	}

	function place(): void {
		if (trigger && shell) placePopover(trigger, shell, { width: 272, align: 'end' });
	}

	async function show(): Promise<void> {
		open = true;
		await tick();
		place();
		items()[0]?.focus({ preventScroll: true });
	}

	function dismiss(restore = true): void {
		if (!open) return;
		open = false;
		if (restore) trigger?.focus({ preventScroll: true });
	}

	function choose(action: () => void): void {
		dismiss(true);
		action();
	}

	function isDetail(
		playlist: PlaylistSummary | PlaylistDetail
	): playlist is PlaylistDetail {
		return typeof (playlist as PlaylistDetail).revision === 'string';
	}

	async function withDetail(
		playlist: PlaylistSummary | PlaylistDetail
	): Promise<PlaylistSummary | PlaylistDetail | null> {
		if (isDetail(playlist)) return playlist;
		const guard = playlistDialogs.guard();
		if (!guard) return null;
		const result = await playlists.fetchDetail(playlist.id);
		if (!playlistDialogs.current(guard)) return null;
		if (result.state === 'ok') return result.value;
		if (result.state === 'error') playlists.notify(result.message);
		return null;
	}

	/** Play the playlist without opening it (the menu's keyboard/screen-reader path). */
	async function play(): Promise<void> {
		if (player.lockedByParty) return;
		await playPlaylistById(playlist.id, playlist.name);
	}

	async function edit(): Promise<void> {
		const guard = playlistDialogs.guard();
		const detail = await withDetail(playlist);
		if (!detail || !playlistDialogs.current(guard)) return;
		playlistDialogs.openEdit(detail);
	}

	async function remove(): Promise<void> {
		const guard = playlistDialogs.guard();
		const detail = await withDetail(playlist);
		if (!detail || !playlistDialogs.current(guard)) return;
		playlistDialogs.openDelete(detail);
	}

	function onKeydown(event: KeyboardEvent): void {
		if (!open) return;
		if (event.key === 'Escape') {
			event.preventDefault();
			event.stopPropagation();
			dismiss();
			return;
		}
		if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;
		const list = items();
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
		if (!open || !menu || !shell) return;
		place();
		const outside = (event: Event) => {
			if (event.target instanceof Node && !shell?.contains(event.target) && event.target !== trigger) {
				dismiss(false);
			}
		};
		const reposition = () => place();
		// Scrolling inside the menu must not re-measure it (that resets its scroll).
		const onScroll = (event: Event) => {
			if (event.target instanceof Node && shell?.contains(event.target)) return;
			// The trigger scrolled out of sight: close rather than leave the menu stranded.
			const at = trigger?.getBoundingClientRect();
			if (at && (at.bottom < 0 || at.top > window.innerHeight)) {
				dismiss(false);
				return;
			}
			place();
		};
		document.addEventListener('pointerdown', outside, true);
		document.addEventListener('focusin', outside, true);
		window.addEventListener('resize', reposition);
		window.addEventListener('scroll', onScroll, true);
		return () => {
			document.removeEventListener('pointerdown', outside, true);
			document.removeEventListener('focusin', outside, true);
			window.removeEventListener('resize', reposition);
			window.removeEventListener('scroll', onScroll, true);
		};
	});
</script>

<button
	class="icon-button more-trigger {className}"
	type="button"
	bind:this={trigger}
	aria-label={label}
	aria-haspopup="menu"
	aria-expanded={open}
	disabled={disabled}
	title={disabled ? 'Connect to change' : undefined}
	onclick={() => (open ? dismiss() : void show())}
	onkeydown={onKeydown}
>
	<Icon name="more" size={18} />
</button>

{#if open}
	<div class="popover-layer popover-surface" bind:this={shell} use:portal>
		<div
			class="menu menu-scroll"
			role="menu"
			aria-label={`Actions for ${playlist.name}`}
			tabindex="-1"
			bind:this={menu}
			use:scrollFade
			onkeydown={onKeydown}
		>
			<button
				class="menu-item"
				type="button"
				role="menuitem"
				disabled={player.lockedByParty}
				onclick={() => choose(() => void play())}
			>
				<Icon name="play" size={18} /> Play
			</button>
			{#if playlist.canEdit}
				<button
					class="menu-item"
					type="button"
					role="menuitem"
					onclick={() => choose(() => void edit())}
				>
					<Icon name="settings" size={18} /> Edit playlist…
				</button>
			{/if}
			{#if playlist.canDelete}
				<button
					class="menu-item menu-item--danger"
					type="button"
					role="menuitem"
					onclick={() => choose(() => void remove())}
				>
					<Icon name="close" size={18} /> Delete playlist…
				</button>
			{/if}
		</div>
	</div>
{/if}

<style>
	.more-trigger {
		flex: none;
	}

	.menu:focus {
		outline: none;
	}

	.menu :is(button):focus {
		outline: none;
		background: var(--surface-hover);
	}

	@media (forced-colors: active) {
		.menu button:focus {
			forced-color-adjust: none;
			background: Highlight;
			color: HighlightText;
		}
	}
</style>
