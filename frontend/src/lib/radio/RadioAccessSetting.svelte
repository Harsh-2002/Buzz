<script lang="ts">
	import { request } from '#lib/api/client.ts';
	import Switch from '#lib/components/Switch.svelte';
	import { session } from '#lib/state/session.svelte.ts';
	import { stationAvailability } from '#lib/state/station-availability.svelte.ts';

	let access = $state<{ accountKey: string; public: boolean } | null>(null);
	let saving = $state(false);
	let error = $state('');
	let current = $derived(access?.accountKey === session.accountKey ? access : null);

	$effect(() => {
		const accountKey = session.accountKey;
		if (!stationAvailability.enabled || !accountKey || !session.canMutate) return;
		const controller = new AbortController();
		void request<{ public: boolean }>('/radio/settings', { signal: controller.signal })
			.then((settings) => {
				if (!controller.signal.aborted) access = { accountKey, public: settings.public };
			})
			.catch(() => {
				if (!controller.signal.aborted) access = null;
			});
		return () => controller.abort();
	});

	async function save(publicAccess: boolean): Promise<void> {
		const accountKey = session.accountKey;
		if (!accountKey || !session.canMutate || saving) return;
		saving = true;
		error = '';
		try {
			const settings = await request<{ public: boolean }>('/radio/settings', {
				method: 'PUT', body: { public: publicAccess }, csrf: session.csrf
			});
			if (accountKey !== session.accountKey) return;
			access = { accountKey, public: settings.public };
			stationAvailability.public = settings.public;
		} catch {
			if (accountKey === session.accountKey) error = 'Couldn’t save Radio access. Try again.';
		} finally {
			saving = false;
		}
	}
</script>

{#if current}
	<div class="radio-access">
		<div class="switch-row">
			<label for="radio-public-switch" id="radio-public-label">Public Radio</label>
			<Switch id="radio-public-switch" labelledby="radio-public-label" describedby="radio-public-help"
				checked={current.public} disabled={saving || !session.canMutate} onchange={save} />
		</div>
		<p class="muted" id="radio-public-help">
			Anyone with the Radio link can listen and vote without signing in.
		</p>
		{#if error}<p class="muted" role="status">{error}</p>{/if}
	</div>
{/if}

<style>
	.radio-access { display: grid; gap: var(--space-2); }
	.switch-row { display: flex; justify-content: space-between; align-items: center; gap: var(--control-gap); }
</style>
