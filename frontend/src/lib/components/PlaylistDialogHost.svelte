<script lang="ts">
	import { goto, invalidateAll } from '$app/navigation';
	import { page } from '$app/state';
	import { tick } from 'svelte';
	import { ApiError } from '#lib/api/client.ts';
	import {
		playlistDialogs,
		playlists,
		type PlaylistDialogRequest
	} from '#lib/state/playlists.svelte.ts';
	import type { PlaylistDetail } from '#lib/api/types.ts';
	import Icon from './Icon.svelte';

	let request = $derived(playlistDialogs.request);
	let dialog = $state<HTMLDialogElement>();
	let cancelButton = $state<HTMLButtonElement>();
	let titleEl = $state<HTMLHeadingElement>();

	let name = $state('');
	let isPublic = $state(false);
	let position = $state('1');
	let busy = $state(false);
	let generation = 0;
	let error = $state<string | null>(null);
	let conflictRevision = $state<string | null>(null);
	let keyboardFocus = $state(true);
	let pressedBackdrop = false;

	let title = $derived.by(() => {
		if (!request) return '';
		if (request.kind === 'create') return 'New playlist';
		if (request.kind === 'edit') return 'Edit playlist';
		if (request.kind === 'delete') return `Delete ${request.playlist.name}?`;
		if (request.kind === 'save') return 'Save queue';
		return `Move ${request.entryTitle}`;
	});

	let nameValue = $derived(name.trim());
	let validName = $derived(
		[...nameValue].length >= 1 &&
			[...nameValue].length <= 100 &&
			!/\p{Cc}/u.test(nameValue)
	);
	let saveTooLong = $derived(request?.kind === 'save' && request.trackIds.length > 500);
	let moveTotal = $derived(request?.kind === 'move' ? request.total : 0);
	let moveNumber = $derived(Number.parseInt(position, 10));
	let validMove = $derived(
		Number.isInteger(moveNumber) && moveNumber >= 1 && moveNumber <= moveTotal
	);
	let canSubmit = $derived.by(() => {
		if (!request || busy) return false;
		if (request.kind === 'delete') return true;
		if (request.kind === 'move') return validMove;
		if (request.kind === 'save') return validName && !saveTooLong;
		return validName;
	});

	function defaultQueueName(sourceTitle?: string): string {
		const date = new Intl.DateTimeFormat(undefined, {
			month: 'short',
			day: 'numeric'
		}).format(new Date());
		return `${sourceTitle?.trim() || 'Queue'} · ${date}`;
	}

	function revisionOf(playlist: { revision?: string }): string | undefined {
		return (
			conflictRevision ??
			(typeof playlist.revision === 'string' ? playlist.revision : undefined)
		);
	}

	/**
	 * A supplied stale revision causes a permanent 409 loop if the dialog keeps
	 * retrying with it. Re-read the detail after a conflict and use its
	 * revision for the next attempt, without replacing the typed name.
	 */
	async function refreshRevision(current: PlaylistDialogRequest): Promise<void> {
		if (current.kind !== 'edit' && current.kind !== 'delete') return;
		const guard = playlistDialogs.guard();
		const result = await playlists.fetchDetail(current.playlist.id);
		if (!playlistDialogs.current(guard) || request !== current) return;
		if (result.state === 'ok') conflictRevision = result.value.revision;
	}

	function isBackdrop(event: MouseEvent): boolean {
		if (!dialog || event.target !== dialog) return false;
		const rect = dialog.getBoundingClientRect();
		return (
			event.clientY < rect.top ||
			event.clientY >= rect.bottom ||
			event.clientX < rect.left ||
			event.clientX >= rect.right
		);
	}

	function close(restoreFocus = true): void {
		// Dismissal is always local and immediate; a late network reply from a
		// cancelled submit must not reopen or navigate this dialog.
		generation += 1;
		busy = false;
		dialog?.close();
		playlistDialogs.close(restoreFocus);
	}

	function failure(cause: unknown): string {
		if (cause instanceof ApiError) {
			if (cause.status === 409) return 'This playlist changed. Review and try again.';
			if (cause.status === 403) return "You don't have permission to change this playlist.";
			if (cause.status === 404) return 'This playlist no longer exists. Refresh the page.';
			if (cause.status === 0) return 'Connect to change.';
			return cause.message;
		}
		return cause instanceof Error ? cause.message : 'Something went wrong.';
	}

	async function submit(event: SubmitEvent): Promise<void> {
		event.preventDefault();
		const current = request;
		if (!current || busy) return;
		if (current.kind !== 'delete' && current.kind !== 'move' && !validName) return;
		if (current.kind === 'save' && saveTooLong) return;
		if (current.kind === 'move' && !validMove) return;
		error = null;
		busy = true;
		const attempt = ++generation;
		const currentAttempt = () => attempt === generation;
		try {
			if (current.kind === 'create') {
				const summary = await playlists.create({
					name: nameValue,
					trackIds: current.trackIds,
					isPublic: false
				});
				if (!currentAttempt()) return;
				dialog?.close();
				playlistDialogs.close(false);
				if (current.after === 'navigate') {
					await goto(`/playlist/${summary.id}`);
				} else {
					playlists.notify(`Created ${summary.name}`, {
						label: 'Open',
						href: `/playlist/${summary.id}`
					});
					// The store already patched the sidebar; only a page that
					// lists playlists needs its one background re-read.
					if (page.url.pathname === '/library/playlists') void invalidateAll();
				}
				return;
			}
			if (current.kind === 'edit') {
				await playlists.update(current.playlist.id, {
					name: nameValue,
					isPublic,
					revision: revisionOf(current.playlist as PlaylistDetail)
				});
				if (!currentAttempt()) return;
				dialog?.close();
				playlistDialogs.close(true);
				if (
					page.url.pathname === '/library/playlists' ||
					page.url.pathname === `/playlist/${current.playlist.id}`
				) {
					void invalidateAll();
				}
				return;
			}
			if (current.kind === 'delete') {
				const playlist = current.playlist;
				const onDetail = page.url.pathname === `/playlist/${playlist.id}`;
				await playlists.remove(playlist.id, revisionOf(playlist as PlaylistDetail));
				if (!currentAttempt()) return;
				dialog?.close();
				playlistDialogs.close(false);
				playlists.notify('Playlist deleted.');
				if (onDetail) await goto('/library/playlists');
				else if (page.url.pathname === '/library/playlists') void invalidateAll();
				return;
			}
			if (current.kind === 'save') {
				const summary = await playlists.create({
					name: nameValue,
					trackIds: current.trackIds,
					isPublic: false
				});
				if (!currentAttempt()) return;
				dialog?.close();
				playlistDialogs.close(true);
				playlists.notify(`Saved to ${summary.name}`, {
					label: 'Open',
					href: `/playlist/${summary.id}`
				});
				// Saving the queue changes no page that is showing (the queue
				// itself is player state, patched already); the sidebar list
				// was updated by the store, so nothing re-reads here.
				return;
			}
			await current.move(moveNumber - 1);
			if (!currentAttempt()) return;
			dialog?.close();
			playlistDialogs.close(true);
		} catch (cause) {
			if (!currentAttempt()) return;
			error = failure(cause);
			if (cause instanceof ApiError && (cause.status === 409 || cause.status === 404)) {
				playlists.refreshList();
				void invalidateAll();
				if (current.kind === 'edit' || current.kind === 'delete') {
					await refreshRevision(current);
				}
			}
		} finally {
			if (currentAttempt()) busy = false;
		}
	}

	$effect(() => {
		const current = request;
		if (!current) {
			generation += 1;
			busy = false;
			if (dialog?.open) dialog.close();
			return;
		}
		error = null;
		conflictRevision = null;
		generation += 1;
		busy = false;
		if (current.kind === 'create') {
			name = '';
			isPublic = false;
		} else if (current.kind === 'edit') {
			name = current.playlist.name;
			isPublic = current.playlist.isPublic === true;
		} else if (current.kind === 'save') {
			name = defaultQueueName(current.sourceTitle);
			isPublic = false;
		} else if (current.kind === 'move') {
			position = String(current.currentIndex + 1);
		}
		void tick().then(() => {
			if (request !== current) return;
			if (dialog && !dialog.open) dialog.showModal();
			keyboardFocus = !window.matchMedia('(hover: none), (pointer: coarse)').matches;
			// Never focus a field on open: the heading takes focus so a screen
			// reader announces the dialog, and a tap or click puts the caret in
			// a field. A confirmation focuses its safe action.
			if (current.kind === 'delete') {
				cancelButton?.focus();
			} else {
				titleEl?.focus({ preventScroll: true });
			}
		});
	});
</script>
<dialog
	class="playlist-dialog"
	class:pointer={!keyboardFocus}
	bind:this={dialog}
	aria-labelledby="playlist-dialog-title"
	oncancel={(event) => {
		event.preventDefault();
		close(true);
	}}
	onpointerdown={(event) => {
		keyboardFocus = false;
		pressedBackdrop = isBackdrop(event);
	}}
	onkeydown={() => (keyboardFocus = true)}
	onclick={(event) => {
		if (pressedBackdrop && isBackdrop(event)) close(true);
	}}
>
	{#if request}
		<form method="dialog" onsubmit={(event) => void submit(event)} aria-busy={busy}>
			<header class="dialog-head">
				<h2 id="playlist-dialog-title" tabindex="-1" bind:this={titleEl}>{title}</h2>
				<button
					class="icon-button close"
					type="button"
					aria-label="Close dialog"
					onclick={() => close(true)}
				>
					<Icon name="close" size={20} />
				</button>
			</header>

			<div class="dialog-body">
				{#if request.kind === 'create' || request.kind === 'edit' || request.kind === 'save'}
					<label class="field">
						<span>Name</span>
						<input
							bind:value={name}
							type="text"
							maxlength="100"
							autocomplete="off"
							spellcheck="false"
							aria-invalid={name.length > 0 && !validName ? 'true' : undefined}
							placeholder="Playlist name"
						/>
					</label>
					{#if request.kind === 'create'}
						<p class="hint">New playlists are private. You can share one later from Edit playlist.</p>
					{:else if request.kind === 'edit'}
						<label class="visibility">
							<input bind:checked={isPublic} type="checkbox" />
							<span>Public to other Jellyfin users</span>
						</label>
						{#if isPublic}
							<p class="warning">
								Anyone with access to this Jellyfin server can see this playlist.
							</p>
						{/if}
					{:else}
						<p class="hint">
							{request.trackIds.length} {request.trackIds.length === 1 ? 'song' : 'songs'} ·
							Private
						</p>
						<p class="hint">Saves the current song and what's next.</p>
						{#if saveTooLong}
							<p class="warning" role="alert">
								This queue is too long to save (500 max).
							</p>
						{/if}
					{/if}
				{:else if request.kind === 'delete'}
					<p class="copy">
						This removes the playlist from Jellyfin. The songs stay in your library.
					</p>
					{#if request.playlist.isPublic === true}
						<p class="warning">Other Jellyfin users will lose access.</p>
					{/if}
				{:else}
					<label class="field">
						<span>New position (1–{moveTotal})</span>
						<input
							bind:value={position}
							type="number"
							min="1"
							max={moveTotal}
							step="1"
							inputmode="numeric"
							aria-invalid={position.length > 0 && !validMove ? 'true' : undefined}
						/>
					</label>
					<p class="hint">Currently position {request.currentIndex + 1} of {moveTotal}.</p>
				{/if}

				{#if error}
					<p class="error" role="alert">{error}</p>
				{/if}
			</div>

			<footer class="dialog-actions">
				<button
					class="button button--secondary"
					type="button"
					bind:this={cancelButton}
					onclick={() => close(true)}
				>
					Cancel
				</button>
				{#if request.kind === 'delete'}
					<button class="button button--danger" type="submit" disabled={!canSubmit}>
						{busy ? 'Deleting…' : 'Delete playlist'}
					</button>
				{:else if request.kind === 'create'}
					<button class="button button--primary" type="submit" disabled={!canSubmit}>
						{busy ? 'Creating…' : 'Create'}
					</button>
				{:else if request.kind === 'edit'}
					<button class="button button--primary" type="submit" disabled={!canSubmit}>
						{busy ? 'Saving…' : 'Save'}
					</button>
				{:else if request.kind === 'save'}
					<button class="button button--primary" type="submit" disabled={!canSubmit}>
						{busy ? 'Saving…' : 'Save queue'}
					</button>
				{:else}
					<button class="button button--primary" type="submit" disabled={!canSubmit}>
						{busy ? 'Moving…' : 'Move'}
					</button>
				{/if}
			</footer>
		</form>
	{/if}
</dialog>

<style>
	.playlist-dialog {
		position: fixed;
		inset: 0;
		width: min(400px, calc(100vw - 2 * var(--space-4)));
		max-width: min(400px, calc(100vw - 2 * var(--space-4)));
		max-height: min(85dvh, 640px);
		margin: auto;
		padding: 0;
		border: 1px solid var(--line-strong);
		border-radius: var(--radius-lg);
		background: var(--surface-raised);
		color: var(--ink);
		box-shadow: var(--shadow-2);
		overflow: hidden;
	}

	.playlist-dialog::backdrop {
		background: color-mix(in oklab, var(--bg) 70%, transparent);
	}

	.playlist-dialog[open] {
		display: block;
	}

	form {
		display: grid;
		grid-template-rows: auto minmax(0, 1fr) auto;
		max-height: inherit;
	}

	.dialog-head {
		display: grid;
		grid-template-columns: minmax(0, 1fr) var(--control);
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-3) var(--space-3) var(--space-3) var(--space-4);
		border-bottom: 1px solid var(--line);
	}

	h2 {
		min-width: 0;
		overflow: hidden;
		font-size: var(--text-h2);
		font-weight: 700;
		letter-spacing: -0.02em;
		line-height: 1.25;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	.close {
		justify-self: end;
	}

	.dialog-body {
		display: grid;
		align-content: start;
		grid-auto-rows: max-content;
		gap: var(--space-4);
		padding: var(--space-4);
		overflow-y: auto;
		overscroll-behavior: contain;
	}

	.hint,
	.copy {
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.45;
	}

	.warning {
		padding: var(--space-3) var(--space-4);
		border: 1px solid color-mix(in oklab, var(--danger) 45%, transparent);
		border-radius: var(--radius-sm);
		color: var(--danger);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.error {
		color: var(--danger);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.visibility {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		min-height: var(--control);
		color: var(--ink);
		font-size: var(--text-body);
		line-height: 1.35;
	}

	.visibility input {
		flex: none;
		width: var(--icon-lg);
		height: var(--icon-lg);
		accent-color: var(--accent);
	}

	.dialog-actions {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		justify-content: flex-end;
		gap: var(--control-gap);
		padding: var(--space-4);
		border-top: 1px solid var(--line);
	}

	.playlist-dialog button:focus,
	.playlist-dialog h2:focus {
		outline: none;
	}

	.playlist-dialog button:focus-visible {
		outline: 2px solid var(--accent);
		outline-offset: 2px;
	}

	.playlist-dialog.pointer button:focus-visible {
		outline: none;
	}

	@media (width < 600px) {
		.playlist-dialog {
			inset: auto 0 0;
			width: 100%;
			max-width: none;
			max-height: 85dvh;
			margin: 0;
			border-radius: var(--radius-lg) var(--radius-lg) 0 0;
			padding-bottom: var(--safe-bottom);
		}

		.dialog-head {
			padding-inline: max(var(--space-4), var(--safe-left)) max(var(--space-3), var(--safe-right));
		}

		.dialog-body {
			padding-inline: max(var(--space-4), var(--safe-left)) max(var(--space-4), var(--safe-right));
		}

		.dialog-actions {
			padding-inline: max(var(--space-4), var(--safe-left)) max(var(--space-4), var(--safe-right));
		}
	}

	@media (prefers-reduced-motion: no-preference) {
		.playlist-dialog[open] {
			animation: dialog-in 160ms var(--ease-out);
		}

		@keyframes dialog-in {
			from {
				opacity: 0;
				transform: translateY(6px) scale(0.99);
			}
			to {
				opacity: 1;
				transform: none;
			}
		}
	}
</style>
