# Personal Jellyfin music player — frontend specification

**Date:** 8 December 2026
**Status:** design research, pre-implementation. No application code was written.
**Evidence standard:** primary W3C, WebKit, Apple, web.dev, and Jellyfin documentation first; secondary sources only where the primary behavior is not documented or where a research finding is explicitly cited.
**Scope:** information architecture, responsive surfaces, discovery, recommendations, offline browsing, installed-PWA behavior, accessibility, and a phased feature/testing matrix.
**Working title:** **Music** (a short, native-like label; final name and icon are open).
**Inspected read-only:** `the standalone Radio checkout` — the existing Go + SvelteKit radio player. No Radio files were edited.

## Decisions at a glance

| Area | Decision |
| --- | --- |
| Navigation | Four destinations — Home, Search, Library, Queue — plus Settings and a persistent Now Playing surface |
| Library model | Albums / Artists / Genres / Songs; A–Z defaults; URL-restorable sort and filters |
| Filter set | Genre, decade, favorites, downloaded; album/artist are navigation scopes, not giant dropdowns |
| Recommendations | Up to 7 local, explainable shelves; no shelf without a visible reason; cold-start fallbacks |
| Offline | Saved metadata, search, filters, artwork, and queue; audio requires a connection unless downloaded later |
| PWA | `display: standalone`, iOS Share-sheet install, shell + catalog + artwork cache tiers, update prompt |
| Accessibility | 44 px primary targets, 320 px reflow, 200% text, no autoplay, APG seek slider, polite live status |
| Delivery | P0 shell → P1 library → P2 playback → P3 search/filters → P4 shelves → P5 offline/install → P6 hardening |

---

## 0. Product stance

This is a **personal** library player, not a shared station and not a Jellyfin web-client clone. The product should feel like a small native music app: open it, see your music, tap once, listen. It should still be honest about what it is: a web app that depends on a Jellyfin server, with a saved copy of the library for browsing when the network is poor or absent.

### Design principles

1. **Artwork leads, chrome recedes.** Use the existing Radio language: dark green-black canvas, warm off-white type, sage accent, album art as the dominant color source. Do not add a second visual brand.
2. **One clear next action per screen.** Play, Resume, or Shuffle. Everything else is secondary or in an overflow menu.
3. **Four destinations, no hamburger.** Home, Search, Library, Queue. Now Playing is a persistent surface, not a fifth tab. Settings lives in the header.
4. **Browse fast, decide late.** Search and filters narrow the library; playback controls stay available without navigating back.
5. **Recommendations explain themselves in plain language.** A shelf is allowed only if the app can say why it exists in one sentence, using signals the listener can recognize.
6. **Offline means browsing, not pretending.** Saved metadata and artwork remain usable; audio that is not on the device is clearly marked as requiring a connection.
7. **Native-like, not native-fake.** Respect safe areas, the iOS status bar, the lock screen, back gestures, text zoom, reduced motion, and the platform's install model. Do not imitate controls the platform already provides.

### Non-goals for the first release

- No social features, shared listening, voting, chat, or public profiles.
- No server-side recommendation model, third-party tracking, or "AI" branding.
- No offline audio downloads in the first release; only offline **browsing**.
- No lyrics, music videos, podcasts, audiobooks, or radio mode.
- No light theme, custom fonts, or theme editor. Dark only, system typography.
- No multi-step onboarding tour; first run is one server/sign-in form.
- No replacement for Jellyfin administration; library scans and metadata fixes stay in Jellyfin.

---

## 1. Evidence baseline

The requirements below are grounded in primary platform and accessibility documentation. Where a behavior is browser- or device-specific, it is marked as a verification item, not a promise.

| Topic | Requirement / finding | Source |
| --- | --- | --- |
| Touch targets | WCAG 2.2 SC 2.5.8 (AA) requires at least **24 × 24 CSS px**, or sufficient spacing; SC 2.5.5 (AAA) sets **44 × 44 CSS px**. This spec uses 44 px for primary controls and never below 24 px. | [W3C Target Size (Minimum)](https://www.w3.org/WAI/WCAG22/Understanding/target-size-minimum), [W3C Target Size (Enhanced)](https://www.w3.org/WAI/WCAG21/Understanding/target-size.html) |
| Reflow | Content must reflow to a **320 CSS px** viewport without two-dimensional scrolling, except for content that legitimately requires it. | [W3C Reflow](https://www.w3.org/WAI/WCAG22/Understanding/reflow.html) |
| Text resize | Text must be resizable to **200%** without loss of content or function. | [W3C Resize Text](https://www.w3.org/WAI/WCAG22/Understanding/resize-text.html) |
| Focus visibility | Keyboard focus must be visible and must not be entirely hidden by sticky headers, bottom bars, or sheets. | [W3C Focus Visible](https://www.w3.org/WAI/WCAG22/Understanding/focus-visible.html), [W3C Focus Not Obscured](https://www.w3.org/WAI/WCAG22/Understanding/focus-not-obscured-minimum.html) |
| Contrast | Body text **4.5:1**; large text **3:1**; controls and focus indicators **3:1** against adjacent colors. | [W3C Contrast (Minimum)](https://www.w3.org/WAI/WCAG22/Understanding/contrast-minimum.html), [W3C Non-text Contrast](https://www.w3.org/WAI/WCAG22/Understanding/non-text-contrast.html) |
| Audio control | If audio longer than 3 seconds autoplays, a mechanism must exist to pause/stop it or control volume independently. This spec avoids autoplay on launch. | [W3C Audio Control](https://www.w3.org/WAI/WCAG22/Understanding/audio-control.html) |
| Motion | Respect `prefers-reduced-motion`; do not make motion the only feedback. | [MDN prefers-reduced-motion](https://developer.mozilla.org/en-US/docs/Web/CSS/@media/prefers-reduced-motion) |
| Status messages | Search counts, save/download state, queue changes, and connection changes should be programmatically announced without stealing focus. | [W3C Status Messages](https://www.w3.org/WAI/WCAG22/Understanding/status-messages.html) |
| Character shortcuts | Single-character shortcuts must be remappable, disableable, or active only on focus. Prefer modifiers and non-character keys. | [W3C Character Key Shortcuts](https://www.w3.org/WAI/WCAG22/Understanding/character-key-shortcuts) |
| Seek slider | Use the APG slider pattern: `role="slider"`, min/max/now, human-readable `aria-valuetext`, keyboard support. | [WAI-ARIA APG Slider](https://www.w3.org/WAI/ARIA/apg/patterns/slider/) |
| Live regions | Use `aria-live="polite"` for ordinary updates; reserve assertive alerts for time-critical failures. | [MDN Live Regions](https://developer.mozilla.org/en-US/docs/Web/Accessibility/ARIA/Guides/Live_regions) |
| iOS standalone | `apple-mobile-web-app-capable`, status-bar style, title, `apple-touch-icon`, and optional startup images are the documented iOS web-app hooks. | [Apple Configuring Web Applications](https://developer.apple.com/library/archive/documentation/AppleApplications/Reference/SafariWebContent/ConfiguringWebApplications/ConfiguringWebApplications.html) |
| Safe areas | With `viewport-fit=cover`, use `env(safe-area-inset-*)` so content avoids the notch, rounded corners, and home indicator. | [WebKit iPhone X](https://webkit.org/blog/7929/designing-websites-for-iphone-x/), [MDN env()](https://developer.mozilla.org/en-US/docs/Web/CSS/env) |
| iOS install model | iOS/iPadOS has **no browser install prompt**; users add via the Share menu. WebKit says that on iOS 26 every site added to the Home Screen opens as a web app by default, and the user can turn that off. | [web.dev Installation](https://web.dev/learn/pwa/installation), [WebKit Safari 26](https://webkit.org/blog/17333/webkit-features-in-safari-26-0) |
| Display mode | `standalone` is the appropriate manifest mode. `display_override` is experimental; do not depend on it for the core experience. | [MDN display](https://developer.mozilla.org/en-US/docs/Web/Progressive_web_apps/Manifest/Reference/display), [MDN display_override](https://developer.mozilla.org/en-US/docs/Web/Progressive_web_apps/Manifest/Reference/display_override) |
| Service worker | Service workers require a secure context (HTTPS or localhost). | [MDN Service Worker API](https://developer.mozilla.org/en-US/docs/Web/API/Service_Worker_API), [MDN Secure Contexts](https://developer.mozilla.org/en-US/docs/Web/Security/Defenses/Secure_Contexts) |
| Storage model | Use IndexedDB for structured data and Cache Storage for request/response assets; use the Storage API to estimate quota and request persistence. | [web.dev Storage](https://web.dev/learn/pwa/offline-data) |
| iOS storage | Safari deletes script-writable storage after seven days of Safari use without interaction, but **Home Screen web apps are exempt from that 7-day cap**; they remain subject to quota pressure and eviction. Quotas are a share of disk, not a fixed 50 MB cap. | [WebKit Tracking Prevention](https://webkit.org/tracking-prevention), [WebKit Storage Policy](https://webkit.org/blog/14403/updates-to-storage-policy/) |
| Performance | Aim for **LCP ≤ 2.5 s**, **INP ≤ 200 ms**, **CLS ≤ 0.1** at the 75th percentile. | [web.dev Core Web Vitals](https://web.dev/articles/vitals) |
| Media keys / lock screen | Media Session API exposes metadata and action handlers for play/pause/seek/next/previous where the platform supports them. | [MDN Media Session API](https://developer.mozilla.org/en-US/docs/Web/API/Media_Session_API), [MDN setActionHandler](https://developer.mozilla.org/en-US/docs/Web/API/MediaSession/setActionHandler) |
| Navigation | Tab bars should represent top-level sections, stay visible, and preserve state; fewer tabs are easier to navigate. Search can be a tab. | [Apple HIG Tab Bars](https://developer.apple.com/design/human-interface-guidelines/tab-bars), [Apple HIG Search Fields](https://developer.apple.com/design/human-interface-guidelines/search-fields) |
| Search refinement | Prefer a broad initial search scope, then let people narrow with a scope bar or tokens. | [Apple HIG Search Fields](https://developer.apple.com/design/human-interface-guidelines/search-fields) |
| Audio UX | Respond to audio controls only when audio is active or in a clear audio context; do not repurpose standard controls. | [Apple HIG Playing Audio](https://developer.apple.com/design/human-interface-guidelines/playing-audio) |
| Jellyfin capabilities | Jellyfin exposes item filters (`genres`, artist/album-artist IDs, favorites, sort, search), similar items, and Instant Mix endpoints for songs, albums, artists, and genres. Jellyfin 12 makes recommendation sources configurable per library and can use ListenBrainz for similar artists. | [Jellyfin OpenAPI](https://api.jellyfin.org/), [Jellyfin 12.0](https://jellyfin.org/posts/jellyfin-release-12.0) |
| Explainable recommendations | Explanations can improve trust and forgiveness when recommendations feel unexpected; feature-based wording such as genre/era is understandable. Brief explanations help people with lower musical sophistication; explanations should be optional for people with low need for cognition. | [Afchar et al., AI Magazine 2022](https://onlinelibrary.wiley.com/doi/full/10.1002/aaai.12056), [Millecamp et al., UMUAI 2022](https://link.springer.com/article/10.1007/s11257-021-09304-9) |
| Multiple choices | Giving people several recommendations with descriptive or imagery-based explanations supported perceived autonomy more than a single opaque recommendation. | [CHI 2026 extended abstract](https://dl.acm.org/doi/full/10.1145/3772363.3799036) |

### What the Radio inspection contributes

| Radio pattern | What to carry forward | What to change for a library |
| --- | --- | --- |
| `global.css` tokens: `#151a18` canvas, `#f4f3ee` ink, `#bce5cf` accent, system font stack, 150 ms feedback easing | Reuse the palette, typography stack, focus ring, and reduced-motion guards | Add denser grid/list tokens; keep accent for playing/active states, not every action |
| `+page.svelte`: album art left, large title, waveform, one prominent Play control | Keep artwork-first hierarchy and a single primary control | Replace live waveform with a seek slider; add transport controls and queue |
| `TrackArtwork.svelte` + `art.ts`: generated disc/band fallback, palette hashing, ambient color sampling | Reuse the fallback artwork system and palette behavior | Cache thumbnails; avoid canvas sampling on cross-origin images without CORS |
| `ProgressBar.svelte`: `role="progressbar"`, percent, `aria-valuetext` | Keep the accessible progress pattern for non-seekable states | Use the APG **slider** pattern for seekable tracks |
| `mediaSession.ts`: metadata + play/pause/stop, intentionally no next/previous for live radio | Reuse metadata/artwork handling | Expose next/previous/seek actions for on-demand playback |
| `manifest.webmanifest`, `sw.js`, `offline.html`, `app.html` viewport/safe-area setup | Reuse the standalone shell, maskable icon, offline fallback, `viewport-fit=cover` | Add catalog cache, artwork cache, install flow, update prompt, and a richer offline screen |
| `UpNext.svelte` / `RecentlyPlayed.svelte`: 44–52 px controls, 67–82 px rows, visible labels, `aria-pressed`, `aria-live` | Keep large row targets and explicit state labels | Replace voting with private queue actions; keep row density high enough for library browsing |
| Copy style: “Next”, “Queue”, “On air”, “Tap to listen” | Short, sentence-case, verb-led copy | Use “Resume”, “Play”, “Shuffle”, “Saved”, “Connect to play” |

---

## 2. Information architecture

### 2.1 Destination model

Four top-level destinations, plus Settings and Now Playing:

| Destination | Purpose | Primary action | Persistence |
| --- | --- | --- | --- |
| **Home** | Resume, recent activity, explainable shelves, genres | Resume / Play | Scroll position per session |
| **Search** | Find anything; refine by type | Open result | Query and scope in URL |
| **Library** | Browse Albums / Artists / Genres / Songs | Play / Shuffle | Tab, sort, filters, view in URL |
| **Queue** | See what plays next; reorder or remove | Play / Pause | Queue persisted locally |
| **Now Playing** | Full player, artwork, seek, queue, favorite, download, share | Play / Pause | Sheet state; back closes it |
| **Settings** | Server, playback, offline storage, motion, about | — | Local settings |

**Why four destinations:** Apple's guidance is that tab bars should represent top-level sections and that fewer tabs are easier to navigate; tab bars should not be used for actions. A fifth “Now Playing” tab would duplicate the persistent mini player and waste the most valuable thumb area. Search earns a destination because it is the fastest path into a large personal library. See [Apple HIG Tab Bars](https://developer.apple.com/design/human-interface-guidelines/tab-bars).

### 2.2 Route map

Use real URLs so every screen is deep-linkable, shareable, restorable, and testable. Do not implement detail views as modal-only state.

| Route | Screen | Notes |
| --- | --- | --- |
| `/` | Home | Shelves; resume hero |
| `/search` | Search landing / results | `?q=&type=all\|songs\|albums\|artists\|genres` |
| `/library` | Library hub | Redirects to `/library/albums` |
| `/library/albums` | Album grid | `?sort=&genre=&decade=&fav=&down=&view=` |
| `/library/artists` | Artist grid | `?sort=&genre=` |
| `/library/genres` | Genre index | A–Z list or grid |
| `/library/songs` | Song list | `?sort=&genre=&decade=&fav=&down=` |
| `/album/[id]` | Album detail | Play/Shuffle; track list; related |
| `/artist/[id]` | Artist detail | Albums, singles/EPs, appears on, similar |
| `/genre/[id]` | Genre detail | Albums and artists |
| `/queue` | Queue | Current + next; reorder |
| `/now-playing` | Full player | Mobile sheet route; desktop panel/route |
| `/settings` | Settings | Account, playback, offline, motion, about |
| `/setup` | First-run server and sign-in | Not in navigation; shown when there is no session |
| `/offline` | Offline fallback | Only when the shell is unavailable or no cache exists |

**History rules**

- Back from a detail returns to the exact grid/list with scroll, tab, filters, and sort preserved.
- Back from Now Playing closes the player sheet, not the album behind it.
- Opening a track's “Go to album” pushes a new history entry; back returns to the player context.
- Filter changes use `pushState` on commit; search typing uses `replaceState` so every keystroke does not create a history entry.
- SvelteKit snapshots are appropriate for ephemeral state such as scroll positions and draft filter values; durable state belongs in the URL or IndexedDB. See [SvelteKit snapshots](https://svelte.dev/docs/kit/snapshots).

### 2.3 Screen-by-screen content placement

#### Home

| Zone | Content |
| --- | --- |
| Header | Desktop: wordmark and settings. Compact: wordmark and settings. Search is a sidebar/tab destination, not a duplicate header icon. No greeting, no carousel controls. |
| Hero | “Continue listening” — one album or track with artwork, title, artist, progress, **Resume**. If nothing is in progress, the hero is the first shelf. |
| Shelf order | Recently added → Recently played → Favorites → Because you played `<artist>` → More like `<album>` → Genres → Rediscover *or* Top artists this month (one, not both). Maximum **7 shelves** after the Continue hero. |
| Shelf card | Artwork, title, one-line subtitle (artist / reason / count). No year on the card; year lives in detail. |
| Footer | Last sync line (“Updated 2 h ago · 1,248 songs”) and a dismissible install card when applicable. |
| Empty | “No music yet. Add music in Jellyfin, then refresh.” with **Retry**. |

#### Search

| Zone | Content |
| --- | --- |
| Header | Sticky search field, autofocus on entry, **Cancel**; scope chips: All, Songs, Albums, Artists, Genres. |
| Pre-query | Recent searches (max 5, clearable) and genre shortcuts. |
| Results | One “Top result” card; then Songs (5 rows), Albums (horizontal), Artists (horizontal), Genres (chips), each with **See all**. |
| Status | “Searching…”, “18 results”, “No results” announced politely. |
| Empty | “Nothing matches ‘…’” with **Clear search**. |
| Keyboard | `Ctrl/Cmd + K` focuses search; `Escape` clears or leaves. No bare `/` shortcut unless remappable. |

#### Library

| Zone | Content |
| --- | --- |
| Header | “Library”; count (“1,248 songs · 96 albums”); **Shuffle** in overflow or toolbar. |
| Tabs | Albums / Artists / Genres / Songs. One segmented control, not nested tabs. |
| Toolbar | Sort dropdown; **Filter** button with active count; grid/list toggle for Albums and Artists. |
| Albums | Responsive square-art grid; title 2 lines, artist 1 line. |
| Artists | Image/initial tile, name, album count. |
| Genres | A–Z list or compact grid with counts. |
| Songs | Dense rows: artwork thumb, title, artist, album, duration, overflow. |
| Empty | “Your library is empty.” with a short explanation and **Refresh**. |

#### Album detail

| Zone | Content |
| --- | --- |
| Hero | Artwork (180–240 px phone, 280–360 px desktop); title; artist link; year · track count · total duration; genre chips; favorite/download/share in overflow. |
| Actions | **Play** (primary), **Shuffle**; overflow: Play next, Add to queue, Download, Go to artist, Share. |
| Track list | Disc headers for multi-disc albums; number, title, duration, favorite indicator, overflow. Current track has a non-color-only marker (icon + “Playing”). |
| Related | “More by `<artist>`” and “Similar albums” (Jellyfin Similar or local genre/era fallback). |
| Unavailable | “This album is not available.” with **Back** and **Retry**. |

#### Artist detail

| Zone | Content |
| --- | --- |
| Hero | Artist image or generated initial/gradient; name; “N albums · M songs”; **Play**, **Shuffle**. |
| Sections | Albums; Singles & EPs; Appears on; Similar artists. Hide empty sections. |
| Actions | Album cards open detail; overflow on each card for Play/Queue. |
| Empty | “No albums by this artist.” |

#### Genre detail

| Zone | Content |
| --- | --- |
| Header | Genre name; “N albums · M songs”; **Shuffle**. |
| Sections | Albums grid; Artists row. |
| Sort | A–Z / Recently added / Release year. No genre filter inside a genre. |
| Empty | “No music in this genre.” |

#### Queue

| Zone | Content |
| --- | --- |
| Current | Compact now-playing card: artwork, title, artist, progress, Play/Pause, Skip. |
| Next | Ordered list; each row has artwork, title, artist, duration, drag handle, **Move up/down**, **Remove**. |
| Footer | Total remaining time; **Clear queue** (confirm if more than 3 items). |
| Empty | “Queue is empty.” with **Shuffle library**. |

#### Now Playing

| Zone | Content |
| --- | --- |
| Artwork | Large, square, centered on phone; left or top on desktop. |
| Metadata | Title; artist link; album link; favorite. |
| Seek | Full-width slider with elapsed and remaining; 44 px hit area; keyboard operable. |
| Transport | Shuffle, Previous, Play/Pause (largest), Next, Repeat. |
| Secondary | Download, Add to queue, Share, Go to album/artist. Volume slider on desktop only. |
| States | Buffering, paused, playing, unavailable, offline, error. Copy explains the next action. |

#### First run / Setup

| Zone | Content |
| --- | --- |
| Header | Wordmark only; no navigation until signed in. |
| Form | Server URL; Quick Connect code or username/password; **Remember this device**. |
| Action | **Connect**; inline validation; no marketing carousel. |
| Errors | “Can’t reach this server”, “Check your sign-in”, “No music library found”; each with a recovery action. |
| After success | Sync the catalog, then land on Home. Explain install/offline later, not during setup. |

#### Settings

| Section | Content |
| --- | --- |
| Account & server | Server URL, signed-in user, sign out. No API keys in the browser. |
| Playback | Stream quality preference (if backend supports), resume behavior, autoplay off by default. |
| Offline | Storage used, last sync, downloaded items (later), **Clear cached library**, **Clear artwork**. |
| Appearance & motion | Dark theme only; “Reduce motion” follows system with optional override. |
| About | Version, source/licences, diagnostics toggle (off by default, sanitized when enabled). |

### 2.4 Data contract expectations

The frontend should consume a small, stable API from the same origin; it must not talk to Jellyfin directly with an API key. The backend researcher owns the exact shape, but the UI needs these capabilities:

| Capability | Minimum fields / behavior | Why |
| --- | --- | --- |
| Catalog snapshot / delta | revision, generatedAt, albums, artists, tracks, genres; pagination or `updatedAfter`; ETag support | First paint from cache; background reconciliation |
| Album | id, title, artist IDs/names, year, genre IDs, track count, duration, art URL, date added, favorite | Grid, detail, shelves |
| Artist | id, name, image URL, album IDs, genre IDs | Artist index/detail |
| Track | id, title, album ID, artist IDs, track/disc number, duration, genre IDs, favorite, play count, last played, stream URL/token | Rows, queue, playback |
| Genre | id, name, album/track counts | Genre index/detail |
| Search | `q`, types, limit/cursor; ranked results with type and subtitle | Search page |
| Filters | genre, decade/year range, favorite, downloaded, sort, view | Library toolbar |
| Playback | short-lived stream URL; progress reporting; next/previous | Audio and Media Session |
| Mutations | favorite/unfavorite; play event; queue is client-owned | Personal library state |
| Auth | same-origin session cookie; Quick Connect or server login; no Jellyfin API key exposed | Security and CORS |

Jellyfin itself supports the relevant primitives: `/Items` with `searchTerm`, `genres`, `artistIds`, `albumArtistIds`, `isFavorite`, and `sortBy`; `/Items/{itemId}/Similar`; and `/Items/{itemId}/InstantMix` (plus song/album/artist/genre Instant Mix routes). See [Jellyfin OpenAPI](https://api.jellyfin.org/). The backend should map these to the app's own IDs and never leak Jellyfin paths or tokens.

**MVP recommendation:** compute shelves on the client from the cached catalog and local play history. This keeps explanations inspectable, works offline, and avoids a server-side recommender. Use Jellyfin Similar/Instant Mix only as an optional source for “More like …”, with a local genre/era fallback.

---

## 3. Responsive surfaces

### 3.1 Breakpoints

| Name | Width | Primary shape |
| --- | --- | --- |
| Compact | 320–599 px | Single column; bottom tabs; mini player; full-screen Now Playing |
| Medium | 600–1023 px | Icon rail or compact sidebar; 3–4 column grids; bottom player |
| Expanded | 1024–1439 px | Full sidebar; 4–5 column grids; bottom player; optional right detail panel |
| Wide | ≥1440 px | Sidebar + content frame max ~1440 px; 5–6 column grids |

Test at **320 × 568**, **360 × 800**, **390 × 844**, **430 × 932**, **768 × 1024**, **1280 × 800**, and **1440 × 900**, plus 200% browser zoom. The 320 px case is a WCAG reflow requirement, not an edge case. See [W3C Reflow](https://www.w3.org/WAI/WCAG22/Understanding/reflow.html).

### 3.2 Desktop (Expanded / Wide)

```text
┌──────────────┬──────────────────────────────────────────────┐
│ Wordmark     │  Header: page title · settings               │
│ Home         │                                              │
│ Search       │  Content: shelves / grid / detail            │
│ Library      │                                              │
│ Queue        │                                              │
│              │                                              │
│ Offline · 2h │                                              │
├──────────────┴──────────────────────────────────────────────┤
│ [art] Title — Artist      ◀ ▶   ─────●──────   ♥  ⤢  Queue  │
└─────────────────────────────────────────────────────────────┘
```

- Sidebar: 232 px; wordmark 24 px; nav rows 44 px; active row uses accent text + 2 px leading bar; storage/sync status at the bottom.
- Content: max ~1200 px inside the sidebar; the app frame caps at ~1440 px; padding `clamp(1.5rem, 3vw, 3.5rem)`; 5–6 album columns at 1280+.
- Player bar: 72–80 px; 56 px artwork; title/artist; transport; seek; favorite; expand; queue. Seek fills the available middle space.
- Hover is an enhancement only. Every hover action has a visible focus and touch equivalent.
- Context menu on right-click is optional; the overflow menu is the canonical path.
- Keyboard: `Ctrl/Cmd + K` opens `/search` and focuses the field; Space play/pause when focus is not in a text field; Left/Right seek when the slider has focus; `Escape` closes sheet/menu. Do not add bare-letter shortcuts without a Settings toggle.

### 3.2.1 Medium (tablet)

- 72 px icon rail with labels on hover/focus; no full sidebar.
- 3–4 album columns; detail pages remain full-page rather than side panels.
- Bottom player bar 64 px; no persistent queue panel.
- Filter sheet or inline toolbar depending on width; test both at 768 px.
- Safe-area handling still applies in landscape; do not lock orientation.

### 3.3 Small phone (Compact)

```text
┌─────────────────────────────┐
│ Music                  ⚙    │  safe-area top
│                             │
│  [ Continue listening ]     │
│  [ art ]  Album             │
│           Artist   ▶ Resume │
│                             │
│  Recently added       See all│
│  [art] [art] [art] →        │
│                             │
│  Because you played X       │
│  [art] [art] [art] →        │
├─────────────────────────────┤
│ [art] Title — Artist  ▶  ⤢  │  mini player
├─────────────────────────────┤
│  Home   Search  Library  Queue│ bottom tabs + safe-area bottom
└─────────────────────────────┘
```

- Bottom tabs: 4 items, 56 px + `env(safe-area-inset-bottom)`; 24 px icons; 11–12 px labels; active accent; no labels hidden.
- Mini player: 64 px; 44 px artwork; title/artist; play/pause; tap anywhere else opens Now Playing. A 2 px progress line sits on top.
- Content scrolls behind the mini player? No: reserve `padding-bottom: calc(mini-player + tab-bar + safe-area + 1rem)` so the last row is reachable and focus is not obscured.
- Album grid: 2 columns at 320–430 px, 8–12 px gap; title 2 lines; artist 1 line.
- Track rows: 56–64 px; 44–48 px thumb; overflow button 44 px.
- Now Playing: full-screen sheet; artwork `min(78vw, 42svh)`; controls in one row; seek above controls; no volume slider (hardware buttons).
- Filters: bottom sheet, not a desktop-style sidebar; **Show N results** pinned above the safe area.
- Search: sticky field; 16 px input font to avoid iOS focus zoom; Cancel always visible.
- No hover-only controls, no drag-only reorder (provide move up/down), no multi-column tables.

### 3.3.1 Content priority by surface

| Content | Desktop | Small phone |
| --- | --- | --- |
| Identity / header | Wordmark + settings in sidebar/top bar | Wordmark + settings; Search is a tab |
| Continue listening | Hero left, artwork 280–360 px | Hero top, artwork 160–200 px |
| Shelves | 4–6 cards visible per row | 2–3 cards with a peek, horizontal scroll |
| Library toolbar | Inline sort/filter | Sticky toolbar; filter opens a sheet |
| Album detail | Art left, track list right | Art top, actions, then track list |
| Now Playing | Bottom bar; optional right panel | Mini player + full-screen sheet |
| Queue | Route or side panel | Queue tab/route |
| Settings | Sidebar/footer entry | Header gear/route |

The phone is not a shrunken desktop: the queue and player become full-screen surfaces, while the library keeps a single-column reading order. The desktop keeps playback persistent at the bottom so browsing and listening do not compete.

### 3.4 iOS installed PWA

- `display: standalone`; status bar `black-translucent`; top padding `max(1rem, env(safe-area-inset-top))`; bottom padding includes `env(safe-area-inset-bottom)`.
- The page background must extend under the status bar and home indicator; the content sits inside the safe area. See [WebKit iPhone X](https://webkit.org/blog/7929/designing-websites-for-iphone-x/).
- Add to Home Screen is manual. Since iOS 26, “Open as Web App” is the default when adding a site, and the user can turn it off. Show instructions only in a browser tab, never inside the installed app.
- WebKit documents the installed app's first-party data as isolated from Safari and exempt from the 7-day script-writable-storage cap, but it is still evictable under quota pressure. Do not promise permanence. See [WebKit Tracking Prevention](https://webkit.org/tracking-prevention).
- Lock screen / Control Center: Media Session metadata with 512 px artwork and play/pause; expose previous/next/seek where the platform supports them and verify every action on a physical device. Update `playbackState` and position state on every track change; clear on stop. See [MDN Media Session API](https://developer.mozilla.org/en-US/docs/Web/API/Media_Session_API).
- Background audio with the screen off is a **physical-device verification item**, not a launch promise. Test on a real iPhone in standalone mode, with Low Power Mode on and off.
- Use `100svh` / `100dvh`, not `100vh`. Handle the software keyboard with `visualViewport` for the search/filter sheets; keep the focused field visible.
- Use the History API for sheets so the iOS back gesture closes Now Playing/Filters before leaving the page. Do not intercept or block the edge-swipe gesture.
- Respect the iOS text-size setting and browser zoom; do not set `maximum-scale=1` or `user-scalable=no`. Radio's viewport is a good baseline: `width=device-width, initial-scale=1, viewport-fit=cover`.
- Splash: static `apple-touch-startup-image` assets matching `#151a18`, or a manifest background + icon. Avoid a white flash.
- Share: use the Web Share API with the canonical URL; fall back to copy link. Do not require an app account for sharing.
- Pull-to-refresh is optional; if added, keep it on Home/Library only and never reload the audio element or the Now Playing sheet.

### 3.5 Poor internet and offline

| Condition | UI behavior |
| --- | --- |
| Cached data available, network slow | Render cached shelves immediately; show a slim “Updating…” line, not a blocking spinner. |
| Cached data available, offline | “Offline · showing saved library” banner with last sync time; browsing, search, filters, and queue editing continue from cache. |
| No cache, offline | “Connect once to save your library for offline browsing.” with **Retry**. |
| Playback requested offline, not downloaded | Track/album shows **Connect to play**; do not spin forever. |
| Artwork missing | Generated fallback artwork from the track/album palette; never a broken-image icon. |
| Request timeout | 3–5 s network timeout, then cached content; retry with bounded backoff. |
| Server error | Specific message and **Retry**; keep cached content visible. |
| Auth expired | “Session expired. Sign in again.” Do not discard cached library until the user signs out. |
| Quota exceeded | “Storage is full. Remove cached artwork or free space.” Keep user state; evict artwork first. |

Rules:

- No layout shift when data arrives: reserve artwork aspect ratios and row heights.
- No blocking full-screen spinner after the first load. Skeletons only for uncached regions, with `aria-hidden="true"` and a polite status.
- Never show a “downloaded” badge for metadata-only cache. Use “Saved for offline browsing” for metadata and “Downloaded” only for audio actually on the device.
- Prefetch only on intent (hover/tap) and not when `navigator.connection.saveData` is true. Safari does not expose the Network Information API consistently; treat it as progressive enhancement.
- Throttle and debounce search; cancel stale requests; keep the last successful result set visible while refining.

### 3.6 Surface feature matrix

Legend: **M** = must ship in the first public version; **S** = should ship; **L** = later; **—** = not applicable.

| Feature | Desktop | Small phone | iOS installed | Poor net / offline |
| --- | --- | --- | --- | --- |
| Bottom tabs / sidebar nav | Sidebar | Bottom tabs | Bottom tabs + safe area | Cached shell |
| Mini player | Bottom bar | Mini player above tabs | Mini player + safe area | Shows “Connect to play” |
| Full Now Playing | Panel/route | Full-screen sheet | Full-screen sheet | Cached metadata; audio gated |
| Album/artist/genre browse | Grid + detail | Grid + detail | Grid + detail | Cached metadata + art |
| Search | Sidebar + `/search` | Sticky search | Sticky search | Local index, partial results |
| Filters/sort | Inline toolbar | Bottom sheet | Bottom sheet | Local filtering |
| Queue reorder | Drag + buttons | Buttons | Buttons | Local queue edits (phase 5) |
| Recommendations | 7 shelves | 7 shelves | 7 shelves | Cached shelves, marked stale |
| Offline browsing | M | M | M | M |
| Offline audio downloads | L | L | L | L |
| Install prompt | Browser prompt | Manual/share | Manual/share | — |
| Media Session | M | M | M | M (when playing) |
| Background audio | M | M | S (verify) | — |
| Push/badging | — | — | L | — |

---

## 4. Search, browse, and filters

### 4.1 Search model

- **One field, one index.** Search across track title, artist, album, genre, and (optionally) composer. Do not make people choose a category before typing.
- **Ranking:** exact title match → title starts-with → title word-prefix → artist/album starts-with → token match → genre match. Use `Intl.Collator` for locale-aware sorting; normalize case and strip diacritics for matching (store a normalized `searchText`).
- **Scope chips:** All, Songs, Albums, Artists, Genres. Default to All; keep the selected scope in `?type=`. This follows Apple's “broad scope first, then refine” guidance. See [Apple HIG Search Fields](https://developer.apple.com/design/human-interface-guidelines/search-fields).
- **Results grouping:** Top result; Songs (5); Albums (horizontal, 10); Artists (horizontal, 10); Genres (chips). Each group has **See all**.
- **Timing:** debounce 200 ms; show a polite “Searching…” status only after 300 ms; cancel stale requests. Local search should feel instant; server search should return within 400 ms.
- **Large libraries:** if the cached catalog exceeds ~10k tracks, use server search for the full result set and a local index for offline top results. Label partial offline results: “Offline search covers saved items.”
- **No fake combobox:** the search field plus a results list is simpler and more robust than an ARIA combobox with `aria-activedescendant` unless the team commits to the full APG pattern. If suggestions are added later, follow the combobox pattern completely.

### 4.2 Browse model

| View | Default sort | Available sorts | Filter scope |
| --- | --- | --- | --- |
| Albums | Title A–Z | Title, Recently added, Release year, Most played | Genre, Decade, Favorites, Downloaded |
| Artists | Name A–Z | Name, Recently added, Most played | Genre |
| Genres | Name A–Z | Name, Track count | — |
| Songs | Title A–Z | Title, Artist, Recently added, Most played, Duration | Genre, Decade, Favorites, Downloaded |
| Album detail | Disc/track order | — | — |
| Artist detail | Release year (newest) | Release year, Title | — |
| Genre detail | Title A–Z | Title, Recently added, Release year | — |

**Defaults:** Library is predictable A–Z; Home is freshness-led (“Recently added”). This avoids a library that reshuffles every time the user opens it.

**Paging:** load 60–100 items per batch. If using intersection-based incremental loading, also provide a visible **Load more** control for keyboard and screen-reader users; preserve scroll position on back.

### 4.3 Filter model

Keep the first release to four filters plus sort. More filters are a later, measured addition.

| Filter | Control | Values | URL |
| --- | --- | --- | --- |
| Genre | Single-select sheet/list | Genre names from the catalog | `genre=<id>` |
| Decade | Single-select chips | 2020s, 2010s, 2000s, 1990s, 1980s, Older | `decade=1990` |
| Favorites | Toggle | On/off | `fav=1` |
| Downloaded | Toggle | On/off (hidden until downloads exist) | `down=1` |
| Sort | Dropdown / sheet | Per view | `sort=title` |
| View | Segmented icon toggle | Grid/list (albums/artists) | `view=grid` |

**Interaction**

- Desktop: inline toolbar under the header; genre and decade as compact selects; favorites/downloaded as toggle chips; active filters shown as removable chips.
- Phone: **Filter** button opens a bottom sheet with sections and a pinned **Show N results** button; **Reset** clears. The result count updates live inside the sheet.
- Active filters must be visible outside the sheet as chips with an “x”; a badge on the Filter button shows the count.
- “No results” includes the active filter summary and **Clear filters**.
- Filters combine with AND; multiple values within one filter (later) combine with OR.
- Filter state is URL-derived, so back/forward and shared links work. Search query typing uses `replaceState`; committed filters use `pushState`.

### 4.3.1 Contextual filters (album / artist / genre)

Album and artist are primarily **navigation scopes**, not giant dropdowns. Filtering by a specific album or artist is done by opening that album/artist or by using the search scope chips. This keeps the global filter sheet short and avoids two competing selection models.

| Context | Filter | UI | Rationale |
| --- | --- | --- | --- |
| Global search | Type: All / Songs / Albums / Artists / Genres | Scope chips | Broad first, then narrow; matches Apple's search-field guidance |
| Library → Songs | Genre, Decade, Favorites, Downloaded | Filter sheet | The four filters that actually partition a large song list |
| Artist detail | Release type: Albums / Singles & EPs / Appears on; Year | Segmented control + year chips | Keeps a prolific artist's page navigable without a global artist filter |
| Album detail | Disc (only for multi-disc albums) | Small disc chips | Track-list organization, not library filtering |
| Genre detail | Sort only | Dropdown | The genre is already the filter; adding another genre filter is confusing |

If explicit album/artist filters are required, they belong on the Songs view as searchable pickers opened from the filter sheet, not as 500-row `<select>` controls in the toolbar. Do not ship that until the simpler navigation-scope flow is measured.

### 4.4 Empty, loading, and error states

| State | Copy | Action |
| --- | --- | --- |
| First load, no cache | “Loading your library…” + skeleton | — |
| Empty library | “No music yet. Add music in Jellyfin, then refresh.” | **Refresh** |
| No search results | “Nothing matches ‘<query>’.” | **Clear search** |
| No filter results | “No songs match these filters.” | **Clear filters** |
| Offline, cached | “Offline · showing saved library. Updated 2 h ago.” | **Retry** |
| Offline, no cache | “Connect once to save your library for offline browsing.” | **Retry** |
| Server unreachable | “Can’t reach your server.” | **Retry**, **Settings** |
| Track unavailable | “This track isn’t available.” | **Next**, **Back** |
| Storage full | “Storage is full. Clear cached artwork to make room.” | **Manage storage** |

---

## 5. Personal recommendations

### 5.1 Principles

1. **Explain or omit.** Every personalized shelf has a one-sentence reason based on a signal the listener can recognize: a play, a favorite, a genre, a date, or a similar album.
2. **Several choices, not one oracle.** Show a shelf of 6–10 items, never a single “recommended for you” card. Multiple options with descriptive explanations supported perceived autonomy in the CHI 2026 study cited above.
3. **Local and inspectable.** Use local play history, favorites, catalog metadata, and optional Jellyfin Similar. Do not use an opaque model or third-party profile.
4. **Quiet personalization.** No “AI”, “smart”, “magic”, or confidence scores. Plain language: “Because you played…”, “New in your library”, “Not played in 3 months”.
5. **Cold start is honest.** Before there is enough history, show editorial/non-personal shelves (Recently added, Genres, All albums). Do not fabricate personalization.

### 5.2 Shelf catalogue

| Shelf | Trigger / rule | Items | Reason line | Dismissible |
| --- | --- | --- | --- | --- |
| **Continue listening** | Album/track progress 5–95%, last played ≤30 days, not completed | 1 hero | “You were 2 tracks into `<album>`.” | No (it is state, not a recommendation) |
| **Recently added** | `dateAdded` descending, ≤30 days | 8 | “New in your library.” | No |
| **Recently played** | Last played ≤14 days, dedupe by album/artist | 8 | “Played recently.” | Yes |
| **Favorites** | Favorite tracks/albums, newest first | 8 | “Albums and songs you liked.” | Yes |
| **Because you played `<artist>`** | Artist affinity from last 90 days; same artist + shared genre; exclude last 10 played tracks | 8 | “Because you played `<artist>`.” | Yes |
| **More like `<album>`** | Jellyfin Similar or local genre/era overlap; exclude same album and recent plays | 8 | “More like `<album>`.” | Yes |
| **Rediscover** | Last played >90 days ago, or added >90 days ago and never played; exclude recently played | 8 | “Not played in 3 months.” | Yes |
| **Genres** | Top 6 genres by play count last 90 days; fallback all genres | 6 | “Genres you play.” | No |
| **Top artists this month** (optional alternate) | Play count last 30 days; show after ≥5 plays; replaces Rediscover when it has more signal | 6 | “Most played this month.” | Yes |

**Home composition:** Continue listening is a hero, not one of the seven shelves. After it, show up to six core shelves — Recently added → Recently played → Favorites → Because you played → More like → Genres — plus **one** optional seventh: Rediscover **or** Top artists this month, whichever has more eligible items; ties go to Rediscover. Do not show both. If a shelf has fewer than 4 items, hide it (except Continue, which is a single hero). Genres is the only always-on discovery shelf in a cold-start library.

### 5.3 Composition rules

- **Dedupe:** an album/track appears once across the page; prefer the earlier, more specific shelf.
- **Diversity:** max 2 tracks per artist per shelf; max 1 album per artist per shelf.
- **Freshness:** recompute on play, favorite, sync, and app foreground; cache the result for the day with a deterministic seed so the page does not reshuffle on every navigation.
- **Stability:** a shelf should not change while the user is scrolling it. Recompute on the next Home visit or after a meaningful event.
- **Exclusions:** current track, unavailable items, the album currently open, and items dismissed via “Show less like this”.
- **Feedback:** “Why this?” opens a small sheet listing the signals (“You played this artist 4 times in the last month”; “Same genre: 1990s rock”). “Show less like this” reduces that artist/genre for 30 days and hides the shelf if it falls below 4 items.
- **No autoplay:** tapping a shelf item starts playback only on explicit tap. Do not autoplay a “recommended next” track.

### 5.4 Shelf UI contract

Keep the shelf model small and explicit so the UI cannot render a personalized shelf without a reason.

| Field | Required | Meaning |
| --- | --- | --- |
| `id` | Yes | Stable shelf identifier for dismissal and analytics-free debugging |
| `title` | Yes | Short shelf heading, e.g. “Because you played Björk” |
| `reason` | Yes for personalized shelves | One sentence shown under the heading; must match the data |
| `signals` | Yes for “Why this?” | Human-readable strings such as “Played 4 times in the last month” |
| `items` | Yes | 4–10 items; each item is `album`, `track`, `artist`, or `genre` with id, title, subtitle, art |
| `seeAllHref` | Optional | Link to the corresponding filtered library view |
| `dismissible` | Yes | Whether “Show less like this” is allowed |

If `reason` is empty, the shelf is non-personal (e.g. Recently added) or it must not render. The UI never invents a reason.

### 5.5 Explanation copy

Use one line under the shelf title; keep it specific, short, and grammatical.

| Shelf | Preferred copy | Avoid |
| --- | --- | --- |
| Because you played | “Because you played **Blonde**.” | “AI picked this for you.” |
| More like | “More like **In Rainbows**.” | “Similar items.” |
| Rediscover | “Not played in 3 months.” | “Forgotten gems!” |
| Recently added | “New in your library.” | “Fresh drops.” |
| Top artists | “Most played this month.” | “Your top artists, powered by…” |
| Favorites | “Albums and songs you liked.” | “Your taste profile.” |

The reason must correspond to actual data. If the app cannot compute the reason, it must not show the personalized shelf. This is both an honesty rule and a debugging aid.

### 5.6 Data and privacy

- Store play events locally: track/album/artist IDs, startedAt, endedAt, completed/skipped, source context (album, search, queue, shelf). Do not store raw search queries longer than needed for recent-search UI.
- Recommendations are computed on-device from the cached catalog and local history. No analytics or third-party calls.
- If Jellyfin is configured with ListenBrainz or another recommendation source, the frontend still talks only to the Jellyfin backend; that data flow is the server owner's configuration, not a browser call.
- If the backend later computes shelves, it must return the same `{ title, reason, signals }` contract and must not replace the local fallback. The UI never displays a reason the backend cannot substantiate.
- Signing out clears local play history, shelf dismissals, and cached personal data. A “Clear listening history” action in Settings is required.

### 5.7 Cold start and fallback

| History available | Home shows |
| --- | --- |
| 0 plays, 0 favorites | Recently added, Genres, All albums (A–Z) |
| 1–4 plays | Recently added, Recently played, Genres, Favorites if any |
| 5+ plays | Full shelf set, minus shelves with <4 items |
| Offline with cache | The last computed shelves, marked “Saved”; no recomputation that requires server data |
| No cache | Offline explainer with **Retry** |

---

## 6. Minimal UI specification

### 6.1 Visual language

Carry the Radio tokens; add only layout tokens. The result should look like the same product family, not a generic dashboard.

| Token | Value | Use |
| --- | --- | --- |
| `--bg` | `#151a18` | Page canvas, status bar, splash |
| `--ink` | `#f4f3ee` | Primary text |
| `--muted` | `#b2b4af` | Secondary text |
| `--faint` | `#989d98` | Metadata, timestamps (6.4:1 on canvas) |
| `--line` | `#f4f3ee24` | Dividers, card borders |
| `--line-strong` | `#f4f3ee40` | Hover/active borders |
| `--surface` | `#252b28` | Cards, inputs, secondary buttons |
| `--surface-hover` | `#343c37` | Hover/pressed surfaces |
| `--accent` | `#bce5cf` | Play, active tab, playing state, focus |
| `--accent-hover` | `#d9f2e4` | Accent hover |
| `--accent-ink` | `#142c20` | Text on accent |
| `--radius` | `0.9rem` | Album art, hero cards |
| `--radius-sm` | `0.6rem` | Buttons, rows, inputs |
| `--nav-width` | `14.5rem` | Desktop sidebar |
| `--tab-height` | `3.5rem` | Mobile bottom tabs |
| `--mini-player` | `4rem` | Mobile mini player |
| `--player-height` | `4.5rem` | Desktop player bar |
| `--frame-max` | `90rem` | App frame cap on wide screens; content inside the sidebar is narrower |

**Rules**

- One accent color. Do not use accent for every link or label; reserve it for the primary action, the active destination, and the playing state.
- No glassmorphism, no heavy shadows except the hero artwork; use 1 px lines and tinted surfaces.
- Ambient artwork tint is allowed on Home, Album, and Now Playing, not on Search/Library/Settings. It must never reduce text contrast.
- Color is never the only state indicator: use an icon, label, or `aria-pressed`.
- Dark only. `color-scheme: dark`. No light theme in MVP.
- System font stack: `-apple-system, BlinkMacSystemFont, system-ui, "Segoe UI", sans-serif`. No web font, no layout shift.

### 6.2 Typography

| Role | Size | Weight | Notes |
| --- | --- | --- | --- |
| Display / album hero | `clamp(2.1rem, 5vw, 4.5rem)` | 750 | `letter-spacing: -0.04em`, `line-height: 1.02` |
| Page title | `clamp(1.9rem, 4vw, 2.8rem)` | 720 | Same tracking |
| Section heading | `clamp(1.3rem, 2.4vw, 1.75rem)` | 700 | Shelf titles |
| Card title | `0.95–1.05rem` | 640 | 2-line clamp |
| Body | `0.95–1rem` | 400–500 | 1.5 line height |
| Meta / artist | `0.82–0.9rem` | 500 | Muted |
| Tab label | `0.68–0.72rem` | 600 | Uppercase? No; sentence case |
| Button | `0.9–1rem` | 650–700 | — |

Use `text-wrap: balance` for hero titles; `overflow-wrap: anywhere` for long titles; 2-line clamp on cards with the full title in the accessible name (not only a `title` attribute).

### 6.3 Layout and grid

- Page gutter: `clamp(1rem, 4vw, 3.5rem)`.
- Album grid: 2 columns at 320, 3 at 480, 4 at 768, 5 at 1024, 6 at 1280+; cap the tile width so very wide screens do not create tiny columns.
- Gap: 8–12 px phone; 16–24 px desktop.
- Rows: 56–64 px phone; 56 px desktop; 44 px minimum interactive area.
- Artwork: `aspect-ratio: 1`; `border-radius: var(--radius)`; `object-fit: cover`.
- Sticky elements: header (search), toolbar (sort/filter), mini player, tabs. Reserve scroll padding so focus is not obscured.
- Bottom padding on scroll containers: `calc(var(--mini-player) + var(--tab-height) + env(safe-area-inset-bottom) + 1rem)` on mobile; `calc(var(--player-height) + 1rem)` on desktop.
- Use `min-height: 100svh` / `100dvh`; avoid fixed heights that clip at 200% text.

### 6.4 Components

| Component | Required behavior |
| --- | --- |
| Shelf | Horizontal scroll with keyboard-focusable cards and a **See all** link; no auto-advance. Scroll snap is optional and disabled under reduced motion. |
| Album card | Link to album; artwork; title; artist; overflow (Play, Queue, Favorite, Download). Whole card is one target; the overflow is a sibling 44 px button, never nested inside the link. |
| Artist card | Link to artist; image/initial; name; album count. |
| Track row | Play on tap; number/art; title; artist; duration; favorite; overflow. Current track has icon + “Playing”. Do not wrap the row in a button that contains the favorite/overflow buttons; make the primary target and actions siblings. |
| Mini player | 64 px; artwork; title/artist; play/pause; tap opens Now Playing; progress line. |
| Full player | Artwork; metadata; seek slider; transport; secondary actions. |
| Seek slider | `role="slider"`; min 0, max duration; `aria-valuetext="1:23 of 3:45"`; arrow/Home/End/Page keys; 44 px hit area; visible thumb. A static waveform may sit behind the rail as decoration; it is never the only seek affordance. |
| Queue row | Drag handle (desktop) + move up/down buttons; remove; 44 px targets; announce moves. |
| Filter sheet | Sections; live result count; Show N results; Reset; focus trap; return focus. |
| Segmented tabs | `role="tablist"` only if panels are real; otherwise use links with `aria-current="page"`. Do not fake tabs. |
| Toast / status | Polite live region; no focus steal; auto-dismiss after 4–6 s unless it contains an action. |
| Empty state | One sentence, one action, no illustration required. |
| Skeleton | Reserved dimensions; `aria-hidden`; one polite “Loading…” status. |

### 6.5 Player states

| State | Visible copy | Control state |
| --- | --- | --- |
| Idle (nothing selected) | “Choose something to play.” | Play disabled or hidden |
| Loading / buffering | “Buffering…” | Play shows spinner/aria-busy |
| Playing | Title + artist; “Playing” icon | Pause |
| Paused | Title + artist; “Paused” | Play |
| Seeking | Time updates; no announcement every tick | Slider focused |
| Ended | “Finished” / next track | Play next or replay |
| Offline, not downloaded | “Connect to play.” | Play disabled; Retry/Connect |
| Unavailable | “This track isn’t available.” | Skip / Back |
| Error | “Playback stopped. Retry.” | Retry |
| Autoplay blocked | “Tap to play.” | Play |
| Session expired | “Session expired. Sign in again.” | Sign in |

**No autoplay on launch.** Restore the last queue and track paused; require an explicit tap. This is native-like (Apple Music does not start playing on launch) and avoids WCAG 1.4.2 audio-control problems.

### 6.6 Copy deck

| Context | Copy |
| --- | --- |
| Primary | **Play**, **Pause**, **Resume**, **Shuffle** |
| Queue | **Play next**, **Add to queue**, **Move up**, **Move down**, **Remove**, **Clear queue** |
| Library | **Albums**, **Artists**, **Genres**, **Songs**, **Filter**, **Sort**, **Show results**, **Reset** |
| Offline | **Offline · showing saved library**, **Updated 2 h ago**, **Connect to play**, **Retry** |
| Downloads (later) | **Download**, **Downloading…**, **Downloaded**, **Remove download** |
| Empty | **No music yet**, **Nothing matches**, **Queue is empty** |
| Errors | **Can’t reach your server**, **This track isn’t available**, **Storage is full** |
| Recommendation | **Because you played …**, **More like …**, **New in your library**, **Not played in 3 months**, **Why this?** |

Style: sentence case, no exclamation marks, no jargon (“cache”, “sync”, “index”, “API”), no “AI”. Say what happened and what to do next.

### 6.7 Motion

- Feedback: 150 ms, `cubic-bezier(0.16, 1, 0.3, 1)`.
- Sheet: 280–320 ms transform/opacity; no bounce that delays input.
- Artwork crossfade: 200–300 ms; disable under reduced motion.
- Progress: update every 250–500 ms; no transition that makes the thumb lag.
- Ambient gradient: CSS only, no `requestAnimationFrame` loop. Pause when the page is hidden.
- `prefers-reduced-motion: reduce`: no ambient animation, no sheet spring, no artwork fades, no waveform. Keep state changes instant.
- Do not animate layout properties; use transform/opacity.

### 6.8 Artwork and imagery

- Reuse the Radio fallback: color field, diagonal band, disc, center cut; deterministic palette from the track/album ID. This guarantees a good-looking card even when Jellyfin has no image.
- Same-origin artwork proxy with width parameters (`?w=160|320|640`) and `srcset`; lazy-load below the fold; `fetchpriority="high"` for hero/Now Playing.
- Cache thumbnails in Cache Storage; full-size art only for the current album/hero or downloaded items.
- Ambient colors: sample a small same-origin thumbnail on canvas; if CORS taints the canvas, fall back to the stored palette. Radio already does this; keep the guard.
- `alt=""` when the title is adjacent and the artwork is decorative; otherwise an accessible name such as “Album art for `<album>` by `<artist>`”.
- Reserve aspect ratio to prevent CLS; show the fallback immediately, then fade in the image on load.

---

## 7. Accessibility acceptance criteria

This is the release gate, not a polish pass. Test with keyboard, VoiceOver (iOS), and at least one desktop screen reader (NVDA or VoiceOver macOS).

| Area | Requirement | How to verify |
| --- | --- | --- |
| Landmarks | `header`, `nav`, `main`, `footer`; one `h1` per page; logical heading order | DOM/accessibility tree |
| Skip link | “Skip to content” first focusable; visible on focus | Keyboard Tab |
| Route change | Focus moves to the new `h1` or main container; page title announced | VoiceOver/NVDA after navigation |
| Focus visibility | 2 px accent outline, 3 px offset; visible on art and dark surfaces | Keyboard through every screen |
| Focus not obscured | Sticky header, mini player, tabs, and sheets never fully cover the focused control; `scroll-padding` set | Tab through lists near the bottom |
| Target size | Primary controls ≥44 × 44 px; absolute minimum 24 × 24 px with spacing | Measure with DevTools |
| Reflow | No horizontal page scroll at 320 px; grids collapse; sheets fit | 320 px viewport, 200% zoom |
| Text resize | No clipped labels or controls at 200%; no fixed-height text containers | Browser zoom 200% |
| Contrast | Body 4.5:1; large text 3:1; controls/focus 3:1 | Contrast checker on tokens and states |
| Non-color state | Playing, favorite, downloaded, active tab all have icon/text/`aria-pressed` | Grayscale screenshot |
| Seek slider | `role="slider"`, min/max/now, `aria-valuetext`, keyboard support | APG slider checks |
| Progress (non-seekable) | `role="progressbar"`, percent, `aria-valuetext`; not focusable | Screen reader |
| Buttons | Icon-only buttons have accessible names; toggles use `aria-pressed` | Accessibility tree |
| Live regions | Track change, play/pause, search count, queue changes, offline status announced politely; no per-second announcements | VoiceOver/NVDA |
| Dialogs/sheets | `aria-modal`, labelled, focus trap, Escape closes, focus returns | Keyboard |
| Queue reorder | Move up/down buttons, not drag-only; announce new position | Keyboard + screen reader |
| Reduced motion | `prefers-reduced-motion` disables ambient/fades/sheet spring; no essential info lost | OS setting |
| Forced colors | Controls remain visible in Windows High Contrast / forced-colors | Emulation |
| Audio control | No autoplay on launch; pause always available; volume not the only control | Manual |
| Shortcuts | No bare-letter shortcuts, or a Settings toggle/remap; `Ctrl/Cmd+K` search; Space play/pause only outside inputs | Keyboard |
| Language | `lang="en"`; track/album titles in their own language where known | DOM |
| Touch | 44 px targets, 8 px spacing; no hover-only actions | Phone |
| Zoom | `viewport` allows zoom; no `maximum-scale=1` or `user-scalable=no` | Mobile Safari |
| Status messages | Save/download/favorite/queue confirmations use `role="status"` and do not steal focus | Screen reader |

**Contrast check:** measured against the canvas, `--ink` is 15.9:1, `--muted` 8.4:1, `--faint` 6.4:1, and `--accent` 12.8:1. The remaining risk is state colors placed over artwork or ambient tints; test text over sampled art and never put body text directly on a busy image.

---

## 8. Native-like PWA and offline browsing

### 8.1 Manifest

Illustrative manifest (final icon filenames and shortcuts depend on the asset pipeline):

```json
{
  "id": "/",
  "name": "Music",
  "short_name": "Music",
  "description": "Your personal Jellyfin music library.",
  "start_url": "/",
  "scope": "/",
  "display": "standalone",
  "orientation": "any",
  "background_color": "#151a18",
  "theme_color": "#151a18",
  "categories": ["music", "entertainment"],
  "icons": [
    { "src": "/icons/icon-192.png", "sizes": "192x192", "type": "image/png", "purpose": "any" },
    { "src": "/icons/icon-512.png", "sizes": "512x512", "type": "image/png", "purpose": "any" },
    { "src": "/icons/icon-maskable-512.png", "sizes": "512x512", "type": "image/png", "purpose": "maskable" },
    { "src": "/icons/icon.svg", "sizes": "any", "type": "image/svg+xml", "purpose": "any" }
  ],
  "shortcuts": [
    { "name": "Search", "url": "/search", "icons": [{ "src": "/icons/search-96.png", "sizes": "96x96" }] },
    { "name": "Favorites", "url": "/library/songs?fav=1" }
  ]
}
```

Notes:

- `display: standalone` is the right mode for a music player. `display_override` is experimental; do not make it a dependency. See [MDN display_override](https://developer.mozilla.org/en-US/docs/Web/Progressive_web_apps/Manifest/Reference/display_override).
- Manifest shortcuts are not consistently supported on iOS; treat them as an Android/desktop enhancement.
- Icons: 192, 512, maskable 512, SVG; `apple-touch-icon` 180 × 180, opaque, no transparency.
- Icon direction: a new mark in the same sage-on-dark language (abstract disc/stack), not the Radio receiver glyph; the Radio icon belongs to the station product.
- No logo or wordmark watermark over album art. The artwork is the identity; the app icon lives in the launcher and favicon.
- The manifest name should match the Home Screen label; “Music” is intentionally generic. If the product gets a distinct name, keep `short_name` ≤12 characters.

### 8.2 iOS meta tags

Illustrative meta set; startup-image files must be generated for the actual device matrix:

```html
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover" />
<meta name="theme-color" content="#151a18" />
<meta name="color-scheme" content="dark" />
<meta name="apple-mobile-web-app-capable" content="yes" />
<meta name="apple-mobile-web-app-status-bar-style" content="black-translucent" />
<meta name="apple-mobile-web-app-title" content="Music" />
<link rel="apple-touch-icon" sizes="180x180" href="/icons/apple-touch-icon.png" />
<link rel="apple-touch-startup-image" href="/launch/390x844.png" media="(device-width: 390px) and (device-height: 844px) and (-webkit-device-pixel-ratio: 3)" />
```

- `apple-mobile-web-app-capable` remains useful for older iOS versions; keep it even though iOS 26 defaults Home Screen sites to web apps. See [Apple Configuring Web Applications](https://developer.apple.com/library/archive/documentation/AppleApplications/Reference/SafariWebContent/ConfiguringWebApplications/ConfiguringWebApplications.html).
- `black-translucent` lets the canvas extend under the status bar; pair it with `env(safe-area-inset-top)` and sufficient contrast.
- Keep the manifest `theme_color` static (`#151a18`); update `meta[name="theme-color"]` to the tinted chrome color on album/Now Playing, and restore it on leave, as Radio does.
- Startup images are optional but reduce the white flash. Radio already ships a full set; reuse the generation approach rather than hand-maintaining dozens of files.
- Do not add `user-scalable=no` or `maximum-scale=1`.

### 8.3 Service worker and cache tiers

| Tier | Storage | Contents | Strategy | Eviction |
| --- | --- | --- | --- | --- |
| **App shell** | Cache Storage | `index.html`/fallback, JS, CSS, icons, manifest, offline page | Precache on install; cache-first for immutable hashed assets; network-first for navigation with offline fallback | Versioned; delete old caches on activate |
| **Catalog metadata** | IndexedDB | Albums, artists, tracks, genres, counts, date added, favorites, last sync, revision | Load cache first; fetch delta/snapshot in background; reconcile by revision | Keep; clear on sign-out/server change |
| **Artwork thumbnails** | Cache Storage | 160/320 px thumbnails, hero 640 px | Stale-while-revalidate; lazy cache on view | LRU; cap ~250 MB; evict artwork first |
| **User state** | IndexedDB | Queue, play history, shelf dismissals, settings | Read/write local; sync favorites when online | Keep; clear on sign-out |
| **Audio downloads** (later) | OPFS/IndexedDB + object URLs | Explicitly downloaded tracks | Explicit download; verify checksum; delete on request | User-managed; never automatic |

Why this split: IndexedDB is for structured, searchable data; Cache Storage is for request/response assets. Both are asynchronous and available to workers. See [web.dev Storage](https://web.dev/learn/pwa/offline-data) and [web.dev Caching](https://web.dev/learn/pwa/caching).

Key caches by build hash, server + user, and catalog revision. On activate, delete caches that are not part of the current build; keep the catalog cache until a successful replacement sync completes.

**Service worker rules**

- Register only in a secure context; HTTPS is required except localhost. See [MDN Service Worker API](https://developer.mozilla.org/en-US/docs/Web/API/Service_Worker_API).
- Do not put authenticated API responses in the static precache. Namespace runtime caches by server + user and clear them on sign-out.
- Do not cache audio streams. Range requests and live segments are network-only.
- Navigation: network-first with a short timeout, then cached shell. If the shell is unavailable, serve `/offline`.
- API: network-first; the app writes successful catalog responses to IndexedDB. On failure, serve the cached entity. Do not serve stale data silently: expose `lastSyncedAt` and show the offline banner.
- Artwork: stale-while-revalidate; cache only successful same-origin responses; respect `Cache-Control` where present.
- Update: a new service worker waits; show “Update ready” with **Reload**. Do not call `skipWaiting()` during playback. Activate on the next cold launch or explicit reload.
- Clear caches on sign-out and on server URL change; keep a “Clear cached library” action in Settings.

### 8.4 Offline browsing UX

**What works offline**

- App shell and navigation.
- Cached album/artist/genre/song metadata.
- Search and filters over the cached index (partial if the library is truncated).
- Artwork thumbnails already cached.
- Queue viewing and editing (local).
- Recommendations computed from cached data; marked “Saved”.

**What does not work offline**

- Streaming audio that is not downloaded.
- Library refresh, favorite sync, auth, and new artwork.
- Jellyfin Similar/Instant Mix calls; fall back to local genre/era.

**Offline screen**

```text
You’re offline
Showing your saved library. Last updated 2 h ago.
[ Browse saved library ]  [ Retry ]
```

If there is no cache: “Connect once to save your library for offline browsing.” Do not show a blank page or a browser error.

**Staleness and auth**

- Load the cached snapshot before waiting on a session or network check. Do not gate offline browsing on a live auth call; gate playback and mutations instead.
- Refresh on launch, visibility change, reconnect, and after mutations; do not poll on a fixed interval.
- Always show `lastSyncedAt` in Settings and on the offline banner.
- If the catalog revision changes after reconnect, reconcile without a full reload; keep scroll position.
- If an entity was deleted on the server, remove it on the next successful sync and explain “This album was removed from your library” if the user is viewing it.

### 8.5 Install flow

| Surface | Behavior |
| --- | --- |
| Chromium (desktop and Android) | Listen for `beforeinstallprompt`; show a single **Install** button in Settings and a dismissible Home card after 3 sessions. Do not prompt on first visit. |
| iOS/iPadOS tab | No prompt exists. Show “Add to Home Screen” instructions in Settings/Home after 3 sessions: open Share, choose **Add to Home Screen**, keep **Open as Web App** on. Describe the steps; do not draw an arrow at a fixed Share-button location (iOS 26 layouts vary). |
| Installed (standalone) | Hide install UI. Show “Installed” in Settings. |

Detection: `matchMedia('(display-mode: standalone)').matches` **or** `navigator.standalone === true` (iOS). Include `navigator.maxTouchPoints > 0` before showing iPhone-specific instructions, because iPad Safari can report a desktop user agent.

### 8.6 Update flow

1. New service worker installs and waits.
2. App shows a non-blocking “Update ready” status with **Reload**.
3. If audio is playing, the copy says “Update after this track” and does not force a reload.
4. On reload, the new worker activates, old caches are deleted, and the app restores the queue and scroll.
5. On the next cold launch, activate automatically if the user ignored the prompt.

This avoids the classic PWA failure where an update reloads mid-track. See [web.dev Updating assets](https://web.dev/learn/pwa/update).

### 8.7 Media Session

- Metadata: title, artist, album, artwork at 96/128/192/256/384/512 px, absolute URLs.
- Actions: `play`, `pause`, `stop`, `previoustrack`, `nexttrack`, `seekbackward`, `seekforward`, `seekto`.
- `setPositionState({ duration, playbackRate, position })` on seek/track change; clear on stop.
- `playbackState`: `playing` / `paused` / `none`.
- Do not install handlers for actions the app cannot perform; catch unsupported actions. See [MDN setActionHandler](https://developer.mozilla.org/en-US/docs/Web/API/MediaSession/setActionHandler).
- On iOS, the lock screen artwork and controls are a key native-like signal; verify on a physical device.

### 8.8 Storage limits and eviction

- Request `navigator.storage.persist()` after install or the first favorite; show the result in Settings (“Kept on this device” vs “Best effort”).
- Use `navigator.storage.estimate()` to show usage/quota; warn at 80% of the app's self-imposed cap.
- Set a default artwork cache cap of **250 MB**; allow “Clear artwork” without touching metadata or queue.
- Handle `QuotaExceededError` explicitly: evict least-recently-used artwork, retry once, then tell the user.
- Do not promise offline data permanence. WebKit documents that installed web apps are exempt from the 7-day cap, but all origins remain subject to quota pressure and eviction. See [WebKit Storage Policy](https://webkit.org/blog/14403/updates-to-storage-policy/).
- On iOS, do not rely on a fixed 50 MB number; quotas are a share of disk and can vary. See [web.dev Storage](https://web.dev/learn/pwa/offline-data).

---

## 9. Phased delivery and testing matrix

### 9.1 Phases

| Phase | Deliverable | Exit criteria | Explicitly not in scope |
| --- | --- | --- | --- |
| **P0 — Shell and design system** | Routes, layout, tokens, icons, manifest, offline page, safe-area handling | App installs; 320 px no horizontal scroll; safe areas correct; no console errors; Lighthouse installable | Data, playback |
| **P1 — Library read** | Setup/sign-in, API client, IndexedDB catalog, Albums/Artists/Genres/Songs, album/artist/genre detail, cached first paint | Sign-in errors handled; 1,000 albums render from cache in <1 s; all routes deep-link; empty/error/offline states; no layout shift | Playback, search, shelves |
| **P2 — Playback and queue** | Audio element, play/pause/seek/next/prev, queue, Now Playing, Media Session | Play/pause/seek/next/prev work; lock screen metadata; queue survives reload; no autoplay | Search, recommendations |
| **P3 — Search and filters** | Search page, ranking, scope chips, library filters, sort, URL state | Local search <150 ms for 5k tracks; filters restore from URL; zero-result state; keyboard operable | Personalized shelves |
| **P4 — Home and recommendations** | Shelves, explanations, dismissals, cold start | Max 7 shelves; every personalized shelf has a reason; cold start works; no duplicates | Offline downloads |
| **P5 — Offline, install, update** | Service worker strategies, offline browsing, install flow, update prompt, storage settings | Offline reload; cached browse/search; install on iOS/Android/desktop; update prompt; quota handling | Offline audio |
| **P6 — Hardening** | Accessibility, performance, error taxonomy, cross-device QA | Axe zero critical; keyboard + VoiceOver pass; CWV budgets met; 320/200% pass | New features |

### 9.2 Feature / surface matrix

| Capability | Desktop | Small phone | iOS standalone | Poor net / offline | Phase |
| --- | --- | --- | --- | --- | --- |
| Shell + navigation | M | M | M | M | P0 |
| Album/artist/genre browse | M | M | M | M (cache) | P1 |
| Album/artist/genre detail | M | M | M | M (cache) | P1 |
| Playback | M | M | M | S (downloaded only, later) | P2 |
| Queue | M | M | M | M (local) | P2 |
| Search | M | M | M | M (partial offline) | P3 |
| Filters/sort | M | M | M | M (local) | P3 |
| Recommendations | M | M | M | S (saved shelves) | P4 |
| Offline browsing | M | M | M | M | P5 |
| Install flow | M | M | M (manual) | — | P5 |
| Update prompt | M | M | M | M | P5 |
| Media Session | M | M | M | M (while playing) | P2 |
| Background audio | M | M | S (verify) | — | P2/P6 |
| Offline audio downloads | L | L | L | L | Post-MVP |

### 9.3 Test matrix

Tooling: Playwright CLI for deterministic browser fixtures and viewport checks; axe-core for automated accessibility; Lighthouse/WebPageTest for Core Web Vitals; a physical iPhone for standalone, lock-screen, background-audio, and storage checks; VoiceOver/NVDA for manual screen-reader passes. Browser emulation is not proof of iOS PWA behavior.

| # | Test | Desktop | Small phone | iOS standalone | Poor net / offline |
| --- | --- | --- | --- | --- | --- |
| 1 | 320 px reflow, no horizontal page scroll | — | Required | Required | — |
| 2 | 200% zoom, no clipped controls | Required | Required | Required | — |
| 3 | Keyboard tab order, focus visible, no traps | Required | Optional | Optional | — |
| 4 | VoiceOver/NVDA announces route, track, queue, status | Required (NVDA/VO) | Required (VO) | Required (VO) | — |
| 5 | Seek slider arrows/Home/End, `aria-valuetext` | Required | Required | Required | — |
| 6 | Queue reorder via buttons, announcement | Required | Required | Required | Required |
| 7 | Reduced motion: no ambient/fades/spring | Required | Required | Required | — |
| 8 | Forced colors / high contrast | Required | Optional | Optional | — |
| 9 | Cold start with no cache | Required | Required | Required | Required (offline explainer) |
| 10 | Warm start from cache, no layout shift | Required | Required | Required | Required |
| 11 | Search 0/1/10k results; stale request cancellation | Required | Required | Required | Required (partial) |
| 12 | Filters + sort restore from URL/back | Required | Required | Required | Required |
| 13 | Play/pause/seek/next/prev + lock screen | Required | Required | Required (physical) | — |
| 14 | No autoplay on launch; resume paused | Required | Required | Required | — |
| 15 | Offline reload → cached browse → reconnect | Required | Required | Required | Required |
| 16 | Install: Chrome/Edge prompt; iOS Share steps | Required | Required (Android) | Required | — |
| 17 | Update ready → reload → queue restored | Required | Required | Required | Required |
| 18 | Quota exceeded → evict art → retry | Required | Required | Required | — |
| 19 | Sign out clears personal cache | Required | Required | Required | — |
| 20 | Slow 3G: cached first paint, no blocking spinner | Required | Required | Required | Required |
| 21 | Server 5xx / timeout / auth expired | Required | Required | Required | Required |
| 22 | Track unavailable / removed from library | Required | Required | Required | Required |
| 23 | Large library 10k tracks: search, scroll, memory | Required | S | S | S |
| 24 | Text truncation: long titles/artists, screen reader full name | Required | Required | Required | — |
| 25 | Share sheet / copy link | Required | Required | Required | — |

### 9.4 Performance budgets (proposed)

| Metric | Budget | Notes |
| --- | --- | --- |
| LCP | ≤2.5 s | 75th percentile, mobile 4G; cached first paint ≤1 s |
| INP | ≤200 ms | Search, filter, play/pause |
| CLS | ≤0.1 | Reserved artwork/rows |
| Initial route JS | ≤180 KB gzip | Excluding artwork; route chunks ≤60 KB |
| Search latency | ≤150 ms local / ≤400 ms server | 5k-track local index |
| Artwork thumbnail | ≤40 KB | 160/320 px, AVIF/WebP where supported |
| First viewport images | ≤500 KB | Lazy-load the rest |
| Memory | ≤150 MB | 10k-track catalog on a mid-tier phone |
| Cache cap | 250 MB artwork | User-clearable; metadata separate |

These are design targets, not platform guarantees. Verify with Lighthouse/WebPageTest and real devices; see [web.dev Core Web Vitals](https://web.dev/articles/vitals).

### 9.5 Phase acceptance details

**P0**

- All four destinations reachable in one tap/click; active state visible and announced.
- Safe-area padding on iPhone; no content under the home indicator or notch.
- Installable manifest; maskable icon renders correctly; offline page served when the shell is unavailable.
- 320 px and 200% zoom pass.

**P1**

- Cached catalog paints before the network responds; a visible “Updating…” status follows.
- Album/artist/genre pages work by URL; back restores grid scroll and filters.
- Artwork fallback appears immediately; no broken images; no CLS.
- Empty library, unreachable server, auth expired, and no-cache offline states are distinct.

**P2**

- Play/pause/seek/next/prev; seek slider keyboard; time labels correct.
- Queue persists across reload; current track survives a route change; no duplicate queue entries.
- Media Session metadata/artwork/actions; lock screen controls verified on a physical iPhone.
- No autoplay; playback resumes only on explicit tap.

**P3**

- Search across title/artist/album/genre; scope chips; top result; grouped results.
- Local search under 150 ms for 5k tracks; stale responses cannot overwrite newer queries.
- Filters combine correctly; URL round-trips; clear/reset works; zero-result copy.
- Keyboard-only search and filter flow.

**P4**

- Every personalized shelf has a reason that matches its data.
- No more than 7 shelves; no duplicate items; no artist flooding.
- Cold start shows non-personal shelves; personalized shelves appear only after enough history.
- Dismiss/“Show less like this” persists; “Why this?” is readable by screen readers.

**P5**

- Offline reload serves the shell; cached library browses; search/filters work locally.
- Install flow works on Chrome/Edge and iOS Share; no install UI inside standalone.
- Update prompt does not interrupt playback; reload restores queue.
- Storage usage shown; clear cache works; quota error handled.

**P6**

- Axe/Lighthouse accessibility: zero critical issues.
- Keyboard, VoiceOver, 200% zoom, reduced motion, forced colors pass.
- CWV budgets met at the 75th percentile; no long tasks >200 ms on search/filter.
- Every error state has a recovery action.

---

## 10. Dependencies, risks, and open questions

### Dependencies

1. **Backend API contract** — catalog snapshot/delta, search, filters, playback session, favorite mutation. The frontend spec assumes these exist; the backend researcher owns their shape.
2. **Auth model** — same-origin session cookie, Quick Connect or server login. Never expose a Jellyfin API key to the browser, and never log tokens, cookies, or signed stream URLs.
3. **Artwork proxy** — same-origin, resizable, cacheable; required for canvas color sampling without tainting.
4. **Playback transport** — direct Jellyfin stream vs backend proxy; CORS, token lifetime, range requests, and codec support must be settled before P2.
5. **Service worker build integration** — versioned asset manifest and update flow; the app shell must be generated with hashed asset names.
6. **Test fixtures** — a seeded library (small, medium, 10k tracks), missing artwork, multi-disc albums, long titles, non-Latin scripts, no-history and heavy-history profiles.

### Risks

| Risk | Impact | Mitigation |
| --- | --- | --- |
| Backend API not ready | Frontend blocked after P0 | Define the contract early; mock with fixtures; keep the client adapter isolated |
| iOS background audio differs from Safari tab | “Native-like” promise fails | Physical-device gate in P2; do not market background playback until verified |
| Storage eviction | Offline library disappears | Persist request; cache metadata cheaply; re-sync on reconnect; never promise permanence |
| Large library | Search/scroll/memory degrade | Pagination/delta; server search above 10k; virtualize long lists; measure |
| Sparse history | Recommendations look empty or fake | Cold-start shelves; minimum item counts; no personalized shelf without a reason |
| PWA install discoverability on iOS | Few installed users | Clear, non-nagging Share instructions after 3 sessions; show value before asking |
| Auth/CORS | Playback or artwork fails | Same-origin proxy; short-lived stream URLs; no API key in client |
| Update reload during playback | Interrupted listening | Defer activation; “Update after this track”; restore queue |
| Offline mutations conflict | Lost favorites/queue changes | MVP offline is read-only browsing; local queue only; sync design in phase 5 |
| Text truncation | Screen reader loses full title | Accessible name includes full title; visual clamp is cosmetic only |
| Accent overuse | Visual noise, weak hierarchy | Accent only for play/active/playing; everything else neutral |

### Open questions

1. Final product name and icon: “Music” is a working label; does it need a personal name (e.g. “Anurag’s Music”)?
2. Auth: Jellyfin Quick Connect, username/password through the backend, or reverse-proxy SSO?
3. Is the library single-user only, or will household profiles arrive in a later phase?
4. Playback: direct Jellyfin stream, backend proxy, or both? Which codecs must work on iOS Safari?
5. Offline audio downloads: ever in scope? If yes, what is the storage budget and codec strategy?
6. Are playlists part of MVP, or is the queue enough? Jellyfin playlists would add a fifth library tab later.
7. Should “Recently added” use Jellyfin `DateCreated` or file metadata date? The UI copy must match the chosen field.
8. Should the app read Jellyfin’s “favorite” flag or keep a local favorite? Prefer Jellyfin as source of truth with optimistic local cache.
9. What is the maximum realistic library size (tracks/albums) for the first release?
10. Does the user want a visible “downloads” section in MVP, or only offline browsing?
11. Should recommendations include “Top artists this month”, or is that too much for a minimal Home?
12. Is a desktop right-hand “Now Playing” panel better than a bottom bar for the primary use case? The spec defaults to a bottom bar for consistency and space.

### Gaps

- No primary source defines how a **standalone iOS web app** handles long-form background audio in every iOS 26 configuration; this must be tested on a physical device.
- Jellyfin 12 changed `GetItems` behavior when filters are requested; the backend must confirm the exact query semantics for its version. See [Jellyfin 12.0](https://jellyfin.org/posts/jellyfin-release-12.0).
- WebKit’s quota category for Home Screen web apps is not stated unambiguously in the storage-policy post; treat all quotas as ceilings and handle eviction. Secondary sources disagree on whether installed apps get the browser 60% quota or the 15% “other app” quota.
- There is no single official PWA install-prompt pattern for iOS; the Share-sheet instructions are a platform constraint, not a standardized API.
- Recommendation research supports explanations generally, but does not prescribe the exact shelf mix for a personal library; the shelf rules here are a product hypothesis to test.

---

## 11. Source register

### Accessibility

- [WCAG 2.2](https://www.w3.org/TR/WCAG22/)
- [Understanding SC 2.5.8 Target Size (Minimum)](https://www.w3.org/WAI/WCAG22/Understanding/target-size-minimum)
- [Understanding SC 2.5.5 Target Size (Enhanced)](https://www.w3.org/WAI/WCAG21/Understanding/target-size.html)
- [Understanding SC 1.4.10 Reflow](https://www.w3.org/WAI/WCAG22/Understanding/reflow.html)
- [Understanding SC 1.4.4 Resize Text](https://www.w3.org/WAI/WCAG22/Understanding/resize-text.html)
- [Understanding SC 2.4.11 Focus Not Obscured](https://www.w3.org/WAI/WCAG22/Understanding/focus-not-obscured-minimum.html)
- [Understanding SC 2.4.7 Focus Visible](https://www.w3.org/WAI/WCAG22/Understanding/focus-visible.html)
- [Understanding SC 1.4.3 Contrast (Minimum)](https://www.w3.org/WAI/WCAG22/Understanding/contrast-minimum.html)
- [Understanding SC 1.4.11 Non-text Contrast](https://www.w3.org/WAI/WCAG22/Understanding/non-text-contrast.html)
- [Understanding SC 1.4.2 Audio Control](https://www.w3.org/WAI/WCAG22/Understanding/audio-control.html)
- [Understanding SC 2.2.2 Pause, Stop, Hide](https://www.w3.org/WAI/WCAG22/Understanding/pause-stop-hide.html)
- [Understanding SC 4.1.3 Status Messages](https://www.w3.org/WAI/WCAG22/Understanding/status-messages.html)
- [Understanding SC 2.1.4 Character Key Shortcuts](https://www.w3.org/WAI/WCAG22/Understanding/character-key-shortcuts)
- [WAI-ARIA APG Slider Pattern](https://www.w3.org/WAI/ARIA/apg/patterns/slider/)
- [MDN ARIA live regions](https://developer.mozilla.org/en-US/docs/Web/Accessibility/ARIA/Guides/Live_regions)
- [MDN prefers-reduced-motion](https://developer.mozilla.org/en-US/docs/Web/CSS/@media/prefers-reduced-motion)

### Platform / PWA

- [MDN Web App Manifest display](https://developer.mozilla.org/en-US/docs/Web/Progressive_web_apps/Manifest/Reference/display)
- [MDN Web App Manifest display_override](https://developer.mozilla.org/en-US/docs/Web/Progressive_web_apps/Manifest/Reference/display_override)
- [web.dev PWA Installation](https://web.dev/learn/pwa/installation)
- [web.dev PWA Caching](https://web.dev/learn/pwa/caching)
- [web.dev PWA Storage](https://web.dev/learn/pwa/offline-data)
- [web.dev PWA Updating assets](https://web.dev/learn/pwa/update)
- [web.dev PWA App design](https://web.dev/learn/pwa/app-design)
- [web.dev Core Web Vitals](https://web.dev/articles/vitals)
- [MDN Service Worker API](https://developer.mozilla.org/en-US/docs/Web/API/Service_Worker_API)
- [MDN Secure Contexts](https://developer.mozilla.org/en-US/docs/Web/Security/Defenses/Secure_Contexts)
- [MDN Media Session API](https://developer.mozilla.org/en-US/docs/Web/API/Media_Session_API)
- [MDN MediaSession.setActionHandler](https://developer.mozilla.org/en-US/docs/Web/API/MediaSession/setActionHandler)
- [MDN env()](https://developer.mozilla.org/en-US/docs/Web/CSS/env)
- [WebKit: Designing Websites for iPhone X](https://webkit.org/blog/7929/designing-websites-for-iphone-x/)
- [WebKit: Updates to Storage Policy](https://webkit.org/blog/14403/updates-to-storage-policy/)
- [WebKit: Tracking Prevention](https://webkit.org/tracking-prevention)
- [WebKit: Full Third-Party Cookie Blocking and More](https://webkit.org/blog/10218/full-third-party-cookie-blocking-and-more)
- [WebKit: Safari 26.0 features](https://webkit.org/blog/17333/webkit-features-in-safari-26-0)
- [Apple: Configuring Web Applications](https://developer.apple.com/library/archive/documentation/AppleApplications/Reference/SafariWebContent/ConfiguringWebApplications/ConfiguringWebApplications.html)
- [Apple HIG: Tab Bars](https://developer.apple.com/design/human-interface-guidelines/tab-bars)
- [Apple HIG: Search Fields](https://developer.apple.com/design/human-interface-guidelines/search-fields)
- [Apple HIG: Playing Audio](https://developer.apple.com/design/human-interface-guidelines/playing-audio)
- [Apple HIG: Layout](https://developer.apple.com/design/human-interface-guidelines/layout)
- [SvelteKit: Single-page apps](https://svelte.dev/docs/kit/single-page-apps)
- [SvelteKit: Snapshots](https://svelte.dev/docs/kit/snapshots)

### Jellyfin

- [Jellyfin OpenAPI](https://api.jellyfin.org/)
- [Jellyfin 12.0 release notes](https://jellyfin.org/posts/jellyfin-release-12.0)
- [Jellyfin music library docs](https://jellyfin.org/docs/general/server/media/music/)

### Recommendation research

- [Afchar et al., “Explainability in music recommender systems,” AI Magazine, 2022](https://onlinelibrary.wiley.com/doi/full/10.1002/aaai.12056)
- [Millecamp et al., “Knowing me, knowing you: personalized explanations for a music recommender system,” UMUAI, 2022](https://link.springer.com/article/10.1007/s11257-021-09304-9)
- [CHI 2026 extended abstract on conversational explanations and choice](https://dl.acm.org/doi/full/10.1145/3772363.3799036)

---

## Appendix A — Radio files inspected (read-only)

| File | Contribution |
| --- | --- |
| `frontend/src/lib/styles/global.css` | Palette, typography, focus ring, reduced-motion conventions |
| `frontend/src/routes/+page.svelte` | Artwork-first layout, hero, controls, safe-area handling, ambient tint |
| `frontend/src/lib/components/TrackArtwork.svelte` | Fallback artwork and image-loading behavior |
| `frontend/src/lib/art.ts` | Palette hashing, ambient sampling, chrome tint |
| `frontend/src/lib/components/ProgressBar.svelte` | Accessible progress semantics and time formatting |
| `frontend/src/lib/components/UpNext.svelte` | Row density, vote/toggle states, live region |
| `frontend/src/lib/components/RecentlyPlayed.svelte` | History disclosure pattern |
| `frontend/src/lib/player/mediaSession.ts` | Metadata/artwork and OS action handling |
| `frontend/static/manifest.webmanifest` | Standalone manifest, icons, categories |
| `frontend/static/sw.js` | Shell-only service worker, network-only rules |
| `frontend/static/offline.html` | Offline copy and visual tone |
| `frontend/src/app.html` | Viewport, theme color, safe-area baseline |
| `frontend/static/icons/icon.svg` | Icon language and accent usage |
| `docs/ARCHITECTURE.md`, `docs/DEVELOPMENT.md` | Runtime boundaries, browser verification limits, build/test workflow |

No files under `the standalone Radio checkout` were modified. The repository was inspected for visual, interaction, and platform patterns only.
