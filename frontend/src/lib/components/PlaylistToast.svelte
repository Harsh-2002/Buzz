<script lang="ts">
	import { playlists } from '#lib/state/playlists.svelte.ts';
	import Icon from './Icon.svelte';

	let notice = $derived(playlists.notice);
</script>

{#if notice}
	<div class="toast" role="status" aria-live="polite">
		<span class="copy">{notice.message}</span>
		{#if notice.actionLabel && notice.href}
			<a class="action" href={notice.href} onclick={() => playlists.dismissNotice()}>
				{notice.actionLabel}
			</a>
		{/if}
		<button
			class="close"
			type="button"
			aria-label="Dismiss notification"
			onclick={() => playlists.dismissNotice()}
		>
			<Icon name="close" size={16} />
		</button>
	</div>
{/if}

<style>
	.toast {
		position: fixed;
		z-index: var(--layer-toast);
		left: max(var(--space-3), var(--safe-left));
		right: max(var(--space-3), var(--safe-right));
		bottom: calc(
			var(--mini-player) + var(--tabs) + var(--safe-bottom) + var(--space-3) +
				var(--transport-alert-reserve, 0px) + var(--party-chip-reserve, 0px)
		);
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		width: min(
			30rem,
			calc(100vw - max(var(--space-3), var(--safe-left)) - max(var(--space-3), var(--safe-right)))
		);
		min-height: 48px;
		margin-inline: auto;
		padding: var(--space-1) var(--space-1) var(--space-1) var(--space-4);
		border: 1px solid var(--line-strong);
		border-radius: var(--radius-md);
		background: var(--surface-raised);
		color: var(--ink);
		box-shadow: var(--shadow-toast);
	}

	/* With large text the message takes a line of its own and the action and
	   close wrap below it, instead of squeezing the text into a sliver. */
	.copy {
		flex: 1 1 10rem;
		min-width: 0;
		font-size: 0.84rem;
		font-weight: 550;
		line-height: 1.4;
		overflow-wrap: anywhere;
	}

	.action {
		flex: none;
		display: inline-flex;
		align-items: center;
		min-height: var(--control);
		padding: 0 var(--space-2);
		border-radius: var(--radius-sm);
		color: var(--accent);
		font-size: 0.8rem;
		font-weight: 650;
		text-decoration: none;
	}

	.close {
		display: grid;
		place-items: center;
		flex: none;
		width: var(--control);
		height: var(--control);
		border-radius: 50%;
		color: var(--muted);
	}

	@media (hover: hover) and (pointer: fine) {
		.action:hover,
		.close:hover {
			background: var(--surface-hover);
			color: var(--ink);
		}
	}

	.action:active,
	.close:active {
		background: var(--surface-hover);
	}

	@media (min-width: 600px) {
		.toast {
			bottom: calc(
				var(--player-height) + var(--space-3) + var(--transport-alert-reserve, 0px) +
					var(--party-chip-reserve, 0px)
			);
			left: calc(var(--rail) + var(--safe-left) + var(--space-3));
			right: max(var(--space-3), var(--safe-right));
		}
	}

	@media (min-width: 1024px) {
		.toast {
			left: calc(var(--sidebar) + var(--safe-left) + var(--space-3));
		}

		:global(html.sidebar-collapsed) .toast {
			left: calc(var(--rail) + var(--safe-left) + var(--space-3));
		}
	}
</style>
