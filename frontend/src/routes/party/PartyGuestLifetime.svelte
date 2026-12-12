<script lang="ts">
	import { guestLifetimeLabel, guestLifetimeOptions, type PartyCapabilities } from '#lib/state/party.ts';

	/** How long a guest link keeps admitting new people. Radios, so a keyboard
	 * or screen reader gets a real group; the pills are the visible state. */
	interface Props {
		value: number;
		caps: PartyCapabilities;
		name: string;
		legend?: string;
		disabled?: boolean;
	}

	let { value = $bindable(), caps, name, legend = 'Link lasts', disabled = false }: Props = $props();
	let options = $derived(guestLifetimeOptions(caps));
</script>

<fieldset class="lifetime" {disabled}>
	<legend>{legend}</legend>
	<div class="options">
		{#each options as minutes (minutes)}
			<label class="option">
				<input
					class="sr-only"
					type="radio"
					{name}
					value={minutes}
					checked={value === minutes}
					onchange={() => (value = minutes)}
				/>
				<span>{guestLifetimeLabel(minutes)}</span>
			</label>
		{/each}
	</div>
</fieldset>

<style>
	.lifetime {
		display: grid;
		gap: var(--space-2);
		min-width: 0;
		margin: 0;
		padding: 0;
		border: 0;
	}

	legend {
		float: left;
		width: 100%;
		padding: 0;
		color: var(--muted);
		font-size: 0.82rem;
		font-weight: 600;
	}

	legend + .options {
		clear: both;
	}

	.options {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
		margin-top: var(--space-2);
	}

	.option span {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		min-height: var(--control);
		padding: 0 var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-pill);
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 620;
		font-variant-numeric: tabular-nums;
		line-height: 1.2;
		white-space: nowrap;
		cursor: pointer;
	}

	@media (hover: hover) and (pointer: fine) {
		.option:hover span {
			border-color: var(--line-strong);
			color: var(--ink);
		}
	}

	.option:active span {
		border-color: var(--line-strong);
		color: var(--ink);
	}

	.option input:checked + span {
		border-color: color-mix(in oklab, var(--accent) 55%, var(--line));
		background: color-mix(in oklab, var(--accent) 10%, transparent);
		color: var(--accent);
	}

	.option input:focus-visible + span {
		outline: 2px solid var(--accent);
		outline-offset: 2px;
	}

	fieldset:disabled .option span {
		opacity: 0.55;
		cursor: not-allowed;
	}
</style>
