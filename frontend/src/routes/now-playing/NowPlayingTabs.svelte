<script lang="ts" module>
	export type NowPlayingTab = 'upnext' | 'related';
</script>

<script lang="ts">
	interface Props {
		active: NowPlayingTab;
		onselect: (tab: NowPlayingTab) => void;
	}

	let { active, onselect }: Props = $props();

	const tabs = [
		{ id: 'upnext' as const, label: 'Up next' },
		{ id: 'related' as const, label: 'Related' }
	];

	let tablist = $state<HTMLDivElement | null>(null);
	let focusIndex = $state(0);

	$effect(() => {
		const index = tabs.findIndex((tab) => tab.id === active);
		if (index >= 0) focusIndex = index;
	});

	function buttons(): HTMLButtonElement[] {
		return Array.from(tablist?.querySelectorAll<HTMLButtonElement>('[role="tab"]') ?? []);
	}

	function onkeydown(event: KeyboardEvent): void {
		const list = buttons();
		const index = list.indexOf(document.activeElement as HTMLButtonElement);
		if (index < 0) return;
		let next = index;
		if (event.key === 'ArrowRight') next = (index + 1) % list.length;
		else if (event.key === 'ArrowLeft') next = (index - 1 + list.length) % list.length;
		else if (event.key === 'Home') next = 0;
		else if (event.key === 'End') next = list.length - 1;
		else if (event.key === 'Enter' || event.key === ' ') {
			event.preventDefault();
			onselect(tabs[index].id);
			return;
		} else {
			return;
		}
		event.preventDefault();
		focusIndex = next;
		list[next]?.focus();
	}

	function onfocusin(event: FocusEvent): void {
		const index = buttons().indexOf(event.target as HTMLButtonElement);
		if (index >= 0) focusIndex = index;
	}

	function onfocusout(event: FocusEvent): void {
		const next = event.relatedTarget;
		if (next instanceof Node && tablist?.contains(next)) return;
		const index = tabs.findIndex((tab) => tab.id === active);
		if (index >= 0) focusIndex = index;
	}
</script>

<div
	class="np-tabs"
	role="tablist"
	aria-label="Now Playing details"
	tabindex="-1"
	bind:this={tablist}
	onkeydown={onkeydown}
	onfocusin={onfocusin}
	onfocusout={onfocusout}
>
	{#each tabs as tab, index (tab.id)}
		<button
			id={`np-tab-${tab.id}`}
			class="np-tab"
			class:active={active === tab.id}
			type="button"
			role="tab"
			aria-selected={active === tab.id}
			aria-controls={`np-panel-${tab.id}`}
			tabindex={focusIndex === index ? 0 : -1}
			onclick={() => {
				focusIndex = index;
				onselect(tab.id);
			}}
		>
			{tab.label}
		</button>
	{/each}
</div>

<style>
	/* The Library tabs' own pattern (LibraryTabs): quiet text pills, the
	   active one a faint accent tint — no rule and no underline. */
	.np-tabs {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		min-height: var(--control);
		padding: var(--space-3) var(--np-panel-pad, var(--space-5)) var(--space-1);
	}

	.np-tab {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		flex: none;
		height: var(--control);
		padding: 0 var(--space-3);
		border-radius: var(--radius-pill);
		color: var(--muted);
		font-size: var(--text-meta);
		font-weight: 600;
		white-space: nowrap;
	}

	@media (hover: hover) and (pointer: fine) {
		.np-tab:hover {
			background: var(--surface);
			color: var(--ink);
		}
	}

	.np-tab:active {
		color: var(--ink);
	}

	/* Current tab: the same tint and accent text as every navigation surface. */
	.np-tab.active {
		background: color-mix(in oklab, var(--accent) 10%, transparent);
		color: var(--accent);
	}

	.np-tab:focus-visible {
		outline-offset: -2px;
	}
</style>
