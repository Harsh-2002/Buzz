<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { artworkStyle } from '#lib/art/colors.ts';
	import { resolveArt } from '#lib/art/cache.ts';
	import { session } from '#lib/state/session.svelte.ts';

	interface Props {
		id: string;
		src?: string | null;
		label?: string;
		decorative?: boolean;
		eager?: boolean;
		class?: string;
		fallbackText?: string;
		/** Keep the previous cover on screen until the next one is decoded, then fade. */
		crossfade?: boolean;
	}

	let {
		id,
		src = null,
		label = '',
		decorative = true,
		eager = false,
		class: className = '',
		fallbackText = '',
		crossfade = false
	}: Props = $props();

	// Two stacked layers. The visible cover is never removed to load the next
	// one: the next cover loads in the other layer, fades in over it once it is
	// decoded, and only then is the older layer cleared.
	const FADE_MS = 180;
	interface Layer {
		url: string | null;
		shown: boolean;
	}
	let layers = $state<[Layer, Layer]>([
		{ url: null, shown: false },
		{ url: null, shown: false }
	]);
	let front = $state(0);
	let retireTimer: ReturnType<typeof setTimeout> | null = null;
	let hasArt = $derived(layers[0].shown || layers[1].shown);
	let frame = $state<HTMLDivElement>();
	let nearViewport = $state(false);
	// The source/account this cell last started loading for. Parent list
	// churn (a refetch replacing item objects) re-runs the loading effect
	// with the same values; without this guard every cover would clear and
	// fade back in although nothing about it changed.
	let activeSource: string | null = null;
	let activeAccount: string | null = null;
	let resolving = false;

	$effect(() => {
		if (!frame || !src || eager || nearViewport) return;
		if (typeof IntersectionObserver === 'undefined') {
			nearViewport = true;
			return;
		}
		const observer = new IntersectionObserver((entries) => {
			if (entries.some((entry) => entry.isIntersecting)) {
				nearViewport = true;
				observer.disconnect();
			}
		}, { rootMargin: '240px' });
		observer.observe(frame);
		return () => observer.disconnect();
	});

	function clearTimer(): void {
		if (retireTimer) clearTimeout(retireTimer);
		retireTimer = null;
	}

	function clearLayer(index: number): void {
		layers[index] = { url: null, shown: false };
	}

	// Fade the shown cover out (a track without art) or drop it at once.
	function retire(): void {
		clearTimer();
		layers[1 - front] = { url: null, shown: false };
		if (!layers[front].shown) {
			clearLayer(front);
			return;
		}
		layers[front].shown = false;
		const index = front;
		retireTimer = setTimeout(() => clearLayer(index), FADE_MS + 40);
	}

	$effect(() => {
		let active = true;
		const source = src;
		const accountKey = session.accountKey;
		const ready = Boolean(source) && (eager || nearViewport);
		const unchanged = source === activeSource && accountKey === activeAccount;
		// Same cover, same account, already loading or shown: keep the
		// <img> exactly where it is. A rerun here only means a parent
		// re-rendered with fresh-but-equal data. The resolve below still
		// runs (an art-cache hit) because this run's cleanup invalidated
		// the previous run's promise; its handler then finds the same URL
		// already showing and leaves the layer untouched.
		if (!unchanged || !resolving) resolving = Boolean(source) && ready;
		if (!unchanged) {
			activeSource = source;
			activeAccount = accountKey;
			untrack(() => {
				// A list cell reused for another item must not show the old cover.
				if (!crossfade) {
					clearTimer();
					clearLayer(0);
					clearLayer(1);
				} else if (!ready) {
					retire();
				}
			});
		}
		if (!source || !ready) return;
		void resolveArt(source, accountKey).then((url) => {
			if (!active) return;
			untrack(() => {
				if (!url) {
					if (crossfade) retire();
					return;
				}
				if (layers[front].url === url) {
					// Back on the cover already showing: drop a half-loaded rival.
					// A rival that is still shown is the cover being faded from
					// (this effect also reruns when the account key churns during
					// the fade); leave it to its retire timer instead of removing
					// it mid-fade and exposing the placeholder.
					if (!layers[1 - front].shown) {
						layers[1 - front] = { url: null, shown: false };
					}
					// The source went empty and came straight back (a queue item
					// whose cover is filled in a moment later): the cover was
					// fading out toward removal. Cancel that and show it again.
					if (!layers[front].shown) {
						clearTimer();
						layers[front].shown = true;
					}
					return;
				}
				clearTimer();
				layers[1 - front] = { url, shown: false };
			});
		});
		return () => {
			active = false;
		};
	});

	async function markLoaded(index: number, event: Event): Promise<void> {
		const image = event.currentTarget as HTMLImageElement;
		const url = image.src;
		try {
			await image.decode();
		} catch {
			// A source can change while decode() is pending; onload still means it painted.
		}
		if (layers[index].url !== url || layers[index].shown) return;
		// A cover that loads in the frame it mounts would start at full opacity
		// and skip the fade: settle the hidden state first.
		void getComputedStyle(image).opacity;
		const older = front;
		layers[index].shown = true;
		front = index;
		clearTimer();
		if (older !== index) {
			// The older cover stays opaque under the fading one until it is covered.
			retireTimer = setTimeout(() => clearLayer(older), FADE_MS + 40);
		}
	}

	function markFailed(index: number, event: Event): void {
		if ((event.currentTarget as HTMLImageElement).src !== layers[index].url) return;
		// The next cover is unusable, so the old one must not stand in for it.
		if (crossfade && index !== front) retire();
		else clearLayer(index);
	}

	onDestroy(clearTimer);
</script>

<div
	class="artwork {className}"
	bind:this={frame}
	class:has-art={hasArt}
	style={artworkStyle(id)}
	role={decorative ? undefined : 'img'}
	aria-label={decorative ? undefined : label}
	aria-hidden={decorative ? 'true' : undefined}
>
	<svg viewBox="0 0 100 100" fill="none" aria-hidden="true" focusable="false">
		<path class="field" d="M0 0h100v100H0z" />
		<!-- The band stripes, pre-clipped to the square: drawn past the
		     viewBox they painted the same, but their boxes stuck out past
		     the cover (and the content frame) on the right edge. -->
		<path class="band" d="M0 62L62 0h32L0 94Z M14 100L100 14v28.5L43.5 100Z" />
		<circle class="disc" cx="56" cy="54" r="29" />
		<circle class="ring" cx="56" cy="54" r="19" />
		<circle class="cut" cx="56" cy="54" r="10.5" />
	</svg>
	{#if fallbackText}
		<span class="fallback-text" aria-hidden="true">{fallbackText}</span>
	{/if}
	{#each layers as layer, index (index)}
		{#if layer.url}
			<img
				src={layer.url}
				alt={decorative ? '' : label}
				decoding="async"
				loading={eager ? 'eager' : 'lazy'}
				fetchpriority={eager ? 'high' : undefined}
				class:loaded={layer.shown && index === front}
				class:under={layer.shown && index !== front}
				class:front={index === front}
				onload={(event) => void markLoaded(index, event)}
				onerror={(event) => markFailed(index, event)}
			/>
		{/if}
	{/each}
</div>

<style>
	.artwork {
		position: relative;
		width: 100%;
		aspect-ratio: 1;
		border-radius: inherit;
		overflow: hidden;
		/* The fading layer's z-index stays inside the cover: it must never rise
		   above a control (the Now Playing play button) laid over the art. */
		isolation: isolate;
		background: var(--art-c);
		container-type: inline-size;
	}

	svg,
	img {
		width: 100%;
		height: 100%;
	}

	img {
		position: absolute;
		inset: 0;
		object-fit: cover;
		object-position: center;
		opacity: 0;
	}

	img.loaded,
	img.under {
		opacity: 1;
	}

	/* The cover that is fading in sits above the one it replaces. */
	img.front {
		z-index: 1;
	}

	.fallback-text {
		position: absolute;
		top: 54%;
		left: 56%;
		display: grid;
		place-items: center;
		width: 21%;
		aspect-ratio: 1;
		transform: translate(-50%, -50%);
		border-radius: 50%;
		color: var(--ink);
		font-size: clamp(0.62rem, 7cqi, 1.42rem);
		font-weight: 760;
		line-height: 1;
		letter-spacing: 0;
		text-align: center;
		text-transform: uppercase;
		text-shadow: var(--shadow-art-text);
		pointer-events: none;
	}

	.artwork.has-art .fallback-text {
		opacity: 0;
	}

	.field {
		fill: var(--art-c);
	}

	.band {
		fill: var(--art-b);
	}

	.disc {
		fill: var(--art-a);
	}

	.ring {
		fill: none;
		stroke: var(--art-c);
		stroke-width: 0.6;
		opacity: 0.5;
	}

	.cut {
		fill: var(--art-c);
	}

	@media (prefers-reduced-motion: no-preference) {
		img {
			transition: opacity var(--motion-route) var(--ease-soft);
		}

		.fallback-text {
			transition: opacity 240ms var(--ease-soft);
		}
	}
</style>
