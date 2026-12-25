<script lang="ts">
	import { page } from '$app/state';
	import { radio } from '#lib/radio/index.ts';
	import { partyLink } from '#lib/state/party.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import { network } from '#lib/state/network.svelte.ts';
	import { session } from '#lib/state/session.svelte.ts';

	let chip = $state<HTMLAnchorElement | null>(null);
	let room = $derived(partySession.room);
	let online = $derived(network.online && !session.offline);
	let onPartyRoute = $derived(page.url.pathname === '/party');
	let show = $derived(Boolean(room && session.signedIn && !onPartyRoute));
	let radioParty = $derived(room?.source === 'radio');
	let audioActive = $derived(
		radioParty
			? partySession.radioListening && radio.player.playing
			: partySession.listening && partySession.audioState === 'playing'
	);
	let audioLabel = $derived.by(() => {
		if (!online) return 'Offline';
		if (radioParty) {
			if (!partySession.radioListening) return 'Tap to listen';
			return radio.player.playing ? 'Listening' : 'Paused';
		}
		if (!partySession.leased) return '';
		const playing = partySession.audioState === 'playing' || partySession.audioState === 'loading';
		if (playing && partySession.listening) return 'Listening';
		return 'Paused';
	});
	let href = $derived(room ? partyLink(window.location.origin, room.id).href : '/party');
	let label = $derived(room ? `In a party ${room.name}. Open Party.` : 'Open Party.');
	let meta = $derived(audioLabel ? `In a party · ${audioLabel}` : 'In a party');

	$effect(() => {
		partySession.syncEnvironment(online, session.signedIn, session.accountKey);
	});

	$effect(() => {
		const root = document.documentElement;
		if (!show || !chip) {
			root.style.removeProperty('--party-chip-reserve');
			return;
		}
		const update = () => {
			root.style.setProperty('--party-chip-reserve', `${Math.ceil(chip!.offsetHeight + 12)}px`);
		};
		update();
		const observer = new ResizeObserver(update);
		observer.observe(chip);
		return () => {
			observer.disconnect();
			root.style.removeProperty('--party-chip-reserve');
		};
	});
</script>

{#if show && room}
	<a
		class="party-chip"
		{href}
		aria-label={label}
		bind:this={chip}
	>
		<span
			class="bars"
			class:playing={audioActive}
			aria-hidden="true"
		>
			<i></i><i></i><i></i>
		</span>
		<span class="copy">
			<span class="eyebrow">{meta}</span>
			<span class="name">{room.name}</span>
		</span>
		<svg class="chevron" width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
			<path d="M9.5 5.5 16 12l-6.5 6.5" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" />
		</svg>
	</a>
{/if}

<style>
	.party-chip {
		position: fixed;
		z-index: var(--layer-party-chip);
		left: max(var(--space-3), var(--safe-left));
		right: max(var(--space-3), var(--safe-right));
		bottom: calc(var(--mini-player) + var(--tabs) + var(--safe-bottom) + var(--space-2));
		display: flex;
		align-items: center;
		gap: var(--space-2);
		width: min(
			26rem,
			calc(100vw - max(var(--space-3), var(--safe-left)) - max(var(--space-3), var(--safe-right)))
		);
		max-width: 100%;
		min-height: 48px;
		margin-inline: auto;
		padding: var(--space-1) var(--space-2) var(--space-1) var(--space-3);
		border: 1px solid var(--line-strong);
		border-radius: var(--radius-md);
		background: var(--surface-raised);
		box-shadow: var(--shadow-1);
		color: var(--ink);
		text-decoration: none;
	}

	@media (hover: hover) and (pointer: fine) {
		.party-chip:hover {
			background: var(--surface-hover);
		}
	}

	.party-chip:active {
		background: var(--surface-hover);
	}

	.copy {
		display: grid;
		gap: var(--space-1);
		flex: 1;
		min-width: 0;
	}

	.eyebrow {
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-caption);
		font-weight: 700;
		letter-spacing: 0.07em;
		line-height: 1.1;
		text-overflow: ellipsis;
		text-transform: uppercase;
		white-space: nowrap;
	}

	.name {
		overflow: hidden;
		font-size: 0.88rem;
		font-weight: 660;
		line-height: 1.25;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.chevron {
		flex: none;
		color: var(--muted);
	}

	.bars {
		display: flex;
		align-items: flex-end;
		justify-content: center;
		gap: 2px;
		flex: none;
		width: 18px;
		height: 18px;
		padding-bottom: 2px;
		color: var(--accent);
	}

	.bars i {
		display: block;
		width: 3px;
		height: 5px;
		border-radius: 999px;
		background: currentColor;
		opacity: 0.55;
		transform-origin: center bottom;
	}

	.bars i:nth-child(2) {
		height: 8px;
	}

	.bars i:nth-child(3) {
		height: 4px;
	}

	.bars.playing i {
		opacity: 1;
	}

	@media (prefers-reduced-motion: no-preference) {
		.party-chip {
			transition:
				background-color var(--motion-feedback) var(--ease-soft),
				border-color var(--motion-feedback) var(--ease-soft),
				scale 120ms var(--ease-out);
		}

		.party-chip:active {
			scale: 0.97;
			transition: scale 90ms var(--ease-out);
		}

		.bars.playing i {
			animation: chip-level 1.05s var(--ease-soft) infinite alternate;
		}

		.bars.playing i:nth-child(2) {
			animation-delay: -0.35s;
		}

		.bars.playing i:nth-child(3) {
			animation-delay: -0.7s;
		}

		@keyframes chip-level {
			from {
				transform: scaleY(0.55);
			}
			to {
				transform: scaleY(1.7);
			}
		}
	}

	@media (min-width: 600px) {
		.party-chip {
			left: calc(var(--rail) + var(--safe-left) + var(--space-3));
			right: var(--safe-right);
			bottom: calc(var(--player-height) + var(--space-3));
			width: min(
				22rem,
				calc(
					100vw - var(--rail) - var(--safe-left) - max(var(--space-3), var(--safe-right))
				)
			);
			margin-inline: 0;
		}
	}

	@media (min-width: 1024px) {
		.party-chip {
			left: calc(var(--safe-left) + var(--space-2));
			width: calc(var(--sidebar) - var(--space-4));
			padding-inline: var(--space-2);
		}

		.bars {
			width: 14px;
		}

		.chevron {
			display: none;
		}

		/* Collapsed rail: a 44 px icon chip, mirroring the toast and alert. */
		:global(html.sidebar-collapsed) .party-chip {
			justify-content: center;
			left: calc(var(--safe-left) + var(--space-2));
			width: calc(var(--rail) - var(--space-4));
			min-height: var(--control);
			padding-inline: 0;
		}

		:global(html.sidebar-collapsed) .copy {
			display: none;
		}
	}
</style>
