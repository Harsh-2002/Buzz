<script lang="ts">
	import { tick } from 'svelte';

	interface Props {
		/** How many upcoming songs would be removed. */
		count: number;
		disabled?: boolean;
		onconfirm: () => void;
	}

	let { count, disabled = false, onconfirm }: Props = $props();

	let confirming = $state(false);
	let trigger = $state<HTMLButtonElement>();
	let cancel = $state<HTMLButtonElement>();

	let question = $derived(`Clear ${count} ${count === 1 ? 'song' : 'songs'}?`);

	async function ask(): Promise<void> {
		if (disabled) return;
		confirming = true;
		await tick();
		cancel?.focus({ preventScroll: true });
	}

	async function dismiss(): Promise<void> {
		confirming = false;
		await tick();
		trigger?.focus({ preventScroll: true });
	}

	function confirm(): void {
		confirming = false;
		onconfirm();
	}

	// A queue that becomes read-only (the Party room took over) drops the question.
	$effect(() => {
		if (disabled) confirming = false;
	});

	// Escape backs out of the question while it is open.
	$effect(() => {
		if (!confirming) return;
		const onKeydown = (event: KeyboardEvent) => {
			if (event.key !== 'Escape') return;
			event.preventDefault();
			event.stopPropagation();
			void dismiss();
		};
		window.addEventListener('keydown', onKeydown, true);
		return () => window.removeEventListener('keydown', onKeydown, true);
	});
</script>

{#if confirming}
	<div class="confirm" role="group" aria-label="Confirm clearing the queue">
		<span class="question" role="status">{question}</span>
		<button class="button button--secondary" type="button" bind:this={cancel} onclick={() => void dismiss()}>
			Cancel
		</button>
		<button class="button button--danger" type="button" onclick={confirm}>Clear</button>
	</div>
{:else}
	<button
		class="button button--quiet clear"
		type="button"
		bind:this={trigger}
		{disabled}
		onclick={() => void ask()}
	>
		Clear queue
	</button>
{/if}

<style>
	.clear {
		min-height: var(--control);
		padding-inline: var(--space-4);
	}

	.confirm {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: flex-end;
		gap: var(--control-gap) var(--space-3);
	}

	.question {
		color: var(--ink);
		font-size: var(--text-meta);
		font-weight: 600;
	}
</style>
