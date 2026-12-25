# Plan

## Release definition and maturity labels

Music is a personal Jellyfin player that feels installed on a phone and at home
on a desktop. Recommendations, Liked Songs, and offline downloads are core
product promises, not later extras.

| Stage | Label | What it proves | What it does not prove |
| --- | --- | --- | --- |
| Phase 0 | Scaffold | Contract-shaped fixtures, HTTP boundaries, shell, CI | Product behavior |
| Phase 1 | **Prototype vertical slice** | Real same-origin auth, catalog, search, direct play, Liked Songs, recommendations, responsive PWA | Downloads, transcode, production readiness, real-server behavior |
| Phase 2 | **Early-release downloads** | Track/album offline manifests, resume, partial albums, storage recovery | Mature multi-device storage, production approval |
| Phase 3 | **Release candidate** | Real Jellyfin gate, accessibility, performance, physical-device checks | Nothing is claimed beyond what the gate records |

The first public release must make these true:

1. Sign in with Jellyfin password or Quick Connect; no invented login.
2. Browse and search the real Jellyfin catalog through the app's own origin,
   with stable app-owned artist and genre IDs.
3. Play, pause, seek, and continue a queue without losing the player across
   routes.
4. Like a song and see it in the permanent Liked Songs destination, with
   Jellyfin as the only source of truth.
5. Get similar tracks from any seed, queue continuation, and Home shelves that
   explain themselves.
6. Download a single track or a complete ordered album, relaunch offline, and
   keep playing with resume.
7. Use the installed PWA on phone and desktop without layout jumps, broken
   back navigation, or controls hidden by safe areas.

**Phase 0 status:** reviewer GO recorded; `docs/fixtures.schema.json` and
`fixtures/seed/library.json` are published. Phase 1 product features start only
after the Phase 0 parity gate.

## Phase 0 — scaffold and HTTP fixtures

**Goal:** make the boundary buildable before either side writes product code.

**Fixture identity:** `docs/FIXTURES.md` is the exact source for artist-name
selection, NFKC/whitespace/lowercase normalization, stable app aliases, and
the separate `fakeUpstream` IDs. `docs/fixtures.schema.json` and
`fixtures/seed/library.json` are the canonical shared data. No fixture may
substitute `/Persons` IDs or a second normalization rule.

| Work | Owner | Exit |
| --- | --- | --- |
| Review `docs/API.md` and this plan | independent reviewer | written approval or concrete corrections |
| Freeze Phase 1 DTOs, errors, cookie/CSRF rules, projection IDs | parent | no open contract questions |
| Frontend fixture **app HTTP server** implementing `/api/v1` | frontend | browser runs against `fixtures/app` through the Vite proxy; cookies and CSRF behave same-origin |
| Backend fake **Jellyfin HTTP server** | backend | Go tests exercise login, projection, catalog, visibility, stream headers, favorites |
| Canonical schema and seed: `docs/fixtures.schema.json`, `fixtures/seed/library.json`; 6 artists, 6 albums (one multi-disc), 24 tracks, 4 genres, 2 users, 2 favorites per user, duplicate position, hidden album/track for user B, missing art, long/non-Latin titles | both | schema validates; fixture app and fake Jellyfin load the same seed and stable aliases |
| Projection proof | backend | fake Jellyfin person IDs differ from app `art-*` IDs; tests fail if code assumes `/Persons` IDs |
| Repo skeleton, root build targets, CI commands | parent | `make test`, `npm run check`, `npm run build` exist or are explicitly absent |
| Shell tokens, routes, and box skeleton | frontend | 320 px and 1440 px render without data; art/player/nav boxes reserved |
| Maturity labels and release gate documented | parent | no prototype claim is mistaken for production |

**Parity gates:**

- **Phase 0 parity:** `fixtures/seed/library.json` validates against
  `docs/fixtures.schema.json`; the frontend fixture app and backend fake
  Jellyfin load the same seed; stable app IDs and scenario expectations match.
  Source artist/genre normalization follows `docs/FIXTURES.md` exactly. Fake
  upstream IDs stay in `fakeUpstream`.
- **Phase 1 composed parity:** frontend calls the Go API; Go calls fake
  Jellyfin. The frontend fixture app is not in this path. This proves the real
  handler, projection, visibility guard, and playback state machine.
- Production still requires the pinned real Jellyfin gate. The reviewer signs
  off on Phase 0 fixtures before Phase 1 features start.

## Phase 1 — prototype vertical slice

**Scope**

Ranking detail: [recommendations.md](research/recommendations.md)
elaborates this plan; `docs/ARCHITECTURE.md` and `docs/API.md` win on conflict.

- Password login, then Quick Connect. Login returns success only; the client
  bootstraps `GET /auth/state`, which is the only CSRF source. Quick Connect is
  browser-bound, expiring, rate-limited, atomic, and idempotent.
- Bounded library projection with app-owned opaque artist/genre IDs; no
  `/Persons` ID assumptions. Visibility and type checks on every ID.
- Library, albums, artists, genres, songs, album/artist/genre detail, search,
  artwork, and a permanent `/library/liked` destination.
- App-owned artwork copies; no HTTP or service-worker cache of protected art
  URLs. Cross-tab account lifecycle.
- Direct playback and live compatible MP3 fallback, with a play session
  bound to the app session, track, source, and stable timebase. Return 415
  with a useful message if neither path is available.
- One persistent audio element, queue, mini player, Now Playing, Media Session.
- Favorites write-through and full cache reconciliation on success/failure.
- Home with nullable `continue` and All Albums fallback; similar, next, and
  feedback/history with shared exclusions and idempotent writes.
- Installable PWA shell with responsive navigation, cached Home/library pages,
  and update prompt.
- Empty, error, offline, expired-session, unavailable, and unsupported-format
  states.

**Explicitly not Phase 1**

- Track or album downloads, OPFS audio, background transfer, byte-level resume.
- HLS, local encoding, and whole-track playback preparation.
- Mature offline deduplication, multi-account storage isolation, quota recovery.
- Physical-device certification of background audio.
- Public social features (profiles, chat, voting), administration, or a second
  catalog. Party Rooms with private/public links and playlists are Phase 1.5+
  surfaces; see `docs/API.md`.

**Exit criteria**

- Phase 0 fixture parity passes. Phase 1 composed parity: the frontend calls
  the Go API, and Go calls fake Jellyfin. The frontend fixture app is not in
  the composed path. Both composed sides match `docs/API.md`.
- A fake Jellyfin artist/person ID differing from the app `art-*` ID does not
  break list, search, detail, art, tracks, albums, or filters.
- User B cannot read user A's hidden item through any ID route, mutation,
  stream, filter, or seed; the result is 404 or 403 as documented.
- Sign-in errors are generic; a wrong password never falls through to Quick
  Connect. A lost Quick Connect response checks `GET /auth/state` first, retries
  the original flow once, and concurrent completion creates one session and one
  upstream token.
- Play/pause/seek/next/previous work; a route change does not restart audio;
  queue and position survive reload; launch is paused.
- A direct stream returns 200/206/416/HEAD correctly; `ps` is required. Only
  `sequence` must increase: backward seeks lower `positionMs`, exact duplicates
  are 204, older sequences are 409 `conflict`, missing/foreign sessions are 403,
  replaced stream/progress is 409 `playback_replaced`, replaced stop is 204.
  Reconnect reuses a valid direct stream. It restarts a progressive stream
  at the saved absolute position without retrying the original codec.
- A format that cannot play directly uses compatible MP3 where Jellyfin
  permits it. If neither path is available, show a persistent error near
  the controls and leave the selected track visible.
- A heart writes through and appears in `/library/liked`; the track, album,
  Liked Songs, Home shelf, and recommendation caches reconcile on success and
  roll back on failure. Offline Liked Songs is read-only.
- The positive Home fixture has four cards per shelf and a non-null continue
  with `trackId` and `positionMs`; the cold fixture has `continue:null` and the
  All Albums fallback. Similar and next match their deterministic expected IDs.
- Every personalized shelf has a reason and signals; cold start shows honest
  shelves. Similar and next apply the same exclusions. Repeated feedback or
  history IDs do not duplicate effects.
- Ranking acceptance: cold start with existing favorites never claims play
  history; sparse genre/year tags stay neutral and do not fabricate a reason;
  feedback expires after 30 days; 100% of personalized shelves/responses have a
  matching reason and signal; zero eligible items omit the shelf; a tiny catalog omits a
  shelf rather than filling it with repeats; Liked Songs stays a Jellyfin-only
  read-only view offline. A future offline-like protocol is not a Phase 1
  dependency and must not block fixture parity.
- Cached Home and library pages render offline without a blocking spinner; the
  offline banner and last-sync time are visible.
- Cross-tab logout, account switch, or `session_revoked` stops playback,
  revokes art URLs, and purges account-scoped art/catalog/queue/playback.
  Downloads stay namespaced and inaccessible until the same account signs in.
- The shell passes the layout, box, and responsiveness gates below at 320, 390,
  768, 1024, 1280, and 1440 px.

### Recommendation engine status (9 December 2026)

The Phase 1 recommendation work is implemented in the Go service; seed
scenario ordering and fixture parity are maintained. The shipped engine has:

- a decayed per-user taste profile (default 90-day half-life), content TF-IDF,
  own-session co-occurrence, MMR diversity, bounded exploration, and computed
  reasons/signals;
- a fixed seed scorer with missing-genre neutrality, track-then-album genre
  fallback, and `Often played through` requiring at least two completes and a
  majority completion rate;
- newest-first `recently_played`, `more_like`, `rediscover`, `top_artists`, and
  `new_for_you` Home shelves;
- an offline replay/evaluation harness (`go run ./cmd/reco-eval`) and a
  background profile manager with a 90-day decision log.

Measured on the deterministic synthetic harness (seed 42, 64 users, 1,600
tracks, 120-day window):

| Surface | Ranker | NDCG@10 | Recall@20 | Hit@1 | Coverage |
| --- | --- | ---: | ---: | ---: | ---: |
| Home affinity | pre-hybrid baseline | 0.0095 | 0.0103 | 0.0000 | 0.0788 |
| Home affinity | hybrid | 0.0842 | 0.0170 | 0.3548 | 0.2031 |
| Next track | fixed / fused hybrid | 0.1588 | 0.2302 | — | 0.5392 |

Home NDCG@10 lift is +0.0747 with a paired-bootstrap 95% CI of
**[0.0507, 0.1018]** (lower bound positive). Next track is parity by
construction because the fixed top five is retained. Hybrid seed ranking on a
2,325-item catalog measured p50 7.7 ms and p95 9.2 ms on the host. These are
synthetic and offline numbers, not a claim about a household library.

Remaining follow-ups are tracked under Phase 2 below.

## Phase 2 — early-release downloads

**Scope**

- Single-track manifest with `durationMs`, versioned `art`, `bytes`, `sha256`,
  strong `ETag`, `contentType`, and a stable file URL.
- Complete-album manifest with versioned `art`, ordered tracks, and `missing`
  rows for permanently unavailable tracks. Preserve duplicate disc/track
  positions; order by `(disc, no, title, trackId)`.
- **Prototype limit:** download direct-playable sources first. The AAC/M4A
  artifact path is gated by the real Jellyfin run, never labelled lossless.
- OPFS part files, IndexedDB journal, per-account job lock and per-rendition
  lock, `Range`/`If-Range` resume, strict 206 offset/total/validator/length
  checks, digest verification.
- On 416 or validator mismatch, refresh the manifest and invalidate only the
  affected track. Completed siblings stay intact.
- Album status derived from verified tracks: `partial(n/m)`, `failed(k)`, or
  `complete`; `complete` never hides a missing row.
- Offline replay from `getFile()` and object URLs.
- Download, pause, resume, remove, and storage usage UI; reference-safe removal;
  per-account and global quota; cross-account resume isolation.
- Install-to-keep guidance on iOS; persistence request; quota handling.
- Artwork downloaded with the album manifest; no grey grid in airplane mode.

**Exit criteria**

- Download a track, kill the app, relaunch, verify, and play offline.
- Download a complete multi-disc album, relaunch offline, play in disc/track
  order, seek, and advance.
- Kill an album download mid-track, relaunch, resume only that track, and never
  re-download verified tracks.
- Force a stale 416/validator change: only the affected track re-downloads;
  completed siblings remain.
- A 206 with wrong offset, total, length, or ETag aborts that track and does not
  write a corrupt blob.
- Download a track individually, then its album: storage grows by the remaining
  tracks, not a duplicate.
- Delete the album but keep the individual track: the track still plays. Delete
  the individual track while the album remains: the album still plays.
- Offline advance over a missing track disables the row, skips it, and
  continues; no silent reorder.
- Two tabs cannot download the same rendition at once; cross-account state does
  not expose or delete the other account's audio.
- Transfer status changes (“Queued”, “Downloading 42%”, “Downloaded”,
  “Failed”) cause no layout shift.
- Chromium desktop and installed Android must pass; the iOS installed PWA must
  pass on a physical device before any iOS offline claim. A Safari tab is
  labelled “install to keep downloads”.

### Recommendation follow-ups (Phase 2)

Ordered by expected value; none blocks the Phase 2 download gate.

1. **Learned linear weights** trained on `rec_decision`, gated at 10,000
   decisions and 5 users. Keep the heuristic/hybrid fallback and a
   `MUSIC_RECO_LEARNED_WEIGHTS=off` switch, and compare in the offline harness
   before enabling. *Evaluated, not built:* cross-validated tuning on the replay
   gave no lift (see “Replay evidence and decisions not taken” in
   `docs/ARCHITECTURE.md`); the decision-count gate has not been reached.
2. **Item2vec or metadata embeddings** as one additional feature, gated by
   replay lift over TF-IDF. *Evaluated, not built:* no lift (the cross-listener
   form lost, the own-session form did nothing); evidence in ARCHITECTURE.
3. **Party group suggestions** with intersection visibility and aggregate
   reasons; a room member must only see tracks they can already access.
   *Design note written, not built* (after guest links settle); see
   “Party group suggestions” in `docs/ARCHITECTURE.md`.
4. **Playlist suggestions** — *done:* `GET /playlists/{id}/suggestions`, the
   collapsed *Suggested songs* section, fixture parity, and a replay entry
   (`docs/API.md`, `docs/ARCHITECTURE.md`).
5. **Optional time-of-day shelf** only if a measurable, honest signal exists.
6. **Audio/DSP spike** only if metadata and content replay prove insufficient.
7. **Clear-history / account-deletion UI** using `ClearRecommendationData` and
   the existing store clear path; logout alone must keep history.

## Phase 3 — release candidate hardening

- Real Jellyfin gate: pinned disposable Jellyfin 12.x, **two non-admin users**,
  **two tabs**, legal synthetic music and metadata, no household media.
- Verify password and Quick Connect, generic denials, policy checks, per-user
  visibility, favorites isolation, artwork account isolation and logout purge,
  direct-play 200/206/416/HEAD/If-Range, unsupported format 415, playback
  reports, cross-tab logout, and direct-source downloads.
- Mark-and-sweep deletion, revalidation, validator-change recovery,
  multi-account namespacing, full offline search over the cached catalog.
- Storage cap, quota recovery, artwork eviction, and clear-data actions.
- Accessibility: keyboard, VoiceOver/NVDA, 200% text, reduced motion, forced
  colors, focus not obscured.
- Performance: 10k-track library, search, scroll, memory, cold start.
- Physical device matrix: iPhone standalone, Android installed, Safari macOS,
  Chrome/Edge desktop.
- Operational runbook: data directory, keys, backup, Known Proxies, HTTPS.

**Production approval requires the pinned real Jellyfin gate.** Fixture-only
success is a prototype, not a release.

## Phase 1.5 — desktop library and playback

**Status (9 December 2026):** WS0 contract is written in `docs/API.md`,
`docs/ARCHITECTURE.md`, `docs/FIXTURES.md`, and
`frontend/src/lib/api/types.ts`. The desktop sidebar, playlists, Related
tracks, device-local queue state, and two-pane Now Playing are implemented;
the committed gates below remain the release evidence. Browser and
physical-device limits are stated in `docs/ARCHITECTURE.md`.

**Scope**

- Persistent desktop sidebar: wordmark, search link, four destinations,
  New playlist, Liked Songs, text-only playlist rows, account footer, and a
  persisted 72 px collapse. No global top bar.
- Two-pane Now Playing at ≥1024 with Up next and Related tabs; the
  existing phone layout keeps one column and no tabs.
- Complete desktop player bar: progress strip, shuffle, repeat `off|all|one`,
  volume/mute, queue, expand, and a more menu.
- Playlist list/detail in Library and playlist CRUD as Jellyfin user data:
  create (private by default), rename, visibility, delete, add tracks, remove
  an entry, move an entry, and save the current queue. No app membership table.
- Related tracks from the existing ranker with `include=tracks`, shown in the
  second right-panel tab.
- Desktop shell, a11y, CLS/INP, offline read-only, and no-regression checks.

**Workstreams and exact file ownership**

| WS | Owns (exact paths) | Does not touch | Depends on |
| --- | --- | --- | --- |
| **WS0 Contract** | `docs/API.md`, `docs/ARCHITECTURE.md`, `docs/PLAN.md`, `docs/FIXTURES.md`, `README.md`, `frontend/src/lib/api/types.ts` | implementation | owner approval |
| **WS1 Shell & sidebar** | `frontend/src/routes/+layout.svelte`, `frontend/src/lib/components/AppNav.svelte`, new `SidebarPlaylists.svelte`, new `SidebarAccount.svelte`, `frontend/src/lib/styles/global.css`, `frontend/src/lib/state/theme-palettes.ts`, new `frontend/src/lib/state/sidebar.svelte.ts`, new `frontend/src/lib/state/playlists.svelte.ts` | `player.svelte.ts`, `LibraryTabs.svelte`, `now-playing/**` | WS0, WS4 state, WS6 list API |
| **WS2 Playlists UI** | `frontend/src/routes/library/playlists/**`, `frontend/src/routes/playlist/[id]/**`, new `PlaylistCard.svelte`, `PlaylistHeader.svelte`, `PlaylistTrackRow.svelte`, `PlaylistDialog.svelte`, `PlaylistPicker.svelte`, `frontend/src/lib/components/LibraryTabs.svelte`, `frontend/src/lib/components/TrackActions.svelte` | `AppNav.svelte`, `+layout.svelte`, `now-playing/**` | WS0, WS6 API, WS7 fixtures, WS1 store methods |
| **WS3 Now Playing** | `frontend/src/routes/now-playing/+page.svelte`, new `NowPlayingPanel.svelte`, `NowPlayingTabs.svelte`, `RelatedPanel.svelte`, new `QueueList.svelte`, `frontend/src/routes/queue/+page.svelte` | `player.svelte.ts`, `PlayerBar.svelte`, `+layout.svelte` | WS4 state interface, WS6 API, WS7 fixtures |
| **WS4 Player bar/state** | `frontend/src/lib/components/PlayerBar.svelte`, `frontend/src/lib/state/player.svelte.ts`, new `frontend/src/lib/state/queue-order.ts`, new `PlayerMenu.svelte`, `VolumeControl.svelte`, `frontend/src/lib/components/icons.ts`, `Icon.svelte` | `TrackActions.svelte`, `now-playing/+page.svelte` | WS0; its own state interface lands first |
| **WS6 Playlists backend** | new `backend/internal/jellyfin/playlists.go`, new `backend/internal/api/playlists.go`, `backend/internal/api/api.go` (route registration), `backend/internal/jellyfin/fake/playlists.go`, `backend/internal/jellyfin/fake/handler.go`, tests | frontend | WS0 |
| **WS7 Fixtures** | new `fixtures/app/playlists.mjs`, `fixtures/app/server.mjs`, `fixtures/app/model.mjs`, `fixtures/app/test/contract.mjs` | backend | WS0 |
| **WS8 Desktop QA** | new `frontend/tests/desktop-shell.spec.ts`, `desktop-a11y.spec.ts`, `desktop-visual.spec.ts` | app files | WS1–WS4 runnable |
| **WS9 Playlist/queue tests** | `frontend/tests/playlists.spec.ts`, `queue-reorder.spec.ts`, `frontend/tests/unit/queue-order.unit.ts` | app files | WS2–WS4 |

Workstream labels keep their original numbers so concurrent agents' assignments
stay stable; WS5 has no remaining scope in this phase.

**Shared-file rules**

- `frontend/src/lib/api/types.ts` is WS0-owned and frozen before WS1–WS4
  start. Ask WS0 for a missing type; do not edit it in parallel.
- `icons.ts` and `Icon.svelte` are WS4-owned. WS4 lands `plus`, `volume`, and
  `mute` first; WS1/WS3 use existing icons.
- `global.css` is WS1-owned. WS4's player styles stay scoped; a shared class is
  added by WS1 first.
- `backend/internal/api/api.go` and fake `handler.go` are WS6-owned; WS6 owns
  route registration.
- `fixtures/app/server.mjs` and `model.mjs` are WS7-owned; WS2/WS3 do not edit
  fixtures.
- `TrackActions.svelte` is WS2-owned; the player menu is WS4-owned.
- Do not run two agents on `player.svelte.ts` or `+layout.svelte`.

**Sequence**

1. WS0 contract and types (done).
2. WS4 player state interface and pure queue-order helpers with unit tests.
3. WS4 icons and player-menu skeleton.
4. WS6 playlist reads/mutations + fake + tests.
5. WS7 fixture playlists and contract tests; `include=tracks` on similar.
6. WS1 shell/sidebar, WS4 player bar, WS3 queue extraction (parallel).
7. WS2 playlist pages/dialogs; WS3 two-pane Now Playing; integration of play
   context, Add to playlist, and Save.
8. WS8/WS9 browser, a11y, CLS/INP, offline, and no-regression checks.

**Exit criteria**

- `docs/API.md` and `types.ts` match both implementations; fixtures and Go
  agree. Backend gates (`gofmt`, `go vet`, `go test`, `go test -race`) and
  frontend gates (`npm run check`, `npm run build`, `npm run test:unit`,
  `npm test`) pass.
- 1440×900, 1280×800, 1024×768, and 1024×600 screenshots show the two-pane,
  the full player bar, and no clipping or page scroll on Now Playing.
- Playlists survive reload and appear in Jellyfin Web; a Jellyfin Web edit
  appears in Music after refresh. Shared and public playlists are read-only.
  Deleting a playlist never deletes tracks, and a non-owner delete returns 403
  without signing the user out.
- Save stores the current track plus upcoming items, caps at 500, and does not
  change playback.
- Related rows play and queue from the included Track; the default
  `/recommendations/similar` response shape is unchanged. The right panel has
  exactly two tabs: Up next and Related.
- Shuffle, repeat, and volume persist across reload on the device and do not
  run while a Party room lease is active.
- No app-side playlist membership table, no second `<audio>`, no hard-coded
  colors, no sticky hover on touch.
- Touch emulation, reduced motion, keyboard-only, offline read-only, and the
  existing desktop/mobile no-regression list pass.

## Parallel ownership

| Path | Owner | Rules |
| --- | --- | --- |
| `backend/**` | backend | Go service, Jellyfin client, projection, auth, catalog, playback, recommendations, downloads, tests |
| `frontend/**` | frontend | SvelteKit routes, components, player, offline store, service worker, fixture app |
| `fixtures/app/**` | frontend | HTTP fixture app implementing `/api/v1` |
| `backend/internal/jellyfin/fake/**` | backend | HTTP fake Jellyfin |
| `fixtures/seed/**` | shared | fixture JSON; parent approval |
| `docs/API.md` | shared | change first; both sides update together |
| `docs/ARCHITECTURE.md`, `docs/PLAN.md`, `README.md`, `AGENTS.md` | shared | parent approval |
| root `Makefile`, `Dockerfile`, `compose.yaml`, CI | shared | parent approval |

- Backend and frontend never import each other's code. The HTTP contract and
  fixture JSON are the only shared boundary.
- Backend owns `backend/go.mod`; frontend owns `frontend/package.json`.
- No agent edits the other side's files. Contract changes go through
  `docs/API.md` first, then a coordinated change.
- Independent review is required before Phase 0 exits and before any
  contract-breaking change merges.

## Shell and layout gates

These apply to mobile and desktop equally; a desktop window narrowed to 320 px
is a supported case.

| Gate | Requirement |
| --- | --- |
| Widths | 320, 390, 768, 1024, 1280, 1440 px; portrait and landscape |
| Navigation | Bottom tabs <600; icon rail 600–1023; sidebar ≥1024; active state visible and announced |
| Appearance | System, Light, and Dark persist and apply to the first paint |
| Player | One `<audio>`; mini/full/queue share state; route change does not restart; restored queue is paused |
| Geometry | Artwork `aspect-ratio:1`; 2-line title and 1-line subtitle reserved; fixed nav/player/progress heights |
| Boxes | Screenshot and DOM box checks for art, title, progress, player, and nav before/during/after loading and status changes |
| Search | Previous results stay visible while loading; `aria-busy` + slim progress; no skeleton flash |
| Recommendations | Shelf swaps atomically in a reserved slot; card count stable during a session; no mid-scroll removal |
| Transfer | Fixed badge and progress line; status text never changes row height |
| Routes | Real URLs; filters/sort in query; `/library/liked` deep link; back restores grid and scroll; Now Playing back closes the sheet |
| Safe areas | `env(safe-area-inset-*)`; content never under notch or home indicator; no zoom lock |
| Motion | 150–200 ms route/sheet; 200–300 ms art crossfade; reduced motion removes all of it |
| Focus | Visible 2 px ring; focus moves to new `h1`; sticky chrome never obscures focus |
| Offline | Inline connection status, cached browse, refresh on reconnect, and app updates in Settings |
| Account | Cross-tab logout/switch stops audio, revokes object URLs, purges old-account caches |
| Copy | Short and natural: “Play”, “Resume”, “Queue”, “Liked”, “Downloaded”, “Connect to play”, “This format can't play here”, “Skipped 2 tracks not downloaded”, “Update ready” |

### Budgets and measurement

| Metric | Budget | How |
| --- | --- | --- |
| CLS, every route | ≤ 0.05 | Playwright + `PerformanceObserver` layout-shift entries |
| CLS, player/nav on resize or status change | ≤ 0.02 | resize 320↔1440 and toggle transfer states |
| LCP, cached / cold mobile 4G | ≤ 2.0 s / ≤ 2.5 s | Lighthouse + WebPageTest or CDP throttling |
| INP | ≤ 200 ms | interaction traces for search, filter, play/pause |
| Local search, 5k tracks | ≤ 100 ms | fixture benchmark |
| Server search p95 | ≤ 400 ms | Go benchmark + API timing |
| Route transition | ≤ 200 ms | trace |
| Initial route JS | ≤ 180 KB gzip | build report |
| Long task on search/filter | none >200 ms | PerformanceObserver longtask |

A failed budget or box check is a release blocker, not a note. Record the device,
browser, network profile, and build hash with every measurement.

The Chromium fixture review (390 × 844, 150 ms RTT, 1.6 Mbps down,
750 kbps up, 4× CPU slowdown) measured cold LCP at 2.36–2.39 s and warm
LCP at 0.95–1.02 s in two runs each on the frontend fixture app. Resize and
offline-status CLS were 0. The cold Queue, Now Playing, Settings, and
Downloads pages went from a maximum CLS of 0.347 to 0 on the tested
390 and 1440 px viewports. The regression checks the first visible render
and the period after the boot screen is removed.

With the same throttle and a fresh, signed-in browser context, three cold
Home runs against the uncompressed embedded build measured 3.30–3.59 s
LCP. The previous compressed preview binary measured 2.66–2.91 s cold and
0.83–0.99 s cached in the embedded fixture. Cold load improved, but it still
exceeded the 2.5 s release budget in that build. The new shell and deferred
off-screen artwork candidate (`9404b28956c4`) measured 2.16–2.23 s cold and
0.76–0.79 s cached across three runs each under the same throttle. Home CLS
was 0 in all six runs. The same embedded candidate also recorded CLS 0 on
cold Queue, Now Playing, Settings, and Downloads at 390 and 1440 px.

A lab Event Timing pass on `9404b28956c4` under the same CPU/network throttle
observed 11 measured input-to-paint interactions at 16–40 ms while typing
and filtering Search, opening an album, and playing and pausing. This is a
small synthetic sample; field INP, large-library timing, true browser zoom,
and physical devices still need verification. The tested catalog and search
pages passed a separate 320 px check with root text set to 200%.

On `9404b28956c4`, HTTPS phone-WebKit emulation passed password sign-in,
Home and album navigation, direct MP3 playback and pause, the signed-in setup
redirect, reconnect refresh, and Now Playing artwork centering. A targeted
retry with the service worker disabled for request interception also passed
delayed artwork and a late playback-stop response during track switching.
The delayed-start race remained inconclusive because that WebKit test timed
out during sign-in. These are Linux browser-engine checks; physical iOS and
lock-screen playback remain open.

## Playback follow-ups

Prioritize queue rows that play directly without changing order, a clear
end-of-queue state with replay from the beginning when autoplay is off, and
resuming a valid track even when its album details fail to load. Separately,
test a progressive conversion delayed beyond the six-second stall watchdog:
startup grace and recovery after playback has begun are different cases.

Measure click or natural end → playback start response → first audio before
changing Jellyfin's stop/start ordering. Bounded recommendation preparation at
the last queue entry and recovery after returning to the app are follow-up
candidates. Verify wake and lock-screen behavior on physical devices.

## Party Mode

Shipped as shared listening rooms for Jellyfin-backed Music sessions, with
private rooms and public rooms that also admit guests without a Jellyfin
account. The current wire contract is `docs/API.md` and the identity/security
model is `docs/ARCHITECTURE.md`; this section tracks the shipped shape and
known non-goals.

- One authoritative room timeline: revision, current entry, play/pause anchor
  at server time, ordered entries (up to 500, duplicates preserved as separate
  entries), and an optional sanitized member-only play `context`. Clients get a
  snapshot plus SSE revision events and re-fetch after reconnect. Rooms survive
  a graceful or hard restart through SQLite persistence (hashes only for
  secrets; bounded outage catch-up).
- The member UI is one shared player, not a second Party screen: `/party` is a
  normal-shell hub (Invite, permissions/source, People, settings); the normal
  PlayerBar, Now Playing, Queue and library actions are routed to the room
  through `party-session` and `party-bridge`. Starting a party from the lobby,
  Play on sheet or player menu promotes the current queue or Radio stream and
  keeps playing; joining is the listener gesture and lands in shared Now
  Playing; ending returns the queue to the host's personal player. Shuffle and
  repeat are inert in a room, queue order and duplicate entries up to 500 are
  preserved, and permissions apply live. Anonymous guests keep the separate
  reduced shell. Radio↔personal switching preempts cleanly, shuffle survives
  Radio, and the PWA fails open/responsive on hanging or weak networks (request
  deadlines, cached fallback, single-flight background work, cached shell on
  navigation timeout).
- A room can be created empty or atomically seeded with a queue and playback
  anchor (`POST /party/rooms` with optional `source` and `queue`). Members edit
  through `POST …/queue/batch` (`replace`, `append`, `next`) under one room
  lock and revision bump; the single `POST …/queue` and guest
  `POST …/guest/queue` routes keep the one-click duplicate refusal. Host-only
  moderation/settings cover invite rotation, member removal and bans, host
  transfer, reordering and ending the room.
- Every member can add when `membersCanAdd` is true and write playback when
  `membersCanControl` is true (both default true; the host is always allowed).
  `membersCanControl:false` returns `403 forbidden` before entry, visibility or
  audio checks for non-host playback writes, including `ended`. Guests receive
  `permissions: {add, controlPlayback}` and never the member `context`.
- Each listener streams the current entry through their own authorized Music
  session: the original when their device supports it, otherwise a
  Jellyfin-converted progressive MP3 from the projected offset. A member who
  can play neither gets `415` on that request without affecting the room.
  Room audio never creates a personal playback session or report and never
  shares the host's token, catalog, favorites, history, recommendations, or
  downloads. A per-room timer advances the queue server-side.
- Shipped caps: 16 live rooms total and 2 per host, 8 members and 500 entries
  per room, 6 guests per public room and 8 public rooms, 64 event streams total
  / 4 per session, room audio of 16 direct streams total / 2 per member and 8
  progressive streams total / 1 per member, guest audio 2 streams per guest /
  12 per room / 32 process-wide, and a 4-hour room TTL. State persists in
  SQLite (`party_rooms` and its child tables).
- Public rooms are the per-room **public** setting (default private):
  expiring, revocable links; guests get a remembered display name and no
  Jellyfin session; signed-in users opening a public link join as members.
  Guest search uses opaque room-scoped tokens; guest queue/playback writes are
  bounded by Origin, CSRF, revision, bans, expiry and rate limits. Guest phone
  listening (`guestAudio`, on from link creation) streams the current and next
  entries through the host seat's upstream session, authorised only by the
  guest room cookie, with immediate revocation. A Jellyfin service account is
  not used. A separate public guest origin remains unimplemented and needs its
  own disposable-Jellyfin, capacity, and abuse gates. Group recommendations are
  also Phase 2.

The committed specs include fixture Party rooms, the Node contract suite and a
composed Go run against the fake Jellyfin. Physical iOS/Android handoff,
real-library rooms, and background continuity remain open, as listed in the
acceptance matrix.

## Acceptance matrix

Legend: **A** automated in Playwright, **M** manual browser, **P** physical
device required, **—** not claimed.

| Scenario | Chrome/Edge desktop | Safari macOS | Android installed | iOS Safari tab | iOS installed PWA |
| --- | --- | --- | --- | --- | --- |
| Cold start, empty cache | A/M | M | P | M | P |
| Cold start, warm catalog | A/M | M | P | M | P |
| Slow 3G/4G, stable shell | A | M | P | M | P |
| Search loading keeps previous results | A | M | P | M | P |
| Recommendation shelf replacement | A | M | P | M | P |
| Transfer status changes, no shift | A | M | P | M | P |
| Offline relaunch, downloaded album | A | M | P | — | P |
| Resize/orientation 320↔1440 | A | M | P | P | P |
| Back/forward, filters, scroll, Liked Songs | A | M | P | P | P |
| Reduced motion, route/sheet/art | A | M | P | P | P |
| Forced buffering, pause, visibility change | A | M | P | P | P |
| Disconnect/reconnect during playback | A | M | P | P | P |
| Compatible MP3 conversion and 415 when unavailable | A | M | P | P | P |
| Two tabs, logout/account switch | A | M | P | P | P |
| Art/player/nav boxes plus CLS/INP | A | M | P | P | P |
| Install flow and update prompt | A/M | M | P | M | P |
| Background/lock-screen audio | M | M | P | M | P (claim only after pass) |
| VoiceOver/NVDA route and player | M | M | P | P | P |

The iOS installed column is a verification target, not a current result. Until
a physical device passes, the product says “designed for installed use” and
does not claim verified background playback or durable storage.

## Environment and verification

- Run automated and destructive scenarios with synthetic media on a disposable
  server. The owner authorized manual validation against the real Jellyfin
  library through the private preview. Use an ordinary Jellyfin session and a
  small set of tracks; record formats and outcomes without library titles or
  identity secrets. Do not change Jellyfin settings for testing.
- Use a pinned disposable Jellyfin 12.x container with **generated sine tones
  and synthetic metadata**. Do not use household music. Record the image
  digest.
- The production gate uses two non-admin users, two browser tabs, at least one
  hidden album and hidden track for user B, a multi-disc album, a duplicate
  disc/track position, and a missing-art album.
- Use the microsandbox for dependency installs, Jellyfin bring-up, and
  integration tests when the host should stay clean:

  ```sh
  msb create --name music-test --cpus 2 --memory 4G --root-disk 20G <image>
  msb exec music-test -- <command>
  msb rm music-test
  ```

- Backend gates: `gofmt -l .`, `go vet ./...`, `go test ./...`,
  `go test -race ./...`.
- Frontend gates: `npm ci`, `npm run check`, `npm run build`; Playwright for
  routes, boxes, stable search, queue continuity, offline fixtures, reduced
  motion, forced buffering, disconnect, and CLS/INP.
- Do not log tokens, cookies, passwords, Quick Connect secrets, `ApiKey=`, or
  full upstream URLs.
- Do not commit credentials, media, databases, generated builds, or `.env`
  files.
- Do not commit or push without the owner's instruction.

### Real-library preview checks

Use the same verified build as the private preview. An authenticated check
uses an ordinary Jellyfin session authorized by the owner; anonymous
readiness and a reachable sign-in screen are separate evidence.

| Area | Evidence to capture |
| --- | --- |
| Accounts and catalog | Password and Quick Connect; Home, search, albums, artists, genres, artwork and Liked Songs; use Jellyfin's assigned library access. Test cross-account denials with disposable users. |
| Playback | Start an available MP3 and representative non-MP3 tracks from the actual library. Record codec and direct/converted path, startup, seek both ways, pause, next/previous, end-of-track autoplay, and recovery after a network drop. Include audible playback on a physical device. |
| Recommendations | Check that a liked song and a seed produce relevant, varied suggestions, that the displayed reasons match the recommendations, and that autoplay respects the existing queue. |
| Downloads | Save a track and an album, reopen offline, seek and advance with artwork present. Check interrupted transfer and storage behavior with fixture media; repeat offline relaunch on installed Android and iOS. |
| Interface | Check phone/desktop layout and interaction at the documented widths, plus keyboard, touch, focus, reduced motion, no clipping, and readable playback errors. Physical lock-screen and background audio checks are separate. |

Record the build, browser/device, setup, and pass/fail for each case. Keep any
sensitive account or library details out of shared evidence.

### Playback compatibility change

Keep a browser-compatible original on the direct path. For other formats,
stream from Jellyfin while it encodes instead of waiting for a completed
playback artifact. Verify startup with an upstream response that is still
sending bytes, and test seeking and reconnect against both paths. Track
downloads still require a complete, verified file before being available
offline.

For the compatible stream, check the delivered codec, bitrate, sample rate
and channel layout against the requested MP3 profile. Cover MP3, AAC/M4A,
ALAC/M4A, FLAC, Opus, Vorbis, and WAV on the browser/device matrix. Compare
startup, seeking near the end, track transitions, and audible clipping or
unexpected level changes with Jellyfin Web using the same sources. Keep
original audio untouched on direct play; format compatibility alone does not
equalize loudness between recordings.

Disposable Jellyfin 12.4.0 returned byte-identical originals on the static
path for the generated MP3, AAC, ALAC, FLAC, Opus, and WAV samples. Its
progressive fallback delivered 44.1 kHz MP3: 160 kb/s for stereo and
downmixed 5.1, and 128 kb/s for mono. It preserved the separation of a
two-tone stereo sample. Jellyfin's default 5.1 downmix boost clipped loud
generated samples; the same samples stayed below full scale with the boost
set to 1 in the disposable server. This setting is server-wide, and Music
does not change it. Household downmix settings and audible library quality
remain unverified.

The December 8 preview binary also passed a composed check against disposable
Jellyfin with 24-second, four-tone files. Music returned byte-identical FLAC
and AAC originals with `206` range support. A forced compatible stream
started with 440 Hz at zero and with 1,320 Hz when requested at 12 seconds,
confirming that the server seeks the audio itself. These were HTTP and
decoded-signal checks, without a browser decoder or physical speaker.

## Risks and decisions

| Risk | Decision |
| --- | --- |
| Artist IDs differ from `/Persons` IDs | Build a bounded projection; fake Jellyfin uses deliberately different person IDs as a test |
| Genre names vary by library | Opaque `gen-*` IDs map to verified names; clients never send raw names |
| Login leaks account state | Generic `invalid_credentials` for all credential/policy denials |
| Quick Connect lost response | Atomic flow completion, idempotent retry, no second app session |
| Art URLs leak through HTTP/SW cache | `no-store`, app-owned blobs, 30-day expiry, logout/account purge |
| Unsupported codec | Prefer direct play, use Jellyfin-compatible MP3 when permitted, and show a retryable alert when playback fails. |
| Play session replay/foreign stream | Bind `ps` to app session, track, source, timebase; reject foreign/replaced |
| Download corrupts on stale range | Strict 206 validation; refresh manifest; invalidate only affected track |
| Duplicate positions | Preserve and order by `(disc, no, title, trackId)`; never drop |
| Two downloads race | Per-account album lock and per-rendition lock |
| iOS audio after PWA reopen (WebKit 295518) | Do not claim until physical test; surface “Tap to retry” |
| Storage eviction / 7-day Safari rule | Install guidance on iOS; persistence request; never promise permanence; audio never auto-evicts |
| Recommendation quality looks generic | Seed-based scorer with explanations and guards; tune with fixtures; no Spotify-parity claim |
| Contract drift between halves | Docs-first changes, HTTP fixture parity gate, no shared generated types |

## Plan validation checklist

- [ ] Owner approves: Jellyfin favorites as Liked Songs, app-owned artist/genre
      IDs, direct-play Phase 1, OPFS album manifests, skip-unavailable offline
      queue.
- [ ] Independent reviewer checks `docs/API.md` for concrete DTOs, nullability,
      errors, cookie/CSRF, projection IDs, visibility guard, playback binding,
      and fixture HTTP boundaries.
- [ ] Backend and frontend owners confirm they can start Phase 0 against the
      HTTP fixtures without touching each other's files.
- [ ] Layout budgets, box checks, and the expanded acceptance matrix are
      accepted as release gates.
- [ ] The pinned two-user/two-tab Jellyfin gate is scheduled before any
      production claim.
- [ ] No Phase 1 product code has been written before this checklist is
      complete. Phase 0 scaffold and fixtures may start after approval.
