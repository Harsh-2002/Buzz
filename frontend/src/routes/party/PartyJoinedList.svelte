<script lang="ts">
	import { tick } from 'svelte';
	import Skeleton from '#lib/components/Skeleton.svelte';
	import { isolateName } from '#lib/state/guest-name.ts';
	import { partySession } from '#lib/state/party-session.svelte.ts';
	import {
		timeAgoLabel,
		type PartyJoinedPerson,
		type PartyMember,
		type PartySnapshot
	} from '#lib/state/party.ts';

	/**
	 * The room's one people list. Everyone seated comes from the room
	 * snapshot (name, chips, Here / Last seen). For the host it also carries
	 * the joined history the snapshot cannot: people who left, when they
	 * first came, and who is removed and can be let back in. A seated person
	 * appears once, matched to their history record when there is one.
	 */
	interface Props {
		room: PartySnapshot;
		/** The room page's polite live region, for confirmation announcements. */
		announce?: (message: string) => void;
	}

	let { room, announce }: Props = $props();

	let confirmMember = $state<{ id: string; action: 'remove' | 'host' } | null>(null);
	let focusReturn = $state<string | null>(null);

	let joined = $derived(partySession.joined ?? []);
	let absent = $derived(
		room.host
			? joined.filter(
					(person) =>
						!person.removed &&
						!person.present &&
						!room.members.some((member) => person.memberId === member.id)
				)
			: []
	);
	let removed = $derived(room.host ? joined.filter((person) => person.removed) : []);

	// Membership changes move the revision, so each new revision re-reads the
	// list. Presence does not move it, and this read is host-only and cheap.
	$effect(() => {
		const revision = room.revision;
		if (!room.host) return;
		void revision;
		void partySession.loadJoined();
	});

	function initials(name: string): string {
		const parts = name.trim().split(/\s+/).filter(Boolean);
		if (!parts.length) return '?';
		const first = Array.from(parts[0])[0] ?? '';
		const last = parts.length > 1 ? (Array.from(parts[parts.length - 1])[0] ?? '') : '';
		return `${first}${last}`.toUpperCase() || '?';
	}

	/** A guest's name is a stranger's text: isolate it inside sentences and accessible names. */
	function spokenMember(member: PartyMember): string {
		return member.kind === 'guest' ? isolateName(member.name) : member.name;
	}

	function spoken(person: PartyJoinedPerson): string {
		return person.kind === 'guest' ? isolateName(person.name) : person.name;
	}

	function isYou(member: PartyMember): boolean {
		return member.id === room.you;
	}

	/** The host's history record for a seated person, when one matches. */
	function joinedFor(member: PartyMember): PartyJoinedPerson | undefined {
		return (
			joined.find((person) => person.memberId === member.id) ??
			joined.find((person) => person.name === member.name && person.kind === member.kind)
		);
	}

	function presenceFor(member: PartyMember): string {
		if (member.online) return 'Here';
		const person = joinedFor(member);
		return person ? `Last seen ${timeAgoLabel(person.lastSeenAt)}` : 'Away';
	}

	/** The host's history for a seated person, under the presence line. */
	function joinedHint(member: PartyMember): string | null {
		if (!room.host) return null;
		const person = joinedFor(member);
		if (!person) return null;
		return member.online
			? `Joined ${timeAgoLabel(person.firstJoinedAt)} · Last seen ${timeAgoLabel(person.lastSeenAt)}`
			: `Joined ${timeAgoLabel(person.firstJoinedAt)}`;
	}

	async function focusSelector(selector: string): Promise<void> {
		await tick();
		for (let waited = 0; waited <= 2000; waited += 50) {
			const target = document.querySelector<HTMLElement>(selector);
			if (target && !(target instanceof HTMLButtonElement && target.disabled)) {
				target.focus({ preventScroll: true });
				return;
			}
			await new Promise((resolve) => setTimeout(resolve, 50));
		}
	}

	async function focusTitle(): Promise<void> {
		await tick();
		document.querySelector<HTMLElement>('#people-title')?.focus({ preventScroll: true });
	}

	/* Seated members: make host / remove, with the same confirmations the
	   room page held before the two lists merged. */
	function askMember(member: PartyMember, action: 'remove' | 'host'): void {
		confirmMember = { id: member.id, action };
		focusReturn = `[data-focus="member-${action}-${member.id}"]`;
		announce?.(
			action === 'remove'
				? `Confirm removing ${spokenMember(member)}.`
				: `Confirm making ${spokenMember(member)} the host.`
		);
		void focusSelector(`[data-focus="member-confirm-${member.id}"]`);
	}

	async function cancelMember(): Promise<void> {
		confirmMember = null;
		announce?.('Kept the party as it is.');
		const back = focusReturn;
		focusReturn = null;
		if (back) await focusSelector(back);
	}

	async function confirmMemberAction(member: PartyMember): Promise<void> {
		const pending = confirmMember;
		if (!pending) return;
		confirmMember = null;
		if (pending.action === 'remove') {
			// A guest name is isolated so it cannot reorder the sentence around it.
			await partySession.removeMember(member.id, spokenMember(member));
		} else {
			await partySession.transferHost(member.id, member.name);
		}
		if (!partySession.error) await focusTitle();
	}

	/* History rows (host only): let back in someone who was removed. */
	async function unban(person: PartyJoinedPerson): Promise<void> {
		await partySession.liftBan(person.id, spoken(person));
	}
</script>

<section
	class="people-section members-section"
	aria-labelledby="people-title"
	data-people-list
	data-joined-list
>
	<header class="section-head">
		<h2 id="people-title" tabindex="-1">People</h2>
		<span class="section-meta">{room.members.length} of {room.limits.members}</span>
	</header>

	{#if room.host && partySession.joined === null}
		<ul class="people people-skeleton" role="status" aria-busy="true" aria-label="Loading people…">
			{#each room.members as member, index (member.id)}
				<li class="member person" aria-hidden="true">
					<Skeleton class="avatar-skeleton" width="40px" height="40px" radius="50%" />
					<div class="member-copy">
						<Skeleton
							width={`${Math.min(58, 28 + room.members.length * 4 + (index % 3) * 6)}%`}
							height="0.95rem"
							radius="var(--radius-pill)"
						/>
						<Skeleton width={`${34 + (index % 2) * 8}%`} height="0.7rem" radius="var(--radius-pill)" />
					</div>
				</li>
			{/each}
		</ul>
		<span class="sr-only" role="status">Loading people…</span>
	{:else}
		<ul class="people">
			{#each room.members as member (member.id)}
				<li class="member person" class:you={isYou(member)}>
					<span class="avatar" aria-hidden="true">{initials(member.name)}</span>
					<div class="member-copy">
						<p class="member-name">
							<bdi class="name-text">{member.name}</bdi>
							{#if isYou(member)}<span class="tag">You</span>{/if}
							{#if member.host}<span class="tag tag--host">Host</span>{/if}
							{#if member.kind === 'guest'}<span class="tag tag--guest">Guest</span>{/if}
						</p>
						<p class="presence" class:away={!member.online}>{presenceFor(member)}</p>
						{#if joinedHint(member)}
							<p class="hint">{joinedHint(member)}</p>
						{/if}
						{#if room.host && !isYou(member) && !member.host}
							{#if confirmMember?.id === member.id}
								<div
									class="confirm"
									role="group"
									aria-label={`Confirm ${confirmMember.action === 'remove' ? 'removing' : 'hosting'} ${spokenMember(member)}`}
								>
									<span>
										{#if confirmMember.action === 'remove'}
											Remove <bdi>{member.name}</bdi>? They can’t rejoin until you let them back.
										{:else}
											Make <bdi>{member.name}</bdi> the host? You’ll become a member.
										{/if}
									</span>
									<button
										class="text-action danger"
										type="button"
										data-focus={`member-confirm-${member.id}`}
										disabled={!partySession.canWrite || partySession.busy}
										onclick={() => void confirmMemberAction(member)}
									>
										{confirmMember.action === 'remove' ? 'Remove' : 'Make host'}
									</button>
									<button class="text-action" type="button" onclick={cancelMember}>Cancel</button>
								</div>
							{:else}
								<div class="member-actions">
									{#if member.kind !== 'guest'}
										<button
											class="text-action"
											type="button"
											data-focus={`member-host-${member.id}`}
											disabled={!partySession.canWrite || partySession.busy}
											onclick={() => askMember(member, 'host')}
										>
											Make host
										</button>
									{/if}
									<button
										class="text-action danger"
										type="button"
										data-focus={`member-remove-${member.id}`}
										disabled={!partySession.canWrite || partySession.busy}
										onclick={() => askMember(member, 'remove')}
									>
										Remove
									</button>
								</div>
							{/if}
						{/if}
					</div>
				</li>
			{/each}
			{#each absent as person (person.id)}
				<li class="member person">
					<span class="avatar" aria-hidden="true">{initials(person.name)}</span>
					<div class="member-copy">
						<p class="member-name">
							<bdi class="name-text">{person.name}</bdi>
							{#if person.kind === 'guest'}<span class="tag tag--guest">Guest</span>{/if}
						</p>
						<p class="presence away">
							Last seen {timeAgoLabel(person.lastSeenAt)} · Joined {timeAgoLabel(person.firstJoinedAt)}
						</p>
					</div>
				</li>
			{/each}
		</ul>
	{/if}

	{#if partySession.spotsLeft === 0}
		<p class="hint">The party is full.</p>
	{/if}

	{#if removed.length}
		<details class="removed-list">
			<summary>
				<span>Removed ({removed.length})</span>
			</summary>
			<ul class="people">
				{#each removed as person (person.id)}
					<li class="member person">
						<span class="avatar" aria-hidden="true">{initials(person.name)}</span>
						<div class="member-copy">
							<p class="member-name">
								<bdi class="name-text">{person.name}</bdi>
								{#if person.kind === 'guest'}<span class="tag tag--guest">Guest</span>{/if}
							</p>
							<p class="presence away">
								Last seen {timeAgoLabel(person.lastSeenAt)} · Removed
							</p>
							<div class="member-actions">
								<button
									class="text-action"
									type="button"
									data-focus={`joined-unban-${person.id}`}
									disabled={partySession.busy}
									onclick={() => void unban(person)}
								>
									Let back in
								</button>
							</div>
						</div>
					</li>
				{/each}
			</ul>
		</details>
	{/if}
</section>

<style>
	.people-section {
		display: grid;
		gap: var(--space-3);
		min-width: 0;
	}

	.section-head {
		display: flex;
		flex-wrap: wrap;
		align-items: baseline;
		justify-content: space-between;
		gap: var(--space-1) var(--space-3);
		padding-bottom: var(--space-3);
		border-bottom: 1px solid var(--line);
	}

	h2 {
		font-size: var(--text-h2);
		letter-spacing: -0.02em;
		line-height: 1.2;
	}

	h2:focus {
		outline: none;
	}

	.section-meta {
		flex: none;
		color: var(--faint);
		font-size: var(--text-meta);
		font-variant-numeric: tabular-nums;
	}

	.hint {
		color: var(--faint);
		font-size: var(--text-meta);
		line-height: 1.45;
	}

	.people {
		display: grid;
	}

	.people-skeleton .member {
		align-items: center;
	}

	.member {
		display: grid;
		grid-template-columns: 40px minmax(0, 1fr);
		align-items: start;
		gap: var(--space-3);
		padding: var(--space-3) 0;
		border-bottom: 1px solid var(--line);
	}

	.member:last-child {
		border-bottom: 0;
	}

	.avatar {
		display: grid;
		place-items: center;
		width: 40px;
		height: 40px;
		border-radius: 50%;
		background: color-mix(in oklab, var(--accent) 16%, var(--surface));
		color: var(--accent);
		font-size: var(--text-meta);
		font-weight: 730;
		letter-spacing: 0.02em;
	}

	.member-copy {
		display: grid;
		grid-template-columns: minmax(0, 1fr);
		gap: var(--space-1);
		min-width: 0;
	}

	/* A name is data, not copy: an unbroken email-style name must wrap inside
	   its column instead of widening the page. */
	.name-text {
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.member-name {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2);
		font-size: var(--text-body);
		font-weight: 620;
		line-height: 1.3;
		overflow-wrap: break-word;
	}

	.tag {
		padding: 1px var(--space-2);
		border: 1px solid var(--line);
		border-radius: var(--radius-pill);
		color: var(--muted);
		font-size: var(--text-caption);
		font-weight: 650;
		line-height: 1.5;
	}

	.tag--host {
		border-color: color-mix(in oklab, var(--accent) 42%, var(--line));
		color: var(--accent);
	}

	.tag--guest {
		color: var(--ink);
	}

	.presence {
		color: var(--muted);
		font-size: var(--text-meta);
		line-height: 1.4;
	}

	.presence.away {
		color: var(--faint);
	}

	.member-actions {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1) var(--space-4);
		margin-inline-start: calc(var(--space-2) * -1);
	}

	.text-action {
		min-height: var(--control);
		padding: 0 var(--space-2);
		color: var(--muted);
		font-size: 0.92rem;
		font-weight: 620;
		text-align: start;
	}

	@media (hover: hover) and (pointer: fine) {
		.text-action:hover:not(:disabled) {
			color: var(--ink);
			text-decoration: underline;
			text-underline-offset: 0.2em;
		}
	}

	.text-action:active:not(:disabled) {
		color: var(--ink);
	}

	.text-action.danger {
		color: var(--danger);
	}

	.text-action:disabled {
		opacity: 0.55;
	}

	.confirm {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-1) var(--space-4);
		padding: var(--space-2) var(--space-4);
		border: 1px solid var(--line);
		border-radius: var(--radius-md);
		background: color-mix(in oklab, var(--surface) 72%, transparent);
		color: var(--muted);
		font-size: var(--text-body);
		line-height: 1.45;
	}

	.confirm > span {
		min-width: 0;
		overflow-wrap: anywhere;
	}

	.confirm > .text-action:first-of-type {
		margin-inline-start: auto;
	}

	.removed-list {
		border-top: 1px solid var(--line);
	}

	.removed-list summary {
		display: flex;
		align-items: center;
		min-height: var(--control);
		color: var(--muted);
		font-size: var(--text-body);
		font-weight: 650;
		cursor: pointer;
		list-style: none;
	}

	.removed-list summary::-webkit-details-marker {
		display: none;
	}

	@media (hover: hover) and (pointer: fine) {
		.removed-list summary:hover {
			color: var(--ink);
		}
	}
</style>
