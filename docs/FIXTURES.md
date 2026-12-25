# Shared fixtures

Two canonical files drive Phase 0:

| File | Purpose |
| --- | --- |
| `docs/fixtures.schema.json` | JSON Schema (2020-12) for the seed |
| `fixtures/seed/library.json` | One synthetic seed: 6 artists, 6 albums, 24 tracks, 4 genres, 2 users |

All values are synthetic. Do not add household names, media, tokens, URLs,
account identifiers, or private metadata.

## Stable app IDs

These IDs are fixture aliases. Clients must treat them as opaque. Production
derives the same shapes from normalized names, but fixtures keep readable aliases.

| Entity | IDs |
| --- | --- |
| Library | `lib-music` |
| Users | `usr-a`, `usr-b` |
| Artists | `art-1` … `art-6` |
| Genres | `gen-1` … `gen-4` |
| Albums | `alb-1` … `alb-6` |
| Tracks | `trk-101` … `trk-124` |
| Playlists | No seed aliases; created at runtime with `pl-`/`ple-` IDs |

Fake upstream IDs are **separate** and live only in `fakeUpstream`. They must
not leak into app responses. In particular, fake Jellyfin person IDs
(`person-*`) deliberately differ from app artist IDs (`art-*`), so code that
assumes `/Persons` IDs fails.

## Derived test libraries

The canonical seed has no artist that owns tracks but no albums. Tests that
need one derive a library from it instead of changing it:

- `fixtures/app/test/credit-seed.mjs` adds artist `art-7` (`Aster Vale feat.
  Brine Harbor`) with one track, `trk-125`, on `alb-1`. The fixture contract
  test and `fixtures/app/test/credit-server.mjs` (used by
  `frontend/playwright.credit.config.ts`, `npm run test:credit`) serve it.
- `backend/internal/api/catalog_detail_test.go` writes the same derivation to a
  temporary seed, including fake Jellyfin IDs, for the `albumArtists` tests.
- The credit seed also adds `;`-joined album artists (`Aster Vale; Brine
  Harbor` and friends, each with one album and track) to test that the
  album-artists list hides a joined credit whose people are all listed
  (`backend/internal/api/artists_joined_test.go`, `npm run test:credit`).

## What the fake Jellyfin models

The fake follows real Jellyfin where a client can be fooled:

- **Optional fields.** `/Items` omits `DateCreated`, `Genres`, `MediaSources`,
  `ParentId`, `SortName`, `ChildCount`, `RecursiveItemCount` and `Etag` unless
  the request's `fields` names them (as `DtoService` does). `ProductionYear`,
  `RunTimeTicks`, `IndexNumber`, `ParentIndexNumber`, `Album`, `AlbumId`,
  artists, `ImageTags` and `UserData` are always sent. A client that forgets a
  field it reads fails a test instead of shipping with empty data.
- **Device tokens.** A token belongs to a (user, `DeviceId`) pair: signing in
  again from the same pair returns the same token, and `Sessions/Logout`
  revokes it for every holder. Backend tests rely on this to prove two app
  sessions never share an upstream device.

## Source artist normalization

This is the exact rule, repeated in `normalization` in the seed:

1. **Album artist** = first non-empty `AlbumArtists[].Name`; if none, first
   non-empty `ArtistItems[].Name`.
2. **Track artist** = first non-empty `ArtistItems[].Name`; if none, the album
   artist.
3. Never split a name on comma, slash, ampersand, or `feat.`. Jellyfin already
   provides arrays; use them. A `;`-joined name that Jellyfin returns as one
   artist item stays one artist (ids never change); only the album-artists
   list leaves out a joined credit whose people are all listed (see
   `GET /artists` in `API.md`).
4. Apply Unicode **NFKC**, trim ends, collapse Unicode `White_Space` runs to one
   U+0020, then Unicode lowercase (`strings.ToLower` after NFKC).
5. Preserve punctuation and diacritics. `Beyoncé` and `Beyonce` are different
   keys; `Aster  Vale` and `Aster Vale` are the same key.
6. An empty name drops the association. Never invent “Unknown Artist”.
7. `artistKey` is the normalized name. `artistId` is `art-` plus the first 12
   lowercase hex characters of
   `SHA-256("artist" || 0x00 || libraryId || 0x00 || artistKey)`.
8. `genreKey` uses the same normalization. `genreId` is `gen-` plus the first
   12 lowercase hex characters of
   `SHA-256("genre" || 0x00 || libraryId || 0x00 || genreKey)`.
9. Display names keep the trimmed source form. When normalized keys collide,
   choose the lexicographically smallest UTF-8 display name, then the source
   item ID. Sort by `normalizedName`, then app ID.

The fixture aliases are stable for tests; they are not the production hash.
`fixtures/seed/library.json` stores `normalizedName` for every artist and genre
so tests can assert the rule without reimplementing it.

## Library shape

| Album | Artist | Year | Discs | Notes |
| --- | --- | --- | --- | --- |
| `alb-1` Glass Meridian | `art-1` Aster Vale | 2024 | 1 | `trk-101`…`trk-104` |
| `alb-2` Tidal Notions | `art-2` Brine Harbor | 2025 | 1 | `trk-105`…`trk-108` |
| `alb-3` Lantern Hours | `art-3` Cinder Lantern | 2023 | 1 | `trk-109`…`trk-112` |
| `alb-4` Quiet Geometry | `art-4` Dove Static | 2026 | 1 | `trk-113`…`trk-116`; no artwork (`artTag:null`) |
| `alb-5` Orchard Static | `art-5` Ember Orchard | 2024 | 1 | hidden from `usr-b` |
| `alb-6` Circuit Bloom | `art-6` Fable Circuit | 2025 | 2 | `trk-121` hidden from `usr-b`; `trk-122` and `trk-123` share disc 2/track 1; `trk-124` is ALAC and unsupported |

Genres: `gen-1` Ambient Pop, `gen-2` Indie Folk, `gen-3` Synth Wave, `gen-4`
Dream Rock. The seed repeats case variants in `fakeUpstream.genres` to exercise
normalization and merging. `trk-111` has a long title and `trk-119` uses a
non-Latin title; neither is real metadata.

Users:

- `usr-a` favorites `trk-101`, `trk-105`; four completed history events at
  `20:00`, `20:04`, `20:08`, and `20:12` UTC on 2026-12-07.
- `usr-b` favorites `trk-109`, `trk-113`; no history; cannot see `alb-5` or
  `trk-121`.

The canonical seed has two listeners. The Node fixture app adds a third,
`usr-c` (`demo-c`, password `fixture`), in memory at startup for Party room
multi-member presence, member removal, and host-transfer checks only. `usr-c`
is not in
`fixtures/seed/library.json` and has no favorites or history; the Go service
still serves exactly the seed's two users. The app fixture accepts synthetic
usernames `demo-a`, `demo-b`, and `demo-c` with password `fixture`. The fake
Jellyfin fixture uses `fixture-<appUserID>` as its synthetic password. These
fixtures test different HTTP boundaries independently; composed tests sign in
through Go with the fake Jellyfin credentials.

## Deterministic scenarios

### Home

`scenarios.home.positive` is for `usr-a` and is a valid positive Home:

- `continue` is non-null: `trackId: trk-103`, `albumId: alb-1`,
  `positionMs: 96000`, `durationMs: 246000`. This is explicit synthetic
  resume state, separate from the completed plays in seed history.
- Shelves fill up to their caps (24 for state shelves, 16 for personalized
  and genre shelves) and appear from four items. The scenario `itemIds` are
  each shelf's ordering prefix:
  - `recently_added` starts `trk-121, trk-122, trk-123, trk-124` and, on this
    24-track library, carries all 24 tracks.
  - `recently_played` starts `trk-109, trk-105, trk-102, trk-101` — newest
    first by history timestamp (`20:12`, `20:08`, `20:04`, `20:00`), skipping
    `skip` events and duplicate tracks. A client must not reverse this list.
    On the canonical library every played track is already on the full
    `recently_added` shelf, so cross-shelf dedupe omits this shelf entirely.
  - `because-artist-art-1`: `alb-2, alb-3, alb-4, alb-5`
  - `genres`: `gen-1, gen-2, gen-3, gen-4`
- `fallback` is `{ "label": "All albums", "href": "/library/albums" }`.

`scenarios.home.cold` is for `usr-b`:

- `continue` is `null`.
- One `recently_added` shelf holding all 19 tracks visible to `usr-b`,
  starting `trk-122, trk-123, trk-124, trk-113`.
- One four-card `genres` shelf: `gen-1, gen-2, gen-3, gen-4`.
- The Liked destination exists, but a Liked shelf is omitted because two
  favorites are below the four-item minimum. There is no “Because you played”
  reason.
- Same fallback.

A fixture app that returns an empty `continue` object, a shelf with fewer than
four cards, or a duplicated item fails the scenario.

The Node fixture app reproduces this scenario and the newest-first
`recently_played` ordering. It does not build a taste profile or emit the
hybrid-only `more_like`, `rediscover`, `top_artists`, or `new_for_you` shelves;
no seed scenario exercises those, and the Go tests own their coverage.

### Similar and next

`scenarios.similar.trk-101` for `usr-a`:

- Request: `trackId=trk-101`, `exclude=[]`.
- Expected: `trk-106, trk-110, trk-113, trk-117`.
- Reason: `More like “Glass Meridian”.`

`scenarios.next.trk-101` for `usr-a`:

- Request: `seedTrackId=trk-101`, `exclude=[trk-106,trk-107,trk-108]`.
- Expected: `trk-110, trk-113, trk-117`.
- Reason: `Keeps the same sound.`

The four similar candidates share genre and era evidence with `trk-101`; the
canonical scenario fixes this exact order and the deterministic ID tie-break.
There is no hard genre/album-artist/track-artist gate: a missing tag is neutral,
not a reason to exclude or invent a neighbour. Completed history already
excludes `trk-105` and `trk-109`. The next request excludes the remaining
eligible tracks on `alb-2` and returns the other three results.

### Playlists (Phase 1.5)

Playlists are **not** in the seed and do not change `docs/fixtures.schema.json`.
The fixture app starts each user with zero playlists and creates them at
runtime through the API, as Jellyfin user data would be. This keeps playlist
membership out of the canonical seed and lets every test create exactly the
state it needs.

- A created playlist gets `pl-` + the first 12 lowercase hex of
  `SHA-256("playlist" || 0x00 || "fixture" || 0x00 || userId || 0x00 || n)`,
  where `n` is a per-process counter. Entries get `ple-` + the first 12 hex of
  the same construction with `"playlist-entry"`, the playlist ID, the track ID,
  and the current entry ordinal. IDs are process-local and opaque; no test may
  hardcode one or reuse it across a server restart.
- `revision` is `rev-` + 12 hex over the name, `isPublic`, and the entry-ID
  order of the entries returned to that account, so any rename, visibility
  change, add, remove, or move changes it. An entry Jellyfin filters out is
  absent rather than counted: `trackCount` can exceed `total` and
  `unavailableCount` stays `0` for a hidden entry. A positional add or move
  returns `409 conflict` while the returned entries are not the whole
  playlist; a plain append stays allowed.
- The fixture emits `owner:"editable"`, `canEdit:true`, `canDelete:true`,
  `isPublic` (authoritative on detail/create/update, `null` on list when not
  cached), `trackCount`, `durationMs`, `total`, `unavailableCount`,
  `artUrls` (up to four distinct album covers from the first four visible
  tracks), `updatedAt`, and `syncedAt`. A fresh process has no playlists, so
  list responses are `{items:[], total:0, hasMore:false}`.
- Private is the default; `POST /playlists` must receive `isPublic:false` when
  the client wants private, and the fixture stores it that way. A public
  playlist is visible to the other fixture user with `owner:"shared"`,
  `canEdit:false`, and `canDelete:false`; a private one is `404 not_found` to
  that user.
- `usr-b` cannot add `trk-121` or any `alb-5` track: the create/add returns
  `404 not_found`. `usr-a` sees them normally.
- The fixture enforces the same caps: 500 tracks per playlist, 100 IDs per
  add, 500 create IDs, 100-entry detail pages, 60 default list pages, and
  `409 conflict` for a supplied stale revision. Removing or moving a stale
  entry ID returns `404 not_found`.
- A non-owner delete/edit on a visible public playlist returns `403
  forbidden`; it must not invalidate the fixture session. Deleting returns
  `204` and removes the playlist only.
- Contract tests create their own uniquely named playlists (for example with a
  test-run suffix) and assert through the API. They must not depend on a
  previous test's playlist or order; run the playlist contract in a fresh
  fixture process when isolation matters.
- `GET /playlists/{id}/suggestions` is served too, with the Go contract's
  shape, caps (`limit` default 12, cap 20; up to 100 `exclude` IDs), reason
  (`Fits “{name}”.`), and visibility (never a playlist track, never a track
  hidden from the caller, at most two per artist). The fixture ranks by shared
  artists and genres only, is deterministic, and is not personalised, so tests
  assert the contract and the rendering, not which songs come back. The shared
  parity table checks status, shape, and reason only for the same reason.
- `fixtures/app/test/playlist-parity.json` is the shared stateless step table.
  The Node contract test and the Go playlist parity test both read it, so a
  path, status, or response-field change is made once for both surfaces.

### Party rooms (Phase 1.5+)

Party rooms add nothing to `fixtures/seed/library.json`; no room, invite,
member, or queue row is seeded. The Go service persists live rooms in SQLite;
the Node fixture app is in-memory and mirrors the wire contract, so restart
persistence and additive migrations are covered by Go tests while the fixture
covers HTTP shapes, statuses, permissions, queue edits and exact keys.

- The Node fixture app adds `usr-c`/`demo-c` at startup so a room can have
  three sessions for presence, member removal, and host transfer. The Go
  service uses the seed's two users; multiple sessions for the same account
  cover the corresponding room behavior.
- The Node fixture adds two Party-only tracks: `trk-party-opus` (`ogg`/Opus,
  direct-play path) and `trk-party-flac` (FLAC marked unconvertible so the
  progressive path returns `415 unsupported_media`). They are reachable by
  track ID for room tests, not by search or catalog list.
- Rooms are private by default or public with a revocable link; invites are
  opaque, returned only in JSON, and rotate on request. A stale write revision
  returns `409 conflict`; an unknown room, non-member, or invalid invite
  returns `404 not_found`. Private rooms reject every guest route as unknown.
- Limits are shared: 16 live rooms total (8 public), 2 per host, 8 members and
  **500 entries** per room, 64 event streams total / 4 per session across
  rooms, room audio of 16 direct streams total / 2 per member plus 8
  progressive streams total / 1 per member, 64 joined people and 6 guests per
  room. Room state survives a restart in Go; the fixture's timers are `unref`ed
  so long songs never hold a test process open.
- Member snapshots carry `settings.{membersCanAdd,membersCanControl,guestAudio}`
  (both add/control default true), `limits.entries: 500`, and a nullable
  sanitized member-only `context`. `PUT /settings` accepts `membersCanControl`;
  non-host playback writes and batch `replace` enforce add/control, and
  guest snapshots carry `permissions: {add, controlPlayback}` without `context`.
- `POST /party/rooms` atomically seeds an optional `queue` (`trackIds`,
  `currentIndex`, `positionMs`, `playing`, sanitized `context`) and `source`
  (`queue` or `radio` when the fixture has Radio enabled); hidden/unknown seed
  tracks return `404` before a room exists, duplicates stay separate entries,
  and the create response resolves tracks. `POST …/queue/batch` mirrors
  `replace`/`append`/`next` with all-or-nothing validation, 500-entry cap,
  permissions, host-only `source:"queue"` radio switch, playable check on a
  replaced current entry, one revision bump and one event; empty replace clears
  queue/playback/context. The single member and guest add routes keep the
  current-or-waiting duplicate refusal (`409 already_queued`), while seeds,
  batches, reorder, playback pick and `ended` preserve duplicates.
- Guest phone listening (`settings.guestAudio`, on from link creation) is
  mirrored: off answers `409 in_person_only`; on, a guest negotiates and
  streams only the current/next entry by opaque entry ID against the host's
  visibility, with the guest etag replaced by a digest (fixture etags embed
  track IDs) so no upstream identifier reaches a guest. The fixture serves
  whole buffers, so the stream caps are shape-checked there and enforced in
  the Go tests.
- Jam parity is mirrored with the same shapes and rules: playback writes
  require `membersCanControl` for non-hosts (the `ended` hint included), the
  server auto-advances the queue on a per-room timer (30-minute fallback
  duration), and guests get `search` (opaque `gt_…` tokens, 30/min per session,
  120/min per room), queue add/delete-own and playback writes (60/min per
  session) under the same revision, duplicate, `membersCanAdd`,
  `membersCanControl`, ban and expiry rules.

### Devices (Play on)

Devices are in-memory in the Node fixture (`fixtures/app/devices.mjs`) and
persisted in the Go service (`devices`, `account_playback`,
`connect_command_log`); neither adds anything to
`fixtures/seed/library.json` — devices are created at runtime through
`POST /devices/register`. The fixture mirrors the Go contract in
`docs/API.md`: client-derived naming with the duplicate-ordinal rule
(`This iPhone`, `This iPhone (2)`, …; names are purely derived — there is
no rename route (`PUT` is 405) and label drift updates the row in place;
`kind` is `phone|tablet|computer`), presence from
heartbeats (45 s online, 90 s while audibly playing, 7-day retention),
claim-before-audio with epoch fencing, commands with acks/idempotent
replay/5 s expiry, server-applied queue edits with strict revision, volume
capability (`422 unsupported_on_device` once known), party-mode refusal,
and transfer with proof-before-fence (10 s proof, 30 s blocked window,
segment kept across the fence).

- `fixtures/app/test/devices-contract.mjs` pins all of the above (naming
  collisions, takeover fencing, ack timeout via an injected `devicesNow`
  clock, queue-edit races, transfer failed/blocked/cancelled, presence
  TTL, cross-account isolation, history single-count). `contract.mjs`
  imports it, so `make test` runs both; it also runs standalone with
  `node fixtures/app/test/devices-contract.mjs`.
- The fixture server accepts an optional `devicesNow` option
  (`createFixtureServer(model, { devicesNow })`) so contract tests can
  advance presence/ack deadlines deterministically; production fixture
  runs use the wall clock. Session expiry is unaffected (wall clock).
- History events may carry `historySegmentId`; the fixture stores it as
  `segmentId` on the recorded event and dedupes by `eventId` exactly like
  the Go service.
- Race cases R1–R10 from the design are covered at the API level here and
  in Go (`backend/internal/api/devices_internal_test.go`); two-audible-tab
  counting across real browser contexts is the Playwright suite's job,
  not this contract test's.
- Fixture-only login reset: one fixture server serves a whole Playwright
  shard, and every spec signs in to the same fixture account from a fresh
  browser context. Without isolation, the previous spec's server-held
  playback queue and active device are adopted by the next spec (a new
  device seeing the account's playback is correct product behaviour, so
  specs must not silently depend on it). The fixture therefore resets
  that account's playback on a successful password login
  (`resetPlaybackForLogin` in `fixtures/app/devices.mjs`, called from the
  fixture auth handler) — queue, current entry, active device, transfer,
  pending commands and volumes cleared; epoch/revision stay monotonic and
  registered clients/device rows are kept. The reset is skipped while any
  device event stream for the account is open, so multi-context tests
  that sign in a second device while the first is connected keep their
  shared playback. There is no reset route and no production equivalent;
  composed (Go) runs do not reset, and composed specs that need a clean
  account sign in or sign out explicitly.

### Playback

`scenarios.playback.direct` starts `trk-101` for `usr-a`; expect
`DirectPlay`, `mediaSourceId: src-101`, `rangeSupported: true`. `src-101`
is an opaque app alias; `jf-source-101` is only used at the Jellyfin boundary.

`scenarios.playback.unsupported` starts `trk-124` with transcoding unavailable,
as in the standalone app fixture; expect `415 unsupported_media`. The
composed Go fixture can enable decoding for this track to exercise the
separate compatible MP3 path.

`scenarios.playback.sequence` for `ps-seq-1`:

| Sequence | Position | Expected |
| --- | --- | --- |
| 1 | 1000 | 204 |
| 2 | 5000 | 204 |
| 3 | 2000 | 204 — backward seek lowers position, sequence still increases |
| 3 | 2000 | 204 — exact duplicate is idempotent |
| 2 | 3000 | 409 `conflict` — older sequence is rejected |

Only `sequence` must increase. `positionMs` may move backward. A non-increasing
sequence with different values is a conflict.

Exact session errors:

- Missing or foreign `ps`: `403 forbidden`.
- Replaced session on stream/progress: `409 playback_replaced`.
- Stop on a replaced session: `204`, idempotent, no effect on the new session.

`scenarios.playback.reconnect` requires the same stream URL and `ps` in
Phase 0, and exactly one upstream start in the composed Phase 1 check.
Reconnect retries the existing `ps`; it does not call
`/playback/start` again. Start is called only after a `403`/`409` and only once,
with the same `requestId`.

### Quick Connect lost response and concurrent completion

`scenarios.quickConnect` fixes `flowId: qc-flow-1`, code `482913`, user
`usr-a`, and a 10-minute expiry.

After a transport error on complete:

1. Call `GET /auth/state` first.
2. If authenticated, stop. Do not retry complete.
3. If unauthenticated, retry the **original flow** complete once with the same
   `qc` cookie.
4. Start a new flow only on `403`, `404`, `409`, or `410`.

Concurrent completion: two `POST .../complete` calls for the same flow both
return `200`, but create exactly one app session and one upstream token. The
completed flow stores a short-lived encrypted session handle so a retry can
return the same result.

### Revoked session

`scenarios.sessionRevoked` expects `401 session_revoked` and the same purge rule
as the API:

- Purge `art`, `catalog`, `queue`, `playback`.
- Keep downloads only as `downloads-namespaced`, inaccessible until the same
  account signs in.
- Stop audio and revoke object URLs in every tab.

## Parity gates

**Phase 0 parity** is fixture-to-contract only:

1. `fixtures/seed/library.json` validates against
   `docs/fixtures.schema.json`.
2. Both HTTP fixtures load the same seed and emit the same stable app IDs.
3. Fake Jellyfin uses `fakeUpstream` mappings; no `person-*` or `jf-*` ID
   appears in an app response.
4. Scenario expectations above are asserted, not just rendered.

**Phase 1 composed parity** is different:

1. Frontend calls the Go API; Go calls the fake Jellyfin HTTP server.
2. The frontend fixture app is not in the composed path.
3. The same seed and scenarios drive both, but the composed run proves the
   real handler, projection, visibility guard, and playback state machine.
4. Production still requires the pinned real Jellyfin gate in `docs/PLAN.md`.

## Validation

```sh
python3 -m json.tool fixtures/seed/library.json >/dev/null
python3 -m json.tool docs/fixtures.schema.json >/dev/null
```

If `jsonschema` is available:

```sh
python3 - <<'PY'
import json, jsonschema
schema = json.load(open('docs/fixtures.schema.json'))
seed = json.load(open('fixtures/seed/library.json'))
jsonschema.validate(seed, schema)
print('seed ok')
PY
```

Fixture owners may add local checks, but the schema and seed stay the canonical
shared boundary.
