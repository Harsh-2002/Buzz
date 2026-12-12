<script lang="ts">
	import { page } from '$app/state';
	import { profile } from '#lib/state/profile.svelte.ts';
	import { nameInitial } from '#lib/state/profile-name.ts';
	import Icon from './Icon.svelte';

	// The profile name when the account has one, else the Jellyfin sign-in name.
	// It stays as the visible row text; the row's accessible name and tooltip
	// name the destination, Settings, which is also what the collapsed rail's
	// avatar-only control announces.
	let name = $derived(profile.shownName);
	let initial = $derived(nameInitial(name));
	let current = $derived(
		page.url.pathname === '/settings' || page.url.pathname.startsWith('/settings/')
	);
</script>

<a
	class="account"
	href="/settings#account"
	aria-label="Settings"
	aria-current={current ? 'page' : undefined}
	title="Settings"
>
	<span class="avatar" aria-hidden="true">{initial}</span>
	<span class="name">{name}</span>
	<Icon name="settings" size={16} class="gear" />
</a>

<style>
	.account {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		width: 100%;
		min-height: var(--control);
		padding: var(--space-1) var(--space-3);
		border-radius: var(--radius-md);
		color: var(--ink);
		text-decoration: none;
	}

	.avatar {
		display: grid;
		place-items: center;
		flex: none;
		width: 28px;
		height: 28px;
		border-radius: 50%;
		background: var(--wash);
		color: var(--ink);
		font-size: 0.75rem;
		font-weight: 700;
		line-height: 1;
	}

	/* An email-style name is one token: one line with an ellipsis reads
	   cleaner than a break in the middle of it. The full name stays in the
	   text node (and in Settings, as the account heading). */
	.name {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		font-size: var(--text-meta);
		font-weight: 600;
		line-height: 1.25;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.account :global(.gear) {
		flex: none;
		color: var(--muted);
	}

	@media (hover: hover) and (pointer: fine) {
		.account:hover {
			background: var(--wash);
		}
	}

	.account:active {
		background: var(--wash);
	}

	.account:focus-visible {
		outline-offset: 0;
	}

	/* On Settings the row takes the same quiet accent tint as a selected nav
	   row: a fill only, no edge bar, and the ink text stays ink. */
	.account[aria-current='page'] {
		background: color-mix(in oklab, var(--accent) 9%, transparent);
	}

	@media (hover: hover) and (pointer: fine) {
		.account[aria-current='page']:hover {
			background: color-mix(in oklab, var(--accent) 13%, transparent);
		}
	}

	.account[aria-current='page']:active {
		background: color-mix(in oklab, var(--accent) 13%, transparent);
	}
</style>
