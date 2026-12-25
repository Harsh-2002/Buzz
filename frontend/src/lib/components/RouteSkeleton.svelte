<script lang="ts">
	import CardGridSkeleton from './CardGridSkeleton.svelte';
	import Skeleton from './Skeleton.svelte';
	import TrackRowsSkeleton from './TrackRowsSkeleton.svelte';
	import type { RouteSkeletonKind } from './skeleton.ts';

	interface Props {
		kind?: RouteSkeletonKind;
		heading?: boolean;
		label?: string;
	}

	let { kind = 'generic', heading = true, label = 'Loading…' }: Props = $props();

	const shelfCards = Array.from({ length: 6 }, (_, index) => index);
	const queueRows = Array.from({ length: 4 }, (_, index) => index);
	const settingCards = Array.from({ length: 4 }, (_, index) => index);
</script>

<div
	class="route-skeleton kind-{kind}"
	role="status"
	aria-busy="true"
	aria-live="polite"
	data-skeleton-kind={kind}
>
	<span class="sr-only">{label}</span>
	<div class="sk-scene" aria-hidden="true">
		{#if kind === 'auth'}
			<div class="sk-auth">
				<Skeleton class="sk-auth-mark" width="46px" height="46px" radius="10px" />
				<Skeleton width="12rem" height="1.45rem" radius="var(--radius-pill)" />
				<Skeleton width="min(100%, 18rem)" height="0.78rem" radius="var(--radius-pill)" />
				<div class="sk-auth-form">
					<Skeleton width="100%" height="2.75rem" radius="var(--radius-sm)" />
					<Skeleton width="100%" height="2.75rem" radius="var(--radius-sm)" />
					<Skeleton class="sk-pill-button" width="100%" height="var(--control)" radius="var(--radius-pill)" />
				</div>
			</div>
		{:else if kind === 'home'}
			{#if heading}
				<div class="sk-page-head"><Skeleton width="7.5rem" height="2rem" radius="var(--radius-pill)" /></div>
			{/if}
			<div class="sk-hero">
				<Skeleton class="sk-hero-art" width="128px" height="128px" radius="var(--radius)" />
				<div class="sk-hero-copy">
					<Skeleton width="9rem" height="0.68rem" radius="var(--radius-pill)" />
					<Skeleton width="min(72%, 22rem)" height="1.5rem" radius="var(--radius-pill)" />
					<Skeleton width="min(45%, 14rem)" height="0.78rem" radius="var(--radius-pill)" />
					<div class="sk-hero-actions">
						<Skeleton width="10rem" height="var(--control)" radius="var(--radius-pill)" />
						<Skeleton width="8rem" height="var(--control)" radius="var(--radius-pill)" />
					</div>
				</div>
			</div>
			<div class="sk-sections">
				{#each [0, 1] as shelf (shelf)}
					<section class="sk-shelf">
						<div class="sk-shelf-head">
							<Skeleton width="10rem" height="1.15rem" radius="var(--radius-pill)" />
							<Skeleton width="5rem" height="0.72rem" radius="var(--radius-pill)" />
						</div>
						<div class="sk-shelf-cards">
							{#each shelfCards as card (card)}
								<div class="sk-shelf-card">
									<Skeleton width="100%" height="auto" radius="var(--radius)" />
									<Skeleton width="72%" height="0.78rem" radius="var(--radius-pill)" />
									<Skeleton width="48%" height="0.64rem" radius="var(--radius-pill)" />
								</div>
							{/each}
						</div>
					</section>
				{/each}
			</div>
		{:else if kind === 'album' || kind === 'playlist' || kind === 'artist' || kind === 'genre'}
			<div class="sk-back"><Skeleton width="5.5rem" height="0.85rem" radius="var(--radius-pill)" /></div>
			<div class="sk-detail-hero">
				<Skeleton
					class="sk-detail-art"
					width="100%"
					height="auto"
					radius={kind === 'artist' ? '50%' : 'var(--radius-md)'}
				/>
				<div class="sk-detail-copy">
					<Skeleton width="5.5rem" height="0.68rem" radius="var(--radius-pill)" />
					<Skeleton width="min(78%, 24rem)" height="2rem" radius="var(--radius-pill)" />
					<Skeleton width="min(42%, 12rem)" height="0.78rem" radius="var(--radius-pill)" />
					<div class="sk-detail-actions">
						<Skeleton width="9rem" height="var(--control)" radius="var(--radius-pill)" />
						<Skeleton width="var(--control)" height="var(--control)" radius="50%" />
					</div>
				</div>
			</div>
			{#if kind === 'album' || kind === 'playlist'}
				<div class="sk-list-tools">
					<Skeleton width="8rem" height="0.72rem" radius="var(--radius-pill)" />
					<Skeleton width="6rem" height="0.72rem" radius="var(--radius-pill)" />
				</div>
				<TrackRowsSkeleton rows={8} showArt={false} label="" />
			{:else if kind === 'artist'}
				<div class="sk-shelf">
					<div class="sk-shelf-head">
						<Skeleton width="6rem" height="1.15rem" radius="var(--radius-pill)" />
					</div>
					<div class="sk-shelf-cards">
						{#each shelfCards.slice(0, 4) as card (card)}
							<div class="sk-shelf-card">
								<Skeleton width="100%" height="auto" radius="var(--radius)" />
								<Skeleton width="70%" height="0.78rem" radius="var(--radius-pill)" />
								<Skeleton width="44%" height="0.64rem" radius="var(--radius-pill)" />
							</div>
						{/each}
					</div>
				</div>
			{:else}
				<CardGridSkeleton kind="album" count={8} label="" />
			{/if}
		{:else if kind === 'tracks'}
			{#if heading}
				<div class="sk-page-head"><Skeleton width="8rem" height="2rem" radius="var(--radius-pill)" /></div>
			{/if}
			<div class="sk-tabs">
				{#each [0, 1, 2, 3, 4] as tab (tab)}
					<Skeleton width="4.5rem" height="2.1rem" radius="var(--radius-pill)" />
				{/each}
			</div>
			<div class="sk-collection-actions">
				<Skeleton width="5.5rem" height="var(--control)" radius="var(--radius-pill)" />
				<Skeleton width="6.5rem" height="var(--control)" radius="var(--radius-pill)" />
			</div>
			<TrackRowsSkeleton rows={10} showArt={false} label="" />
		{:else if kind === 'albums' || kind === 'artists' || kind === 'genres'}
			{#if heading}
				<div class="sk-page-head sk-split-head">
					<Skeleton width="8rem" height="2rem" radius="var(--radius-pill)" />
					<Skeleton width="7rem" height="var(--control)" radius="var(--radius-pill)" />
				</div>
			{/if}
			<div class="sk-tabs">
				{#each [0, 1, 2, 3, 4] as tab (tab)}
					<Skeleton width="4.5rem" height="2.1rem" radius="var(--radius-pill)" />
				{/each}
			</div>
			<CardGridSkeleton
				kind={kind === 'artists' ? 'artist' : kind === 'genres' ? 'genre' : 'album'}
				count={8}
				label=""
			/>
		{:else if kind === 'queue'}
			{#if heading}
				<div class="sk-page-head sk-split-head">
					<Skeleton width="6rem" height="2rem" radius="var(--radius-pill)" />
					<Skeleton width="5rem" height="var(--control)" radius="var(--radius-pill)" />
				</div>
			{/if}
			<div class="sk-queue-current">
				<Skeleton width="88px" height="88px" radius="var(--radius)" />
				<div class="sk-queue-copy">
					<Skeleton width="min(70%, 18rem)" height="1.15rem" radius="var(--radius-pill)" />
					<Skeleton width="min(44%, 11rem)" height="0.74rem" radius="var(--radius-pill)" />
					<Skeleton width="100%" height="3px" radius="var(--radius-pill)" />
					<Skeleton width="6rem" height="0.68rem" radius="var(--radius-pill)" />
				</div>
				<Skeleton width="var(--control)" height="var(--control)" radius="50%" />
			</div>
			<div class="sk-collection-actions">
				<Skeleton width="6rem" height="var(--control)" radius="var(--radius-pill)" />
				<Skeleton width="6rem" height="var(--control)" radius="var(--radius-pill)" />
			</div>
			<TrackRowsSkeleton rows={6} showArt label="" />
		{:else if kind === 'radio'}
			{#if heading}
				<div class="sk-page-head sk-split-head">
					<Skeleton width="6rem" height="2rem" radius="var(--radius-pill)" />
					<Skeleton width="9rem" height="0.78rem" radius="var(--radius-pill)" />
				</div>
			{/if}
			<div class="sk-radio">
				<div class="sk-radio-stage">
					<Skeleton class="sk-radio-cover" width="100%" height="auto" radius="var(--radius)" />
					<div class="sk-radio-copy">
						<Skeleton width="min(76%, 22rem)" height="1.8rem" radius="var(--radius-pill)" />
						<Skeleton width="min(46%, 13rem)" height="0.78rem" radius="var(--radius-pill)" />
						<Skeleton width="100%" height="2rem" radius="var(--radius-sm)" />
						<Skeleton width="100%" height="3px" radius="var(--radius-pill)" />
						<div class="sk-radio-controls">
							<Skeleton width="8.5rem" height="var(--control)" radius="var(--radius-pill)" />
							<Skeleton width="var(--control)" height="var(--control)" radius="50%" />
						</div>
						<Skeleton width="min(55%, 16rem)" height="0.72rem" radius="var(--radius-pill)" />
					</div>
				</div>
				<div class="sk-radio-schedule">
					<section class="sk-radio-block">
						<Skeleton width="4rem" height="1.05rem" radius="var(--radius-pill)" />
						<div class="sk-radio-entry">
							<Skeleton width="var(--control)" height="var(--control)" radius="var(--radius-sm)" />
							<div class="sk-radio-entry-copy">
								<Skeleton width="64%" height="0.78rem" radius="var(--radius-pill)" />
								<Skeleton width="40%" height="0.66rem" radius="var(--radius-pill)" />
							</div>
						</div>
					</section>
					<section class="sk-radio-block">
						<Skeleton width="4.5rem" height="1.05rem" radius="var(--radius-pill)" />
						{#each queueRows as row (row)}
							<div class="sk-radio-entry">
								<Skeleton width="var(--control)" height="var(--control)" radius="var(--radius-sm)" />
								<div class="sk-radio-entry-copy">
									<Skeleton width={`${58 + (row % 2) * 12}%`} height="0.78rem" radius="var(--radius-pill)" />
									<Skeleton width={`${32 + (row % 3) * 6}%`} height="0.66rem" radius="var(--radius-pill)" />
								</div>
								<Skeleton width="3.5rem" height="2rem" radius="var(--radius-pill)" />
							</div>
						{/each}
					</section>
				</div>
			</div>
		{:else if kind === 'party'}
			{#if heading}
				<div class="sk-page-head sk-split-head">
					<Skeleton width="12rem" height="2rem" radius="var(--radius-pill)" />
					<Skeleton width="10rem" height="0.78rem" radius="var(--radius-pill)" />
				</div>
			{/if}
			<div class="sk-party-grid">
				{#each [0, 1, 2, 3] as card (card)}
					<section class="sk-party-card">
						<Skeleton width="5.5rem" height="1.05rem" radius="var(--radius-pill)" />
						<Skeleton width="88%" height="0.74rem" radius="var(--radius-pill)" />
						<Skeleton width="64%" height="0.74rem" radius="var(--radius-pill)" />
						<div class="sk-party-card-actions">
							<Skeleton width="5.5rem" height="var(--control)" radius="var(--radius-pill)" />
							<Skeleton width="4.5rem" height="var(--control)" radius="var(--radius-pill)" />
						</div>
					</section>
				{/each}
			</div>
		{:else if kind === 'search'}
			{#if heading}
				<div class="sk-page-head"><Skeleton width="6rem" height="2rem" radius="var(--radius-pill)" /></div>
			{/if}
			<Skeleton width="100%" height="3rem" radius="var(--radius-pill)" />
			<div class="sk-tabs">
				{#each [0, 1, 2, 3, 4] as tab (tab)}
					<Skeleton width="4.5rem" height="2.1rem" radius="var(--radius-pill)" />
				{/each}
			</div>
			<div class="sk-search-top">
				<Skeleton width="5rem" height="0.66rem" radius="var(--radius-pill)" />
				<Skeleton width="min(55%, 16rem)" height="1.25rem" radius="var(--radius-pill)" />
				<Skeleton width="min(36%, 10rem)" height="0.72rem" radius="var(--radius-pill)" />
			</div>
			<TrackRowsSkeleton rows={5} label="" />
		{:else if kind === 'settings'}
			{#if heading}
				<div class="sk-page-head"><Skeleton width="7rem" height="2rem" radius="var(--radius-pill)" /></div>
			{/if}
			<div class="sk-settings-grid">
				{#each settingCards as card (card)}
					<section class="sk-settings-card">
						<div class="sk-settings-copy">
							<Skeleton width="7.5rem" height="0.92rem" radius="var(--radius-pill)" />
							<Skeleton width="82%" height="0.7rem" radius="var(--radius-pill)" />
							<Skeleton width="54%" height="0.7rem" radius="var(--radius-pill)" />
						</div>
						<Skeleton width="3.75rem" height="1.9rem" radius="var(--radius-pill)" />
					</section>
				{/each}
			</div>
		{:else if kind === 'now-playing'}
			<div class="sk-now-playing">
				<div class="sk-now-art">
					<Skeleton width="100%" height="auto" radius="var(--radius-lg)" />
				</div>
				<div class="sk-now-copy">
					<Skeleton width="min(72%, 24rem)" height="1.8rem" radius="var(--radius-pill)" />
					<Skeleton width="min(44%, 14rem)" height="0.8rem" radius="var(--radius-pill)" />
					<Skeleton width="100%" height="3px" radius="var(--radius-pill)" />
					<div class="sk-now-controls">
						<Skeleton width="var(--control)" height="var(--control)" radius="50%" />
						<Skeleton width="3.5rem" height="3.5rem" radius="50%" />
						<Skeleton width="var(--control)" height="var(--control)" radius="50%" />
					</div>
					<div class="sk-tabs">
						{#each [0, 1, 2] as tab (tab)}
							<Skeleton width="4.5rem" height="2.1rem" radius="var(--radius-pill)" />
						{/each}
					</div>
				</div>
			</div>
		{:else}
			{#if heading}
				<div class="sk-page-head"><Skeleton width="8rem" height="2rem" radius="var(--radius-pill)" /></div>
			{/if}
			<div class="sk-generic-lines">
				<Skeleton width="72%" height="0.85rem" radius="var(--radius-pill)" />
				<Skeleton width="54%" height="0.75rem" radius="var(--radius-pill)" />
			</div>
			<TrackRowsSkeleton rows={6} label="" />
		{/if}
	</div>
</div>

<style>
	.route-skeleton {
		width: 100%;
		min-width: 0;
	}

	.sk-scene {
		display: grid;
		gap: var(--page-header-gap);
		min-width: 0;
	}

	.kind-auth .sk-scene {
		justify-items: center;
	}

	.sk-auth {
		display: grid;
		justify-items: center;
		gap: var(--space-3);
		width: min(100%, 26rem);
		padding-top: var(--space-4);
		text-align: center;
	}

	.sk-auth-mark {
		margin-bottom: var(--space-2);
	}

	.sk-auth-form {
		display: grid;
		gap: var(--space-3);
		width: 100%;
		margin-top: var(--space-3);
	}

	.sk-page-head {
		display: flex;
		align-items: center;
		min-height: 2.4rem;
	}

	.sk-split-head {
		justify-content: space-between;
		gap: var(--space-3);
		flex-wrap: wrap;
	}

	.sk-hero {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-4);
		align-items: start;
	}

	.sk-hero-art {
		box-shadow: none;
	}

	.sk-hero-copy {
		display: grid;
		gap: var(--space-3);
		align-content: start;
		min-width: 0;
	}

	.sk-hero-actions,
	.sk-detail-actions,
	.sk-collection-actions,
	.sk-party-card-actions {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
		align-items: center;
	}

	.sk-sections {
		display: grid;
		gap: var(--section-gap);
	}

	.sk-shelf {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
	}

	.sk-shelf-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-3);
	}

	.sk-shelf-cards {
		display: grid;
		grid-auto-flow: column;
		grid-auto-columns: minmax(128px, 156px);
		gap: var(--space-4);
		overflow: hidden;
		padding-bottom: var(--space-1);
	}

	.sk-shelf-card {
		display: grid;
		gap: var(--space-2);
		align-content: start;
		min-width: 0;
	}

	.sk-shelf-card > :first-child {
		aspect-ratio: 1;
		height: auto;
	}

	.sk-back {
		display: flex;
		align-items: center;
		min-height: 1rem;
	}

	.sk-detail-hero {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-4);
		align-items: end;
	}

	.sk-detail-art {
		width: min(60vw, 200px);
		aspect-ratio: 1;
		height: auto;
	}

	.sk-detail-copy {
		display: grid;
		gap: var(--space-3);
		align-content: end;
		min-width: 0;
	}

	.sk-list-tools {
		display: flex;
		justify-content: space-between;
		gap: var(--space-3);
		padding-top: var(--space-2);
		border-top: 1px solid var(--line);
	}

	.sk-tabs {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
	}

	.sk-queue-current {
		display: grid;
		grid-template-columns: 88px minmax(0, 1fr) auto;
		gap: var(--space-4);
		align-items: center;
		padding-bottom: var(--section-gap);
		border-bottom: 1px solid var(--line);
	}

	.sk-queue-copy {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
	}

	.sk-radio {
		display: grid;
		gap: var(--section-gap);
		min-width: 0;
	}

	.sk-radio-stage {
		display: grid;
		gap: var(--space-4);
		align-items: start;
		padding-bottom: var(--space-3);
		border-bottom: 1px solid var(--line);
	}

	.sk-radio-cover {
		width: min(100%, 10rem, 31svh);
		aspect-ratio: 1;
		height: auto;
		border-radius: var(--radius);
	}

	.sk-radio-copy {
		display: grid;
		gap: var(--space-3);
		align-content: start;
		max-inline-size: 36rem;
		min-width: 0;
	}

	.sk-radio-controls {
		display: flex;
		gap: var(--control-gap);
		align-items: center;
		margin-top: var(--space-1);
	}

	.sk-radio-schedule {
		display: grid;
		gap: var(--space-5);
		min-width: 0;
	}

	.sk-radio-block {
		display: grid;
		gap: var(--space-2);
		padding-top: var(--space-5);
		border-top: 1px solid var(--line);
	}

	.sk-radio-block:first-child {
		padding-top: 0;
		border-top: 0;
	}

	.sk-radio-entry {
		display: flex;
		align-items: center;
		gap: var(--control-gap);
		min-height: var(--row);
		padding-block: var(--space-2);
	}

	.sk-radio-entry + .sk-radio-entry {
		border-top: 1px solid var(--line);
	}

	.sk-radio-entry-copy {
		display: grid;
		flex: 1;
		gap: var(--space-2);
		min-width: 0;
	}

	.sk-party-grid,
	.sk-settings-grid {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-4);
	}

	.sk-party-card,
	.sk-settings-card {
		display: grid;
		gap: var(--space-3);
		padding: var(--card-pad);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
		align-content: start;
	}

	.sk-settings-card {
		grid-template-columns: minmax(0, 1fr) auto;
		align-items: start;
	}

	.sk-settings-copy {
		display: grid;
		gap: var(--space-2);
		min-width: 0;
	}

	.sk-party-card-actions {
		margin-top: var(--space-1);
	}

	.sk-search-top {
		display: grid;
		gap: var(--space-3);
		width: min(100%, 30rem);
		padding: var(--card-pad);
		border: 1px solid var(--line);
		border-radius: var(--radius-lg);
		background: var(--surface);
	}

	.sk-now-playing {
		display: grid;
		gap: var(--space-6);
		align-items: center;
		min-width: 0;
	}

	.sk-now-art {
		width: min(100%, 24rem);
		margin-inline: auto;
	}

	.sk-now-art :global(.skeleton) {
		aspect-ratio: 1;
		height: auto;
	}

	.sk-now-copy {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
	}

	.sk-now-controls {
		display: flex;
		align-items: center;
		justify-content: center;
		gap: var(--space-4);
		padding-block: var(--space-2);
	}

	.sk-generic-lines {
		display: grid;
		gap: var(--space-3);
	}

	@media (min-width: 600px) {
		.sk-hero {
			grid-template-columns: 160px minmax(0, 1fr);
			gap: var(--space-5);
			align-items: center;
		}

		.sk-hero-art {
			width: 160px;
			height: 160px;
		}

		.sk-shelf-cards {
			grid-auto-columns: minmax(144px, 168px);
		}

		.sk-detail-hero {
			grid-template-columns: 232px minmax(0, 1fr);
			gap: var(--space-5);
		}

		.sk-detail-art {
			width: 232px;
		}

		.sk-radio-stage {
			grid-template-columns: minmax(0, min(34%, 12.5rem, 42svh)) minmax(0, 1fr);
			align-items: center;
			gap: var(--space-6);
		}

		.sk-radio-cover {
			width: 100%;
		}

		.sk-party-grid,
		.sk-settings-grid {
			grid-template-columns: repeat(2, minmax(0, 1fr));
		}

		.sk-now-playing {
			grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
		}
	}

	@media (min-width: 1024px) {
		.sk-radio-stage {
			grid-template-columns: minmax(0, min(34%, 15rem, 42svh)) minmax(0, 1fr);
		}
	}
</style>
