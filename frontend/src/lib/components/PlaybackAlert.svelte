<script lang="ts">
	import { player } from '#lib/state/player.svelte.ts';

	interface Props {
		variant?: 'banner' | 'panel';
	}

	let { variant = 'banner' }: Props = $props();
	let titleId = $derived(`playback-alert-title-${variant}`);

	$effect(() => {
		if (variant !== 'banner' || typeof document === 'undefined') return;
		const open = Boolean(player.error);
		document.documentElement.classList.toggle('playback-alert-open', open);
		return () => document.documentElement.classList.remove('playback-alert-open');
	});
</script>

{#if player.error}
	<section
		class="playback-alert danger"
		class:panel={variant === 'panel'}
		role="alert"
		aria-labelledby={titleId}
	>
		<div class="body">
			<span class="mark" aria-hidden="true">
				<svg viewBox="0 0 20 20" fill="none">
					<path d="M10 6.2v4.9" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" />
					<circle cx="10" cy="14.1" r="1" fill="currentColor" />
					<path
						d="M8.5 3.7 2.4 14.2a1.8 1.8 0 0 0 1.6 2.7h12a1.8 1.8 0 0 0 1.6-2.7L11.5 3.7a1.8 1.8 0 0 0-3 0Z"
						stroke="currentColor"
						stroke-width="1.5"
						stroke-linejoin="round"
					/>
				</svg>
			</span>

			<div class="copy">
				<p class="title" id={titleId}>{player.errorTitle}</p>
				<p class="message">{player.error}</p>
				{#if player.errorDetail}
					<p class="detail">{player.errorDetail}</p>
				{/if}
			</div>
		</div>

		{#if player.canRetry}
			<button class="retry" type="button" onclick={() => void player.retry()}>
				Retry
			</button>
		{/if}
	</section>
{/if}

<style>
	/* The alert wraps instead of squeezing its text: at 100% the message and
	   Retry share a line (the 11.5rem basis fits every phone width), and at
	   large text the message takes the line and Retry drops below it. The
	   status dock's measured height, and so its reserve, follows. */
	.playback-alert {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-3);
		width: 100%;
		padding: var(--space-3);
		border: 1px solid var(--line-strong);
		border-radius: var(--radius-md);
		background: var(--surface-raised);
		box-shadow: var(--shadow-toast);
		pointer-events: auto;
		container: playback-alert / inline-size;
	}

	.playback-alert.danger {
		border-color: color-mix(in oklab, var(--danger) 52%, var(--line));
	}

	.mark {
		display: grid;
		place-items: center;
		flex: none;
		width: var(--space-6);
		height: var(--space-6);
		border-radius: 50%;
		background: var(--surface);
		color: var(--muted);
	}

	.danger .mark {
		color: var(--danger);
	}

	.mark svg {
		width: var(--icon-md);
		height: var(--icon-md);
	}

	.body {
		display: flex;
		align-items: inherit;
		gap: var(--space-3);
		flex: 1 1 11.5rem;
		min-width: 0;
	}

	.copy {
		display: grid;
		gap: var(--space-1);
		min-width: 0;
		flex: 1;
	}

	.title {
		font-size: 0.84rem;
		font-weight: 720;
		line-height: 1.25;
	}

	.message,
	.detail {
		font-size: var(--text-meta);
		line-height: 1.4;
		overflow-wrap: anywhere;
	}

	.message {
		color: var(--muted);
	}

	.detail {
		color: var(--faint);
	}

	.retry {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		flex: none;
		margin-inline-start: auto;
		min-height: var(--control);
		padding: 0 var(--space-4);
		border-radius: var(--radius-pill);
		background: var(--accent);
		color: var(--accent-ink);
		font-size: var(--text-meta);
		font-weight: 720;
	}

	@media (hover: hover) and (pointer: fine) {
		.retry:hover {
			background: var(--accent-hover);
		}
	}

	.retry:active {
		background: var(--accent-hover);
	}

	.playback-alert.panel {
		padding: var(--space-4);
		gap: var(--space-3);
	}

	.panel .mark {
		width: var(--space-6);
		height: var(--space-6);
	}

	.panel .title {
		font-size: 0.92rem;
	}

	@media (min-width: 600px) {
		.retry {
			padding-inline: var(--space-5);
		}
	}

	/* Large text on a phone (200% leaves the alert about 8rem wide): the
	   decorative mark gives its column to the message. Never at 100%, where the
	   narrowest alert is 18rem. */
	@container playback-alert (width < 16rem) {
		.mark {
			display: none;
		}
	}

	@media (width < 360px) {
		.playback-alert {
			align-items: flex-start;
		}

		.retry {
			align-self: center;
		}
	}
</style>
