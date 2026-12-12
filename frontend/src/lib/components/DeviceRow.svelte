<script lang="ts">
	import type { Snippet } from 'svelte';
	import Icon from './Icon.svelte';
	import type { IconName } from './icons.ts';
	import { deviceStateTag, deviceSubline } from '#lib/devices/state.ts';
	import type { DevicePlayback, DeviceRow } from '#lib/devices/api.ts';

	interface Props {
		device: DeviceRow;
		/** 'current' is the large playing-device card; 'row' is a list row. */
		variant?: 'current' | 'row';
		playback?: DevicePlayback | null;
		/** Current-variant track lines. */
		trackTitle?: string | null;
		trackSubtitle?: string | null;
		/** State tag override (e.g. Tap to play here); computed when omitted. */
		stateTag?: string;
		/**
		 * This device's local audible state. When supplied (this device is the
		 * active player), tag and sub-line read it instead of the server
		 * playback record, so the row can never contradict the player bar.
		 */
		localState?: { playing: boolean; blocked: boolean } | null;
		pending?: boolean;
		disabled?: boolean;
		ariaDisabled?: boolean;
		onclick?: () => void;
		/** Extra copy under the sub-line. */
		children?: Snippet;
		/** Trailing actions (Settings buttons). */
		actions?: Snippet;
	}

	let {
		device,
		variant = 'row',
		playback = null,
		trackTitle = null,
		trackSubtitle = null,
		stateTag,
		localState = null,
		pending = false,
		disabled = false,
		ariaDisabled = false,
		onclick,
		children,
		actions
	}: Props = $props();

	function kindIcon(d: DeviceRow): IconName {
		if (d.kind === 'phone') return 'phone';
		if (d.kind === 'tablet') return 'tablet';
		if (d.kind === 'computer') return 'computer';
		return 'devices';
	}

	/**
	 * The state tag belongs to the current-device card only. In list rows the
	 * muted line already says everything ('This device', 'Playing · 0:42 of
	 * 3:10', 'Last seen 2 min ago'), so a second label would repeat it.
	 */
	let tag = $derived.by(() => {
		if (stateTag) return stateTag;
		return deviceStateTag(device, playback, localState);
	});

	let subline = $derived(
		pending
			? 'Playing there…'
			: deviceSubline(device, { playback, isControllerForActive: false, localState })
	);
	let interactive = $derived(Boolean(onclick) && variant === 'row');
	let away = $derived(!device.online);
</script>

{#if interactive}
	<button
		class="device-row sheet-focusable"
		class:active={device.isActivePlayer}
		class:away
		type="button"
		data-device-id={device.id}
		aria-current={device.isActivePlayer ? 'true' : undefined}
		aria-disabled={ariaDisabled ? 'true' : undefined}
		{disabled}
		onclick={onclick}
	>
		<span class="device-icon" aria-hidden="true"><Icon name={kindIcon(device)} size={20} /></span>
		<span class="device-copy">
			<span class="device-name"><bdi>{device.name}</bdi></span>
			<span class="device-sub">{subline}</span>
			{#if children}{@render children()}{/if}
		</span>
		{#if actions}<span class="device-actions">{@render actions()}</span>{/if}
	</button>
{:else}
	<div
		class="device-row"
		class:current={variant === 'current'}
		class:away
		data-device-id={device.id}
		aria-current={device.isActivePlayer ? 'true' : undefined}
	>
		<span class="device-icon" aria-hidden="true">
			<Icon name={kindIcon(device)} size={variant === 'current' ? 24 : 20} />
		</span>
		<span class="device-copy">
			<span class="device-name"><bdi>{device.name}</bdi></span>
			{#if variant === 'current' && (trackTitle || trackSubtitle)}
				{#if trackTitle}
					<span class="device-track" title={trackTitle}>{trackTitle}</span>
				{/if}
				{#if trackSubtitle}
					<span class="device-sub" title={trackSubtitle}>{trackSubtitle}</span>
				{/if}
			{:else}
				<span class="device-sub">{subline}</span>
			{/if}
			{#if children}{@render children()}{/if}
		</span>
		{#if variant === 'current' && tag}
			<span class="device-state">
				{#if device.isActivePlayer}<Icon name="check" size={16} />{/if}
				<span>{tag}</span>
			</span>
		{/if}
		{#if actions}<span class="device-actions">{@render actions()}</span>{/if}
	</div>
{/if}

<style>
	/*
	 * One anatomy for every device surface: a 24px icon column aligned to the
	 * name's first line, the copy, and the actions on the trailing edge. The
	 * content edge is the host card's text edge; interactive rows extend their
	 * hover fill past it (negative inline margin) so nothing looks indented.
	 */
	.device-row {
		display: grid;
		grid-template-columns: 1.5rem minmax(0, 1fr) auto;
		align-items: start;
		column-gap: var(--space-3);
		row-gap: var(--space-2);
		width: 100%;
		min-height: var(--control);
		padding: var(--space-2) 0;
		border: 0;
		background: transparent;
		color: var(--ink);
		text-align: left;
	}

	button.device-row {
		width: calc(100% + 2 * var(--space-2));
		margin-inline: calc(-1 * var(--space-2));
		padding: var(--space-2);
		border-radius: var(--radius-md);
		cursor: pointer;
	}

	.device-row.away {
		color: var(--faint);
	}

	.device-row.active {
		background: var(--wash);
	}

	button.device-row:focus-visible {
		outline: 2px solid var(--accent);
		outline-offset: -2px;
	}

	@media (hover: hover) and (pointer: fine) {
		button.device-row:not([aria-disabled='true']):hover:not(:disabled) {
			background: var(--surface-hover);
		}
	}

	button.device-row:active:not([aria-disabled='true']):not(:disabled) {
		background: var(--surface-hover);
	}

	/* The current-device card: the same row, larger and quieter. */
	.device-row.current {
		min-height: calc(var(--row) + var(--space-2));
		padding: var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}

	/* Quieter than a heading, so a full device name ('Chrome on Windows')
	   fits next to the state tag on a phone. */
	.device-row.current .device-name {
		font-size: var(--text-body);
		font-weight: 650;
	}

	/* The icon is centred on the name's first line, so a one- or two-line
	   copy block never leaves it floating. */
	.device-icon {
		display: grid;
		place-items: center start;
		align-self: start;
		width: 1.5rem;
		height: calc(var(--text-body) * 1.3);
		color: var(--muted);
	}

	.device-row.current .device-icon {
		color: var(--accent);
	}

	.device-copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
	}

	.device-name {
		min-width: 0;
		overflow: hidden;
		font-size: var(--text-body);
		font-weight: 650;
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.device-name :global(bdi) {
		display: block;
		max-width: 100%;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.device-track {
		min-width: 0;
		overflow: hidden;
		font-size: var(--text-body);
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.device-sub {
		min-width: 0;
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.3;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.device-row.away .device-sub {
		color: var(--faint);
	}

	.device-state {
		display: inline-flex;
		align-items: center;
		align-self: start;
		gap: var(--space-1);
		height: calc(var(--text-body) * 1.3);
		color: var(--accent);
		font-size: var(--text-meta);
		font-weight: 650;
		white-space: nowrap;
	}

	.device-actions {
		grid-column: 3;
		grid-row: 1;
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		align-self: center;
		justify-content: flex-end;
		gap: var(--space-1);
	}

	@media (width < 600px) {
		.device-actions {
			grid-column: 2 / -1;
			grid-row: auto;
			justify-content: flex-start;
			align-self: start;
			/* The quiet buttons carry their own inline padding (space-4); pull the
			   first label onto the name's left edge. */
			margin-inline-start: calc(-1 * var(--space-4));
		}
	}
</style>
