<script lang="ts">
	/**
	 * The one on/off control. It is a labelled button (role="switch") with a
	 * 44 px hit area; the track is 48 x 28 so the state reads at a glance.
	 * Name it with `label` or `labelledby`, or point a <label for={id}> at it.
	 */
	interface Props {
		checked: boolean;
		onchange: (next: boolean) => void;
		id?: string;
		label?: string;
		labelledby?: string;
		describedby?: string;
		disabled?: boolean;
	}

	let { checked, onchange, id, label, labelledby, describedby, disabled = false }: Props = $props();
</script>

<button
	{id}
	class="switch"
	type="button"
	role="switch"
	aria-checked={checked}
	aria-label={label}
	aria-labelledby={labelledby}
	aria-describedby={describedby}
	{disabled}
	onclick={() => onchange(!checked)}
>
	<span class="track"><span class="thumb"></span></span>
</button>

<style>
	.switch {
		display: grid;
		flex: none;
		place-items: center;
		min-width: var(--control);
		min-height: var(--control);
	}

	.track {
		display: flex;
		align-items: center;
		width: 48px;
		height: 28px;
		padding: 3px;
		border: 1px solid var(--line-strong);
		border-radius: var(--radius-pill);
		background: var(--surface);
	}

	.thumb {
		width: 20px;
		height: 20px;
		border-radius: 50%;
		background: var(--faint);
	}

	.switch[aria-checked='true'] .track {
		border-color: var(--accent);
		background: color-mix(in oklab, var(--accent) 24%, var(--surface));
	}

	.switch[aria-checked='true'] .thumb {
		background: var(--accent);
		transform: translateX(20px);
	}

	.switch:disabled {
		opacity: 0.55;
	}

	@media (forced-colors: active) {
		.switch[aria-checked='true'] .track {
			background: Highlight;
		}

		.switch[aria-checked='true'] .thumb {
			background: HighlightText;
		}
	}

	@media (prefers-reduced-motion: no-preference) {
		.thumb {
			transition:
				transform var(--motion-feedback) var(--ease-out),
				background-color var(--motion-feedback) var(--ease-soft);
		}
	}
</style>
