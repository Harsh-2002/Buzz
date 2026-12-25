# Architecture

## Radio integration

Radio is a listening section in Music and an optional public landing page at
`/radio`. Both audiences listen to the same continuous station. The Radio
scheduler owns the live program, confirmed Next and voting queue. A listener
can pause or leave locally; personal device controls do not pause or seek the
station for everyone.

Keep the existing Radio playout engine and station database in the Music
process through the first cutover. The station's library scope and anonymous
listener session remain separate from Music's account session. Public access
defaults off. Access rules cover the complete station surface, including
artwork, event streams and media URLs issued before a configuration change.

The signed-in view uses the Music shell. Browsing Radio leaves a song playing;
explicitly tuning in borrows the local audio output, saving the personal queue
and position. Leaving Radio listening must not erase or automatically resume
that queue. An active Party and a station listener cannot simultaneously own
one device's output. Devices needs a station-aware playback source: handing
off Radio joins the same live station, preserves local paused/playing intent,
and uses target playback confirmation before releasing the source. Never send
a station track ID through personal queue or Party playlist operations.

One station track may be at most 20 minutes (the normalized rendition is capped
at 32 MiB, comfortably inside the 512 MiB service budget). This keeps long DJ
mixes out of both scheduler rounds and frozen fallback lists. A rendition that
still cannot be prepared (bad encoding, empty stream, or over-limit metadata)
is suppressed and its entry invalidated so the locked fallback plays instead of
retrying the same slot forever; startup recovery applies the same rule to an
already-planned slot.

Treat sharing the live station with a Party as a station source. Keep station
voting and the live program separate from Party transport; Party members can
listen or stop without changing the global station. Preserve ordinary Party
controls for song queues.

Cutover requires an integrated fixture preview, cross-session access and
restart tests, playback and transfer checks with two devices, and a rollback
that preserves both databases. Keep the old deployment serving until those
gates pass, then redirect its public address to `/radio` and retire the old
process without deleting its data.

## Runtime boundaries

Music is one Go executable with an embedded SvelteKit build and SQLite for
durable state. The browser talks only to the app's own origin. Jellyfin is the only
required upstream and is never called from the browser.

```text
SvelteKit PWA ── same-origin /api/v1 ── Go service ── Jellyfin HTTP(S)
      │                                    │
      └── OPFS + IndexedDB (downloads,     └── SQLite (sessions, encrypted
          catalog pages, art copies, queue)     token, projection, history)
```

Rules:

- One data directory. SQLite is the only server-side database; there is no
  mandatory queue, cache service, or streaming server.
- The Go service is the only writer. Use one connection pool with a single
  writer connection, or a serialized write path.
- Every personal row (listening history, feedback, play sessions, download
  metadata) carries a Jellyfin `user_id`. Browser caches and OPFS paths are
  namespaced by that ID; a user switch must not expose another user's data.
- Jellyfin also owns playlists. Playlist membership, order, visibility, and
  sharing are written through; there is no SQLite playlist or membership
  table. The app caches reads only.
- The frontend is built statically and embedded in the Go binary for release.
  Development may run Vite separately, but the API stays same-origin through a
  proxy.
- No generic Jellyfin proxy. Every upstream route is allowlisted and built from
  validated IDs and fixed parameters. Redirects are refused.
- Send `X-Content-Type-Options: nosniff`, a CSP with `frame-ancestors 'none'`,
  `Referrer-Policy: no-referrer`, and HSTS on HTTPS. Do not enable CORS.
  The UI's own CSP has no `'unsafe-inline'` for scripts: see
  [Page policy](#page-policy).
- Server URL is deployment configuration (`MUSIC_JELLYFIN_URL`), not a value
  typed into the browser. This avoids SSRF and keeps one deployment bound to one
  library. The sign-in screen shows no server name, host or URL in any state:
  password is the one primary flow, with Quick Connect (or, when it is off but
  a Jellyfin Web URL is configured, an Open Jellyfin Web link) as a secondary.
- The browser never receives a Jellyfin token, a Jellyfin URL, an upstream
  error body, or an upstream `Location` header.

**Proxy bounds**

- Fixed upstream base URL and allowlisted paths; never proxy a client-supplied
  URL, host, path, or query string; never follow a redirect.
- Forward only `Content-Type`, `Content-Length`, `Content-Range`,
  `Accept-Ranges`, `ETag`, `Last-Modified`, and `Cache-Control` where allowed.
  Drop `Set-Cookie`, `Server`, `X-Powered-By`, `WWW-Authenticate`, `Location`,
  and hop-by-hop headers.
- JSON ≤ 8 MiB, images ≤ 8 MiB and a pixel cap, request bodies ≤ 16 KiB.
  The server reserves four direct and four progressive stream slots. Streams
  use a 64 KiB copy buffer and cancel on disconnect, playback stop or
  replacement, or app-session revocation. Progressive streams also have a
  20-second write deadline and a 30-second idle deadline.

## Identity and sessions

Password login calls `POST /Users/AuthenticateByName` with a per-sign-in random
`DeviceId` (see the Jellyfin devices bullet below) and the modern `Authorization: MediaBrowser Client="Music",
Device="…", DeviceId="…", Version="…"` header. Quick Connect calls
`POST /QuickConnect/Initiate`, shows the six-digit code, polls
`GET /QuickConnect/Connect?secret=…` server-side, and exchanges the secret with
`POST /Users/AuthenticateWithQuickConnect`. The secret never reaches the
browser. Password is the bootstrap path; Quick Connect needs a second,
already signed-in Jellyfin client and cannot bootstrap a fresh install.

- The Jellyfin access token is stored AES-256-GCM encrypted with a key file
  (`0600`), bound to `server_id`, `user_id`, and `device_id` as AAD. The
  password is never stored.
- The browser gets `__Host-music_session` (`Secure`, `HttpOnly`,
  `SameSite=Lax`, `Path=/`). The session token is stored only as SHA-256 in
  SQLite, with a 30-day absolute TTL and a 7-day idle TTL.
- The CSRF token is derived with HMAC-SHA-256 over a domain-separated label and
  the session token. It is returned **only** by `GET /api/v1/auth/state`;
  login and Quick Connect return success and then the client bootstraps state.
  Mutations require it in `X-CSRF-Token` and require an exact `Origin` match.
- A per-browser device ID is generated with `crypto.randomUUID()` and kept in
  `localStorage` as `music.deviceId`. It is an identifier, not a secret, and is
  sent to this server only (rate limits); Jellyfin never sees it.
- Profile identity is the Jellyfin user from `/Users/Me`; Buzz creates no local
  user database and never links accounts by email or name.
- **External OIDC sign-in** (for example Pocket ID) is an optional second front
  door administered from **Settings → Sign-in** or the equivalent admin API.
  A signed-in user explicitly links their Jellyfin account through OIDC. The
  link stores only an encrypted, dedicated Jellyfin device credential bound to
  `(issuer, subject, server, user)`. Each OIDC sign-in uses that credential to
  authorize a fresh Jellyfin Quick Connect device, so every app session keeps
  its own Jellyfin token and logout only revokes that session. Quick Connect
  must remain enabled in Jellyfin; unlinking revokes the link credential and
  its upstream device best effort. Password, Quick Connect, and the existing
  Jellyfin Web SSO path remain break-glass alternatives. OIDC settings and link
  tokens live in `music.db`; the client secret and link tokens use the same
  encrypted store keys as session tokens and belong in every backup.
- **One Jellyfin device per sign-in.** Jellyfin keeps one access token per
  (user, `DeviceId`) and returns that same token to a second sign-in from the
  same pair, so signing out of one session would revoke every session that
  shared the browser's ID. The server therefore never sends the browser's
  `deviceId` upstream: each password login and each Quick Connect flow gets a
  fresh random `music-…` `DeviceId`, stored with that session's encrypted token
  (an identifier, not a secret; the token's AAD still binds it) and used for
  every upstream call the session makes. The browser's ID only feeds rate
  limits. Ending a session by sign-out, replacement by a new sign-in,
  revocation, or being found expired releases its own Jellyfin device best effort (`POST
  /Sessions/Logout` with its own token), so no registered device is left
  behind. A rejected token revokes only the session that holds it.
- Login failures are generic: unknown user, wrong password, disabled account,
  remote-access denial, and device approval all return the same
  `401 invalid_credentials`. Do not reveal which condition applied. Server and
  rate-limit failures are separate.
- `session_revoked` means Jellyfin rejected the stored token (401); stop
  playback, clear the app session, purge account-scoped art/catalog/queue/
  playback, and show sign-in. `item_forbidden` means a specific item is denied
  (403); do not log out and do not reveal why.
- A successful login rechecks `/Users/Me` and the account policy (not disabled,
  media playback enabled, library visible) before creating the app session.
- Rate-limit password attempts per client IP and per username; return `429`
  with `Retry-After` rather than letting the app amplify Jellyfin lockout.
- Logout calls `POST /Sessions/Logout` for that session's own device, deletes
  the encrypted token and app session, and clears both cookies. If upstream
  logout fails, still clear local state and say the upstream session may
  remain.

**Quick Connect**

- Start returns a high-entropy `flowId` and binds it to a separate 256-bit
  HttpOnly `__Host-music_qc` cookie stored as a hash. Flows expire after 10
  minutes, are single-use, and are rate-limited.
- Status and completion require the matching `qc` cookie.
- Completion is atomic and keyed by the flow; the completed result is stored on
  the flow row with a short-lived encrypted session handle. After a lost
  response the client calls `GET /auth/state` first; if authenticated it stops.
  Otherwise it retries the original flow once; a new flow starts only on 403,
  404, 409, or 410. Concurrent completions return success but create one session
  and one upstream token.
- Completion rechecks `/Users/Me` and policy, then stores the token, creates one
  session, and clears the `qc` cookie.

**Cross-tab lifecycle**

`accountKey` identifies the current server + user. Every tab listens on a
`BroadcastChannel` for login, logout, and account switch, and also revalidates
on `visibilitychange`. A change stops playback, revokes all object URLs, purges
account-scoped artwork and catalog caches, and re-bootstraps. Downloaded audio
remains namespaced and inaccessible until the same account signs in; Settings
offers “Remove downloads”.

Use a non-administrator Jellyfin user. Never use an API key: Jellyfin grants an
API key the administrator role, which is broader than this app needs. Trust
`X-Forwarded-For` only from the configured reverse-proxy peer. If Jellyfin is
itself behind a proxy, add the app's outbound address to its Known Proxies so
remote-access and session checks see the right client.

## Library projection and visibility

The server builds a bounded projection of the selected music library from
albums and tracks the current user can see. It is a rebuildable index for
stable artist/genre IDs, sorting, and filters, not a canonical catalog. Exact
source-name selection and normalization are defined in `docs/FIXTURES.md`; the
implementation must match that rule.

- Scan `/Items` pages with `includeItemTypes=MusicAlbum,Audio`,
  `recursive=true`, `fields=AlbumArtists,ArtistItems,Genres,ProductionYear,DateLastSaved,MediaSources`,
  and bounded page sizes. Cap at 50,000 tracks; set `truncated:true` beyond it.
- Derive `artistId` as `art-` + a deterministic hash of the library ID and
  normalized artist name. Include album artists and track artists. A track row
  uses the first track artist, falling back to the album artist; artist detail
  uses album-artist membership for albums and track-artist-only credits for
  “appears on”. Derive `genreId` as `gen-` + a deterministic hash of the
  normalized genre name. Keep display names and source IDs server-side. On a
  normalized-name collision, choose the lexicographically smallest UTF-8
  display name, then the source item ID.
- Do not use `/Persons` IDs as app artist IDs. Do not assume
  `AlbumArtists[].Id` equals a person ID. Album/track membership and names come
  from the projection.
- Artist artwork is a deterministic album-cover fallback from the artist's
  visible albums, resolved by the same opaque artist ID. A missing image uses
  the generated fallback.
- Sort artists and genres before paging. Never page a Jellyfin response whose
  order is not controlled.

**Visibility guard**

Before any ID read, mutation, media request, filter, or recommendation seed,
resolve it server-side and verify:

1. the item type matches the route or operation;
2. it belongs to the selected music library;
3. the current Jellyfin user can see it.

An absent, invisible, or wrong-type item returns `404 not_found`. An explicit
upstream denial returns `403 item_forbidden`. Do not leak whether a hidden item
exists, and never pass a client-supplied Jellyfin artist, genre, album, or item
ID upstream without this check.

## Catalog

Jellyfin is authoritative. Music derives browse views from the last successful
visible-library scan and keeps one SQLite snapshot per Jellyfin server and
account. A snapshot is a rebuildable cache. Only complete scans
are saved, up to 64 MiB per row and 30 days of age; the row excludes upstream
tokens and transcoding URLs.

**Library selection.** There is no library setting. The scan lists the account's
Music views in Jellyfin's order and projects the one named exactly `Music`
(case and surrounding space ignored), otherwise the first; with one view that
view is used whatever its name. The rule keeps no state, so the same views always
give the same library, and its id and name are in the projection's `library`
(`/library`, `/auth/state`). The live access check accepts the projected library
while any Music view still lists it, and reports it not visible (the snapshot is
dropped and the next scan chooses again) when it disappears. An account with no
Music view has no library. Opaque ids are derived from the chosen library's
source id, so choosing a different library changes them.

The scan requests every optional Jellyfin field it reads (`DateCreated`,
`Genres`, `MediaSources`, `AlbumArtists`, `ArtistItems`, `ProductionYear`):
Jellyfin sends `DateCreated`, `Genres` and `MediaSources` only when named, and a
real server otherwise returns albums and tracks with no added date. The fake
Jellyfin omits unrequested members the same way, so a missing request fails a
test. The library-added date comes from `DateCreated`, an album with none takes
its newest track's date, and a still-unknown date stays the zero time: it sorts
last and is sent as `null`. A snapshot carries a schema version; a snapshot
from before added dates were requested (version 1) is discarded on load and the
projection rebuilds once with real dates (no data is lost; nothing else is
derived from it).

The catalog is shared by an account's sessions, but a scan runs with the token
of the session that started it. If Jellyfin rejects that token the scan retries
with the account's other live sessions, and a failed access check keeps the
shared view while another session exists. Only when no session can scan is the
rejection treated as the account being denied, and the view and snapshot are
dropped; revoking one session purges the account's view only when it was the
last live session.

After restart, the server checks the live account and library before reusing a
snapshot. The snapshot keeps its build time, so it is rebuilt only if it is
already older than the account's refresh interval; a restart alone does not
touch Jellyfin for the catalog. While a refresh runs, browsing can use the last
validated view. Transient failures retry with backoff; an authoritative denial
discards the view.

**Refresh interval.** The projection is rebuilt from Jellyfin no more often than
a per-account interval (1–1440 minutes, default 15, set in Settings; there is no
environment variable). Every read is served from the in-memory copy, then the
durable snapshot. A rebuild starts only when a request finds the copy older than
the interval (one rebuild at a time per account, so an idle account has no
timer), or when the person presses **Refresh now** in Settings, which ignores the
interval and failure backoff and is limited to one per account every 30 seconds.
The saved interval is read once per account when its entry first loads and is
updated in place when the preference is saved, so the scheduler never queries
SQLite per request. The manager's clock is injectable, which is how the tests
prove the spacing. See [Library refresh](API.md#library-refresh). Playback, favorites, and downloads also check live
authorization before accessing the upstream item or serving saved bytes.

The client caches the last successful catalog pages in IndexedDB for offline
browsing and reuses common, non-search navigation responses for 30 seconds
within the same account. Favorites lists and play-history sorts bypass this
short cache. Reconnect refreshes the active route. A known access denial clears
that account's cached responses; an item `404` removes the affected response.
Transient connection failures can still show the last saved page with an
offline status.

## Favorites and Liked Songs

- `Liked Songs` is a permanent, deep-linked Library destination at
  `/library/liked`, backed by `GET /api/v1/tracks?favorite=true`. It has its own
  sort and scroll state and is not only a transient query.
- `PUT`/`DELETE /api/v1/tracks/{id}/favorite` writes through to
  `POST`/`DELETE /UserFavoriteItems/{itemId}` and returns the updated track.
- There is no app-side likes table. The client cache mirrors the last server
  response for display and is replaced on the next successful read.
- Offline, Liked Songs is read-only: cached rows render, the heart is disabled,
  and the copy says “Connect to change”. Do not queue local like mutations in
  Phase 1; a divergent local favorite would violate the source-of-truth rule.
- On a successful favorite write, the store's override is the new state and
  every visible heart (player bar, Now Playing, track rows and menus, album
  and playlist pages, queue) patches in place from it; broadcast the change
  to other tabs, whose stores apply the same override. Only the in-memory
  navigation reuse is dropped, so the next visit re-reads fresh server state;
  the offline cache is never wiped and the current page is never invalidated
  for a like. Liked Songs derives its rows from the same override, so an
  unlike there removes just that row. On failure, restore the previous heart
  and leave caches unchanged; the row keeps the failure note until the next
  successful write.
- Album favorites follow the same rule through
  `/api/v1/albums/{id}/favorite` and reconcile album cards, album detail,
  artist pages, and Home shelves.

Playlists are separate Jellyfin user data. Liked Songs is a favorites view, not
a playlist, and never appears in the playlist list. Playlist membership and
order are written through to Jellyfin; see
[Playlists](#playlists-desktop-phase) below.

## Live updates without flicker

The UI is live: state changes arrive from button presses, other tabs, and
background re-reads while the listener is looking at the page. A change must
touch only what it changed. The rules, enforced by the `no-flicker` specs:

- **Patch the entity, keep identities.** A mutation updates the one record
  it changed (an override entry, a store summary, a local detail patch) and
  leaves every other object identity alone. Lists are keyed by stable IDs,
  and no `{#key}` block is keyed on data whose content changes. Replacing a
  whole array with fresh-but-equal objects is a last resort, never the
  reconcile step for a single-item change.
- **Optimistic in place, rollback quiet.** Writes apply to the store first
  (the heart fills before the request returns), reconcile from the server
  answer without a reload, and roll the one override back on failure with
  the existing inline feedback. A pending write does not dim, disable-out,
  or skeleton the control it came from beyond refusing a second tap.
- **Background re-reads are invisible.** A refetch keeps the current page
  and scroll position, and shows loading UI only when there is nothing to
  show yet (first load). No skeleton, spinner, or `aria-busy` appears over
  content that already exists. Artwork cells never clear a cover whose
  source and account are unchanged, whatever their parents re-render.
- **Skeleton loading before content.** When there is nothing to show yet
  (session connect, Radio connect, Playlist opening, Party opening/people
  list, Search suggestions, Related songs, and route data taking more than a
  short beat), the page renders a geometry-matched skeleton from the shared
  `Skeleton` / `TrackRowsSkeleton` / `CardGridSkeleton` / `RouteSkeleton`
  primitives with one polite status label. The palette-derived sheen follows
  every theme (including public Radio), switches off under reduced motion and
  forced colors, and never replaces content that already exists. Route
  skeletons are destination-aware (`routeSkeletonKind`) and stay out of the
  way of projection-building and Search's keep-previous-results rule.
- **Live events patch, they do not reload.** A `BroadcastChannel` message
  (a like, a playlist change, a queue write in another tab) updates the
  affected store entries in place. A route re-read follows only when the
  visible page itself displays the changed collection (for example the
  Playlists list or the edited playlist's own page).
- **One source of truth per fact.** Like state lives in the favorites
  store's overrides and is read the same way by every surface, so the
  player bar, Now Playing, rows, menus, and the queue cannot disagree for
  a frame. Measured with these rules: liking or unliking a song removes
  and re-adds zero artwork or row nodes outside the affected row, keeps
  scroll position, and shifts no layout (CLS 0).

## Playback

The browser uses one `<audio>` element for the lifetime of the app. It is never
recreated on route changes. Direct play uses a fresh Jellyfin source and the
browser's declared container and codec support. If Jellyfin allows
transcoding, unsupported sources stream as progressive MP3. Music sends
those bytes as they arrive instead of preparing a playback artifact.
Direct play seeks with HTTP Range; progressive streams restart at an
absolute offset.

After playback settles, Music prepares one upcoming queue entry: artwork,
missing track details, or the local file when playing downloaded music.
Speculative network work is skipped on data-saving and very slow connections
where the browser reports them. Online audio still opens at the switch, under
the normal Jellyfin access checks. Listening-history events are stored locally
and uploaded separately so a slow history request cannot delay a queued track.
Each pending event has its own account-scoped storage key; an upload from one
tab only removes the events it acknowledged.

The server's download artifact cache is capped at 512 MiB. Download artifacts
expire after 30 days without use. This cache is separate from saved copies on
listeners' devices; clearing a server artifact does not remove a completed
offline download.

**Start**

`POST /api/v1/playback/start` validates the track, its library membership, and
visibility, calls Jellyfin `PlaybackInfo`, and matches the source container and
codec to the browser's declared formats. It returns a same-origin stream URL, a
`playSessionId`, the selected `mediaSourceId`, and a stable `timebase`
(`id`, `startedAt`, `basePositionMs`).

- If direct playback is unavailable and Jellyfin permits it, use progressive
  MP3. If neither path is available, return `415 unsupported_media`.
- The play session is bound to the app session, track, `mediaSourceId`, and
  timebase. It cannot be reused for another track or source.
- Starting another track replaces the active session atomically and stops its
  report. `requestId` makes an identical start idempotent while active.
- Commands from the same app session are serialized through their Jellyfin
  reports. Session replacement commits in one SQLite transaction; a failed
  insert leaves the previous session active. Streaming does not take this lock.

**Stream**

`GET|HEAD /api/v1/tracks/{id}/stream` requires the `ps` play-session parameter;
it is not optional. The server verifies the play session, app session, track,
and source before reading bytes.

- Direct `200` full body with `Accept-Ranges: bytes`, `Content-Length`, `ETag`, and
  `Content-Type: audio/*`.
- `206` with `Content-Range: bytes start-end/total`, exact `Content-Length`,
  and the same strong `ETag`.
- `416` with `Content-Range: bytes */total`, no body.
- `HEAD` mirrors `GET` status and headers with no body.
- `If-Range` mismatch returns `200` full; an invalid range returns `416`.
- Progressive `200` has `Accept-Ranges: none`; byte ranges are ignored. A
  progressive `HEAD` validates the session without starting an encode.
- A missing or foreign session returns `403 forbidden`; a replaced session
  returns `409 playback_replaced`.

**Reports**

`POST /api/v1/playback/progress` requires a strictly increasing `sequence`;
`positionMs` may decrease on a backward seek. An exact duplicate of the last
sequence, position, and paused state is idempotent; any lower sequence is
`409 conflict`. `POST /api/v1/playback/stop` is idempotent, including after
replacement, and never double-counts a play. The server keeps one report per
play session: progress updates the latest position, stop finalizes it, and
replacement closes the previous session. Do not also call
`/UserPlayedItems` for the same completion.

**Client recovery**

- Weak network: on `waiting`/`stalled`, preserve position. Bounded recovery
  reuses a valid direct stream, replaces a `403`/`409` session, or restarts a
  progressive stream at the current position with the same logical `requestId`.
  Respect intentional pauses and offer Retry if recovery fails.
- An intentional pause releases a progressive stream. Resuming keeps the
  queued track and absolute position, and continues under the same logical
  request without a second listening-history start. An attached direct stream
  resumes from its current position without issuing another seek.
- Paused: persist the queue, track, and position on `visibilitychange` and
  `pagehide`; restore paused on launch. Do not autoplay after a reload.
- Media Session metadata, artwork, position state, and next/previous handlers
  are updated on every track change. The lock-screen and Control Centre cover
  is a short ascending list of small JPEGs (128, 256 and up to 320 px) drawn
  from the cover the player already holds (no second request) and embedded as
  `data:` images with their `sizes` and `type`, never a `blob:` URL or a WebP:
  the OS loads Media Session artwork itself, iOS shows one image from the list
  (the first; older versions only accepted a small one and showed a grey box
  or the generic note for a larger one), cannot read a page's blob URL, and
  drops an image whose size it cannot read. The art is read through the same
  account-scoped cache and at most eight songs are kept. Real-device lock
  screens cannot be tested here; a browser spec asserts the JPEG entries, their
  declared sizes and the small-first order.
- The browser-tab title shows `Title • Artist` while a track is loaded, the same
  text playing or paused, at most 60 characters cut on a grapheme boundary with
  one ellipsis (the title wins the budget; a long artist is cut, and a title too
  long to leave room for one drops the artist). Names are untrusted: control and
  bidi override characters are removed and a right-to-left name is wrapped in a
  first-strong isolate. Routes keep setting their own `<title>`; a small
  controller (`tab-title.ts`) composes `nowPlaying ?? routeTitle`, learns each
  route title from a `MutationObserver` on `<head>` and recognises its own last
  write, so a route change never shows the route title for even a frame. The
  route title returns when nothing is loaded (sign-out, account switch) and while
  Party holds the audio element. Only the member layout starts it, so a Party
  guest page keeps its own title. The favicon never changes with playback.

A tap that starts playback carries the list it was tapped in as the queue,
starting at the tapped item: Home shelf track cards, the Search top-result
track, Now Playing related rows and playlist suggestions preview-play from
their full list, and downloaded rows play from the whole row. Single-track
playback is reserved for explicit one-off actions; omitting a track row's
`onplay` handler drops that list context, so list rows must pass one. New
playback row-hits are disabled while a Party room leases the player.

## App icon

The mark is a pair of beamed eighth notes on a solid rounded-square tile, drawn
as one bold filled silhouette from the palette's accent (tile) and accent-ink
(glyph), at least 3:1 in all eight Classic/Mono/Ocean/Lilac × Day/Night variants.
`frontend/scripts/build-icons.mjs` renders every favicon, touch icon, PWA icon,
maskable icon (glyph inside the 80% safe circle) and manifest
from `app-icon-spec.ts`; the boot shell copies the same path at 46 px (a test
fails if the two drift). In the app, `AppLogo.svelte` imports the same path,
stroke, and tile radius and paints the tile in `--accent` with the glyph in
`--accent-ink`, so the sidebar brand and the sign-in mark are the official
logo in every palette (a unit test fails if the component stops importing
the shared glyph). There are no OS launch images (see below). An installed Home
Screen icon is cached by the OS: it changes only when the app is removed and
added again (iOS) or the installed app is updated (Android and desktop).

**The Apple touch icon is the one exception to the palette pair.** A web app
added to an iOS Home Screen is a web clip with exactly one `apple-touch-icon`:
iOS ignores `media` (per-appearance) variants on that link and does not use
the web-manifest icons for the clip, so there is no way to supply separate
Light, Dark, Tinted and Clear images the way a native app can. iOS 18/26
instead derives those appearances from the single image — Dark dims it, and
Tinted/Clear render it as a luminance map (light pixels become the bright
tinted/glass foreground, dark pixels the dark glass background). Apple
documents the appearances, that the system automatically generates variants
not provided, and that the native tinted slot is a grayscale image whose
brightness the system uses to apply the tint. Polarity is therefore
mandatory: a light tile with a dark glyph (the old Night accent pair)
inverts into a bright slab with a muddy hole in Tinted/Clear — the failure
seen on a real phone — while a dark tile with a bright glyph survives every
derivation. The touch icons in `APPLE_TOUCH_ICONS` (`app-icon-spec.ts`) are
full-bleed opaque 180×180 squares (iOS applies the corner mask; no baked
rounding, no alpha) in every variant: tile = a deep, saturated shade of the
palette hue (Classic deep green, Ocean deep blue, Lilac deep purple, Mono
near-black grey; Day and Night differ only slightly), glyph = near-white
tinted with the palette, glyph about 64% of the tile width and centred in
the tile. Unit tests decode every generated PNG and assert, from its pixels,
tile luminance ≤ 0.18 and glyph ≥ 0.85 (ours are ≤ 0.065 and ≥ 0.899),
glyph-on-tile contrast ≥ 7:1 as-is and after the Dark dim (luminance ×0.75),
and a glyph-minus-tile luminance delta ≥ 0.6 for the Tinted/Clear mapping,
with the glyph inside 55–70% width and centred within ±1%. Those simulations
approximate iOS rendering; they are not captures from a phone. Favicons, the
manifest and maskable icons, and the splash tile keep the accent/accent-ink
pair unchanged — they never go through the iOS luminance derivation, and
their ≥3:1 contrast already holds. An existing iOS install keeps the old
icon until the app is removed from the Home Screen and added again.

**Palette-less defaults are Mono, in both modes.** Before any account
palette is known, the served default assets (`favicon.svg`/`.ico`/`-16`/`-32`,
`icons/icon.svg`, `icon-192`/`512`, `icon-maskable-512` and
`apple-touch-icon.png`) are copies of the Mono day variant — near-black tile
with a white glyph, one monochrome mark that reads on light and dark browser
tabs and does not flip with the system appearance (unit tests assert the
defaults decode pixel-for-pixel equal to the Mono day files). The
palette-less `manifest.webmanifest` is the Mono night manifest byte-for-byte
(canvas `#141414`, the static no-cache/no-script default the synchronous
boot script immediately resolves to the System+Mono value for the device),
and `app.html`'s no-cache default palette is `mono`. The
constants are `DEFAULT_ICON_*` in `app-icon-spec.ts`, shared by the
generator and the tests. The eight user-chosen variants are unchanged.

Every other surface uses the same palette tokens: tile = accent, glyph =
accent-ink, canvas/background = `bg`, wordmark and boot text = `ink`. The
manifest `background_color` and `theme_color` are the canvas, so the
Chrome-generated Android/desktop splash (icon + name on `background_color`)
sits on the same colour as the boot shell. Unit
tests assert the generator, boot-shell and manifest tokens are identical per
variant, the glyph on its tile is ≥3:1, and the wordmark ink on the canvas
is ≥4.5:1.

**Palette at first paint.** The inline boot script in `app.html` resolves the
cached per-account palette pair and theme mode from `localStorage` before
the body paints (a cache written before modes synced previews the legacy
local choice the signed-in refresh then seeds; no authenticated cached
account — signed out or a guest link — always resolves to System+Mono,
following `prefers-color-scheme`), sets the `--boot-*` tokens, the
`theme-color`, `color-scheme`, and status-bar metas, the
favicon/touch-icon/manifest links. `app-icons.ts` then keeps the
same set in sync on any live palette/mode/System change. Settings →
Appearance carries one helper line saying the icon uses the colours picked
when the app is added. Honest limits: on iOS the installed icon (and the
launch image an older install captured) cannot change until the app is
removed and re-added; on Android/desktop the icon updates only when the
installed app refreshes its manifest. The runtime swap keeps future installs
correct, not existing ones. Settings → Appearance therefore carries a
dismissible one-line banner — “Remove and re-add the app to your Home Screen
to drop its old launch screen.” — shown on iOS standalone installs only, once
per `ICON_VERSION` (`music.iconVersion` in `localStorage`; never in a browser
tab), and detected synchronously at first paint so dismissing it is the
only movement it ever causes.

**One splash.** There is no OS launch image: a second layer (the iOS
`apple-touch-startup-image` PNGs) swapped with the page's own splash a moment
after launch and could be stale, so it was removed. The boot splash in
`app.html` is the only one, on every surface (browser tab, installed app on
iOS, Android and desktop, and guest links). It is one flat composition in
every variant: the accent tile (24% of the short edge, capped at 144 CSS px)
centred slightly above the optical centre (centre at 44% of height), the
wordmark `Music` below it in the system font (semibold, −0.02em, palette
ink), and the flat palette canvas — no vignette, gradient, tile shadow or
other text. The `SPLASH_*` constants in `app-icon-spec.ts` drive it, and unit
tests fail if the copies drift. Before the page's first byte iOS shows its
own blank screen (the manifest `background_color`, the palette canvas); that
interval is the browser's, not ours.

The first-paint boot shell paints that composition immediately; then, only after 600 ms, a
quiet loading state fades in: a gentle 1.8 s logo breathing (scale
1→1.04, transform/opacity only) and a 120 px × 2 px indeterminate progress
line under the wordmark, both static under `prefers-reduced-motion`. Status
text appears only for real phases — `Opening your music…` (authenticating),
`Preparing your music…` (projection building), `Offline — showing saved
music` (offline with a snapshot) — in a reserved line, so nothing shifts.
While the splash is up, auth, the Home response, first-screen art
(hero + first shelf, resolved and `decode()`d through the existing art
cache), player restore and the palette/profile preferences all load in
parallel as they already do; the splash holds until that critical set is
ready, 350 ms minimum displayed. The 4 s cap is soft: past 4 s the splash
keeps holding (a projection build likewise extends the hold, since it has
its own status) instead of revealing onto a blank screen — the 10 s stalled
notice with Reload remains the escape. The breathing transform freezes the
moment the splash leaves, so the handoff size is exactly the splash size.
While the splash is mounted, `theme.apply()` also writes the live palette
into the `--boot-*` tokens, so a server palette arriving after first paint
changes on the splash itself rather than ghosting between splash and app.
The splash then crossfades out over 180 ms (instant under reduced motion)
and unmounts. Signed out, there is still only one logo: the sign-in page's
mark starts at the exact splash tile rect (FLIP inverse transform), the
splash tile hides the instant it paints, and the mark glides ~280 ms
ease-out to its anchor (the column's left edge, sharing it with the title,
subtitle and field labels; nearer the 44% splash centre vertically on tall
screens) while the form fades in below — never two logos at once, instant
under reduced motion. The splash tile is centred and the anchor is at the
left edge, so the glide has a real horizontal component as well as the
vertical settle. Signed out, splash and sign-in both use System+Mono (below),
so the canvas follows the device light/dark setting through the handoff. The
separate `Preparing your music…` pill in the layout is suppressed only
while the splash covers the app. A browser tab gets the same splash, so
there is one composition everywhere. The splash adds no
network requests — it gates the reveal on loads the app already makes —
and the handoff is CLS 0 (opacity-only fade over an already-laid-out app).
Inline script/style changes stay covered by the hashed CSP: policies are
derived from the served bytes in `backend/internal/web`, and `style-src`
keeps `'unsafe-inline'` for the boot stylesheet.

## Recommendations

Ranking runs in Go so it is testable, consistent across devices, and available
to the Home, similar, and queue-continuation surfaces from one implementation.
It uses only the local catalog projection, Jellyfin favorites, and the app's
listening history. Detailed rationale and evaluation notes:
[recommendations.md](research/recommendations.md).
That note is research; this architecture and `docs/API.md` remain the contract.

When the current track is the seed for **Play similar**, the player replaces
only the upcoming queue with the recommendations. The current stream, play
position, and paused or playing state stay in place.

**Signals**

- Catalog: genre overlap, release-era distance, album artist, track artist,
  album, duration, and library-added date.
- Personal: favorite, completion rate, skip rate, recency, play count, and
  explicit “show less like this” feedback.
- Context: active queue, current track, last played tracks, and the seed.

**Recommendation modes**

The mode is fixed at `hybrid` in production (it is not configuration); tests
select `off` or `heuristic` through `app.NewWithRecs`.
`off` keeps the state-only Home shelves and returns empty similar/next.
`heuristic` runs the fixed seed scorer below with the defect fixes. `hybrid`
adds the per-user profile, content similarity, and own-session co-occurrence.
Home uses the full hybrid ranker. Similar and next use a two-stage shape: the
fixed scorer retrieves and fixes its top five, then the stored profile re-ranks
only the tail.

**Fixed seed scorer**

Heuristic mode and the hybrid retrieval stage score candidates with weighted,
normalized signals:

| Signal | Weight | Note |
| --- | --- | --- |
| Shared genre | 0.40 | Jaccard overlap of genre sets; track genres first, album fallback |
| Era proximity | 0.20 | 1.0 within 3 years, decaying to 0 at 15 |
| Same album artist | 0.15 | Excludes the seed album |
| Shared track artist | 0.10 | Collaborations and features |
| Favorite | 0.10 | From Jellyfin user data |
| Completion affinity | 0.05 | Completed plays / starts |

There is no hard genre/album-artist/track-artist gate. A missing tag is
neutral: it cannot exclude a candidate by itself, and a candidate with no
computed positive contribution is dropped rather than given an invented
reason. Apply the **same exclusions to similar and next**: the seed, the seed
album, the active queue in `exclude`, tracks played in the last 6 hours, the
last 10 distinct tracks, and `less_like_this` feedback. Cap two tracks per
artist and one track per album. `Often played through` requires at least two
completes and a completion rate of at least 0.5; one complete is never repeat
evidence.

**Hybrid ranker**

- **Per-user profile.** A decayed affinity profile over tracks, artists, albums,
  genres, Unicode script proxies, and decades. The half-life is a constant of
  90 days. Starts, completes, skips, favorites, and
  feedback carry different event weights; negatives live in a separate map so
  one skip cannot erase a long positive history.
- **Content similarity.** Exact cosine over TF-IDF vectors built from artist,
  album artist, album, genre (track then album fallback), decade, script,
  duration bucket, and title tokens. No approximate index; the catalog is
  bounded by the visible projection.
- **Own-session co-occurrence.** Item pairs from the same listener's sessions,
  with a 30-minute inactivity boundary, a five-track window, distance
  weighting, shrinkage, and the same decay half-life. The graph is capped at 32
  edges per item and 6000 total, and its stored score is decayed so an old pair
  cannot rank like a recent one. No household or cross-user aggregate is built.
- **Diversity.** MMR (`λ = 0.92`) over a relevance pool of at least 120
  candidates (`limit × 20`), with per-artist and per-album caps. Selected
  items use the same content space for similarity, not an unrelated proxy.
- **Exploration.** A fixed fraction of 0.05 (a constant) can replace
  at most the last slot of a five-or-more-item list with a bounded candidate
  from the lower-scoring half of the pool. Ranking stays deterministic for a
  fixed clock, profile, catalog, seed, and random seed.
- **Explanations.** Computed contribution terms (`profile_similarity`,
  `seed_genre`, `seed_era`, `seed_artist`, `cooccurrence`, `favorite`,
  `completion`, `rediscovery`, `novelty`, penalties) produce `signals`; a
  result with no positive term is not a recommendation. Reason text uses only
  terms the engine actually computed.

An exploration fraction of `0` disables exploration (the tests use it). The
engine performs no network I/O and reads no other account's history.

**Background profile and decision log**

One manager goroutine rebuilds profiles incrementally from new history events,
coalesces notifications, persists stats and co-occurrence before the profile
row, and retries a failed rebuild with 30 s → 30 min backoff. The profile row is
the commit marker a later process loads; derived tables are rebuildable and
never make an older profile look newer than its evidence. Per-phase budgets
bound the history read (5 s) and persistence (10 s); a request never rebuilds.
Incremental updates apply only events newer than the stored profile. A late
event (an offline queue flushed days later, an import) would be skipped by that
timestamp test forever, so the profile also stores a history watermark: the
highest insertion order it has counted. An event above the watermark whose
timestamp is not newer than the profile's latest event (an equal timestamp
counts) forces a full rebuild from the retained history, with the existing
backoff. A profile stored before the watermark existed gets one such rebuild to
record it. The worker never builds from the newest-500 history slice a request
passes in (`RequestHistoryWindow`): a slice that long may be truncated, so it
reads the full history instead. Co-occurrence keeps at most 32 edges per item
and 6000 total, with a decayed distance-weighted score; exploration picks from
the lower-scoring half of the candidate pool.

The manager logs exactly the items rendered by each surface, with the
listener's own profile version, score, and signals. A later history event
attaches `started`, `completed`, or `skipped` to a matching impression within
10 minutes. `rec_decision` rows are purged after 90 days using its
`created_at` index, and expired feedback is purged on the same sweep.
Impressions and outcomes are local and never exposed to the browser.

Home reuses two bounded caches: a per-projection LibraryView for full-library
orderings and a per-profile candidate set of at most 1500 track IDs for the
seed shelf. Similar and next take repeat/completion evidence from the stored
profile and overlay events newer than its build; accounts without a profile use
the newest 1000 history events as the fallback. `New for you` claims “Fits your
listening” only when the ranker computed a positive profile contribution for a
rendered item.

`history_events` is kept forever; sign-out and ordinary cleanup do not delete it.
There is no retention setting: at household scale the table stays small, and a
pruning option would silently change the taste profile, which is rebuilt from
retained history.
`rec_decision` (90 days) and expired feedback are still purged on a bounded
background sweep.

**Playlist suggestions**

`GET /api/v1/playlists/{id}/suggestions` answers “what else fits this
playlist, for me” (contract in `docs/API.md`). The seed is the playlist's own
tracks as this account can see them, read through the same path as the detail
route, so a playlist the account cannot read is a 404/403 and a track hidden from
the account never seeds or appears. The ranker (`recs.Engine.RankPlaylist`)
summarises the playlist as:

- a **content centroid** in the TF-IDF space the other surfaces use, over at
  most 120 evenly spaced seeds (weight 0.46), so cost does not grow with a
  500-track playlist;
- the **artists and genres it already holds**, as normalised shares (0.12 and
  0.10), which is what produces `More from …` and `Shared genre: …`;
- the caller's **own profile and own-session co-listening** through the same
  contribution terms Home uses, as a small personal term (0.10), plus a
  **skip penalty** of 0.5 times the square of the song's own skip evidence, so
  one skip barely matters and repeated skips remove a song.

A candidate must relate to the playlist (centroid cosine ≥ 0.05, a shared
artist or genre, or a co-listening edge); a song that only fits the listener's
taste is a Home recommendation. Results use MMR over a 96–160 candidate pool,
at most two per artist and two per album, with no exploration slot, so the same
inputs give the same list. Cost on a 2,325-track library is about 4 ms p50 for
a 20- or 500-track playlist once the per-profile caches are warm
(`TestPlaylistRankBudget`, `BenchmarkRankPlaylist2325x500`; budget 30 ms). Only
the caller's profile is read; the engine is stateless and takes no other
account's data, which `TestPlaylistSuggestionsIgnoreAnotherAccountsTaste`
verifies end to end.

**Surfaces**

- `GET /api/v1/playlists/{id}/suggestions?limit=12&exclude=…` returns playlist
  suggestions with full tracks. The playlist page shows them as a collapsed
  *Suggested songs* section on editable playlists: nothing is requested until
  it is opened, rows stay in place after an add (shown as Added) so nothing
  reflows, and Refresh sends the IDs already shown as `exclude`.
- `GET /api/v1/home` returns `continue` (nullable), up to seven shelves, and an
  always-present `fallback` link to All Albums. Continue listening is a hero,
  not a shelf. A personalized shelf must include `reason` and `signals`; if the
  reason cannot be computed, omit the shelf.
- `GET /api/v1/recommendations/similar?trackId=…&exclude=…` returns seed-based
  neighbours for “More like this” and the track overflow menu.
- `GET /api/v1/recommendations/next?seedTrackId=…&exclude=…` returns queue
  continuation. The client appends only after the current queue is exhausted.
- `POST /api/v1/recommendations/feedback` is idempotent by `feedbackId`, records
  “show less like this” for 30 days, and hides a shelf that falls below four
  items.
- `POST /api/v1/history/events` is idempotent by `eventId`, records play,
  complete, and skip events, and accepts up to 50 per request. The client
  flushes on track change and reconnect.

**Cold start**

No plays and no favorites: Recently added, Genres, and the All Albums fallback.
Favorites only: keep the Liked destination, show a Liked shelf only with four
eligible favorites, and never claim play history from a favorite alone.
Recently played appears with four distinct non-skip events. Because you played
needs at least one completed play in the last 30 days and four eligible
adjacent albums. The hybrid affinity shelves (More like, Back into, Your top
artists, New for you) wait for at least five starts and a ready
profile; they are omitted rather than guessed. Home caps at seven shelves, so
Genres can be displaced when enough personalized shelves qualify. Never
fabricate a personal reason.

**Phase 1 ranking acceptance**

| Gate | Pass condition |
| --- | --- |
| Cold start with existing favorites | Zero plays but one or more favorites keeps the Liked destination; a Liked shelf appears only at four eligible favorites. Favorites never create a play claim: with no play history, only state shelves appear, and “Because you played” is omitted. |
| Sparse tags | Missing genre or year is neutral: do not exclude the track solely for it. A reason must cite only signals that exist; if no signal remains, omit the personalized shelf. |
| Feedback expiry | `feedbackId` is idempotent; `less_like_this` hides the item and `dismiss_shelf` hides the shelf for 30 days. After expiry, a shelf returns only with four eligible items; no indefinite suppression. |
| Reason fidelity | Every personalized shelf or recommendation response has a reason and at least one stored signal that matches its items. Non-personal shelves use `reason:null`. A random-only candidate never gets a personalized reason. |
| Zero eligible | If a shelf cannot reach four unique eligible items, omit it. Do not backfill with duplicates or repeat the same item; the All Albums fallback remains. Similar/next may return an empty `items` array. |
| Tiny catalog and diversity | Apply two tracks per artist and one track per album; prefer unheard. If a tiny catalog cannot produce four unique items, omit the shelf rather than padding it with repeats. Similar/next keep one track per album and two per artist; the client's own queue order is not rewritten. |
| Favorites and offline | Jellyfin remains the only favorites source: no local likes table, Liked Songs is `GET /tracks?favorite=true`, and offline is read-only. A future offline-like protocol is not a Phase 1 dependency and must not block fixture parity. |

**Privacy**

No analytics, telemetry, cloud account, or third-party recommendation call.
Listening history, the taste profile, co-occurrence edges, and the decision log
are local to the app database and scoped to one account; no cross-user
aggregate exists. Hidden tracks never enter the engine's per-account catalog.
Signing out removes the session and upstream token but deliberately keeps
history and recommendation state for the next sign-in. Only an explicit
account deletion/clear action removes it; no such UI or route ships in Phase 1.
A Jellyfin ListenBrainz configuration is the server owner's business and never
a browser call.

**Replay evidence and decisions not taken**

The offline harness (`go run ./cmd/reco-eval`, golden tests in
`internal/recs/harness_test.go` and `playlist_test.go`) replays a synthetic
corpus: 64 listeners, 1,600 tracks, a time split, graded NDCG@10 over every
held-out hit, and a paired bootstrap (1,000 rounds) whose **lower bound** is the
gate. The corpus is generated from taste clusters, so it shows whether the
ranker uses history the way the generator makes listeners behave. It is not
evidence about real listening, and a household of 2–8 listeners cannot power a
replay of its own: the 6-listener variant yields 4 held-out queries.

| Surface | Ranker | NDCG@10 | 95% CI of the paired lift |
| --- | --- | ---: | --- |
| Home | current affinity shelf | 0.0095 | |
| Home | hybrid | 0.0842 | +0.0747 [0.0497, 0.1003] over current |
| Playlist (42 queries) | last-track seed scorer (what exists without the feature) | 0.1918 | |
| Playlist | playlist centroid, no profile | 0.3746 | +0.1829 [0.1185, 0.2557] over last-track |
| Playlist | centroid + profile term (shipped) | 0.3673 | −0.0073 [−0.0401, 0.0274] vs centroid alone |

- **The personal term in playlist suggestions is not shown to help.** Over
  personal weights from 0.05 to 0.5 the mean difference from the centroid alone
  stayed between −0.012 and −0.017 with intervals spanning zero, and a strong
  artist-level skip penalty measurably hurt (−0.09, interval below zero) because
  the corpus's skips are random noise rather than dislike. The shipped term is
  therefore small (0.10) with a square-law, song-level skip penalty. It is kept
  because it is the only route by which a skip, a favorite, or own-session
  co-listening can change a list, not because the replay rewards it. The replay
  cannot measure that benefit; `TestPlaylistSuggestionsHonourSkips` pins the
  behaviour instead.
- **Item-to-item embeddings were not built.** A PPMI-plus-truncated-SVD
  embedding (24 dimensions, 30-minute sessions, five-track window), the same
  family as item2vec, was fused with the hybrid Home ranker by reciprocal rank
  fusion. Trained across all listeners it *lost* on the 64-listener corpus
  (−0.0138, [−0.0268, −0.0009]); trained only on the listener's own sessions,
  the privacy-compatible form, it did nothing (−0.0012, [−0.0089, 0.0069]),
  because Home excludes everything the listener has played and an own-session
  embedding has no vector for anything they have not. At household scale the
  replay produced 4 and 2 queries, too few for an interval. A cross-listener
  model would also break the rule that no cross-account aggregate is built. No
  code shipped; revisit only with a replay that has enough listeners and a
  documented decision to relax that rule.
- **Learned weights were not built.** Coordinate-ascent tuning of the Home
  contribution weights on half the listeners, scored on the other half
  (two folds, two corpora), changed NDCG@10 by −0.0050 ([−0.0220, 0.0103]) and
  −0.0038 ([−0.0169, 0.0083]); each fold chose different weights, which is
  overfitting at this size. The PLAN gate (10,000 decisions and five listeners)
  stands: `rec_decision` is being written, and the household has fewer than
  five listeners.
- The late-event watermark and the full-history read (the worker no longer
  builds from a request's newest-500 slice) close the backfill gaps.

**Party group suggestions (design note, not built)**

Not started: a group surface needs the public-room design settled first. The intended shape:

- *Seed and scope.* A host-triggered **Suggest for the room** action, per room.
  The seed is the room's queue and recently played tracks (the same centroid
  and artist/genre shares as playlist suggestions). Nothing is stored on any
  profile, and no room-level taste is persisted.
- *Visibility first.* Candidates come from the **intersection** of the
  catalogs visible to every present member that has an account, so no member can
  be shown a track they cannot already access. Guests have no profile and add
  nothing to taste; they are not allowed to widen the intersection.
- *Blend.* Each present member's profile scores the candidates inside the
  server; the scores never leave it. Each member's scores are converted to
  within-member rank percentiles, so a listener with a sharp profile does not
  outweigh the others, then combined by least misery: `0.5 × mean + 0.5 × min`
  of the percentiles. A track one member has skipped repeatedly (the same
  song-level skip evidence as playlist suggestions) is excluded for the room.
- *Explanation.* Aggregate only: `Fits what the room plays`, `Shared genre: …`,
  `Nobody here has skipped it`. Never a per-member attribution such as
  “because Alex plays …”, which would disclose a profile.
- *Approval.* Suggestions are proposals the host accepts into the existing
  Party queue under the room's current add rules; nothing is queued
  automatically. Recompute when membership changes.
- *Evidence before shipping.* Extend the harness with synthetic rooms of two to
  four listeners and gate on the **minimum** member NDCG@10, not the mean: the
  blend must beat the mean-only blend with a positive interval lower bound.
- *Logging.* Decisions under a `party` surface keyed by the host's account and
  a room hash, with aggregate signals only.

## Downloads and offline replay

Downloads are Phase 2. The model is:

- **Rendition** — the bytes for one track at one codec/bitrate/source version:
  `{renditionId, trackId, bytes, sha256, etag, contentType, durationMs, art}`.
- **Album manifest** — ordered metadata and rendition references:
  `{albumId, title, artist, year, art, tracks:[{disc, no, title, artist,
  durationMs, renditionId}], missing:[]}`.
- **Pin** — the user's intent to keep an album or a track.
- **Job** — the persisted download journal:
  `{jobId, scope, targetId, tracks:{renditionId:{state, committedBytes,
  attempts, error}}}`.

One rendition is stored once and referenced by any number of manifests and
pins. Deduplicate on bytes or a server content key, never on title alone.

**Storage**

- Audio bytes: OPFS at `/users/<userId>/renditions/<renditionId>/part-NNNN`
  while downloading. After every part verifies, concatenate them into one
  `<renditionId>.audio` file, verify the final digest, and delete the parts.
  Playback uses that single file; parts exist for resume, not for playback.
- The service worker is network-only for `/api/v1/*`. It never caches a
  protected art URL, a partial media response, or a Range response.
- Metadata, manifests, pins, jobs, queue, and listening history: IndexedDB,
  namespaced by `userId`.
- App shell: Cache Storage. Artwork: app-owned IndexedDB/OPFS blobs, not HTTP
  or service-worker cache; see the PWA section.
- Per-account download cap defaults to 8 GB and is user-adjustable. A global
  browser cap also applies. At the cap, pause new jobs and ask the user to
  remove something; never delete another account's audio.

**Transfer**

1. Fetch the manifest; it includes `durationMs`, `art` version, `bytes`,
   `sha256`, `etag`, `contentType`, and a same-origin file URL per track. Both
   manifest routes reject a browser-reported cross-site request with `403
   forbidden`, and a ready manifest is returned only after a live visibility
   recheck. A track hidden since the catalog read is `missing` in an album
   manifest, or `404` for a track manifest.
2. Download fixed-size parts with `Range` and `If-Range`. A `206` appends; a
   `200` restarts that track; `416` triggers a manifest refresh. The first
   non-zero Range part rechecks visibility live; later parts may reuse a 30 s
   per-(session, track, source, validator) result, while the account download
   policy and app session stay live on every request.
3. Validate every `206`: start/end/total match the request and manifest
   length, `Content-Length` equals the range length, and the `ETag` matches.
   Any mismatch aborts that track.
4. Update `committedBytes` only after the part write resolves.
5. Concatenate the verified parts into one file, verify final length and
   SHA-256, then mark the track `complete` and delete the parts.
6. Album status is derived from verified tracks: `partial(n/m)` for missing or
   unavailable rows, `failed(k)` for transfer failures, never a temporary lie.
   `complete` means every available track verified; it never hides a missing
   row.

On relaunch, any `downloading`/`verifying` row without a live Web Lock becomes
`interrupted`; recompute committed bytes from part files (minimum of recorded
and actual size) and resume. If a verified final file already exists, mark the
rendition complete and discard leftover parts. If a final file exists but does
not match the digest, delete it and rebuild from the parts. If a `416` or
validator mismatch reveals a new source version, refresh the manifest and
invalidate **only the affected track**; completed siblings stay intact.

Hold two locks: `dl:${userId}:album:${albumId}` for the job and
`dl:${userId}:rend:${renditionId}` for each rendition. A track download and an
album download of the same rendition cannot race. A second tab shows
“Downloading in another tab” instead of starting a duplicate.

**Playback and queue**

A partial album is usable. Missing tracks remain visible and disabled. When
offline and advancing, the player skips entries whose audio is not downloaded,
announces “Skipped N tracks not downloaded”, and continues to the next
available track. It does not reorder the album or silently drop rows. Online,
the row can offer “Connect to play”. Duplicate disc/track positions are kept
and ordered by title then track ID.

**Deletion and quota**

Delete the manifest or pin, then mark-and-sweep renditions no remaining
manifest, incomplete job, or track pin references. Deleting an album keeps a
separately pinned track. Deleting a track that an album still references keeps
the blob. A blob currently playing is deferred until the audio element releases
its URL. A startup and post-deletion sweep reconciles OPFS/IndexedDB orphans in
bounded passes (at most 500 removals per pass) and only inside the account's
own directory. Quota accounting is per account and global; cross-account
eviction never deletes another account's audio. Resume after account switch
only for the same account.

**Server artifact**

Jellyfin's transcode output is not a stable artifact: its length and validators
can change per request. The Go service therefore exposes a stable download
rendition per track. Phase 2 prototype downloads are limited to direct-playable
sources. A fixed-profile AAC/M4A artifact is gated by the real Jellyfin gate,
never labelled lossless, generated once, and cached under the data directory,
keyed by item ID, source validator, and profile. It returns `Content-Length`, a
strong `ETag`, `Accept-Ranges: bytes`, and `X-Music-SHA256`. The digest is
computed once when the artifact is prepared and stored with its metadata; the
client verifies it after assembly, and the file route never re-hashes. A ready
manifest is metadata plus a URL; it does not copy bytes into the response.
Generation may return `202` with a retry hint; the manifest is not “ready”
until the digest exists. The artifacts directory is bounded (512 MiB total,
256 MiB playback renditions) and swept at startup and every 15 minutes; room is
made only when enqueuing, reusing a sweep less than 5 s old, and worker DB
calls have 5 s timeouts.

## PWA shell and layout

Main navigation has four destinations on every size: Home, Search, Library,
and Settings. On phones and tablets (under 1024 px) all four are nav items,
as icons with accessible names on phones. On desktop (1024 px and up, expanded
sidebar and collapsed 72 px rail alike) the upper main menu holds only Home,
Search, and Library; Settings lives in the account row at the foot of the
sidebar — avatar, display name, and gear in one 44 px link to
`/settings#account`, with accessible name and tooltip `Settings`,
`aria-current="page"` on `/settings`, and a quiet accent tint there. In the
collapsed rail the same link is the 44×44 px avatar-only control at the foot.
On desktop the sidebar also holds the wordmark, the search affordance, New
playlist, Liked Songs, the playlist list, and that account footer. Library is current for
every `/library/*` route. Liked Songs and Downloads sit in the Library tab bar
after a separator as icon-only tabs (heart and download, with a download count
badge); **Playlists** is a text tab after Songs. Queue is in the Now Playing header and the player bar.
Track actions open in a dismissible bottom sheet on phones and next to the
track on wider screens. Tap opening and dismissal leave controls unhighlighted;
keyboard focus inside the menu uses a local fill and icon/text color.
Nothing focuses a text field on its own: opening a page, dialog, menu or picker
never moves focus to an input (dialogs focus their title, and a tap or click
puts the caret in a field). Text inputs and selects use a quiet local focus
state: the 1 px border steps to `--muted` and the fill to `--surface-hover`,
with no outer ring, glow or accent halo. Buttons, links, switches and tabs keep
the visible focus ring.
Library contains the permanent **Liked Songs** route at `/library/liked`.
The PWA and service worker require HTTPS, with a localhost development
exception. In Dark, Light, and System modes, the page, navigation, mini-player,
and browser theme-color share the same canvas color. Accent is reserved for
play, active navigation, the playing state, and focus.
Now Playing blends a tone sampled from the current cover into a full-width
gradient. On phone layouts both ends of the gradient share the browser tint
through the safe areas, so the status bar and bottom toolbar meet the canvas.
Leaving Now Playing or losing the cover restores the normal browser tint.
Background changes do not affect the stream or layout.

**Appearance.** Mono is the default palette in both slots: an account that has
never explicitly chosen a palette gets Mono for day and Mono for night, in the
frontend store, the boot shell, the CSS root tokens, and the server default.
Every Mono token is an exact neutral grey (R=G=B), so accents, focus rings,
selected tints, switches, progress and the like heart carry no green cast.
Classic remains available as an explicit choice and retains the original warm
canvas and green controls; Ocean uses cooler blue surfaces, and Lilac uses
warmer violet surfaces. Day and night versions have separately tuned
foregrounds and accents. The palette names describe the colors; they do not
assume a device or mood. A saved appearance row is only written by an explicit
save, so an account that chose Classic keeps Classic; accounts with no row
simply start on the Mono default.

An account saves one day palette, one night palette, and one theme mode
(System, Light, or Dark) on the Music server, synced across its devices. The
mode defaults to **System** and the palettes to Mono in both slots, so an
account that has never saved anything is System+Mono. System uses the
device's appearance to choose the appropriate palette. Music refreshes these
choices when signing in, returning to the app, or reconnecting, keeps the
last saved appearance cached per account on the device (`music.appearance.
<accountKey>`, mode included) for the first paint and offline, and applies
another tab's cached change at once through the storage event. A Settings
mode change applies optimistically and saves with the same pattern as the
palettes (revert plus a quiet inline notice on failure). Cover art still
determines the Now Playing gradient, with the selected palette used for its
underlying canvas and controls.

**Signed-out state is always System+Mono.** The sign-in page, Quick Connect,
a guest page, and the moments after sign-out or session expiry ignore any
cached account mode/palette and follow the device with the Mono pair —
boot splash colours, `theme-color`, the status-bar style, and the
favicon/manifest/touch-icon links included — until a successful sign-in
applies the account's saved appearance. Signing out therefore returns to
System+Mono immediately, with no flash of the previous account's palette.

**Migration seed.** Before modes synced, the mode lived only in the
browser-local `music-theme` key. On the first signed-in load where the
server reports `modeSet:false` (no explicit mode saved yet), a valid legacy
value is saved once as the account's mode and the local key removed; with
no legacy value the account stays System. Stored palette pairs are never
changed by the seed. See [Appearance preferences](API.md#appearance-preferences).

**Settings.** Account, appearance, playback, library, app, offline storage, and
downloads share one page, in that order. Playback has a single switch,
Autoplay continuation.

On phones and tablets (under 1024 px) the sections are one plain column, as
before. From 1024 px the sections become quiet outlined cards (1 px line, the
`--card-pad` padding, `--section-gap` between them) in CSS columns: two columns
from 1024 px and three from 1760 px. Columns rather than grid rows, so a short
card never leaves a hole beside a tall one; each card is kept whole and the DOM
order is the reading order down each column (Account is always the first card of
the first column). The page frame caps the content at 1920 px and centres it
beyond that, so the right gutter equals the left (`--page-gutter`) and the
content spans at least 85 % of the main area from 1280 px up. Rows inside a card
drop their own frame so outlines never nest, and the `#account` anchor keeps
working. Values that arrive after the first paint (profile name, refresh times)
sit in fixed-height lines, so nothing moves when they load.

**Library refresh.** Library has **Refresh library from Jellyfin every
[−] N [+] minutes**: a numeric field (1–1440, default 15, 16 px text, no
automatic focus, quiet muted-border/fill focus) with 44 px stepper buttons. It
saves on blur or Enter, or on each step, with the same calm inline "Saved", an
optimistic update that rolls back with a message on failure, and the
`revision` conflict rule as the palettes and the profile name; it is stored per
Jellyfin account (`GET/PUT /preferences/library`, see
[Library refresh](API.md#library-refresh)) and cached per account on the device.
A value that is not a whole number from 1 to 1440 is refused on the device with
its text kept so it can be fixed, and never sent. Below it, **Last refreshed**
and **Next refresh** ("After 10:22") come from the server's cached copy, and
**Refresh now** starts an immediate refresh. The page then re-reads the state a
few times with growing delays (1.2 s up to 15 s, at most five reads) until the
rebuild finishes; there is no standing poll. A 429 answers "Refreshed a moment
ago. Try again shortly." and the button waits. Offline the controls are disabled
with "Connect to change this setting."

**Profile name.** Account has a **Profile name** field (40 characters,
44 px, 16 px text so iOS does not zoom) with the helper "Shown in Music
instead of your sign-in name." It saves on blur or Enter with a calm inline
"Saved", **Use sign-in name** clears it, and Escape reverts the field. The
name appears optimistically and rolls back with a message if the save fails;
nothing focuses the field automatically. It is a per-Jellyfin-account app
preference stored by the Music server next to the palettes
(`GET/PUT /preferences/profile`, see [Profile name](API.md#profile-name)),
cached per account on the device so it shows before the first request returns,
and refreshed when signing in, returning to the app, or reconnecting. Offline
the field is disabled with a note, as the palette pickers are. A write carries
the last known `revision`; if another device saved first, the field shows that
device's name and asks the person to try again.

Jellyfin stays authoritative for identity: `user.name` from `GET /auth/state`
is still the sign-in name, and the profile name is display text, never used for
authorization. It replaces the sign-in name as the visible text of the sidebar
account row (and its initial-letter avatar) and as the Settings account
heading; the row's accessible label and title name its destination, `Settings`.
The row is always one line with an ellipsis, so an email-style sign-in
name no longer wraps. The sign-in name appears as secondary text ("Signed in
as …") only in Settings, and only when a profile name is set. Party shows the profile
name to other members and guests (see [Party rooms](#party-rooms-private-and-public-guests)),
and the Jellyfin name only when there is none.
Signing out and clearing listening data keep the name, as they keep the
palettes.

Design references: [Apple color guidance](https://developer.apple.com/design/human-interface-guidelines/color),
[Android themes](https://developer.android.com/design/ui/mobile/guides/styles/themes),
the [WCAG text contrast guidance](https://www.w3.org/WAI/WCAG22/Understanding/contrast-minimum.html),
and the [systematic review of color and emotion](https://doi.org/10.3758/s13423-024-02615-z).

### Design tokens

`frontend/src/lib/styles/global.css` is the single source of spacing,
radius, type, elevation and layer values. Components use the tokens instead of
local 5/6/10/14/18/22 px one-offs.

| Group | Tokens |
| --- | --- |
| Spacing | `--space-1…7` = 0.25/0.5/0.75/1/1.5/2/3 rem (4/8/12/16/24/32/48 px at the default size); they follow the root text size |
| Page | `--page-gutter` = 1 rem phone, 1.25 rem ≥430, 1.5 rem ≥600, 2 rem ≥1280, 3 rem ≥1920; `--frame` = 1920 px; `--section-gap` = 1.5/2/3 rem; `--page-header-gap` = 1/1.5 rem |
| Rows and cards | `--row` 64 px and `--row-compact` 56 px (minimum heights; rows grow with large text), `--row-pad-y` 0.5 rem, `--row-pad-x` 0.75 rem, `--row-gap` 0.5 rem, `--card-pad` 1/1.5 rem, `--control` 44 px |
| Menus | `--menu-pad` 1 rem, item padding 0.75/1 rem, item gap 0.25 rem, control gap 0.5 rem |
| Radii | `--radius-sm` 8, `--radius-md`/`--radius` 12, `--radius-lg` 16, `--radius-pill` 999 px |
| Type | rem, so 200% root text scales every label: `--text-h1` 1.75/2.25/2.5 rem (28/36/40 px at 320/600/1024+), `--text-h2` 1.25, `--text-body` 1, `--text-meta` 0.8125, `--text-caption` 0.75 (minimum) |
| Icons | `--icon-md/lg` 18/20 px, stroke 2 |
| Layers | nav 20, player 30, party chip 35, alert 40, popover 50, toast 60, skip 100 |
| Elevation | `--shadow-1`, `--shadow-2`/`--shadow-art`, `--shadow-toast`, `--shadow-art-text`; Day versions are ink-tinted, never black |
| Quiet surfaces | `--wash` (ink at 6%) for hover; selected rows use accent at 9%; the sidebar uses outlines, not fills |
| Desktop chrome | `--chrome-top` (24 px) is the top inset of the sidebar header and the Now Playing top row so the two line up; the player bar is 96 px (16 px seek strip, 80 px row) |

`--line` and `--line-strong` derive from the live palette `--ink`, and
`--danger` is mixed with it, so Mono/Ocean/Lilac never inherit Classic's
green rules. `--sidebar`, `--rail`, `--tabs`, `--mini-player` and
`--player-height` are px values (as are `--control` and the icon sizes): 200% text
may not grow fixed chrome, which stays near a fifth of a 568 px screen. Rows
use `min-height`, never a fixed height, so large text wraps instead of clipping.
The layer scale is applied to the shell (`.app-nav`, `.player`,
`.party-chip`, `.status-dock`, `.toast`, `.skip-link`). Menus and popovers
use `--layer-popover` (50): render them `position: fixed` with the
`.popover-layer` class and move the node to `<body>` with `use:portal`
(`#lib/actions/portal.ts`), so the nav (20) and player (30) stacking contexts
can never trap them under the alert (40) or the party chip (35). Native
`<dialog>` elements stay in the browser top layer. Popover code caps its height
to the space above `player.y − 8` and flips upward when needed.

Shared page utilities live in the same file: `.page` (content frame),
`.page--gutter` (frame plus safe-area gutter when the host has no padding),
`.page-header` with `__eyebrow`/`__title`/`__meta`/`__actions`, `.section`,
`.empty-state`, `.back-link` (44 px hit area), and `.chip`/`.pill` (32 px
visual, 44 px chip hit area: the pseudo-element is measured from the padding
box, inside the 1 px border, so it extends 7 px). The artist link under a song
title is small text with a 44 px hit area made the same way, extended mostly
downward into the row's own bottom padding so it takes little of the title
above; the row's play button stays the primary target and the link only owns the
artist text and its margin. Page headers use `--page-header-gap`; sections use
`--section-gap` and `--space-4` internal gaps.

**Shared components and utilities.** Pages compose these instead of local copies:

- `Pager` (Previous/Next page links and the item range, in a labelled landmark), `TrackList` (the
  `ul` and size container every track list shares) with `TrackRow` and
  `PlaylistTrackRow`, `CardGrid` (album, artist and genre cards; columns follow
  the content frame, not the viewport), `CollectionActions` (Play, Shuffle and
  extra actions for album, artist, genre and playlist headers), `Switch` (the
  only on/off control, 44 px hit area), `ClearQueueButton` (inline
  `Clear N songs?` with Cancel/Clear; Escape backs out), `StatePanel` and
  `ErrorState`.
- `use:portal` and `placePopover`/`scrollFade` (`#lib/actions`) with the
  `.popover-layer`, `.popover-surface`, `.menu-scroll`, `.menu-item`,
  `.menu-sep` and `.scroll-fade` classes build every menu: portaled to
  `<body>`, fitted to the viewport above the player, scrolling inside with an
  edge fade because scrollbars are hidden.
- Large text: a scrolling grid (menus, sheets, dialog bodies, panel lists)
  sets `grid-auto-rows: max-content` so rows grow instead of overlapping, and a
  grid inside a narrow page uses `minmax(0, 1fr)` columns so one wide child
  cannot widen the page. Titles break long words (`overflow-wrap: anywhere`).
- `.status-dock` (one fixed slot above the player for connectivity and
  playback alerts), `.page`, `.page-header`, `.section`, `.empty-state`,
  `.back-link`, `.chip`/`.pill`.

**Header order.** Every page starts with its `.page-header`: eyebrow (optional),
title, meta, then actions. Library pages render the header, then the Library
tabs, then the content, in that DOM order, so keyboard focus follows the
visual order (header controls such as the Albums sort come before the tabs).
Detail pages with a parent (playlist) put a 44 px back link above the header.

**Track rows.** Songs, Search, Album, Liked, Playlist and Queue rows share the
64 px row, 0.5/0.75 rem padding and the same breakpoints: below 600 px the
duration and play glyph are dropped (art and title are the play target), 600 px
and up shows the play glyph, index and duration, and only from 1024 px does the
album name join the artist line. Queue items store a single
`Artist · Album` subtitle, so that line truncates instead of dropping the album.

**Cards play where they are.** An album card already plays straight from a
badge on its cover instead of making the listener open the album and press
Play there. Artist and genre cards, and artist/genre items in Home shelves,
share the same pattern: a relative wrapper around the card link holds an
absolutely positioned cover frame (`pointer-events: none`, `aspect-ratio: 1`)
whose only tap target is a sibling quick-play button (never nested in the
link) sized `var(--control)` (44 px) around a 32 px accent badge labelled
`Play <name>`, with a busy guard and `disabled` while a Party lease holds the
player. The card body still navigates and the wrapper adds no layout. An
artist plays as its page does (each album's tracks in order under an artist
context) and a genre as its page does (its first title-sorted page under a
genre context); `frontend/src/lib/state/quick-play-collections.ts` owns both
loads and the detail pages reuse it, so the card and the header cannot drift.
Artist and genre loads are not gated offline locally: whatever the catalog
returns is handed to the player, which surfaces its own notice.

Layout breakpoints are exactly 600 and 1024 px, with gutter-only steps at 430,
1280 and 1920 (a 1440 step changes only the section gap). Use matched `width < 600px` / `min-width: 600px` pairs so an
edge never matches both sides; 360 px is a content reference, not a shell
breakpoint. The shell keeps the phone bottom tabs below 600 px; from 600 to
1023 px (tablets, 768 px portrait, phone landscape) it switches to the 72 px
icon rail, which is icon-only (accessible names carry the labels) like the
phone tabs and the collapsed desktop rail. On phones the current tab is a
64 × 40 pill centred behind its 24 px icon (never closer than 8 px to the
cell edge, even at 320 px), in the same accent tint and colour as the Library
tabs and the desktop rail; the cell itself is never filled. The current icon
is heavier (the house solid), the others outline. With the mini player above,
the bar has no rule of its own; alone, a hairline marks its edge. The
mini player above carries no expand chevron: the whole title area opens Now
Playing, and the play button is the 44 px control. Short-height rules are the only
other media queries: below 500 px of height and 600 px of width (landscape
phones) the tabs shrink to 48 px and the mini player to 52 px; from 1024 px wide
and at most 720 px high Now Playing, album and artist headers, and the card grid have landscape
rules at ≤520 px high. Track lists adapt to their own width with container
queries in rem, so large text behaves like a narrow screen: below 22rem the art
shrinks to 32 px and titles may take two lines; when the title column would drop
under 8rem Like moves into the row menu; below 14rem art, track number and play
glyph go. More and Remove keep their 44 px targets.

Shell status rules: the phone mini player exists only while a track is loaded;
`html.player-idle` collapses `--mini-player` and `main`'s bottom padding
together, so nothing is hidden behind an absent bar. On Now Playing under
600 px the tabs and mini player are hidden and `--tabs`/`--mini-player`
collapse to 0, so docked status sits at the screen edge. While a text field is
focused on a phone the mini player is hidden (not removed), so the keyboard
never leaves a bar over the content and no padding changes.
Connectivity and playback errors share one fixed `.status-dock` above the
player, never an in-flow row, so going offline or reconnecting cannot shift
the page; the dock aligns to the page gutter on desktop and clears the rail or
sidebar (and the collapsed rail). Its measured height is
`--transport-alert-reserve`; toasts, the party chip and `main`'s bottom padding
read it together with `--party-chip-reserve`, and `scroll-padding-bottom`
includes both. The party chip contracts to a 44 px icon on the collapsed rail.

| Width | Navigation | Player | Content inset |
| --- | --- | --- | --- |
| 320–599 px | 60 px bottom tabs + safe area | 64 px mini player above tabs, only while a track is loaded | bottom `60 + safe-area + 24 px`; add 64 px while playing |
| 600–1023 px | 72 px icon rail | 64 px bottom bar | left 72 px; bottom `64 + 24 px` |
| 1024–1439 px | 232 px sidebar, collapsible to 72 px | 96 px player bar | left 232 px (72 collapsed); bottom `player + 24 px` |
| ≥1440 px | 232 px sidebar, collapsible to 72 px | 96 px player bar | same; the content frame is `--frame` = 1920 px and centred only beyond that |

The content frame takes the whole width between the sidebar (or rail) and the
window edge, inside equal gutters: 32 px from 1280 and 48 px from 1920. It is
capped at 1920 px of content and centred, which only happens in windows wider
than about 2200 px (with the sidebar open), so there is never a dead strip beside
the content on 1440–2160 px windows. Home shelves, grids and lists measure the
frame, not the viewport: a shelf's title, See all and card row share the frame's
edges, and "See all" text ends on the right gutter. At 1024 px and up a shelf
row shows a whole number of cards that exactly fills it (3 columns from 1024,
then 4…10 at 840/1056/1272/1488/1704/1920/2136 px of shelf width), so a wider
window adds a column instead of leaving a gap; the rest scrolls sideways.
Home shelves carry enough items to fill the row (state shelves up to the
24-item cap, personalized and genre shelves up to 16, appearing from four),
the clipping edge fades subtly, and fine-pointer desktop gets quiet
previous/next arrows on hover or focus. Phones keep the plain peeking rail.
Card grids use `auto-fill`. In a track list at least 56rem wide (Songs, Liked,
Search, Playlist) the album leaves the credits line and becomes its own column
beside Title/artist, and the queue page's `Artist · Album` line becomes a column
beside the title; Like, More and the time stay right-aligned. Now Playing takes
the page gutter on both sides.

Rules:

- Artwork is always `aspect-ratio: 1`; titles reserve two lines; subtitles
  reserve one; shelf rows and player/nav have fixed heights. Skeletons use the
  same boxes.
- One `<audio>` element lives above the router. Mini player, Now Playing, and
  Queue read the same store. A route change never stops or restarts playback.
- Home's Continue listening card follows the same current track and playhead.
  It uses saved listening history when there is no current track.
- The compact player keeps Play/Pause on the trailing side, with a full-height
  Now Playing link beside it. It uses the same compact controls when large
  text or safe-area insets leave too little width for expanded controls.
- On phones, Now Playing puts Play Similar just left of Previous and Like
  just right of Next, with Play/Pause centered. On short, wide landscape
  viewports, the controls sit beside the cover.
- Search keeps the previous result set visible while the next query loads,
  marked `aria-busy` with a slim progress line. Results replace only when
  complete. Live updates preserve the draft, caret, and focus; an explicit
  submission moves focus to the results.
- **Tap to play.** Album and playlist covers carry a corner play badge, and
  sidebar playlist rows, the sidebar Liked Songs row, and the Liked Songs
  card on the Playlists page carry a trailing play button: each starts the
  collection from its first song without opening its page, while the card or
  row itself still navigates. Sidebar buttons are revealed on hover (fine
  pointers) or keyboard focus; every target is 44 px, disabled while another
  device holds playback, and the playlist menu's first item is Play for
  keyboard and screen-reader users.
- Recommendation shelves update atomically in a reserved slot. During a
  session the card count stays stable; a shelf that loses too many items is
  hidden on the next Home visit, not while the user is scrolling.
- Download status uses a fixed badge and fixed progress line. “Queued”,
  “Downloading 42%”, “Downloaded”, and “Failed” must not change row height.
- Filters and sort live in the URL. Album, artist, genre, Liked Songs, queue,
  and Now Playing are real routes. Back restores the previous grid and scroll;
  Now Playing pushes history and back closes it.
- Route transitions are 150–200 ms opacity/transform. Reduced motion removes
  them. Focus moves to the new `h1`; sticky chrome never obscures the focused
  control.
- Safe areas use `viewport-fit=cover` and `env(safe-area-inset-*)`. Use
  `100svh`/`100dvh`; never `100vh` for the shell. Never disable zoom.
- Offline and update status never take a layout row: the offline line lives in
  the fixed status dock above the player (or above the tabs when idle), so an
  offline/online transition moves no content. A reconnect reconciles silently; an update waits
  for an explicit reload and never interrupts audio.
- Liked Songs empty state is “No liked songs yet”; offline it is read-only with
  “Connect to change”.

**App-owned artwork**

The service worker does not cache `/api/v1/art/*` and the browser HTTP cache is
disabled with `Cache-Control: private, no-store`. The app fetches the protected
art URL with the session cookie, stores the bytes as an account-scoped blob in
IndexedDB or OPFS (`server + user + item + tag + size`), and creates an object
URL for `<img>`. Object URLs are revoked on unmount; blobs expire after 30 days
or when the tag changes. Logout and account switch purge the old account's art.
Cross-tab account events force the same purge and stop playback.

**Budgets**

| Metric | Budget |
| --- | --- |
| CLS, all routes | ≤ 0.05 |
| CLS, player/nav during resize or status change | ≤ 0.02 |
| LCP, cached / cold mobile 4G | ≤ 2.0 s / ≤ 2.5 s |
| INP | ≤ 200 ms |
| Local search, 5k tracks | ≤ 100 ms |
| Server search p95 | ≤ 400 ms |
| Route transition | ≤ 200 ms |
| Initial route JS | ≤ 180 KB gzip |

Measured with Playwright and `PerformanceObserver` layout-shift entries, plus
screenshot/DOM box checks for artwork, player, progress, and navigation at
320, 390, 768, 1024, 1280, and 1440 px. A budget or box failure is a blocker.

## Desktop library and playback (Phase 1.5)

Phase 1.5 is desktop-first at ≥1024 px. Phone layouts stay as they are except
Library gains a Playlists tab; a phone keeps its single-column Now Playing and
gets no Related tab.

### Shell and navigation

- One shell: a fixed 232 px sidebar (`--sidebar: 14.5rem`) with a 1 px right
  border, a scrollable middle, and a fixed footer. It is not a floating card,
  and there is no global top bar.
- Sidebar header: the brand link — a 28 px official logo tile (`AppLogo`)
  followed by the `Music` wordmark — to `/` (`Music, Home`, 44 px target, no
  fill), aligned with the nav icons' left edge, plus a 36×36 collapse control in a 44 px hit
  area. There is exactly one Search entry, the `Search` item in the menu below:
  no second search field above it (a styled link to the same page was removed as
  a duplicate). Search is a link to `/search`, so the Search page owns the draft,
  caret, and focus.
- The four app destinations stay Home, Search, Library, and Settings. On
  desktop the upper main menu is Home, Search, and Library only; Settings is
  the account-row link in the footer (below), in both the expanded sidebar and
  the collapsed rail. Under 1024 px Settings remains the fourth nav item.
  On `/library/*`, `/playlist/*`, `/album/*`, `/artist/*`, and `/genre/*`,
  Library stays current; the active playlist is also current. Two indicators
  are correct: section plus item. On `/settings` at desktop sizes no upper
  menu item is current and the account row is.
- Under a divider (the pinned block's 8 px grid gap is the only space around
  it, so New playlist sits as far below the divider as Liked Songs sits below
  New playlist): a full-width 44 px `New playlist` pill, the pinned
  `Liked Songs` row (heart, the title and a `N songs` line like a playlist row;
  the line is reserved so the count arriving never moves the title), then the
  user playlists.
  The list is text-only: title plus `N songs` or `Shared · N songs`. No cover
  in the sidebar. It scrolls with a hidden scrollbar and a 24 px bottom fade;
  the scroller keeps 24 px bottom padding so the last row clears the fade.
- Footer: a 44 px account row with a 28 px initial avatar, the display name,
  and a gear icon; it links to `/settings#account` and is the one desktop
  Settings entry, with accessible name and tooltip `Settings`. On `/settings`
  it carries `aria-current="page"` and a quiet accent tint (a fill only, no
  edge bar; the ink text stays ink). Sign-out, downloads removal, and storage
  stay in Settings. There is no second account menu.
- Two nav landmarks: `Main` and `Playlists`. Rows are 52 px; every target is at
  least 44 px. Playlist rows expose a trailing 32×32 more button (44 px hit)
  only when `canEdit`/`canDelete`; it is visible at 55% opacity and is never
  hidden from keyboard or touch.
- Collapse: `music.sidebar.collapsed` (device-local) persists a 72 px icon
  rail. It shows the logo mark alone at the same x as expanded (the wordmark
  folds to zero width, animated only under no-preference motion), an expand control, icon-only navigation with
  accessible labels (Home, Search, Library), a plus button, a heart button, a library button to
  `/library/playlists`, and the avatar — the same account-row link, 44×44 px
  with accessible name `Settings`, so the rail still reaches Settings. The playlist list is hidden. Focus
  stays on the toggle; width animates 180 ms only on user action and not under
  reduced motion or on first load. At <1024 the sidebar is not rendered; the
  collapsed preference is remembered for the next desktop visit.
- Loading uses six 52 px skeleton rows; empty says `No playlists yet` with
  `Create one`; error says `Couldn't load playlists.` with `Try again`; offline
  renders the cached list read-only and disables create/more with
  `Connect to change`.
- The sidebar never owns canonical membership. It renders the playlist store,
  which reads the API and reconciles after mutations.

### Now Playing two-pane

At ≥1024 Now Playing is a fixed-height immersive page (`100dvh`), not a
centered sticky column:

```text
page        = 100dvh
top bar     = 48 px
grid        = 100dvh − var(--player-height) − 48 px
art width   = min(column, 520 / 480 / 360 px)
art height  = grid − 220 px
```

- Inline padding is 32/28/24 px at 1440/1280/1024; the grid gap is 32/24/20;
  the right panel is 400/384/360 px. The art column takes the rest.
- `.np-grid` is `minmax(0, 1fr) var(--np-panel)`. The left pane vertically
  centers the square art (border radius `var(--radius)`, semantic art shadow)
  with the artwork inside the art box, then a one-line (ellipsised) title and one
  line of artist/album links. The right panel is a solid `var(--bg)` surface
  with no outer border or divider lines: separation is spacing only, and there
  is no translucent card over the cover gradient.
- The local 48 px top bar holds close/back (44 px), a two-line `Playing from`
  crumb with the context title (or `Queue`), `Add to playlist`, and `Queue`
  (which focuses the Up next tab instead of navigating). No search or avatar.
- Tabs are `Up next` and `Related`, styled exactly like the Library tabs
  (quiet left-aligned pills, accent tint when active, no underline): 44 px, roving tabindex, arrow keys
  with wrap, Home/End, and **manual** activation (Enter/Space) because Related
  fetches on first open. The active tab persists across track changes and
  resets to Up next when the route is re-entered.
- Up next rows use the same 64 px geometry as `TrackRow`. The current row has
  animated bars (static under reduced motion), an ink title and a quiet
  `--wash` tint: no filled highlight bar. A static `N songs · duration` line
  (`formatUpNextSummary`) replaces filter chips; the duration appears only when
  every upcoming duration is known, never as `0:00`. Rows have a play target,
  a duration, and a trailing 44 px more menu (hover-revealed with a fine
  pointer, always visible on touch) with Play, Move up, Move down, Move
  to top, Remove, and Add to playlist. Reorder announces
  `Moved <title> to position N of M.` through one polite live region. Drag is
  not required; the menu is the WCAG 2.5.7 path.
- One calm `Playing from <name>` line plus a quiet `Save` button stays above
  the panel content on every tab. Save is the queue save: current plus upcoming, 500 max. There is exactly one
  `Playing from` line on screen: the panel header at ≥1024, the top-bar crumb
  below it. `Clear queue` is a quiet text button at the end of the Up next list and on `/queue`, and asks
  `Clear N songs?` inline before removing anything.
- No large in-page transport on desktop. One 56 px play/pause overlay on the
  artwork calls `player.toggle()`; the player bar owns previous/next/seek.
- Empty queue and no related tracks are normal states. With no current track
  Now Playing shows only a centered `Nothing playing` state with a `Browse
  library` link: no placeholder cover, seek bar, disabled transport or panel.
- At 1024×600 the art is 256 px and the panel scrolls internally; the page
  does not scroll and nothing is clipped. At <1024 the existing single column,
  top row, and page transport stay; there are no tabs.

### Player bar

At ≥1024 the bar is 96 px tall and spans the full viewport, including under
the sidebar, with `background: var(--bg)` and no top border: the seek strip is
the bar's only top edge. Clicking an empty part of the bar opens Now Playing
(the title link is the keyboard and assistive route; buttons, the seek strip,
volume and menu keep their own behaviour); on `/now-playing` it does nothing.

- A 24 px full-width progress strip is the seek control (3 px track, accent
  fill, thumb on hover/focus). Keyboard: arrows ±5 s, Page Up/Down ±30 s,
  Home/End. This replaces the separate middle slider on desktop; the phone bar
  keeps its current layout.
- The 52 px content row is `minmax(0, 1fr) auto minmax(0, 1fr)`: art plus
  title and subtitle linking to `/now-playing`; shuffle, previous, play, next,
  repeat; Like, volume, Queue, More, plus elapsed/total at ≥1280. The
  title uses the column's available width (no fixed px cap); the 1024–1279
  layout drops the duplicate elapsed text so every control keeps an 8 px gap.
- Shuffle and repeat show **on** as the accent colour and off as the quiet
  default (the glyphs share the 24-grid, stroke 2, round caps and joins, with
  the arrowheads at the right ends).
- **Changing songs never flashes.** The bar, the mini player, Now Playing and
  the Queue page read the new song from its queue entry (title, artists,
  cover URL and the cached track for Like), so they show it on the next frame
  with no catalog request. A cover is two stacked layers (`Artwork`
  `crossfade`): the old cover stays until the new one is fetched and decoded,
  then the new one fades in over it in 180 ms (instant under reduced motion)
  and the old layer is cleared; art, title and subtitle boxes have fixed
  sizes, so nothing moves. The player fetches and decodes the next queue
  entry's cover while a song plays (`preloadArt`, the existing account-scoped
  blob cache), so a normal skip needs no request at all and a new album costs
  at most one cover request. Same album, same layer: nothing is touched. On
  desktop Now Playing the stage title is one ellipsised line (the full title is
  its tooltip and the panel's current block), so a long title never changes the
  height under the cover, which the stage centres.
- Shuffle is a device-local boolean; repeat is `off|all|one`; the repeat-one
  icon shows a small `1`. Both expose state through `aria-pressed` and an
  accessible name (`Repeat: all`) and announce through the existing live
  region without duplicating messages.
- Volume and mute are device-local. Volume is a 72–88 px slider at fine
  pointers; coarse pointers hide the slider and keep mute. Never use Web Audio
  to bypass iOS's read-only element volume.
- Queue navigates to `/queue` from content pages and focuses Up next on Now
  Playing. There is one queue surface, not two.
- More holds Add to playlist, Go to album, Go to artist, Play similar, Save
  queue as playlist, Autoplay continuation (checkbox), Open queue, and a Party
  entry (Open party in a room, otherwise Start a party), with
  arrow/Home/End/Escape and focus return.
- Inside a Party room the normal PlayerBar, Now Playing, Queue and library
  actions become the shared room's UI; there is no second Party player,
  queue, transport or seek surface. `party-session` adapts the room snapshot
  to `QueueItem`s and registers a narrow `party-bridge` so `player`'s public
  play/queue methods delegate to the room's batch endpoint
  (`replace`/`append`/`next`, 500-entry cap, duplicate entries preserved)
  while `player.lockedByParty` gates personal play actions by permission.
  Shuffle/repeat are inert in a party; playback controls follow
  `settings.membersCanControl`, adding follows `membersCanAdd` (host always
  allowed). Opening a queue party without listening pauses any hidden
  personal stream or station. Starting (lobby, Player menu or Play on) or
  joining a party keeps the current song or station audible while the party
  stream plan resolves, then swaps the single element through a deferred lease
  (`acquireAudioLease(..., { deferred: true })`); a failed plan abandons the
  lease and leaves the previous audio untouched. Shuffling and playing a
  library collection from Radio preempts the station and starts the device's
  listener. The Party lease ignores personal queue edits, restores the saved
  personal queue and flags on release, and never sends the personal play
  context to guests. When the host ends a room, the shared queue is adopted
  back into the host's personal player at the same anchor: the personal stream
  is negotiated while the party audio still plays (`prepareQueueHandoff`) and
  committed synchronously after release, with paused staying paused. Ending a
  Radio-sourced party returns the adopted station output to ordinary personal
  Radio without restarting the stream.

### Playlists (desktop phase)

Playlists are Jellyfin user data, written through. There is no app-side
membership table, no local order, and no seed. The API contract in
`docs/API.md` is the boundary; the app maps Jellyfin playlists to `pl-…` and
Jellyfin playlist entries to `ple-…` and never exposes the upstream IDs.
Only audio playlists are exposed.

Jellyfin filters playlist entries by the caller's visibility before returning
them. `trackCount` may therefore exceed `total`, `unavailableCount` counts only
returned entries this app cannot render, and `revision` covers the entries
returned to that caller. Positional adds and moves require the returned entries
to be the whole playlist; otherwise the server returns `409 conflict` rather
than guess an index in a hidden full order. Jellyfin itself interprets a move
index over the caller-visible entries, so the app passes the visible index
through unchanged.

- Create is private by default. The create request sends `IsPublic:false`
  explicitly because Jellyfin defaults it to true. Public is opt-in in Edit
  playlist with a warning. Shared and public playlists are read-only here; the
  app respects Jellyfin shares but does not add its own sharing UI. Creates
  over 100 songs use an empty create plus 100-song batches; a failed batch gets
  one compensating delete attempt, logged, and the 201 summary falls back to
  the accepted IDs if the upstream re-read fails.
- The Library gains a `Playlists` text tab after Songs. `/library/playlists`
  has a full-width Liked Songs card first, then cards with a 2×2 mosaic
  (`repeat(auto-fill, minmax(150px, 1fr))`), title, and `N songs` or
  `Shared · N songs`. Cards carry no Private/Public suffix; visibility shows on
  the playlist page. The card is a link; its art is `aria-hidden`.
- `/playlist/{id}` has a `Playlists` back link, a 232 px 2×2 mosaic header,
  the title, a meta line (`N songs · duration · Private|Public|Shared`, plus
  `N hidden` when Jellyfin filtered entries and `N unavailable` when rows
  cannot render), then Play, Shuffle, Add to queue, and More for owners. The
  badge is `Private` or `Public` for the owner and `Shared` otherwise. Rows are
  64 px (the shared track row) and clicking one plays the whole playlist from
  that index with a `playlist` context.
  Read-only playlists keep Play, Shuffle, Add to queue, Go to album, and Go to
  artist; edit actions are hidden. Reorder is menu-based and optimistic.
  Reordering is disabled with a visible inline reason while `trackCount`
  differs from `total` or `unavailableCount > 0`; a positional `409 conflict`
  rolls back, refreshes, and shows a short inline note instead of an error
  banner.
- Delete confirms `Delete <name>?` and says the songs stay in the library; for
  a public playlist it adds that other Jellyfin users will lose access.
- Dialogs are native `<dialog>`/`showModal()`: Create, Save queue, Add to
  playlist, Edit playlist, Move to position, and Delete confirm. Desktop width
  is 400 px; mobile is a bottom sheet. Focus returns to the trigger.
- Add to playlist appears in the track sheet and row menus. Duplicate
  membership is allowed and hints `Already contains this song`; it is not a
  block. Save queue means current plus upcoming, capped at 500.
- Reads use the 30 s account-scoped cache; the list caches its enriched art for
  the same window, and art reads are bounded to 24 playlists, four at a time,
  under a 2 s aggregate budget. A cached detail refreshes favorite/played/play
  count from the current projection. Mutations invalidate and broadcast on the
  `playlists` channel. Offline is read-only and never queues mutations.
  A 403 on a non-owner delete is a permission result; it must not log out or
  purge caches. A 404 from a stale entry ID means “refresh this playlist”.
- Async playlist dialogs and pickers take an account guard before awaiting and
  abandon a late result for a different account. They never open for the next
  account or revive a deleted playlist.
- There is no playlist cover upload in Phase 1.5 and no per-user sharing UI.

### Related tracks

- Related calls `/recommendations/similar?...&include=tracks&limit=8` with the
  active queue in `exclude`. Rows use the returned full Track; Play all and Add
  need no extra fetch. Reasons and signals come from the existing ranker; no
  popularity or mood is invented. When the seed is current, Play all calls
  `replaceUpcoming` so the active stream is untouched.
- The panel caches related tracks in memory per track and session only. It
  fetches only at desktop width, shows an offline state without a request, and
  reloads the seed's list after reconnect or Retry succeeds. It is the only
  right-panel tab besides Up next.

### Queue model

The queue is continuous across routes and reloads and owns the only `<audio>`
element. Play context (`kind`, `title`, optional `id`/`href`) is saved with
the queue and shown in the Now Playing crumb. Kinds are `album`, `playlist`,
`search`, `shelf`, `songs`, `liked`, `artist`, `genre`, `download`, `similar`
and `queue`; Songs, Liked Songs, an artist and a genre each play with their own
context and link back to their page; an `href` is restored only when it
is a root-relative app path. Shuffle, repeat, volume, muted,
and volumeBeforeMute are device-local and restored before the first play; they
are not account data and are not synchronized. Shuffle randomizes only
upcoming items, keeps the played prefix, and restores the prior order only if
the upcoming set was not edited. Repeat `all` wraps without reshuffling;
repeat `one` replays the natural end but never traps manual Next. Appends while
shuffled stay in arrival order. With no current item, Play next and Add to
queue make the first added song the current, not-playing item without starting
playback. Queue row menus resolve their entry against the live queue, so a row
moved or removed while its menu is open cannot act on a different song. The
Party room lease ignores personal
shuffle/repeat, drives the shared queue through batch edits and server
playback, and resumes saved state on release; while leased, personal queue
mutations are routed to the party (`replace`/`append`/`next`, duplicates
preserved, 500-entry cap). Repeat one records a new history start per loop in
Phase 1.5; the play-count inflation is accepted.

## Party rooms: private and public (guests)

The wire contract is in `docs/API.md` ([Room visibility](API.md#room-visibility),
[Public rooms and guests](API.md#public-rooms-and-guests)). This section is the
identity and security model. There is no feature switch: every room is
**private** (the default) or **public**, a per-room choice of its host. A private
room has no guest surface; every guest route answers it exactly as it answers a
room that does not exist.

### Scope

A **public** room has one public link. A signed-in Jellyfin user who opens it is a
normal **member** (own Jellyfin audio, every member right). A person without a
Jellyfin account opens the same link, gives a display name **once**, and joins
the room as an anonymous **guest** seat. Guest audio plays on the guest's own
device by default (`settings.guestAudio` is **on** from the moment a link is
created; the host switches it off to keep the room on the host's speaker):
Music is a proxy authenticated with Jellyfin, and the authentication
is between the guest client and this service, so the room's audio streams to
the guest through the host seat's existing upstream Jellyfin session,
authorised solely by the guest room cookie. Only the room's current and next
entries resolve (by opaque entry ID), and no Jellyfin token, user, library or
track identifier ever reaches a guest
(direct guest streams do not even forward an `ETag`). This supersedes the
earlier rule that public rooms never use the host's token to serve a guest.
Out of scope, and not implemented: a party-only Jellyfin service account, a
public guest origin, chat, artwork.

**Jam model.** Private/public is only the authentication layer in front of
one shared room; behaviour after joining is identical for members and
guests. There is one queue and one playback anchor. Every room offers a
seeded/batch queue (up to **500** entries): `POST /party/rooms` may seed a
queue atomically, and `POST …/queue/batch` replaces, appends or inserts next
under one room lock with one revision bump, event and persisted snapshot.
Duplicates are preserved as separate entries; only the single
`POST …/queue` (member) and `POST …/guest/queue` routes refuse a song that
is already current or waiting, keeping the one-click Add UX. Every seat hears
the room on its own device, sees who is here and who added each song, can
**add** songs (subject to the host's `membersCanAdd` switch), **remove songs
it added**, and **write playback** when the host's `membersCanControl` switch
is on (default true; play, pause, seek, skip, pick a song) with last writer
winning by room revision; no seat is "the" controller. Reordering and removing
another person's song stay host-only, as do settings, members, invites,
host transfer and ending the room. The server, not any client, advances the
queue: a per-room timer (re-armed on every playback or queue change,
cancelled when the room ends) moves to the next entry when the projected
position reaches the current entry's captured duration — unknown durations
fall back to a generous 30 minutes — and at the end of the queue leaves the
last entry current, paused, at its end position. A listener that reaches
its stream's end first may send an `ended` hint on the playback write as a
correction. So a host who leaves the page never stalls the room. The member
play context (`kind`, `id`, `title`, `href`) is sanitized by the shared
Devices/Party sanitizer (kind allowlist, bounded fields, root-relative href
only), stored on the room and persisted, and is never included in a guest
snapshot; guests get only `permissions: {add, controlPlayback}` copied from
the room settings. Guests reach the same actions only through the guest
routes: search runs with the host seat's visibility and names results solely
by opaque, room-scoped `gt_…` tokens stored server-side as hashes, so a guest
can add songs without ever seeing a library or track identifier.

**Rooms survive a restart.** Every committed room change (a revision bump)
marks the room dirty; one writer goroutine snapshots dirty rooms under the
lock and rewrites each room's full snapshot — header (including
`members_can_control` and the sanitized `context_json`), members, entries,
joined/ban records and live guest sessions — to SQLite in a single
transaction outside the lock, debounced (250 ms) so a burst is one write.
Ends are urgent deletes, as are creation, bans/lifts, link changes, invite
rotation and host transfer (security writes do not wait out the debounce). Only hashes persist, exactly as held in memory
(invite hashes, guest-link hash + expiry/minted time, identity and
room-cookie hashes, guest cookie-token hashes, app session IDs); search
tokens and the guest-end ring stay runtime-only. A graceful stop flushes
synchronously with a `down_at` stamp before exit. Restore runs inside
server construction, before any Party route serves: expired rooms and
expired/idle guest sessions are dropped, seats whose app session is gone
are dropped (a room whose host seat is gone ends and its rows are deleted),
each surviving room's revision is bumped by one so clients refetch, seats
start offline, and auto-advance timers re-arm. Playback after downtime:
at most 2 minutes down continues seamlessly (the anchor projects to now,
catching up chained through entries that ended); longer downtime restores
paused at the position projected at the stop, so a party never plays into
the void. `SIGKILL` loses at most the debounce window plus one atomic
in-flight transaction. The tables are additive (`party_rooms`,
`party_room_members`, `party_room_entries`, `party_room_joined`,
`party_room_joined_cookies`, `party_room_guest_sessions`; the
`members_can_control` and `context_json` columns are additive migrations on
older databases); row counts stay bounded by the live-room caps, ending a
room deletes its rows, and restore plus the periodic sweep purge expired
leftovers.

### Principals

| | Member | Guest |
| --- | --- | --- |
| Cookie | `__Host-music_session` | `__Host-music_guest` (room session) and `__Host-music_guest_id` (remembered device) |
| Backing identity | App session in SQLite → Jellyfin user and token | Room-scoped, anonymous, **no Jellyfin session at all** |
| Server storage | SHA-256 of the token in SQLite | Room session: SHA-256 in SQLite (`party_room_guest_sessions`). Identity: SHA-256 + chosen name in SQLite (`party_guest_identity`) |
| Lifetime | 30 days / 7 days idle | Room session: room expiry (≤ 4 h) / 10 min idle. Identity: 180 days sliding |
| CSRF | HMAC `csrf` label | HMAC `guest-csrf` label; the identity routes use exact `Origin` only |
| Survives restart | Yes | Yes — the room, seats, queue, playback, bans, links and live guest sessions persist in SQLite; presence rebuilds from reconnected streams |
| Can reach | Catalog, playback, Party member routes | One room's guest routes: snapshot, events, leave, search, queue add/delete-own, playback, and current/next entry audio while the host switch is on; the identity routes |

A room seat is `partyMember{id, sessionID, userID, name, guest, joinedID}`. For a
guest `sessionID` is the guest session ID (`gst_…`), `userID` is empty and `guest`
is true. `joinedID` names the room's record of that person (below). Three
separations keep the principals apart:

1. **Cookies are read by different code.** `getSessionAuth` reads only the member
   cookie; `guestPrelude` (every authenticated guest route) reads only the room
   cookie; the identity cookie is read only by the three identity routes and by
   guest `join`. A request carrying the wrong cookie is simply unauthenticated on
   the other side. The identity cookie is never a credential for anything: it
   names a remembered name and nothing else.
2. **`partyAccess` refuses a guest seat.** Even if a guest session ID reached a
   member route, member authorization finds a seat with `guest:true` and answers
   `404`. Guest routes in turn require `guest:true`.
3. **A signed-in user never becomes a guest.** The public link on the member
   route makes a member; the guest route needs no session and never consults one.

A guest can never be the host: host transfer rejects a guest target, and host
routes resolve the host by member session, never by a client-supplied member ID.

### The joined list and bans

A room keeps one `partyJoined` record per person who ever sat in it (64 at most),
for the life of the room: member or guest, display name, first joined, last seen.
It is the host's history of the room (`GET …/joined`) and the home of bans. A
record is keyed by the Jellyfin account (members) or the guest identity hash
(guests); a seat points at its record (`joinedID`), never the reverse, so a second
session of one account cannot hide the first.

- A removed **member** is barred by Jellyfin account: every seat of the account
  closes and a fresh sign-in is refused (the same `404` as a wrong invite).
  Removing the host's own other session is a plain removal.
- A removed **guest** is barred by identity hash **and** by the room-cookie hash of
  the seat that was removed (a short list per record), so neither a fresh room
  cookie nor a rejoin with the same identity gets back in. A banned person who
  also forgets their identity and drops the room cookie is a new person to the
  server: rotating the link is the real control. Lifting the ban clears every
  key it was held under — the barred marker, the recorded room-cookie hashes
  and their guest-end ring entries — so the same browser rejoins from its
  stale cookie instead of being told "removed" again on landing; a landing
  that presents a link never names the ban at all (its join gets the generic
  dead-link answer), which keeps banned, private, expired and unknown rooms
  indistinguishable to anyone holding only a link.
- Lifting a ban is moderation, not an optimistic edit, and needs no revision.
- When the list is full the oldest person who is neither seated nor barred is
  dropped first, then the oldest barred one.

### Remembered identity

- The identity value is 256 random bits minted by the server at a **successful**
  join; a client never chooses it, and a cookie value a client sends is only ever
  looked up by hash. A `__Host-` cookie cannot be set by a sibling subdomain,
  which closes cookie-tossing fixation.
- The row holds the SHA-256, the display name, and created / last-seen times.
  Expiry slides (180 days from last use; the stored time is renewed at most hourly
  so a busy guest is not a write per request) and is enforced on every read as
  well as by a purge at startup and hourly.
- Growth is bounded three ways: 5000 rows (the least recently used is evicted),
  minting is limited to 5/hour per source and 200/hour in total (over the limit
  the join still succeeds, without an identity), and a row is minted only after a
  join succeeded, so an invalid or guessing request never writes.
- `GET /party/guest/identity` has one `404` for a missing, malformed, unknown or
  expired cookie, never touches the database for a malformed value, says nothing
  about any room or ban, and is limited per source.
- **Forget me** deletes the row, clears the cookie and closes the identity's seats
  in every live room; the rooms' own records stay until the room ends.

### Guest session and link

- The **invite** is `pg_` + 256 random bits. The server stores only its SHA-256
  on the room and compares in constant time; it appears only in the create,
  visibility-change and rotate response to the host. It is never in a snapshot,
  event, URL path or query, log line, or error body. Only the public link admits
  a guest: the member invite is not a guest credential.
- The link is `…/party?room=<id>&guest=1#<invite>`. The fragment is not sent by
  browsers, so it is absent from server and proxy logs and from `Referer`. The
  page reads it into memory and strips it with `history.replaceState` before the
  join request. It posts the invite in the **request body**.
- Join mints a **new** server-generated 256-bit room-session token; a client never
  chooses its token. Only its SHA-256 is held. The cookie is `__Host-`, `Secure`,
  `HttpOnly`, `SameSite=Lax`, `Path=/`. A `__Host-` cookie cannot be
  path-scoped, so room binding is server-side: a session belonging to room A is
  `404` on room B. A browser holds one room session; an identity holds one seat per
  room.
- Joining is checked in one order so a response never says whether an invite is
  valid to someone who does not hold it: `Origin`, the source's failure budget,
  body shape, name syntax, ban, invite, the valid-invite budget, caps, name
  uniqueness. The comparison runs on the same path whether the room is missing,
  private, expired or public.
- Guests are counted and capped under the room lock (per room, per process, per
  stream), so a race cannot overfill a seat. The identity is minted **after** the
  seat is committed, outside the lock, so SQLite I/O never waits behind room state.
- Idle and absolute expiry are checked on every request and by a sweep run lazily
  on any room access and by a 30-second timer; the timer is hygiene, not the only
  expiry check.
- **Making a room private** removes every guest seat and session at once (their
  streams close, `401 guest_session_expired`) and withdraws the link. Members
  stay, including those who came through the link. Bans on guests persist, so a
  later switch back to public does not readmit a barred person; each public
  period mints a fresh link.
- **Presence is not content.** A guest's first event stream opening or last one
  closing changes who is online but never `partyRoom.revision`. It bumps
  `partyRoom.presence` and signals each stream's presence gate, which sends one
  coalesced `event: presence` (leading edge at once, a trailing event 2 s later,
  the final value always delivered). Moderation and visibility changes are not
  optimistic edits: in a public room, removing someone and changing visibility or
  the link ignore `revision`; link conflicts are decided by link state. In a
  private room removing a member keeps the strict revision rule. Member presence
  still bumps the revision.
- **Join accounting.** Anonymous callers must not be able to spend what a real
  guest needs, so the join limits are split by outcome. Failures (anything that
  is not a valid invite, including a bad body or name, a private room, a barred
  identity) charge a per-source, a per-source+room and a global failure bucket;
  the first two are checked, without charging, *before* any work, so a source that
  is guessing is refused whatever it sends, while the global bucket only ever
  refuses another failing request. The room key is a hash of the room ID as
  written, so a real and an unknown room limit the same way. Valid-link attempts
  are bounded by separate per-source buckets. The client key masks IPv6 to its
  `/64`, and the limiter map is capped (soonest-to-expire evicted first). Behind a
  TLS-terminating proxy without `MUSIC_TRUSTED_PROXIES` every client would share
  one bucket: that is a **startup warning**, not a refusal.
- **Names are checked on a skeleton.** Control, format, blank-glyph and
  default-ignorable characters are refused, combining marks need a base and are
  capped at 2, and the stored name is NFC. Reserved words and uniqueness compare
  an NFKC, confusable-folded, accent-stripped, separator-stripped skeleton, so
  fullwidth, Greek and Cyrillic look-alikes of `host`, `system`, `you`, `admin`
  and `owner` are refused. A guest name is unique among the guests **currently in**
  the room: leaving, idling out, **Forget me** and removal release it. A ban lives
  on the identity hash and room-cookie hash, never on a name, so a barred person
  cannot return under another name. Names are never compared with member names,
  so a guess cannot confirm who is signed in. Bidi
  isolation of right-to-left names is the renderer's job.
- **Display names.** A member appears under the display name from their profile
  (`GET /preferences/profile`), captured when they create or join, and only when
  there is none under their Jellyfin name. Guests see the same member list with
  one difference: `partyMember.guestVisibleName()` shows them a guest's own name, a
  member's **profile** name, and `Listener` for a member without one, so a Jellyfin
  username (often an email) never reaches a guest. The rule is applied in the one
  place the guest snapshot is built; guest events carry only integers.

### What a guest can never reach

The room cookie is accepted by exactly these routes: guest `join` (optional, to
resume), `session`, snapshot, `events`, `leave`, `search`, `queue` (add and
delete-own), `playback` (only when `membersCanControl` is on), and — only
while the host's phone-listening switch is on — the guest audio negotiation
and stream routes for the current and next entries. The
identity cookie by `join` and the three identity routes. Everything else, in
particular the catalog, the member search route, art, favorites, playlists,
personal playback, streams,
recommendations, history, downloads, preferences, and every member Party route,
authenticates the member cookie only. The guest snapshot is a separate type built
from room state alone. It involves no Jellyfin call, token or projection, so it
cannot disclose Jellyfin identities, library IDs or track IDs. (The guest
search, queue-add, playback and audio routes do call Jellyfin, and they do so
only with the host seat's session, resolving tracks and entries server-side;
search returns at most 20 display-string results behind opaque `gt_…` tokens,
and every guest write is bounded by Origin, guest CSRF, the room revision,
bans and expiry, and per-session/per-room rate limits.) The guest snapshot
also carries the two room permission bits as `permissions: {add,
controlPlayback}`; it never carries the member-only `context`. Queue entries
carry display strings captured when the adding seat queued the song, plus an
opaque room entry ID; the joined list is host-only.

### Threat model summary

| Threat | Control | Residual |
| --- | --- | --- |
| Library scraping through guest APIs | No catalog route accepts a guest cookie; DTOs have no track/album/artist IDs; guest search returns at most 20 display-string results per query (30/min per guest session, 120/min per room) behind opaque room-scoped `gt_…` tokens stored only as hashes, resolved server-side for queue adds; the audio stream is limited to the current/next entry by opaque room entry ID, with no upstream identifier (not even an ETag) forwarded | Queue titles and artists are visible by design, a seated guest holding the link can search the host-visible library by title/artist/album strings and hear the current/next song, and while seated can also steer the shared queue and playback within the revision and rate bounds |
| Invite guessing / enumeration | 256-bit invite, 128-bit room ID, constant-time hash compare, one `404` body for every join failure (wrong, expired, private, unknown, barred), validation order that leaks nothing, failure limits per source, per source+room and global that treat real and unknown rooms alike | A holder of the link can join until it expires or rotates |
| Locking guests out of joining (rate-limit exhaustion) | Failures and valid attempts are counted apart; only failing requests are charged to the shared buckets; per-source budgets (IPv6 as `/64`); the global ceiling refuses only failing requests; capped limiter map; startup warning for https without trusted proxies | One source can lock itself, and everyone sharing its address, out of joining for a minute at a time by guessing |
| Presence churn defeating moderation / amplifying refetches | Guest presence never moves `revision`; one coalesced `presence` event; connects limited per session and source; kick, ban lift, link and visibility changes ignore `revision` in a public room | A guest can still join and leave repeatedly (each a revision change), bounded by the join limits |
| Link leakage (Referer, history, logs, caches) | Fragment only; body-only transport; `Referrer-Policy: no-referrer`; `no-store` on `/party`; `X-Robots-Tag: noindex, nofollow`; never logged; short link lifetimes and rotation; every guest capability (audio, search, queue, playback) dies with the guest session, and the host can switch phone listening off | A browser's own history, session restore or tab sync may record the first address before the page strips it; screenshots, forwarding. A leaked public link can join under a fresh name and listen to the room's current/next songs, search titles, and steer the shared queue while the link is valid |
| Script injection reading the invite before the store takes it | No `'unsafe-inline'` for scripts: every inline script is allowed by its SHA-256 only, there is no `{@html}`, `eval` or inline handler, and the stash is read once | A same-origin script that is already allowed to run |
| CSRF on guest mutations | Exact `Origin` plus per-session HMAC token; distinct labels for member and guest; the cookie-only identity routes require exact `Origin` | None known |
| Room-session theft | Random 256-bit token, hash-only storage, `HttpOnly`, `Secure`, `__Host-`, short idle, room-bound | Malware on the guest device |
| Party database disclosure | Persisted rooms hold only SHA-256 hashes of invites, links and cookies (256-bit preimages), app session IDs (identifiers, already in `sessions`) and display strings/context; no plaintext secret is ever written. `music.db` is already a secret backup (keys + encrypted tokens) | Anyone holding `music.db` can read room names, member/guest display names, queue titles/durations, sanitized member play context and who was banned — treat backups as secrets, as before |
| Identity theft or fixation | 256-bit server-minted value, hash-only storage, `HttpOnly`, `Secure`, `__Host-` (no subdomain can set it), never adopted from a client, grants only a remembered name | Malware or a shared browser profile: another person on that browser can join as the remembered name; "Not you? Change name" and Forget me |
| Identity enumeration | 256-bit space; one `404` body for missing, malformed, unknown and expired; no room or ban information; 30/min per source; malformed values never reach the database | None known |
| Ban evasion | Ban on the identity hash and the room-cookie hash; member bans on the Jellyfin account; records survive until the room ends; rotation | A person who forgets the identity, drops the room cookie and still holds a valid link is a new person: rotate the link |
| Identity table growth (DoS) | 5000 rows with least-recently-used eviction; mint only after a successful join; 5/h per source and 200/h in total; 180-day purge at start and hourly | A sustained flood of valid joins from many sources can evict idle identities (they are asked for a name again) |
| Privilege escalation to member or host | Separate cookies and lookups; `partyAccess` rejects guest seats; host-transfer rejects guests; the identity is no credential | None known |
| Jellyfin name disclosure | Guests see profile names only (`Listener` otherwise); guest-name uniqueness ignores member names; the joined list is host-only | Signed-in members see each other's Jellyfin name; a profile name is public to the room |
| Seat / memory / goroutine exhaustion | 6 guests per room, 8 public rooms, 64 sessions, 32 streams, join limits, a 10 s body deadline, a capped limiter, sweep | A distributed flood can fill the global guest budget until the host makes the room private |
| Display-name abuse | Length, control/format/blank-glyph/`<` `>` rejection, mark limits, NFC, reserved words and uniqueness on a confusable skeleton | Look-alikes outside the confusable table, and bidi reordering unless the UI isolates names; the UI always badges guests |
| Log / PII leakage | Room and member IDs, keyed-hash of client IP; no names, tokens, identities, invites or cookies | Operator logs hold room IDs |

### Residual risks

- A public link is a bearer secret for an unauthenticated room seat. It is for a
  private gathering; do not post it. Phone listening defaults **on**, so a
  leaked link that is still valid lets a new device **listen to the room's
  current and next songs**, search the host-visible library in bounded
  string results, and steer the shared queue and playback while seated; the
  controls are the link lifetime, rotation, the private switch, banning, and
  the host turning phone listening (and `membersCanAdd` / `membersCanControl`)
  off. Guest audio is
  bounded (2 streams per guest, 12 per room, 32 process-wide, 20 negotiations
  a minute per guest, 30 searches a minute per guest), but every guest stream
  is bytes the host's Jellyfin must serve — direct bytes cheaply, progressive
  MP3 as one encode per stream — so a public room left on is a standing, if
  small, bandwidth and encode cost. With phone listening off the exposure
  stays queue titles, artists, durations, search results, and the names of
  members and guests.
- Origin topology is unchanged: guests must reach `MUSIC_PUBLIC_ORIGIN`. This is
  fine on the LAN or WireGuard with a trusted certificate. Making the main
  origin public to serve guests is not part of this design; a separate guest
  origin is.
- There is no persisted audit. Moderation events are logged as structured lines
  (`party.guest.*`) with room and member IDs and a keyed IP hash only.
- Rooms persist in SQLite (above), so a graceful restart ends nothing: a
  deploy is invisible to a running party. A hard kill (`SIGKILL`) loses at
  most the 250 ms debounce window plus one atomic in-flight write — an end
  in that window can resurrect once, everything else reverts to the last
  persisted snapshot. Presence, open streams, search tokens and the
  guest-end ring are runtime state and rebuild (or empty) on restart.

### Room names, the guest queue and the create form

A room name is up to 40 characters with no break opportunity, so every place it
renders must be able to shrink below it: the page grid is one `minmax(0, 1fr)`
column, header children and the settings row take `min-width: 0`, the title and
the "Join this room instead of leaving …" prompt break anywhere
(`overflow-wrap: anywhere`), and the Party chip ellipsizes it on one line. No
page may scroll sideways at 320 px; `tests/party-layout.spec.ts` checks the
member and guest rooms at 320, 390, 1024 and 1440.

The guest queue row has a number column only when its container is at least
34 rem wide. Below that the row is a single column. That container rule comes
**after** the base `.queue-row` and `.queue-index` rules in the stylesheet: at
equal specificity the later rule wins, and the base two-column template used to
outlive the hidden number and leave the text a 24 px column. The text column is
at least 8 rem and never splits a word.

The Party lobby starts or joins with no visibility choice: a **Start a party**
card with an optional **Party name** and one button (starting promotes the
current queue and playback, or the live station, into the room and keeps
playing), and a **Join a party** card that opens a pasted invite link. The
lobby lead says plainly "Invite people into your player and listen together."
The `/party` room page is a normal-shell hub with four cards: **Invite**
(the **Party link** for Jellyfin accounts and — created on demand — the
**Link for people without an account** with its acknowledgement and
15 min–4 h lifetime), **What everyone can do** (host switches for
`membersCanControl` and `membersCanAdd`, both on by default, plus the
Listening source switch between Queue and Live Radio), **People** (one list,
with host moderation and joined history) and **Party settings** (rename,
leave/end). There is no separate Party now-playing, queue or transport on the
page: both signed-in host and members use the normal PlayerBar, Now Playing,
Queue and library, and joining an invite is the listener gesture that starts
that device's room audio and lands in Now Playing (or the hub when the queue
is empty). Leaving the room or signing out releases the lease and drops the
room. Anonymous guests keep their separate reduced shell below.
One vocabulary applies everywhere a person reads it — party, never room:
**Start a party** (Play on sheet, player menu, lobby button), **Join this
party**, **Party settings**, **Leave party**, **End party**, a **Party
name** field. API fields, routes (`/party?room=`) and internal names keep
saying room; only the words a person sees changed.
Each link section offers a quiet **Show QR code** action beside
Share/Copy: an inline panel with a QR code for the exact string those
actions use, so someone beside the host can scan and join (Spotify Jam
style). The code is encoded **entirely on the device** by the lazy
`#lib/components/qr-encoder.ts` (a dynamic import of the MIT, dependency-
free `qrcode-generator`, error correction level M): it lands in its own
chunk, works offline, and the link is never sent to an image service.
`QrCode.svelte` draws it as one SVG path — dark modules on a white tile
with a 4-module quiet zone in Day and Night alike (never inverted, or it
stops scanning) — at `min(15rem, 100%)`, labelled `QR code to join this
party`, with the link still there as text and actions. The guest link's
code appears only while the one-time link itself is on screen; the
secret stays out of the address bar and logs exactly as before, and the
code encodes the same string Copy/Share send. The member lobby's paste box
pastes a public link and confirms joining as a member.
### Guest interface

The guest page is a separate branch of the app, not a state of the member
Party room. Everything below is shipped and covered by
`tests/party-guest.spec.ts`, `tests/party-public.spec.ts`,
`tests/party-guest.unit.ts`, `tests/party-guest-sw.unit.ts`,
`tests/guest-link.unit.ts`, `tests/party-guest-retry.unit.ts`,
`tests/party-guest.preview.spec.ts` and
`tests/csp-party-guest.preview.spec.ts`
(`tests/party-guest-composed.spec.ts` runs the same flows against the Go
service; public rooms need no switch).

- **Route and shell.** A guest link is `/party?room=<id>&guest=1`. The layout
  decides this once, at load, and draws `main.guest-shell` alone: no tabs, rail
  or sidebar, no mini player or status dock, no Party chip or playlist hosts, and
  no member `<audio>` element (the guest page creates its own, and starts
  listening on it at the join whenever the host's switch is on — the
  default — with one tap only when the browser blocks autoplay). The guest page starts no member session, player
  restore, downloads, artwork or catalog caches, and does not register the
  service worker. A change of the URL's guest flag reloads the document, so
  member and guest state cannot mix. One exception crosses over in the same
  tab: the guest store probes `GET /auth/state` once (its only member-route
  call, learning only whether a Jellyfin session exists). A signed-in member
  who opens a public link is handed to the member app — layout, page and page
  branch all read the one `asMember` flag — and joins as a member from the
  usual confirm card, never silently; the invite crosses over in memory only
  (a plain field captured at probe time, consumed by the member page on join
  or on a dead link). The member Party page's paste box pastes a public link
  into that same confirm card.
- **The secret.** `app.html` runs a small inline script before the app starts.
  For a guest link it removes the fragment from the address bar and this history
  entry, and hands the invite over as a read-once, non-enumerable
  `window.__musicGuestInvite`. The router therefore never sees it, and the guest
  store holds it in memory and posts it in the `join` body. While seated it
  stays in memory (so “Forget me” can return to the landing in the same tab);
  it is dropped on leaving, on every end state except full/unreachable (where
  Try again needs it), on dispose, and after a reload there is no copy at all.
  It is never in storage, a URL, a header, a log or the DOM; the page
  sends `Referrer-Policy: no-referrer`, `X-Robots-Tag: noindex, nofollow` and
  `Cache-Control: no-store` for `/party` (and repeats the first two as `<meta>`
  tags once it runs), and has no outbound links. What the script cannot control
  is what the browser recorded **before** it ran: the browser's own immutable
  Navigation Timing entry (readable only by this page's scripts) and, on some
  browsers, its history store, session restore, tab sync or address-bar
  suggestions may keep the first address. Nothing in the page can remove that,
  so keep guest links short-lived and rotate one that may have been seen; the
  host's lifetime choice (15 min–4 h) and New link are the controls.
- **One definition of a guest link.** `src/lib/state/guest-link.js` holds
  `guestLinkEntry(pathname, search, hash)`. The router, the layout and the
  Party page use it, and its text is copied between markers into the first
  inline script of `app.html`; `tests/guest-link.unit.ts` fails if the two
  copies differ and runs both over every combination of path, query and
  fragment. The rules: `/party` and `/party/` are the Party page; `guest=1`
  must appear exactly once (`guest=%31` counts, `guest=0&guest=1` does not); a
  fragment on a guest link is always removed; a fragment that begins like a guest
  invite (`pg_`) is removed from **any** Party address, and kept only for a real
  guest link. The skip link's `#main-content` is never touched.
- **Opening the link again.** A link pasted into the same tab only changes the
  fragment, so the page does not reload. The guest store listens for
  `hashchange`, reads and strips the invite, and starts again unless the guest is
  already in. A guest who reloads before joining has lost the invite (the page
  held the only copy); the page then says “This link needs to be opened again
  from the host”, a fact about this page that reveals nothing about the room.
  While the app is still starting, the boot screen's “Reload Music” link on a
  guest link points at the same address without its fragment, never at the
  member app.
- **Service worker.** `static/sw.js` skips `/api/` and answers navigations
  network-first without putting them in a cache, so a guest page, its API and
  its cookie never enter Cache Storage. The worker is unit-tested as shipped.
- **States.** Opening, join card, joined room, and one end screen per cause:
  generic dead link (wrong, rotated or expired; one message), “Open the link
  again” (no secret in this page: copied without it, or reloaded before
  joining), room full (retry keeps the link), removed, “The host made this
  room private”, session ended, left, and server unreachable (retry keeps the
  link). There is no guests-off state: `guestRooms` is always true and privacy
  is per-room; a private room's link gets the same generic dead-link message
  as a bad one. A `429` holds Join back for `Retry-After`. Name rules are mirrored
  client-side (1–24 characters, no control, format or `<>` characters, not
  `host`/`system`); the server's `invalid_name` and `name_taken` land on the
  field. The server answers one `401 guest_session_expired` for a private
  switch, a room ending, an idle timeout and a restart, so the client cannot
  tell them apart from the code alone: a seat that was healthy within the last
  30 s (an open stream keeps it alive, so it did not idle out) reads as “The
  host made this room private”, while a stale seat reads as “Your session
  ended”; `404` shows “The room has ended”. The contract does not reveal
  whether the browser already holds a seat in another room, so Join replaces it
  without a warning. A returning device (live `__Host-music_guest_id`) sees
  “Join as \<name\>” with “Not you? Change name” beside it instead of the name
  field; after joining, the room offers **Change name** (`PUT
  /party/guest/identity`) and **Forget me on this device** (`DELETE` identity,
  then the landing with a first-time name field).
- **Room view.** The same Jam screen members see, in the same words: the
  room name with “You’re in · N listening”, Now playing (title, artist, a
  local-clock progress line that advances only while the room is playing
  and fresh) with the shared transport — previous, play/pause, next and
  seek — for **every** seat, member or guest alike, writing playback
  through that seat's own route (member `PUT …/playback`, guest
  `PUT …/guest/playback`) with last writer winning by revision and a
  quiet refetch on conflict; no seat is presented as the controller. The
  queue has **Add songs** for everyone: members search the library as
  before, guests search through `GET …/guest/search` (opaque `gt_…`
  tokens, never a track id) and add with `POST …/guest/queue`; a song
  already current or waiting reads “In queue” and the server refuses a
  second copy either way. Anyone can pick a waiting song to play it and
  remove a song they added (the guest snapshot carries display strings
  only, so the guest store tracks the entry ids its own adds returned);
  reordering and removing other people's songs stay host-only. People
  lists everyone from the one `members` list — guests badged **Guest**,
  the host badged **Host**, names exactly as the server sends them (a
  member without a profile name arrives as “Listener”). Listening on this
  phone is the default: joining starts it at once (aligned to the room
  anchor once, at the join and again on a track change, with no
  mid-stream sync corrections; the next entry is pre-resolved), and one
  tap only when the browser blocks autoplay. A single quiet status line
  says Listening / Paused / Connecting… / Tap to listen. The host-speaker
  line ("Playing on the host's speaker.") appears only while the host has
  turned **Listen on their phones** off for an in-person party. Media
  Session metadata comes from the room display strings only, and playback
  stops cleanly on leave, kick, room end, private switch, toggle-off or
  offline. Nothing in the running room mentions private or public, and
  nothing assumes a host device: the server advances the queue on its own
  timer, and a listener whose stream ends first sends one `ended` hint
  per room anchor as a correction. The event stream is reopened by the
  client (a refused connect closes an `EventSource` for good) with a
  1–60 s backoff that grows while it keeps failing. An `EventSource`
  cannot read headers, so a `Retry-After` on a refused snapshot read
  holds both the next read and the next reopen. A stream that opens and
  drops at once does not reset the backoff or the clock, and after 10
  minutes without a healthy stream the page stops and shows “Can’t reach
  the room” with Try again. Wake-ups collapse to at most one snapshot
  read per 1.5 s, and returning to the tab or the network revalidates the
  session through the same floor and backoff. A `presence` event (guest
  rooms; the member and guest streams both listen) only refreshes online
  dots: it never counts as a revision and triggers at most one snapshot
  read per 3 s. Guest names are rendered in `<bdi>` and isolated with
  FSI/PDI in the host's removal notice and accessible names; room names
  are isolated in the tab title, so a right-to-left or crafted name
  cannot reorder the text around it. Track changes are announced once in
  a polite live region; each new screen takes focus on its heading.
  Leave asks first and uses the guest CSRF token from `join`/`session`.
  A `429` on join shows the full `Retry-After` (up to 10 minutes,
  uncapped, unlike polling callers) and holds Join back; a source over
  its failure budget gets it even with a real link.
- **Host.** `GET /party/capabilities` supplies only lifetimes and caps
  (`guestRooms` is always true; privacy is a per-room choice, not a server
  switch). Create is a name and **Start a party**: every party starts
  private and lands on the hub. In the hub's **Invite** card the host
  sees the **Party link** for Jellyfin accounts (Share/Copy, Show QR code,
  New link) and a **Link for people without an account** section: before a
  link exists it says only the party link works right now and offers
  **Create link** (the contract's acknowledgement sentence and a 15 min–4 h
  lifetime, default from the server); once created it shows the link once
  (copy, or share where the browser has it), its expiry and time left, guests
  joined of the cap, **New link**, and **Turn off link** (confirming that
  people without an account will be removed), plus the single **Listen on
  their phones** switch beside them — on by default from the moment the link
  is created, which is the `guestAudio` host switch, to be turned off only for
  an in-person party playing on the room speaker. The link is held
  only in memory. It is dropped at its expiry, when the Party view closes, and
  on Done or a reload; it is not offered again. If the server builds the link
  from an address other than the one the host is using, the panel says so: a
  loopback default (`MUSIC_PUBLIC_ORIGIN` unset) is replaced by the address in
  the host's browser for copying and sharing, and any other mismatch keeps the
  operator's address with a note to open it once before sharing. The same
  hub's People card lists everyone from
  `GET …/joined` — Member/Guest tags, first joined and last seen as relative
  times, an online dot — with Remove (ban) for people present and a collapsed
  **Removed** list whose **Let back in** lifts the ban; it re-reads on every
  revision. Guests appear in the member list with a **Guest** tag and Remove
  (no Make host). “Members can add songs” governs members **and guests**
  alike, and every seat — host, member or guest — listens on their own
  device and (while `membersCanControl` is on, default true) writes shared
  playback; the host keeps moderation, settings, invites, reordering, other
  people's songs and ending the room. Queue seeds and batch edits keep
  duplicates as separate entries up to 500, while one-click Add still refuses
  a current-or-waiting duplicate. The member room shows no host-device hints:
  songs advance on the server whether or not the host is listening.

### Page policy

The UI is served with one Content-Security-Policy per HTML document:
`default-src 'self'`, `script-src 'self'` plus the `'sha256-…'` of every inline
`<script>` in that document, and no `'unsafe-inline'` or `'unsafe-eval'` for
scripts. `style-src` keeps `'unsafe-inline'` for the `style` attributes Svelte
writes for measured geometry. Markup injected into a page therefore cannot run
script, and cannot read the invite stash. The Party QR code needs no
allowance beyond this: it is inline SVG drawn from a local matrix (no
`<img>`, no canvas, no request), so `img-src` is untouched and the
`style-src` inline allowance already covers its presentation.

- **Hashes come from the bytes served.** `backend/internal/web` hashes the inline
  scripts of every embedded `.html` once at startup (`index.html`, `200.html`,
  `offline.html`), so a script added to `app.html` or emitted by SvelteKit is
  covered without a build step and cannot drift from the build. The shell the
  service worker precaches is fetched by name and carries its own policy, so the
  offline copy runs under the same hashes. No dependency is added.
- **What a hash cannot cover.** Inline event handler attributes and
  `javascript:` URLs; the Go test fails if the built shell has either.
- **Guest route headers.** `/party` and `/party/…` shells are sent with
  `Cache-Control: no-store`, `X-Robots-Tag: noindex, nofollow` and
  `Referrer-Policy: no-referrer`; every other shell keeps `no-cache`.
- **Development.** `vite dev` and `vite preview` send no headers. The test helper
  `tests/csp-shell.ts` applies the same policy to a preview run (its directives
  are compared with `web.go` by `tests/csp-shell.unit.ts`), and
  `tests/csp-party-guest.preview.spec.ts` loads Home, the guest landing and
  Settings under it and fails on any violation. Against the Go service
  (`MUSIC_E2E_ORIGIN`) the same specs, and the release shell's offline test, run
  under the real header.
- **Tests.** `backend/internal/web/csp_test.go` (every inline script of the
  served shell is hashed, no `'unsafe-inline'` for scripts, hashes follow the
  document, the embedded build is fully covered, guest-route headers);
  `tests/party-guest-composed.spec.ts` repeats this against the running binary.

## Devices (Play on)

The wire contract is in `docs/API.md` ([Devices (Play on)](API.md#devices-play-on)).
This section is the client model. One account has one audible player (the
epoch holder); every other signed-in client is a controller. Guests are never
devices, and a device inside a Party room is inert for personal playback.

### Identity, presence and the store

- `frontend/src/lib/devices/identity.ts` derives the coarse deterministic
  label (`Chrome on Mac`, `Safari on iPhone`, `Music on iPhone` when
  installed; `kind` phone/tablet/computer; `standalone`) from UA Client
  Hints when they agree with the UA, else a minimal UA parse — never the UA
  string itself, and never a guessed model. Chromium's GREASE decoy brand
  ('Not A Brand', 'Not/A)Brand', 'Not;A=Brand'...) is ignored in every
  spelling, so the label is a real browser name or falls back to the UA. iOS exposes no model and no
  UA-CH, so the label stops at `iPhone`/`iPad`; `userAgentData` is ignored
  when it contradicts the UA (emulated contexts). Only
  `{name, kind, standalone}` plus the existing `music.deviceId`
  (`browserKey`) and a per-tab `sessionStorage` client id leave the device.
  The label contract is `<Browser> on <Platform>` for tabs, `Music on
  <Platform>` for the installed PWA, with kind from the form factor; a
  38-case corpus of real UA strings (`tests/devices-identity.unit.ts`)
  pins every browser/platform combination, and labels never leave the
  letters/digits/space/hyphen/parentheses charset or 40 chars. Brave's UA
  is Chrome-identical, so registration awaits its `navigator.brave.isBrave()`
  probe (bounded 300 ms) and Arc/modern Vivaldi — which send
  Chrome-identical brands by design — honestly read as Chrome. There is
  **no rename** anywhere: names are purely derived, and a label change
  (Brave probe, Android model, PWA install sharing storage) updates the
  same server row in place. The server numbers duplicate base labels
  (`… (2)`): different browsers on one machine are different devices
  (`Chrome on Mac`, `Safari on Mac`), two profiles of one browser share a
  label with ordinals, and two tabs of one profile are one device with
  two clients. A new registration forgets an away duplicate of the same
  label+kind unseen for at least 24 h (ghost collapse for cleared
  storage); rows otherwise linger away until the 7-day retention sweep,
  and Forget remains for other devices. `music.deviceId` is per browser
  profile in localStorage; storage-blocked contexts fall back to a
  per-page-load key, never a shared constant (which would collapse
  distinct profiles into one row).
- `frontend/src/lib/devices/store.svelte.ts` is the one source of truth:
  registration, foreground heartbeats (30 s, 60 s while audibly playing,
  stopped while hidden and paused, resumed on
  `visibilitychange`/`pageshow`/`online`/Page-Lifecycle `resume` with an
  SSE rebuild + snapshot), the per-account SSE stream
  (`snapshot`/`revision`/`command`/`command_result`/`presence`),
  revision-monotonic patch-in-place snapshot application (device rows and
  queue entries keep object identity; presence-only snapshots never
  re-render playback), epoch fencing, command dispatch with 5 s acks
  (10 s transfer proof), dedupe by `commandId`, and optimistic
  pause/play/seek that reconciles quietly. A snapshot whose revision is
  not newer settles commands only. The store is started per signed-in
  account from the layout and cleared on sign-out; when the server has no
  Devices routes it stays unavailable and every surface behaves exactly
  as before. **Identity is sticky and self-healing.** One registration is
  in flight per tab (concurrent starts coalesce); the browser key
  (`music.deviceId`) and the tab client id are memoised for the tab's
  lifetime, so a mid-session storage clear cannot re-key the tab onto a
  second server row. A transient registration failure retries with
  bounded backoff (1 s → 45 s, kicked early by
  visibility/online/resume) instead of disabling Devices for the tab;
  only a register-route 404/405 marks the server unsupported. When the
  server loses the tab's client record — a session rotation deleting the
  old session's clients, a prune while the tab was frozen with a dead
  stream, a restart wiping the in-memory hub — the tab detects it
  (heartbeat/state 404, a full snapshot whose `you` is null, a 404-looping
  SSE stream probed by snapshot) and re-registers with the same
  `browserKey`, which reuses the same row and device id. Nothing after a
  successful register (snapshot application, the player's adoption
  callback, events) can null the identity, and a you-less snapshot never
  demotes this tab's own row: `thisDevice` is re-derived from the local
  device id on every application. A device can never forget itself (the
  store refuses locally, the server answers 403, and no surface offers
  Forget on this device's row), and while the server list cannot name
  this device the surfaces render a degraded self row instead of letting
  it disappear.
- `frontend/src/lib/devices/api.ts` is the only module that speaks to
  `/api/v1/devices*`; normalisers tolerate the documented names and the
  obvious aliases, and partial claim responses (no device list) patch
  playback without wiping rows.

### The player as a commanded output

The player store binds itself to the devices store (`bindDevices`): it
reports discrete state (debounced through the existing `persist()` funnel)
with stable per-entry ids, executes remote commands through the same
public methods a tap uses, and claims the epoch **before** audible start
on an explicit local play. Opening the app, restoring a paused queue, and
registering never claim. Pressing Play on the same queue another device
holds *adopts* the server state at the projected position; explicitly
playing different content claims `replace` and fences the old player.
A newer epoch fences this client silent (`stopSession(record=false)`, so
a transfer never records a skip and history stays one continuous listen;
the server `historySegmentId` rides along on history events). Remote
`play` that the browser blocks (`NotAllowedError`) reports `blocked`:
controllers mirror “Tap Play on …” and the target keeps the epoch paused
until its own Play tap. Server-applied kinds (shuffle/repeat/autoplay and
queue edits) are adopted from the next snapshot — the player never
reshuffles or reorders locally for them — and settle by
`revisionApplied`. Volume is a per-player-device command settled by
command-result with `volume0to100`; it is never account state, and the
slider only renders for targets that report support (never on iOS, whose
element volume is read-only). A controller never claims the OS Media
Session; the audible player's lock-screen controls report as local-origin.
While another device is *live*, transport seeks, queue edits and mode
switches dispatch absolute commands (no `toggle` anywhere); while the
active device is away, the local restored queue shows and local play
claims silently.

**Report freshness and adoption.** Persisting locally and reporting to
the server are separated by a 400 ms debounce, so adoption must never
regress fresher local state to an older server queue. The player tracks
persist/report generations: while a local change is unreported, snapshot
adoption defers and re-applies after the report lands. It also tracks
the queue signature both sides last agreed on (claim, adoption, boot
sync); a snapshot whose queue matches that baseline while the local
queue has diverged is a stale echo and is kept local, while any other
server change (remote queue or flag edits) adopts. At boot, the restored
queue's `updatedAt` is compared with the server anchor: a newer local
queue wins and is claimed back as the synced queue — notably, a device
that was the active player when it unloaded restores its own state.
`pagehide` and visibility-hidden flush the pending report immediately
with a keepalive fetch (same CSRF/Origin rules as every mutation), so
the common reload-inside-the-debounce case syncs the server before
unload and the boot comparison is only the safety net. Starting a new
queue while already the player claim-replaces it, because state reports
only seed an empty server queue; without the claim the server would keep
the previous queue and later adoptions would regress to it.

### Controller surfaces

Controller mode engages only while the active device is online
(`devices.remoteLive`); an away active device never hijacks this client's
display. The player bar (desktop), mini player and Now Playing then render
the remote track (thin server entry enriched once with its track DTO for
art/likes), project position from the anchor on a 1 s tick, and dispatch
transport/seek/volume/queue edits. The desktop bar reserves the
“Playing on …” line from first paint; below 1024 px it takes the subtitle
slot, so nothing shifts either way (CLS 0). Queue surfaces render the
server queue with play-entry, remove and move-by-command; Play similar
stays local-only while controlling (a takeover action, disabled there).
Track taps on a controller take over on that controller; “Play next / Add
to queue” dispatch `queue_add` to the active device.

### The one sheet

`DevicePicker` is the only Play-on surface: the existing dialog pattern
(PlaylistPicker), a bottom sheet below 600 px and an anchored card above
the trailing edge of the player bar from 1024 px. Top to bottom:

1. **Current card** — `DeviceRow` in its `current` variant: the active
   device (this one or remote), kind icon, name, a state tag (Playing /
   Paused / Away / Tap to play here / This device) and the current track's
   title and artist in muted ink. When this device is the active player,
   the tag and sub-line read this device's local audible state
   (`player.playing`/`deviceIsBlocked`) instead of the server playback
   record, so the card can never contradict the player bar while a local
   report is in flight; a controller showing another device keeps the
   server truth (`deviceStateTag`/`deviceSubline` in `devices/state.ts`).
2. **Devices** — the other signed-in devices as `DeviceRow` rows (icon,
   name, `This device`, `Away · last seen …` disabled rows, `In a room`
   rows while it holds the Party lease); tapping a row transfers playback
   with the position carried from the anchor. With no other device the
   section is the one honest line `No other devices`.
3. **Party** — one quiet `Start a party` action that calls
   `startPartyFromCurrentPlayer` (promotes the current queue/station and
   starts listening) and navigates to the hub. While this client is
   in a party (member or host) the section is a party card instead — party
   name, `N listening`, `Invite` (copies the host invite, else opens the
   party) and `Leave party`/`End party` through the existing handlers — and the
   device list is replaced by the single line `Playing in the Party`:
   Connect controls never take over room audio.
There is no Output row: a browser cannot read or reliably switch the system
audio route, so the sheet does not offer an output picker. The system route
(speakers, headphones, AirPods) is chosen in the operating system.

Roving focus (arrows/Home/End) walks the sheet's buttons, focus returns to
the invoking button, rows announce only their own outcome through one
polite live region, hover is fine-pointer only, motion is opacity-only
and gone under reduced motion, and names render in `<bdi>`. The player-bar
and Now Playing Devices buttons open this sheet everywhere; in a Party
room the same button carries a listening-count badge instead of
disappearing. Settings → Devices reuses `DeviceRow` with Forget for
other devices (this device's row is never forgettable from here) and no
rename affordance — names are derived, never edited. Its rows read the
same local-truth state as the sheet's card for this device.

### Timeline sync

The controller's clock is derived, never polled. The playback record carries
the raw anchor (`positionMs` at `anchoredAt`) and `serverTime`; the store
projects it with its own elapsed time since the snapshot arrived, so a skewed
device clock cannot move it. `projectedPositionMs` never returns `NaN` (an
unusable `serverTime` shows the anchored position) and the snapshot's own
`serverTime` stands in for a record that has none. The playing device checks
its audio against the server's projection every 5 s while audibly playing and,
on resuming after a stall, immediately: past 750 ms of drift it sends a
`correction` report, the server broadcasts `position` without a revision bump,
and every controller (including the player) re-anchors in place. Pause, seek,
track change and transfer are ordinary reports, so the controller is exact at
each event and within about a second between them. A transfer from a paused
device loads the track paused at the same position on the target; the next
Play resumes from there.

### Report healing (a lost report cannot strand the server record)

State reports are the only way the server record learns play/pause/entry/
queue changes, so a single lost report used to leave it wrong indefinitely
(the Play on card said Paused while the device played; only a hard refresh
re-reported at boot). Two mechanisms now own convergence. Both live in the
devices store/player and are covered by pure decision functions in
`devices/state.ts` (`isRetryableStateFailure`, `deviceReconcileDecision`):

- **Bounded retry in the store.** `reportState` resends the *same* report —
  idempotent by the player's persist generation — after 0.5 s, 1.5 s, 4 s
  and 10 s, then stops. Only transport failures, timeouts and 5xx retry; a
  stale epoch or any other 4xx is a contract answer and is never retried.
  A newer generation cancels the older loop, and online / visibility / SSE
  reconnect wakes a sleeping loop immediately. Pagehide (keepalive) reports
  stay single-attempt.
- **Continuous reconciliation by the active player.** On every heartbeat,
  drift check, snapshot/SSE reconnect and a 5 s timer, the player compares
  its audible truth (playing, current entry, queue signature) with the
  server record. When they persistently differ — the server revision
  unchanged for at least 3 s and the mismatch seen at two consecutive
  checks, with no local change pending and no remote command being applied
  — it sends one full report. A server-originated change (a controller's
  pause/next) bumps the revision and resets the comparison, so it always
  wins until applied; controllers need no change and simply show the
  healed server truth.

### Handoff timing (critical path, pre-warm, lead compensation)

The transfer critical path is kept to the unavoidable upstream work:
tap → `POST /devices/transfer` → `command` frame → negotiate → first byte →
audible → proof → fence. Measured against a simulated slow upstream
(negotiation +1.5 s, first stream byte +4 s, both in the handoff spec):
tap to audible is those two delays plus ≤400 ms of our overhead, and the
old device fences within 300 ms of the proof (one SSE hop; proof and fence
are the same server handler). The trims that keep it there:

- **Payload-first.** The transfer command already carries the anchored
  playback, so the target normalises it and negotiates immediately — no
  snapshot fetch, and the previous local session's stop runs *in parallel*
  (proof-before-fence is about the old *device*, which the server fences
  on proof; the target's own prior session is replaced by its new
  `/playback/start` regardless). Track-metadata fetch and that stop also
  run in parallel inside `startCurrent`. While a slow start is in flight
  the target sends a non-audible loading report every 3 s, which extends
  the server proof deadline adaptively (above) instead of expiring at 10 s.
- **Lead compensation.** Each device learns its own command-to-audible
  latency as an EMA (persisted per account/device, capped at 8 s) and a
  playing transfer loads at projected position + lead, bounded by the
  track end — so the audio lands in step with the still-playing source
  instead of repeating the latency's worth of music. The first transfer
  to a device has no lead yet (its position is behind by that one latency;
  the source keeps playing throughout, so nothing is silent); from the
  next transfer the error is the EMA's residual, well inside 1.5 s.
- **Pre-warm.** A transfer that loads paused, and a paused queue restored
  at boot, negotiate in the background immediately. A direct plan attaches
  the source paused (`preload`), so the first Play press is audible in
  well under 400 ms. A progressive (transcoded) plan is only *cached* —
  the pause-release rule still applies, no live encoder slot is held while
  paused — so Play pays the stream start (the Jellyfin encode spin-up at
  the offset, which no client trick removes) but not the negotiation.
  A paused seek before the cached plan's anchor invalidates it.
- **Instrumentation.** The whole path emits `music-handoff:*` performance
  marks (tap, request, command, negotiate, src, canplay, playing, proof,
  fence, prewarm, reconcile); a test may install `window.__musicHandoff`
  to collect them with wall-clock times across pages. No network traffic,
  no environment variables.
- **Controller UX.** The tap immediately shows an optimistic
  `Switching to <device>…` line in the sheet/strip's reserved notice line
  (no layout shift); it resolves to the real state, to `Tap Play on …`
  when the target is blocked, or to a clear failure at the proof deadline.
- **Autoplay-blocked targets are unchanged and physical-device-bound:** an
  iOS/Safari target cannot start audio from a remote command, so it mirrors
  `Tap Play there` and the tap completes the transfer; the tap path itself
  (pre-warmed direct, or cached progressive) is the fast path measured
  above. Lock-screen/background behaviour still needs a physical device.

### Live account sync

Likes, playlists, the profile name, the appearance (palette and mode) and the
library settings are account state, so a change on one device shows on every
other open device within a second, with no reload. The Go service and the
fixture publish an `account` event on the per-account device stream after each
successful change; the layout hands it to the same handlers the cross-tab
`BroadcastChannel` already uses (`favorites.applyRemote*`,
`playlists.remoteChanged`, `profile.refresh`, `theme.refreshPalettes`,
`libraryRefresh.refresh`). Likes patch in place; the rest re-read in the
background without a loading state, and a playlist page re-reads only while it
is the visible page. Requests carry `X-Music-Client`, the event echoes it as
`origin`, and the tab that made the change ignores its own event. Volume and
downloads stay per device on purpose: a speaker's level and the files stored on
one device mean nothing on another.

### App updates

Every launch fetches the page and its hashed code from the network first, so a
relaunched app, online, already runs the new version; the service worker only
keeps the offline shell. A new worker waits in the background. When the app
is hidden and nothing is playing, downloading or in a Party room, the waiting
update is applied then (reload out of sight), so the next open is current.
Settings > App shows `Reload for update` while one is waiting for the manual
path, and the section is absent when there is nothing to press.

### Row anatomy

`DeviceRow` is the one row for Settings, the Play on list and the current
card: a 24px icon column on the name's first line, the copy (name, one muted
line), and actions on the trailing edge (below the copy under 600px). The muted
line carries the state once ('This device', 'Playing · 0:42 of 3:10', 'Last
seen 2 min ago'); only the current-device card adds a state tag. Interactive
rows extend their hover fill past the content edge so icons align with the
sheet's text edge; Party reuses the same geometry.

### Limits and honesty

- Presence is heartbeat-derived (45 s, 90 s while audibly playing), shown
  for 7 days; only `online` devices are controllable. A vanished active
  device stays active and away — nothing auto-transfers; “Play on this
  device” (or any explicit claim) moves playback.
- Transfer proves audible playback on the target before the server fences
  the old device; a blocked target keeps the old device playing for the
  30 s window, cancellable from the sheet. Brief overlap is bounded by
  one SSE hop and stated, not hidden. The 10 s proof deadline extends
  adaptively while the target reports liveness (see Handoff timing).
- iOS reality is unchanged and unverified on this client: an installed
  PWA keeps playing while audible in the background, but a paused
  background page is suspended within a couple of minutes and goes
  `away`; no web API wakes it, and there is no Web Push in this feature.
  Desktop and Android foreground/targets behave as the fixtures show;
  lock-screen and background-audio behaviour still need the
  physical-device matrix in [Verification limits](#verification-limits).


## Failure and recovery

| Condition | Behaviour |
| --- | --- |
| Jellyfin unreachable | Serve the shell and cached pages; show “Can’t reach your server” with Retry. Do not delete the token or claim the library is empty. |
| Jellyfin 401 (`session_revoked`) | Stop playback, revoke object URLs, clear the app session, purge account-scoped art/catalog/queue/playback, and show sign-in. Downloads stay namespaced and inaccessible until the same account signs in. |
| Jellyfin per-item 403 (`item_forbidden`) | Keep the session; show “Not available to this account.” |
| Projection building | 503 with Retry-After; show “Preparing your music…” and retry. |
| Unsupported source | 415 at playback start; “This format can't play here.” No transcode in Phase 1. |
| Stream 416 | No body, `Content-Range: bytes */total`; retry once from zero, then “Playback stopped.” |
| Playback replaced | Old stop is idempotent; new session continues; no double count. |
| Download interrupted | `interrupted`; recompute bytes and resume only that track. |
| Stale download validator | Refresh manifest; invalidate only the affected track. |
| Quota exceeded | Pause the job, keep verified tracks, ask the user to remove audio or artwork. |
| Offline advance over missing track | Disable the row, skip it, announce the skip. |
| Account switch / logout | Stop playback, revoke object URLs, purge old account caches; downloads stay namespaced. |
| Service worker update | “Update ready”; defer while playing; restore queue after reload. |

On a short phone (320 × 568) the sign-in form is taller than the screen and the
browser has scrolled it to the focused field. Replacing it with "Preparing your
music…" would shrink the document and clamp that scroll, sliding the mark. The
sign-in page therefore holds the form's height through the swap
(`min-height` set just before the DOM changes), so the mark keeps its place;
`tests/signin-handoff.spec.ts` guards 320 × 568, 390 and 1440. The header is
one left-aligned block — mark, title, and subtitle share the column's left
edge with the field labels (logical properties keep the edge in RTL) —
while fields and buttons stay full width, so the centred splash tile
glides diagonally (a real horizontal component) to the mark's anchor. The
error slot between Password and Sign in
reserves exactly two lines at its 0.875rem size with the form gap pulled
down around it, so the button never moves when an error appears and the
empty space above it is only those two reserved lines.

## Data directory

```text
data/
  music.db          sessions, encrypted tokens, projection, play sessions,
                    history, feedback, recommendation profile/stats/decisions,
                    download metadata
  secret.key        CSRF/HMAC key, 0600
  token.key         token-encryption key, 0600
  artifacts/        cached download renditions (Phase 2)
```

Back up `music.db` and both keys together as secrets. The external backup is
not modified by this project.

## Verification limits

- Automated test suites use fixtures and the disposable Jellyfin. The owner
  has authorized the LAN/WireGuard-only preview to connect to the household
  Jellyfin for manual testing.
- A disposable Jellyfin 12.4.0 server (linux/amd64 image digest
  `sha256:7da5184caa38c553f219f6772476540081f392a68049e2b68c923f6daf877f8e`)
  passed password sign-in, Quick Connect approval through a signed-in
  non-admin user, browser-flow cookie rejection, lost-response replay,
  catalog and disc ordering, favorites isolation, direct playback Range/HEAD,
  playback reporting, and MP3 download manifest and byte checks with synthetic
  users and audio. This was an API preflight; the full release matrix is
  still open.
- The observed Jellyfin source ETag changed on a size change but did not
  change when the bytes were replaced with the same size and modification
  time. Download digests verify the bytes Music serves; stale detection is
  limited by the source validator.
- No physical iPhone or Android device has been tested. Installed-PWA audio
  after relaunch, lock-screen controls, background playback, and iOS quota
  behaviour remain unverified. The same applies to Devices: presence,
  and transfer are verified only against
  Chromium fixtures and emulated user agents, never on a physical phone,
  and a suspended iOS page is expected to read as away, not controllable.
- Browser storage quotas and the seven-day Safari rule are documented platform
  behaviour, not measured on this app.
- `docs/API.md` is the app's own contract, not a Jellyfin contract. Both sides
  must test against it before claiming integration.
- Production is not approved by fixture tests alone. It requires the pinned
  disposable Jellyfin gate in `docs/PLAN.md`, with two users, two tabs, legal
  synthetic music, and the desktop/mobile checks listed there.

## Downloaded hearts, album-less covers, and coarse-pointer play targets

A downloaded queue item carries a thin song built from its local manifest
(id, title, artist, album when the manifest names it, disc/number,
duration; `favorite` is a placeholder). That is enough for the heart and
credits to render on Now Playing and the player bar with no server read,
offline included; online, the item is enriched in place with the full
server song — the real favorite state — once per song per session, and
again after a reload or when the downloaded queue is started again. A
track with no album still gets a cover attempt: the one shared helper
(`trackArtUrl(albumId, trackId)`) falls back to `/api/v1/art/{trackId}`,
which the server resolves to the track's own primary image (or its
album's) and 404s when the track has neither, leaving the generated
fallback cover. Home's Continue cover is itself the Resume/Pause button
(the whole 128/160 px art box, disabled exactly when Resume is), and the
sidebar playlist/Liked Songs play targets are shown in the muted colour
on coarse pointers instead of waiting for a hover that never comes;
fine pointers keep the hover/focus reveal and no row geometry moves.

## Opening and closing Now Playing

Opening Now Playing (the mini player, a title link or the Now Playing button)
and closing it (the Close button) is one short view transition, started by
`onNavigate` in `routes/+layout.svelte` only for those two navigations and only
where `document.startViewTransition` exists. The old page fades out in 110 ms
and the new one fades in and settles 12 px over 240 ms. On a phone (under 600
px, where the bars leave the screen) the mini-player cover and the big cover
share the transition name `np-art`, so the cover grows into place and shrinks
back over 340 ms; wider windows keep the mini player and get the page fade
only. The names exist only while `html[data-vt]` is set, so they never
collide. It is skipped under `prefers-reduced-motion`, Save-Data, 2 GB or
less of device memory and 2 or fewer cores, and for a browser or swipe back
gesture (which brings its own animation) unless the Close button asked for it.
The navigation never waits on it. Real-device feel (iOS Safari 18+) is not
tested here; a spec asserts that it starts, clears and is skipped under
reduced motion.
