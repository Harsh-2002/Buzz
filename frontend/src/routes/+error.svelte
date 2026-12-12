<script lang="ts">
	import { page } from '$app/state';
	import Icon from '#lib/components/Icon.svelte';
	import { network } from '#lib/state/network.svelte.ts';

	// A page that fails to open (a lost connection, a version that replaced the
	// page's files) shows this inside the app, so the player and the tab bar stay
	// and playback is never interrupted. Reload also picks up a newer version.
	let notFound = $derived(page.status === 404);
	let offline = $derived(!network.online);
	let title = $derived(
		notFound ? 'Page not found' : offline ? 'You’re offline' : 'Something went wrong'
	);
	let message = $derived(
		notFound
			? 'This page doesn’t exist or has moved.'
			: offline
				? 'This page isn’t saved on this device. Your music keeps playing.'
				: 'This page couldn’t open. Your music keeps playing.'
	);
</script>

<svelte:head>
	<title>{title} · Buzz</title>
</svelte:head>

<section class="error-card" role={notFound ? 'status' : 'alert'} data-error-page={page.status}>
	<span class="mark" aria-hidden="true">
		<Icon name={notFound ? 'search' : 'refresh'} size={22} />
	</span>
	<div class="copy">
		<h1>{title}</h1>
		<p>{message}</p>
	</div>
	<div class="actions">
		{#if !notFound}
			<button class="button button--primary" type="button" onclick={() => window.location.reload()}>
				Reload
			</button>
		{/if}
		<a class="button button--secondary" href="/">Go to Home</a>
	</div>
</section>

<style>
	.error-card {
		display: grid;
		justify-items: center;
		align-content: start;
		gap: var(--space-4);
		max-width: 24rem;
		margin: clamp(var(--space-6), 14vh, 7rem) auto 0;
		text-align: center;
	}

	.mark {
		display: grid;
		place-items: center;
		width: calc(var(--control) + var(--space-2));
		height: calc(var(--control) + var(--space-2));
		border-radius: 50%;
		background: var(--surface);
		color: var(--accent);
	}

	.copy {
		display: grid;
		gap: var(--space-2);
	}

	h1 {
		font-size: var(--text-h2);
		line-height: 1.2;
	}

	p {
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.5;
	}

	.actions {
		display: flex;
		flex-wrap: wrap;
		justify-content: center;
		gap: var(--space-2);
	}
</style>
