<script lang="ts">
	import Icon from './Icon.svelte';
	import type { IconName } from './icons';

	interface Props {
		title: string;
		message: string;
		actionLabel?: string;
		actionHref?: string;
		onAction?: () => void;
		tone?: 'empty' | 'error' | 'info';
		/** Replaces the default album/refresh glyph. */
		icon?: IconName;
	}

	let {
		title,
		message,
		actionLabel,
		actionHref,
		onAction,
		tone = 'empty',
		icon
	}: Props = $props();
</script>

<div class="state empty-state" role={tone === 'error' ? 'alert' : 'status'}>
	<span class="mark" aria-hidden="true">
		<Icon name={icon ?? (tone === 'error' ? 'refresh' : 'album')} size={20} />
	</span>
	<div class="copy">
		<h2>{title}</h2>
		<p>{message}</p>
	</div>
	{#if actionLabel && actionHref}
		<a class="button button--secondary" href={actionHref}>{actionLabel}</a>
	{:else if actionLabel && onAction}
		<button class="button button--secondary" type="button" onclick={onAction}>{actionLabel}</button>
	{/if}
</div>

<style>
	/* The card itself is the shared .empty-state: icon, title, message, one
	   44 px action, with the same padding and radius on every screen. */
	.state {
		max-width: 40rem;
		background: var(--surface);
	}

	.mark {
		display: grid;
		place-items: center;
		width: var(--control);
		height: var(--control);
		border-radius: 50%;
		background: var(--bg);
		color: var(--accent);
	}

	.copy {
		display: grid;
		gap: var(--space-1);
	}

	h2 {
		color: var(--ink);
		font-size: var(--text-body);
		letter-spacing: -0.01em;
	}

	p {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.5;
	}
</style>
