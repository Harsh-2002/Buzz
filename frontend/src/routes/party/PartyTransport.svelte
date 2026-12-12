<script lang="ts">
	import Icon from '#lib/components/Icon.svelte';
	import { formatDuration } from '#lib/format.ts';

	/**
	 * The Jam transport, identical for members and guests: previous,
	 * play/pause, next, and an optional seek. No seat is "the" controller —
	 * whoever taps writes the shared room playback.
	 */
	interface Props {
		playing: boolean;
		canPlay: boolean;
		canPrevious: boolean;
		canNext: boolean;
		canWrite: boolean;
		busy?: boolean;
		duration: number;
		seekOpen: boolean;
		seekValue: number;
		seekAt: number | null;
		seekProgress: number;
		onPrevious: () => void;
		onToggle: () => void;
		onNext: () => void;
		onToggleSeek: () => void;
		onSeekInput: (value: number) => void;
		onSubmitSeek: (event: SubmitEvent) => void;
	}

	let {
		playing,
		canPlay,
		canPrevious,
		canNext,
		canWrite,
		busy = false,
		duration,
		seekOpen,
		seekValue,
		seekAt,
		seekProgress,
		onPrevious,
		onToggle,
		onNext,
		onToggleSeek,
		onSeekInput,
		onSubmitSeek
	}: Props = $props();
</script>

<div class="room-controls">
	<div class="transport">
		<button
			class="icon-button transport-step"
			type="button"
			aria-label="Previous track"
			disabled={!canPrevious || !canWrite}
			onclick={onPrevious}
		>
			<Icon name="previous" size={19} />
		</button>
		<button
			class="icon-button room-play"
			type="button"
			aria-label={playing ? 'Pause party' : 'Play party'}
			disabled={!canPlay || !canWrite}
			aria-busy={busy}
			onclick={onToggle}
		>
			<Icon name={playing ? 'pause' : 'play'} size={19} filled />
		</button>
		<button
			class="icon-button transport-step"
			type="button"
			aria-label="Next track"
			disabled={!canNext || !canWrite}
			onclick={onNext}
		>
			<Icon name="next" size={19} />
		</button>
	</div>
	{#if canPlay && duration > 0}
		<button
			class="text-action seek-toggle"
			type="button"
			aria-expanded={seekOpen}
			aria-controls="party-seek"
			aria-label={seekOpen ? 'Hide seek' : 'Show seek'}
			onclick={onToggleSeek}
		>
			Seek
		</button>
	{/if}
	{#if seekOpen && canPlay && duration > 0}
		<form id="party-seek" class="seek" onsubmit={onSubmitSeek}>
			<div class="seek-head">
				<span class="hint">Seek to {formatDuration(seekValue)}</span>
				<button
					class="button seek-go"
					class:button--secondary={seekAt !== null}
					class:button--quiet={seekAt === null}
					type="submit"
					disabled={seekAt === null || !canWrite}
				>
					Seek
				</button>
			</div>
			<input
				type="range"
				min="0"
				max={duration}
				step="1000"
				value={seekValue}
				disabled={!canWrite}
				aria-label="Seek position"
				aria-valuetext={formatDuration(seekValue)}
				style={`--seek-progress:${seekProgress}%`}
				oninput={(event) => onSeekInput(event.currentTarget.valueAsNumber)}
			/>
		</form>
	{/if}
</div>

<style>
	.room-controls {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-3) var(--space-4);
		padding-top: var(--space-4);
		border-top: 1px solid var(--line);
	}

	.seek-toggle {
		margin-inline-start: auto;
	}

	.transport {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	.transport-step {
		border: 1px solid var(--line);
		background: color-mix(in oklab, var(--surface) 55%, transparent);
	}

	.room-play {
		width: 48px;
		height: 48px;
		background: var(--accent);
		color: var(--accent-ink);
	}

	@media (hover: hover) and (pointer: fine) {
		.room-play:hover:not(:disabled) {
			background: var(--accent-hover);
		}
	}

	.room-play:active:not(:disabled) {
		background: var(--accent-hover);
		color: var(--accent-ink);
	}

	/* The seek bar gets its own row so it is never squeezed beside the
	   transport buttons. */
	.seek {
		display: grid;
		gap: var(--space-1);
		flex: 1 1 100%;
		min-width: 0;
	}

	.seek-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
	}

	.seek-go {
		padding-inline: var(--space-4);
	}

	.hint {
		color: var(--faint);
		font-size: var(--text-meta);
		line-height: 1.45;
	}

	.text-action {
		min-height: var(--control);
		padding: 0 var(--space-2);
		color: var(--muted);
		font-size: 0.92rem;
		font-weight: 620;
		text-align: start;
	}

	@media (hover: hover) and (pointer: fine) {
		.text-action:hover:not(:disabled) {
			color: var(--ink);
			text-decoration: underline;
			text-underline-offset: 0.2em;
		}
	}

	.text-action:active:not(:disabled) {
		color: var(--ink);
	}

	.text-action:disabled {
		opacity: 0.55;
	}

	input[type='range'] {
		appearance: none;
		width: 100%;
		height: var(--control);
		margin: 0;
		background: transparent;
	}

	input[type='range']::-webkit-slider-runnable-track {
		height: 4px;
		border-radius: var(--radius-pill);
		background: linear-gradient(
			to right,
			var(--accent) var(--seek-progress, 0%),
			var(--line-strong) var(--seek-progress, 0%)
		);
	}

	input[type='range']::-webkit-slider-thumb {
		appearance: none;
		width: 18px;
		height: 18px;
		margin-top: -7px;
		border-radius: 50%;
		background: var(--ink);
	}

	input[type='range']::-moz-range-track {
		height: 4px;
		border-radius: var(--radius-pill);
		background: var(--line-strong);
	}

	input[type='range']::-moz-range-progress {
		height: 4px;
		border-radius: var(--radius-pill);
		background: var(--accent);
	}

	input[type='range']::-moz-range-thumb {
		width: 18px;
		height: 18px;
		border: 0;
		border-radius: 50%;
		background: var(--ink);
	}

	input[type='range']:disabled {
		opacity: 0.5;
	}
</style>
