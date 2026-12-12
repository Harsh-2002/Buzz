<script lang="ts">
	import Icon from './Icon.svelte';
	import { player } from '#lib/state/player.svelte.ts';

	let percent = $derived(Math.round(player.volume * 100));
	let muted = $derived(player.muted || player.volume === 0);
	let label = $derived(muted ? 'Unmute' : 'Mute');

	function setVolume(value: number): void {
		player.setVolume(value / 100);
	}
</script>

<div class="volume">
	<button
		class="icon-button"
		type="button"
		aria-label={muted ? 'Unmute' : 'Mute'}
		aria-pressed={muted}
		title={label}
		onclick={() => player.toggleMute()}
	>
		<Icon name={muted ? 'mute' : 'volume'} size={18} />
	</button>
	<input
		class="slider"
		type="range"
		min="0"
		max="100"
		step="1"
		value={percent}
		aria-label="Volume"
		aria-valuetext={`${percent} percent`}
		style={`--volume-progress:${percent}%`}
		oninput={(event) => setVolume(Number(event.currentTarget.value))}
	/>
</div>

<style>
	.volume {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	.slider {
		appearance: none;
		width: 72px;
		height: 24px;
		background: transparent;
	}

	/* iOS ignores HTMLMediaElement.volume; keep the mute button only. */
	@media (pointer: coarse) {
		.slider {
			display: none;
		}
	}

	@media (min-width: 1280px) {
		.slider {
			width: 88px;
		}
	}

	.slider::-webkit-slider-runnable-track {
		height: 3px;
		border-radius: 999px;
		background: linear-gradient(
			to right,
			var(--accent) var(--volume-progress),
			var(--line-strong) var(--volume-progress)
		);
	}

	.slider::-webkit-slider-thumb {
		appearance: none;
		width: 10px;
		height: 10px;
		margin-top: -3.5px;
		border-radius: 50%;
		background: var(--ink);
		opacity: 0;
	}

	.slider:focus-visible::-webkit-slider-thumb {
		opacity: 1;
	}

	@media (hover: hover) and (pointer: fine) {
		.slider:hover::-webkit-slider-thumb {
			opacity: 1;
		}
	}

	.slider::-moz-range-track {
		height: 3px;
		border-radius: 999px;
		background: var(--line-strong);
	}

	.slider::-moz-range-progress {
		height: 3px;
		border-radius: 999px;
		background: var(--accent);
	}

	.slider::-moz-range-thumb {
		width: 10px;
		height: 10px;
		border: 0;
		border-radius: 50%;
		background: var(--ink);
		opacity: 0;
	}

	.slider:focus-visible::-moz-range-thumb {
		opacity: 1;
	}

	@media (hover: hover) and (pointer: fine) {
		.slider:hover::-moz-range-thumb {
			opacity: 1;
		}
	}

	.slider:disabled {
		opacity: 0.55;
	}

	@media (prefers-reduced-motion: no-preference) {
		.slider::-webkit-slider-thumb,
		.slider::-moz-range-thumb {
			transition: opacity 120ms var(--ease-soft);
		}
	}
</style>
