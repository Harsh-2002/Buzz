<script lang="ts">
	import type { Snippet } from 'svelte';
	import Icon from './Icon.svelte';
	import { safeInternalHref } from '#lib/url.ts';

	interface Props {
		id: string;
		title: string;
		reason?: string | null;
		signals?: string[];
		dismissible?: boolean;
		seeAll?: string | null;
		seeAllLabel?: string;
		onDismiss?: () => void;
		feedback?: string | null;
		children: Snippet;
	}

	let {
		id,
		title,
		reason = null,
		signals = [],
		dismissible = false,
		seeAll = null,
		seeAllLabel = 'See all',
		onDismiss,
		feedback = null,
		children
	}: Props = $props();

	let distinctReason = $derived(
		reason && reason.trim().replace(/[.!?]+$/, '') !== title.trim().replace(/[.!?]+$/, '')
	);
	let seeAllHref = $derived(safeInternalHref(seeAll));

	// The rail scrolls sideways; arrows and the edge fade follow its position.
	// They only exist on fine-pointer desktop (see the styles), but tracking the
	// scroll position is harmless everywhere else.
	let railEl = $state<HTMLDivElement>();
	let canScrollLeft = $state(false);
	let canScrollRight = $state(false);

	function updateScrollState(): void {
		const rail = railEl;
		if (!rail) return;
		canScrollLeft = rail.scrollLeft > 4;
		canScrollRight = rail.scrollLeft + rail.clientWidth < rail.scrollWidth - 4;
	}

	function scrollRailPage(direction: 1 | -1): void {
		const rail = railEl;
		if (!rail) return;
		rail.scrollBy({ left: direction * Math.max(160, rail.clientWidth * 0.9) });
	}

	$effect(() => {
		const rail = railEl;
		if (!rail) return;
		updateScrollState();
		const resize = new ResizeObserver(updateScrollState);
		resize.observe(rail);
		const mutation = new MutationObserver(updateScrollState);
		mutation.observe(rail, { childList: true });
		return () => {
			resize.disconnect();
			mutation.disconnect();
		};
	});
</script>

<section class="shelf" aria-labelledby={`${id}-title`}>
	<header>
		<h2 id={`${id}-title`}>{title}</h2>
		{#if seeAllHref}
			<a class="see-all" href={seeAllHref}>{seeAllLabel}</a>
		{/if}
	</header>
	{#if distinctReason}
		<p class="reason">{reason}</p>
	{/if}
	{#if signals.length > 0 || (dismissible && onDismiss)}
		<details class="why">
			<summary>Why this?</summary>
			<ul>
				{#each signals as signal (signal)}
					<li>{signal}</li>
				{/each}
			</ul>
			{#if dismissible && onDismiss}
				<button type="button" onclick={onDismiss}>Show less like this</button>
				<p class="feedback" role="status">{feedback ?? ''}</p>
			{/if}
		</details>
	{/if}
	<div class="rail-wrap">
		<!-- svelte-ignore a11y_no_noninteractive_tabindex (the rail scrolls with the keyboard when it overflows) -->
		<div
			class="rail"
			bind:this={railEl}
			tabindex={canScrollLeft || canScrollRight ? 0 : undefined}
			onscroll={updateScrollState}
			class:fade-left={canScrollLeft}
			class:fade-right={canScrollRight}
		>
			{@render children()}
		</div>
		<button
			class="rail-arrow rail-arrow-prev"
			type="button"
			aria-label="Scroll left"
			disabled={!canScrollLeft}
			onclick={() => scrollRailPage(-1)}
		>
			<Icon name="chevron-left" size={20} />
		</button>
		<button
			class="rail-arrow rail-arrow-next"
			type="button"
			aria-label="Scroll right"
			disabled={!canScrollRight}
			onclick={() => scrollRailPage(1)}
		>
			<Icon name="chevron-right" size={20} />
		</button>
	</div>
</section>

<style>
	.shelf {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
	}

	header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-4);
		min-width: 0;
	}

	h2 {
		font-size: var(--text-h2);
		line-height: 1.2;
	}

	.reason {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.why {
		color: var(--muted);
		font-size: var(--text-meta);
	}

	/* A 44 px target with a tighter look: padding grows the hit area and the
	   negative margin keeps the text on the page gutter. */
	.why summary {
		display: inline-flex;
		align-items: center;
		min-height: var(--control);
		margin-inline-start: calc(var(--space-3) * -1);
		padding-inline: var(--space-3);
		border-radius: var(--radius-sm);
		cursor: pointer;
		color: var(--faint);
	}

	.why ul {
		display: grid;
		gap: var(--space-1);
		padding-left: var(--space-4);
		list-style: disc;
	}

	.why button {
		margin-top: var(--space-2);
		min-height: var(--control);
		padding: 0 var(--space-4);
		border-radius: var(--radius-pill);
		background: var(--surface);
		color: var(--muted);
		font-size: var(--text-meta);
	}

	@media (hover: hover) and (pointer: fine) {
		.why button:hover {
			color: var(--ink);
			background: var(--surface-hover);
		}
	}

	.why button:active {
		color: var(--ink);
		background: var(--surface-hover);
	}

	.feedback {
		min-height: 1.35em;
		margin-top: var(--space-1);
		color: var(--muted);
	}

	.see-all {
		display: inline-flex;
		align-items: center;
		flex: none;
		min-height: var(--control);
		margin-inline-end: calc(var(--space-3) * -1);
		padding-inline: var(--space-3);
		border-radius: var(--radius-sm);
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 600;
		text-decoration: none;
	}

	@media (hover: hover) and (pointer: fine) {
		.see-all:hover {
			color: var(--ink);
			text-decoration: underline;
		}
	}

	.see-all:active {
		color: var(--ink);
	}

	/* The rail scrolls sideways, so its overflow would clip focus rings:
	   padding gives them room and the matching margin keeps cards aligned. */
	.rail {
		display: grid;
		grid-auto-flow: column;
		grid-auto-columns: 144px;
		gap: var(--space-4);
		margin: calc(var(--space-2) * -1);
		padding: var(--space-2);
		overflow-x: auto;
		overscroll-behavior-x: contain;
		scroll-padding-inline: var(--space-2);
		scrollbar-width: none;
	}

	.rail::-webkit-scrollbar {
		display: none;
	}

	.rail-wrap {
		position: relative;
		min-width: 0;
	}

	/* Scroll arrows are desktop-only affordances; phones and tablets keep the
	   plain swipe rail. The buttons join the layout only at desktop widths. */
	.rail-arrow {
		display: none;
	}

	@media (prefers-reduced-motion: no-preference) {
		.rail {
			scroll-snap-type: x proximity;
			scroll-behavior: smooth;
		}

		.rail > :global(*) {
			scroll-snap-align: start;
		}
	}

	@media (min-width: 600px) {
		.rail {
			grid-auto-columns: 176px;
			gap: var(--space-5);
		}
	}

	/* Desktop: the row shows a whole number of cards that exactly fill the
	   shelf, from the title's left edge to where "See all" ends. A wider window
	   adds a column (--cols) instead of leaving a gap; the rest scrolls. The
	   steps are (cols x 192 px) + ((cols - 1) x 24 px), measured on the shelf,
	   so a card stays between about 192 and 265 px. */
	@media (min-width: 1024px) {
		.shelf {
			container-type: inline-size;
			--cols: 3;
		}

		.rail {
			grid-auto-columns: calc((100% - (var(--cols) - 1) * var(--space-5)) / var(--cols));
		}

		/* A subtle fade on whichever edge clips cards. The classes follow the
		   scroll position, so the fade moves to the hidden side as you scroll. */
		.rail.fade-right {
			-webkit-mask-image: linear-gradient(
				to right,
				#000 calc(100% - var(--space-5)),
				transparent
			);
			mask-image: linear-gradient(to right, #000 calc(100% - var(--space-5)), transparent);
		}

		.rail.fade-left {
			-webkit-mask-image: linear-gradient(to right, transparent, #000 var(--space-5));
			mask-image: linear-gradient(to right, transparent, #000 var(--space-5));
		}

		.rail.fade-left.fade-right {
			-webkit-mask-image: linear-gradient(
				to right,
				transparent,
				#000 var(--space-5),
				#000 calc(100% - var(--space-5)),
				transparent
			);
			mask-image: linear-gradient(
				to right,
				transparent,
				#000 var(--space-5),
				#000 calc(100% - var(--space-5)),
				transparent
			);
		}

		.rail-arrow {
			position: absolute;
			top: 50%;
			z-index: 1;
			display: grid;
			place-items: center;
			width: var(--control);
			height: var(--control);
			border: 1px solid var(--line);
			border-radius: 50%;
			background: var(--surface);
			color: var(--muted);
			box-shadow: var(--shadow-1);
			transform: translateY(-50%);
			opacity: 0;
			pointer-events: none;
		}

		.rail-arrow-prev {
			inset-inline-start: var(--space-2);
		}

		.rail-arrow-next {
			inset-inline-end: var(--space-2);
		}

		@container (min-width: 840px) {
			.rail {
				--cols: 4;
			}
		}

		@container (min-width: 1056px) {
			.rail {
				--cols: 5;
			}
		}

		@container (min-width: 1272px) {
			.rail {
				--cols: 6;
			}
		}

		@container (min-width: 1488px) {
			.rail {
				--cols: 7;
			}
		}

		@container (min-width: 1704px) {
			.rail {
				--cols: 8;
			}
		}

		@container (min-width: 1920px) {
			.rail {
				--cols: 9;
			}
		}

		@container (min-width: 2136px) {
			.rail {
				--cols: 10;
			}
		}
	}

	/* Arrows appear while the shelf is hovered or holds focus, on
	   fine-pointer desktop only; a disabled arrow (at either end) stays
	   hidden. */
	@media (hover: hover) and (pointer: fine) and (min-width: 1024px) {
		.shelf:hover .rail-arrow:not(:disabled),
		.shelf:focus-within .rail-arrow:not(:disabled) {
			opacity: 1;
			pointer-events: auto;
		}

		.rail-arrow:hover {
			background: var(--surface-hover);
			color: var(--ink);
		}
	}

	.rail-arrow:active {
		background: var(--surface-hover);
		color: var(--ink);
	}

	@media (prefers-reduced-motion: no-preference) and (min-width: 1024px) {
		.rail-arrow {
			transition: opacity var(--motion-feedback) var(--ease-out);
		}
	}
</style>
