// The browser-tab title while music is loaded: `Title • Artist`.
//
// This file is dependency-free (no runes, no imports) so Node can run its unit
// tests directly. tab-title.svelte.ts wires it to the player and the document.
//
// Rules
// - A loaded track (playing or paused) shows `Title • Artist`, the same text
//   either way. Nothing loaded, signed out, a Party lease, or a guest page
//   shows whatever title the current route set.
// - Text only: no pause glyph, no marquee. At most 60 characters, cut on a
//   grapheme boundary with a single ellipsis.
// - Track and artist names are untrusted text. Control characters and bidi
//   overrides are removed; a name with right-to-left letters is wrapped in a
//   first-strong isolate so it cannot reorder the separator or its neighbour.

export const MAX_TAB_TITLE = 60;
const SEPARATOR = ' • ';
const ELLIPSIS = '…';
const FSI = String.fromCharCode(0x2068);
const PDI = String.fromCharCode(0x2069);

// Controls, line/paragraph separators and bidi marks/embeddings/overrides/
// isolates. Zero-width joiners stay: emoji sequences and Persian need them.
const STRIP = /[\p{Cc}\p{Zl}\p{Zp}؜‎‏‪-‮⁦-⁩]/gu;
// Hebrew, Arabic and its extensions, Syriac, Thaana, NKo, Samaritan,
// Mandaic, Arabic presentation forms, and the RTL supplementary scripts.
const RTL =
	/[֐-ࣿיִ-﷿ﹰ-﻿\u{10800}-\u{10FFF}\u{1E800}-\u{1EFFF}]/u;
/** The placeholders the queue uses when a track has no artist. */
const PLACEHOLDER_SUBTITLES = new Set(['Song', 'Not downloaded']);

function clean(value: string | null | undefined): string {
	return (value ?? '').normalize('NFC').replace(STRIP, ' ').replace(/\s+/gu, ' ').trim();
}

function graphemes(value: string): string[] {
	if (typeof Intl !== 'undefined' && 'Segmenter' in Intl) {
		const segmenter = new Intl.Segmenter(undefined, { granularity: 'grapheme' });
		return Array.from(segmenter.segment(value), (part) => part.segment);
	}
	return Array.from(value);
}

function isolate(value: string): string {
	return RTL.test(value) ? `${FSI}${value}${PDI}` : value;
}

function cut(parts: string[], count: number): string {
	return parts.slice(0, count).join('').trimEnd();
}

export interface TitleSource {
	subtitle: string;
	track?: { artist?: { name: string } | null } | null;
}

/**
 * The artist for a queue item. The queue's subtitle reads `Artist · Album`
 * (or a placeholder), so a loaded Track is the better source; offline items
 * have none, and then the first subtitle segment is the artist.
 */
export function trackArtist(item: TitleSource): string {
	const fromTrack = clean(item.track?.artist?.name);
	if (fromTrack) return fromTrack;
	const first = clean(item.subtitle.split(' · ')[0]);
	return PLACEHOLDER_SUBTITLES.has(first) ? '' : first;
}

/**
 * `Title • Artist`, at most MAX_TAB_TITLE characters. The title wins the
 * budget; a long artist is cut with an ellipsis, and a title too long to leave
 * room for one drops the artist. Returns null when there is no usable title.
 */
export function composeNowPlaying(
	title: string | null | undefined,
	artist: string | null | undefined
): string | null {
	const name = clean(title);
	if (!name) return null;
	const by = clean(artist);
	const nameParts = graphemes(name);
	const byParts = by ? graphemes(by) : [];
	const room = MAX_TAB_TITLE - 1; // one cell reserved for the ellipsis

	if (byParts.length === 0) {
		return nameParts.length <= MAX_TAB_TITLE
			? isolate(name)
			: isolate(cut(nameParts, room) + ELLIPSIS);
	}
	if (nameParts.length + SEPARATOR.length + byParts.length <= MAX_TAB_TITLE) {
		return `${isolate(name)}${SEPARATOR}${isolate(by)}`;
	}
	const left = room - nameParts.length - SEPARATOR.length;
	if (left >= 2) {
		return `${isolate(name)}${SEPARATOR}${isolate(cut(byParts, left) + ELLIPSIS)}`;
	}
	return nameParts.length <= room ? isolate(name) : isolate(cut(nameParts, room) + ELLIPSIS);
}

/** Anything with a settable `title`; the real one is `document`. */
export interface TitleTarget {
	title: string;
}

/**
 * Composes `nowPlaying ?? routeTitle` onto a document without fighting the
 * router. Routes keep setting their own `<title>`; the controller learns each
 * new route title from the document itself (a MutationObserver calls
 * `observed()`), remembers it, and writes the song over it only while a track
 * is loaded. Writing a title back is the only thing it ever does, and it
 * recognises its own last write, so there is no loop.
 */
export class TabTitleController {
	#target: TitleTarget;
	#routeTitle: string;
	#applied: string;
	#nowPlaying: string | null = null;

	constructor(target: TitleTarget) {
		this.#target = target;
		this.#routeTitle = target.title;
		this.#applied = target.title;
	}

	/** The latest title a route set, whether or not a song is covering it. */
	get routeTitle(): string {
		return this.#routeTitle;
	}

	/** Set to the composed song title, or null to give the route its title back. */
	setNowPlaying(title: string | null): void {
		this.#absorb();
		this.#nowPlaying = title;
		this.#render();
	}

	/** Call when the document's title may have changed (a route navigated). */
	observed(): void {
		this.#absorb();
		this.#render();
	}

	/** Stop covering the route title for good. */
	stop(): void {
		this.setNowPlaying(null);
	}

	/**
	 * Anything on the document that is not our last write came from a route.
	 * Running this before every write also catches a route title that landed
	 * in the same tick as a track change and has not been observed yet.
	 */
	#absorb(): void {
		const current = this.#target.title;
		if (current !== this.#applied) this.#routeTitle = current;
	}

	#render(): void {
		const desired = this.#nowPlaying ?? this.#routeTitle;
		if (this.#target.title !== desired) this.#target.title = desired;
		this.#applied = desired;
	}
}
