<script lang="ts">
	interface Props {
		/** Accessible name of the navigation landmark, e.g. "Song pages". */
		label: string;
		page: number;
		totalPages: number;
		total: number;
		firstItem: number;
		lastItem: number;
		hasMore: boolean;
		href: (target: number) => string;
	}

	let { label, page, totalPages, total, firstItem, lastItem, hasMore, href }: Props = $props();
</script>

<nav class="pager" aria-label={label}>
	{#if page > 1}
		<a class="pager-link" href={href(page - 1)} rel="prev">
			Previous<span class="sr-only"> page</span>
		</a>
	{:else}
		<span class="pager-link" aria-disabled="true">
			Previous<span class="sr-only"> page</span>
		</span>
	{/if}
	<p class="pager-status" aria-live="polite">
		Page {page} of {totalPages} · {firstItem}–{lastItem} of {total}
	</p>
	{#if hasMore}
		<a class="pager-link" href={href(page + 1)} rel="next">
			Next<span class="sr-only"> page</span>
		</a>
	{:else}
		<span class="pager-link" aria-disabled="true">
			Next<span class="sr-only"> page</span>
		</span>
	{/if}
</nav>

<style>
	.pager {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: center;
		gap: var(--space-2) var(--space-4);
		padding-top: var(--space-5);
		border-top: 1px solid var(--line);
	}

	.pager-link {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		min-width: var(--control);
		min-height: var(--control);
		padding: 0 var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-pill);
		background: var(--surface);
		font-size: var(--text-meta);
		font-weight: 650;
		text-decoration: none;
	}

	@media (hover: hover) and (pointer: fine) {
		.pager-link:hover {
			background: var(--surface-hover);
		}
	}

	.pager-link:active {
		background: var(--surface-hover);
	}

	.pager-link[aria-disabled='true'] {
		color: var(--faint);
		opacity: 0.6;
	}

	.pager-status {
		color: var(--muted);
		font-size: var(--text-caption);
		font-variant-numeric: tabular-nums;
		text-align: center;
	}
</style>
