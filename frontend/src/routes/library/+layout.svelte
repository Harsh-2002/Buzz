<script lang="ts">
	import type { LayoutProps } from './$types';

	let { children }: LayoutProps = $props();
</script>

<div class="library">
	{@render children()}
</div>

<style>
	/*
	 * Every Library page renders its header, then <LibraryTabs />, then its
	 * content, so keyboard order matches the visual order. The grid gap owns the
	 * space between them.
	 */
	.library {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--page-header-gap);
		min-width: 0;
	}

	.library > :global(.page-header),
	.library > :global(.page-head) {
		margin-bottom: 0;
	}

	/* Headers with actions beside the title (sort, New playlist). */
	.library :global(.page-head) {
		display: flex;
		flex-wrap: wrap;
		align-items: flex-end;
		justify-content: space-between;
		gap: var(--space-2) var(--space-4);
		min-width: 0;
	}

	.library :global(.page-heading) {
		display: grid;
		gap: var(--space-2);
		flex: 1 1 10rem;
		min-width: 0;
	}

	/* One actions slot for every Library page (Albums sort, Playlists sort and
	   New playlist): beside the title, right-aligned, and under it only when the
	   title cannot keep 10rem (large text). On phones each action is a 44 px
	   icon, so the slot fits beside the title down to 320 px. */
	.library :global(.page-head > .page-header__actions) {
		flex: none;
		flex-wrap: nowrap;
		justify-content: flex-end;
		min-width: 0;
	}

	.library :global(.page-head h1) {
		font-size: var(--text-h1);
		line-height: 1.05;
	}

	.library :global(.page-head .meta) {
		overflow: hidden;
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
</style>
