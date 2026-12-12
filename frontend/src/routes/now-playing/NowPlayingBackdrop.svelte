<script lang="ts">
	import { onMount } from 'svelte';
	import { resolveArt } from '#lib/art/cache.ts';
	import { theme } from '#lib/state/theme.svelte.ts';
	import { coverTint, sampleCover } from './cover-palette.ts';

	let { src, accountKey }: { src?: string | null; accountKey: string | null } = $props();
	let sample = $state<Awaited<ReturnType<typeof sampleCover>>>(null);
	let phone = $state(false);
	let dark = $derived(theme.resolved === 'dark');
	let tone = $derived(
		sample ? coverTint(sample, theme.canvasColor, dark, dark ? 0.75 : 0.26) : theme.canvasColor
	);
	let edge = $derived(
		phone && sample ? coverTint(sample, theme.canvasColor, dark, dark ? 0.55 : 0.17) : null
	);

	onMount(() => {
		// The phone layout: narrow, or a landscape phone (short and wide).
		const query = window.matchMedia(
			'(width < 600px), (orientation: landscape) and (width >= 600px) and (height <= 500px)'
		);
		const update = () => (phone = query.matches);
		update();
		query.addEventListener('change', update);
		return () => {
			query.removeEventListener('change', update);
			theme.setPlayerChromeColor(null);
		};
	});

	$effect(() => {
		theme.setPlayerChromeColor(edge);
	});

	$effect(() => {
		const source = src;
		const account = accountKey;
		if (!source || !account) {
			sample = null;
			return;
		}

		let active = true;
		let timer: ReturnType<typeof setTimeout> | null = null;
		let tries = 0;
		// The cover renderer uses the same account-scoped blob; sampling adds no
		// fetch. A failed resolve or decode used to be final for the song, so the
		// blend stayed off until another song played: try again a few times.
		const attempt = async (): Promise<void> => {
			const url = await resolveArt(source, account);
			if (!active) return;
			const color = url ? await sampleCover(url) : null;
			// Source changes and route teardown can happen during image decode.
			if (!active || src !== source || accountKey !== account) return;
			if (color) {
				sample = color;
				return;
			}
			if (tries < 4) {
				timer = setTimeout(() => void attempt(), [800, 2000, 5000, 12000][tries++] ?? 12000);
			} else {
				sample = null;
			}
		};
		void attempt();
		return () => {
			active = false;
			if (timer) clearTimeout(timer);
		};
	});
</script>

<div class="art-ambient" aria-hidden="true" style:--music-cover-tone={tone}></div>

<style>
	@property --music-cover-tone {
		syntax: '<color>';
		inherits: false;
		initial-value: transparent;
	}

	.art-ambient {
		position: fixed;
		inset: 0;
		z-index: -1;
		pointer-events: none;
		transition-property: none;
		/* Safari uses one tint for both bars, so both ends must meet it. */
		--canvas-edge: var(--now-playing-edge, var(--bg));
		background: linear-gradient(
			to bottom,
			var(--canvas-edge) 0%,
			var(--music-cover-tone) 30%,
			color-mix(in srgb, var(--music-cover-tone) 25%, var(--canvas-edge)) 70%,
			var(--canvas-edge) 100%
		);
	}

	@media (min-width: 600px) {
		.art-ambient {
			/* Fill the content area above the fixed player. */
			left: calc(var(--rail) + var(--safe-left));
			bottom: var(--player-height);
		}
	}

	@media (min-width: 1024px) {
		.art-ambient {
			left: calc(var(--sidebar) + var(--safe-left));
		}

		:global(html.sidebar-collapsed) .art-ambient {
			left: calc(var(--rail) + var(--safe-left));
		}
	}

	@media (prefers-reduced-motion: no-preference) {
		.art-ambient {
			transition: --music-cover-tone 550ms var(--ease-soft);
		}
	}
</style>
