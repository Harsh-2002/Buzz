<script lang="ts">
	import { page } from '$app/state';
	import { downloads } from '#lib/downloads/manager.svelte.ts';
	import Icon from './Icon.svelte';

	const primary = [
		{ href: '/library/albums', label: 'Albums' },
		{ href: '/library/artists', label: 'Artists' },
		{ href: '/library/genres', label: 'Genres' },
		{ href: '/library/songs', label: 'Songs' },
		{ href: '/library/playlists', label: 'Playlists' }
	] as const;

	const secondary = [
		{ href: '/library/liked', label: 'Liked songs', icon: 'heart' },
		{ href: '/library/downloads', label: 'Downloads', icon: 'download' }
	] as const;

	let rail = $state<HTMLElement>();
	let hasOverflow = $state(false);
	let atStart = $state(true);
	let atEnd = $state(false);
	let downloadJobs = $derived(downloads.activeJobs);
	let downloadCount = $derived(downloadJobs.length);
	let downloadBadge = $derived(downloadCount > 9 ? '9+' : String(downloadCount));
	let downloadFailed = $derived(downloadJobs.some((job) => job.state === 'failed'));

	function current(href: string): boolean {
		return page.url.pathname === href;
	}

	function syncOverflow(): void {
		if (!rail) return;
		hasOverflow = rail.scrollWidth > rail.clientWidth + 1;
		atStart = rail.scrollLeft <= 1;
		atEnd = rail.scrollLeft + rail.clientWidth >= rail.scrollWidth - 1;
	}

	function keepFocusVisible(event: FocusEvent): void {
		const target = event.target;
		if (!rail || !(target instanceof HTMLElement)) return;
		const targetRect = target.getBoundingClientRect();
		const railRect = rail.getBoundingClientRect();
		if (targetRect.left < railRect.left) {
			rail.scrollLeft -= railRect.left - targetRect.left + 8;
		} else if (targetRect.right > railRect.right) {
			rail.scrollLeft += targetRect.right - railRect.right + 8;
		}
	}

	$effect(() => {
		if (!rail) return;
		syncOverflow();
		const observer = new ResizeObserver(syncOverflow);
		observer.observe(rail);
		rail.addEventListener('scroll', syncOverflow, { passive: true });
		window.addEventListener('resize', syncOverflow);
		return () => {
			observer.disconnect();
			rail?.removeEventListener('scroll', syncOverflow);
			window.removeEventListener('resize', syncOverflow);
		};
	});

	/**
	 * Reveal the current tab without moving anything else: scroll only as far
	 * as needed so the tab sits fully inside the rail, clear of the edge fades.
	 * Centering used to push the first tabs off the start on phones.
	 */
	function revealSelected(): void {
		if (!rail) return;
		const selected = rail.querySelector<HTMLElement>('[aria-current="page"]');
		if (!selected) return;
		const inset = 32;
		const left = selected.offsetLeft;
		const right = left + selected.offsetWidth;
		if (left < rail.scrollLeft + inset) {
			rail.scrollTo({ left: Math.max(0, left - inset) });
		} else if (right > rail.scrollLeft + rail.clientWidth - inset) {
			rail.scrollTo({ left: right - rail.clientWidth + inset });
		}
	}

	$effect(() => {
		const path = page.url.pathname;
		if (!rail) return;
		void path;
		revealSelected();
	});

	$effect(() => {
		if (!rail) return;
		window.addEventListener('resize', revealSelected);
		return () => window.removeEventListener('resize', revealSelected);
	});
</script>

<nav class="library-nav" aria-label="Library views">
	<div class="primary-tabs">
		<div class="rail" bind:this={rail} onfocusin={keepFocusVisible}>
			{#each primary as item (item.href)}
				<a href={item.href} aria-current={current(item.href) ? 'page' : undefined}>{item.label}</a>
			{/each}
		</div>
		{#if hasOverflow && !atStart}
			<span class="edge start" aria-hidden="true"></span>
		{/if}
		{#if hasOverflow && !atEnd}
			<span class="edge end" aria-hidden="true"></span>
		{/if}
	</div>
	<div class="shortcuts">
		{#each secondary as item (item.href)}
			<a
				class="icon-tab"
				href={item.href}
				aria-label={item.label}
				aria-describedby={item.icon === 'download' && downloadCount > 0
					? 'library-download-status'
					: undefined}
				aria-current={current(item.href) ? 'page' : undefined}
			>
				<span class="icon-wrap">
					<Icon
						name={item.icon}
						size={18}
						filled={item.icon === 'heart' && current(item.href)}
					/>
					{#if item.icon === 'download' && downloadCount > 0}
						<span class="badge" class:failed={downloadFailed} aria-hidden="true">
							{downloadBadge}
						</span>
						<span class="sr-only" id="library-download-status">
							{downloadCount === 1
								? '1 item in the download queue'
								: `${downloadCount} items in the download queue`}
						</span>
					{/if}
				</span>
			</a>
		{/each}
	</div>
</nav>

<style>
	.library-nav {
		display: flex;
		gap: var(--space-2);
		align-items: center;
		min-width: 0;
	}

	.primary-tabs {
		position: relative;
		min-width: 0;
	}

	.shortcuts {
		display: flex;
		flex: none;
		gap: var(--space-1);
		padding-inline-start: var(--space-2);
		border-inline-start: 1px solid var(--line-strong);
	}

	.rail {
		position: relative;
		display: flex;
		align-items: center;
		gap: var(--space-1);
		min-height: var(--control);
		overflow-x: auto;
		overscroll-behavior-x: contain;
		scroll-padding-inline: var(--space-5);
		scrollbar-width: none;
	}

	.rail::-webkit-scrollbar {
		display: none;
	}

	a {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		gap: var(--space-1);
		flex: none;
		height: var(--control);
		padding: 0 var(--space-3);
		border-radius: var(--radius-pill);
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 600;
		text-decoration: none;
		white-space: nowrap;
	}

	.icon-tab {
		width: var(--control);
		min-width: var(--control);
		padding: 0;
	}

	.icon-wrap {
		position: relative;
		display: grid;
		place-items: center;
	}

	.badge {
		position: absolute;
		top: -6px;
		right: -8px;
		display: grid;
		place-items: center;
		min-width: 18px;
		height: 18px;
		padding: 0 var(--space-1);
		border-radius: var(--radius-pill);
		background: var(--accent);
		color: var(--accent-ink);
		font-size: var(--text-caption);
		font-weight: 760;
		font-variant-numeric: tabular-nums;
		line-height: 1;
		pointer-events: none;
	}

	.badge.failed {
		background: var(--danger);
		color: var(--bg);
	}

	@media (hover: hover) and (pointer: fine) {
		a:hover {
			background: var(--surface);
			color: var(--ink);
		}
	}

	a:active {
		color: var(--ink);
	}

	a:focus-visible {
		outline-offset: -2px;
	}

	/* Current tab: the same tint and accent text as every navigation surface. */
	a[aria-current='page'] {
		background: color-mix(in oklab, var(--accent) 10%, transparent);
		color: var(--accent);
	}

	a[aria-current='page']:focus-visible {
		outline-offset: -2px;
	}

	/* A soft fade shows that more tabs wait beyond the edge. */
	.edge {
		position: absolute;
		z-index: 1;
		inset-block: 0;
		width: var(--space-6);
		pointer-events: none;
	}

	.edge.start {
		inset-inline-start: 0;
		background: linear-gradient(to left, transparent, var(--bg) 85%);
	}

	.edge.end {
		inset-inline-end: 0;
		background: linear-gradient(to right, transparent, var(--bg) 85%);
	}
</style>
