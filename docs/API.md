# HTTP API

This is the app's contract, not a Jellyfin contract. Phase 1 is everything
except the routes marked **Phase 2** and the desktop additions marked
**Phase 1.5**. DTO examples below illustrate shape;
`docs/FIXTURES.md` and `fixtures/seed/library.json` define the expected seeded
scenario values. A prototype may use the fixture servers, but a production
release requires the pinned disposable Jellyfin gate in `docs/PLAN.md`.

## Conventions

- Base path: `/api/v1`. Health is root-relative. The PWA, API, and audio share
  one origin.
- JSON is UTF-8. Request bodies are capped at 16 KiB. Responses use
  `Cache-Control: private, no-store` unless stated otherwise.
- Album and track IDs are app-owned opaque IDs (`alb-…`, `trk-…`) validated as
  `^[A-Za-z0-9_-]{1,128}$`. The server maps them to Jellyfin item IDs and
  resolves/verifies them before every read, mutation, media request, filter, or
  recommendation seed. Clients must not assume an app ID is a Jellyfin ID or
  build an upstream URL from it.
- Artist IDs are app-owned opaque IDs (`art-…`), built from the selected
  library's visible albums and tracks. They are never Jellyfin `/Persons` IDs.
  The same ID is used by artist lists, search, detail, artwork, track/album
  DTOs, and filters.
- Genre IDs are app-owned opaque IDs (`gen-…`) mapped server-side to verified
  genre names. Clients never send a raw genre name as a filter.
- Durations and positions are integer milliseconds. Timestamps are RFC 3339
  UTC.
- Lists use `{items, offset, limit, total, hasMore, syncedAt}`. `limit` defaults
  to 60 and is capped at 100; `offset` is capped at 10000.
- All unsafe methods (`POST`, `PUT`, `DELETE`) require an exact `Origin`
  header matching the deployment origin. Requests with a session also require
  `X-CSRF-Token`. Login and Quick Connect start/complete are the only unsafe
  routes allowed without a session, and they still require `Origin`.
- The CSRF token comes only from `GET /auth/state`. No login, Quick Connect,
  bootstrap, or mutation response returns it.
- There is no CORS. The browser never receives a Jellyfin token, a Jellyfin
  URL, or an upstream error body.

### Canonical DTO rules

- Every documented field is present. Nullable scalars are explicit `null`;
  arrays are `[]`, never `null`; nullable objects are explicit `null`.
- `artist` is nullable on an album with no album artist and on a track with
  no track or album artist. A track `artist` is the first track artist, falling
  back to the album artist. `album` is nullable on an orphan track. The UI
  supplies “Unknown artist” or “Unknown album”, never a fabricated name.
- `lastPlayedAt`, `continue`, `top`, `reason`, `artUrl`, and download `art` may
  be `null` as documented. `signals` and `missing` are always arrays.
- All lists have deterministic tie-breakers before paging:
  - artists: normalized name, then `artistId`;
  - genres: normalized name, then `genreId`;
  - albums: requested sort key, then `albumId`;
  - tracks: requested sort key, then `trackId`;
  - album tracks: `discNumber`, `trackNumber`, `title`, `trackId`;
  - search groups: rank, then ID;
  - recommendations: score, then ID.
- An invisible, absent, or wrong-type item returns `404 not_found` unless
  Jellyfin explicitly denies the current account, which returns
  `403 item_forbidden`. Do not leak whether a hidden item exists.

### Error envelope

```json
{
  "error": {
    "code": "invalid_credentials",
    "message": "Check your username and password.",
    "retryable": false
  }
}
```

`code` is stable; `message` is safe to display. Add `field` only for a
validation error. `reason` appears only on the guest `401` errors (see
[Guest errors](#errors)): it names why that cookie's own session ended and is
absent otherwise. Never include upstream text, tokens, cookies, or URLs.

| Status | Codes |
| --- | --- |
| 400 | `invalid_request`, `invalid_id`, `invalid_range`, `invalid_name`, `guest_ack_required` |
| 401 | `unauthenticated`, `invalid_credentials`, `session_revoked`, `guest_session_expired`, `guest_removed` |
| 403 | `forbidden`, `item_forbidden` |
| 404 | `not_found` |
| 405 | `method_not_allowed` |
| 409 | `conflict`, `quick_connect_disabled`, `playback_replaced`, `rendition_preparing`, `room_full`, `name_taken`, `in_person_only`, `stale_epoch`, `device_away`, `device_in_party`, `device_not_active` |
| 410 | `expired`, `track_unavailable`, `command_expired` |
| 413 | `body_too_large` |
| 415 | `unsupported_media` |
| 422 | `unsupported`, `unsupported_on_device` |
| 429 | `rate_limited` (include `Retry-After`) |
| 500 | `internal` |
| 502 | `server_unreachable`, `server_bad_response` |
| 503 | `projection_building`, `server_starting`, `unavailable` |
| 504 | `server_timeout` |

`416` on a media or download route is a binary response with no JSON body; see
the Range rules.

A `403 forbidden` on a playlist mutation is a permission result, not
`session_revoked`. It never clears the session: see
[Playlists](#playlists-phase-15).

## Phase 1 surface

| Area | Routes |
| --- | --- |
| Auth | `GET /auth/state` · `POST /auth/password` · `POST /auth/quick-connect/start` · `GET /auth/quick-connect/{flowId}` · `POST /auth/quick-connect/{flowId}/complete` · `POST /auth/logout` · `GET /auth/oidc/start` · `GET /auth/oidc/callback` · `GET /auth/oidc/link` · `POST /auth/oidc/link/start` · `DELETE /auth/oidc/link` · `GET /auth/oidc/settings` · `PUT /auth/oidc/settings` |
| Preferences | `GET /preferences/appearance` · `PUT /preferences/appearance` · `GET /preferences/profile` · `PUT /preferences/profile` · `GET /preferences/library` · `PUT /preferences/library` · `POST /library/refresh` |
| Catalog | `GET /library` · `GET /albums` · `GET /albums/{albumId}` · `GET /artists` · `GET /artists/{artistId}` · `GET /genres` · `GET /genres/{genreId}` · `GET /tracks` · `GET /tracks/{trackId}` |
| Search | `GET /search` |
| Artwork | `GET/HEAD /art/{itemId}` |
| Favorites | `PUT/DELETE /tracks/{trackId}/favorite` · `PUT/DELETE /albums/{albumId}/favorite` |
| Playback | `POST /playback/start` · `GET/HEAD /tracks/{trackId}/stream` · `POST /playback/progress` · `POST /playback/stop` |
| Discovery | `GET /home` · `GET /recommendations/similar` · `GET /recommendations/next` · `POST /recommendations/feedback` · `POST /history/events` |
| Playlists (Phase 1.5) | `GET /playlists` · `POST /playlists` · `GET /playlists/{playlistId}` · `PUT /playlists/{playlistId}` · `DELETE /playlists/{playlistId}` · `POST /playlists/{playlistId}/tracks` · `DELETE /playlists/{playlistId}/tracks/{entryId}` · `PUT /playlists/{playlistId}/tracks/{entryId}/position` · `GET /playlists/{playlistId}/suggestions` |
| Health | `GET /healthz` · `GET /readyz` (root-relative) |

Phase 2 adds the download routes at the end. Everything above is Phase 1
except the Phase 1.5 desktop additions: playlists and Related tracks. Phase 1.5
does not gate the Phase 1 vertical slice and does not change existing response
shapes except the optional `include=tracks` field on
`GET /recommendations/similar`.
Streaming prefers the original and can stream a compatible MP3 from Jellyfin
while it encodes.

## Party rooms (development contract)

A Party room is a temporary shared queue. It is bound to the host's app session
and **survives a server restart** (see [Restart behaviour](#restart-behaviour)):
the room, its queue, playback anchor, members, guests, bans and links are
restored from SQLite, so a deploy of a few seconds is invisible to a running
party. Every room is **private** or **public**
(see [Room visibility](#room-visibility)); the host chooses, and private is the
default. The host and every other **member** are signed-in Jellyfin users.
People without a Jellyfin account can join a **public** room as **guests**
(see [Public rooms and guests](#public-rooms-and-guests)). A room grants no
catalog or media permission to anyone.

Member routes need an existing Music session backed by Jellyfin and, for writes,
`Origin` and CSRF. The invite is opaque, expires with the room, and is sent only
in JSON; never put it in an API query or path.

| Route | Request and result |
| --- | --- |
| `GET /party/capabilities` | No session. Limits and defaults for the UI; see [Capabilities](#capabilities). |
| `POST /party/rooms` | Optional `{name, visibility, guestAcknowledgement, guestLinkMinutes, source?, queue?}`; see [Create a room](#create-a-room). Creates an empty, paused room or atomically seeds its queue and playback; returns `201` with `{room, invite}`, plus the public-link fields for a public room. An account can host at most 2 live rooms; more returns `409 conflict`. |
| `POST /party/rooms/{roomId}/join` | `{invite}` joins as a **member**, idempotently for the same session; returns the room snapshot. `invite` is the room's member invite, or, in a public room, the public link's invite (a signed-in user who opens a public link joins as a member). |
| `GET /party/rooms/{roomId}` | Returns the member's room snapshot. |
| `GET /party/rooms/{roomId}/events` | SSE: sends the current revision as an initial `revision` event, and then the latest revision after changes. Use the snapshot to recover after reconnect or a missed revision. Event data is a JSON integer. A `presence` event is also sent in a room that has had guests; see [Presence](#presence-and-revision). |
| `POST /party/rooms/{roomId}/queue` | `{trackId, revision}` appends a song visible to the member who requests it; the single-add route refuses a song already current or waiting (`409 already_queued`, field `trackId`) and enforces the 500-entry cap (`409 conflict`). Returns the new snapshot. |
| `POST /party/rooms/{roomId}/queue/batch` | Any member; `{revision, mode:"replace"\|"append"\|"next", trackIds, currentIndex?, positionMs?, playing?, context?, audioFormats?, source?}`. Atomically replaces, appends, or inserts after the current entry, with one revision bump/event/persist schedule under the room lock. Every `trackId` must be visible to the caller (`404` and no change otherwise), at most 500 entries, and duplicates are preserved as separate entries. `replace` with `[]` clears the queue, stops playback (`entryId:null`, paused, position `0`) and clears `context`. For `replace`, `currentIndex` defaults to `0` for a non-empty queue and may be `null` only with `playing:false` and `positionMs:0`; the selected entry must be playable with `audioFormats` (omitted means legacy MP3/AAC, else `415 unsupported_media`) before anything changes. `append` adds at the end; `next` inserts immediately after the current entry (or at the start when there is no current entry). `context` is sanitized; `replace` sets it (omitted becomes `null`), and `append`/`next` keep it unless supplied (`null` clears). Non-host `append`/`next` require `membersCanAdd`; non-host `replace` requires both `membersCanAdd` and `membersCanControl`; the host is always allowed. `source` accepts only `"queue"` and is host-only: a host `replace` while the room uses `radio` switches it to `queue` atomically; any other batch while `source` is `radio` is `409 conflict`. Returns the new snapshot. |
| `PUT /party/rooms/{roomId}/playback` | Any member with `membersCanControl` (default true; the host is always allowed; the guest twin is `PUT …/guest/playback`). A non-host member gets `403 forbidden` when `membersCanControl` is off, before entry selection, visibility or audio checks (including `ended:true`). `{entryId, playing, positionMs, revision, audioFormats?, ended?}` sets the current entry and playback anchor. `entryId` may be `null` only with `playing:false` and `positionMs:0`. A selected entry must be visible to the caller and either direct-playable in one of the caller's `audioFormats` (omitted means legacy MP3/AAC) or convertible by Jellyfin; otherwise `415 unsupported_media`. `ended:true` is a listener's end-of-stream hint: `entryId` must then name the room's current entry (`400 invalid_request` field `ended` when null, `409 conflict` when stale), and the server advances exactly as its auto-advance would, ignoring `playing`/`positionMs`. Returns the new snapshot. |
| `GET /party/rooms/{roomId}/entries/{entryId}/audio?formats=…&positionMs=…` | Current entry only. Negotiates the requesting member's playback path with their own Jellyfin session; no encode and no personal session. `formats` uses the `/playback/start` tokens (`mp3`, `aac-adts`, `aac-mp4`, `alac-mp4`, `flac`, `opus-ogg`, `vorbis-ogg`, `opus-webm`, `pcm-wav`); omitted means legacy MP3/AAC, present (even empty) is an explicit list. Returns `{entryId, mode: "direct"\|"progressive", contentType, basePositionMs, durationMs, streamUrl}`. `415 unsupported_media` applies to that member only; a non-current, unknown, or invisible entry is `404`. Members of a public room use these routes exactly like members of a private one. |
| `GET\|HEAD /party/rooms/{roomId}/entries/{entryId}/stream?formats=…&positionMs=…` | Current entry only, via the member's own Jellyfin permissions. **Direct:** the original audio with `Accept-Ranges: bytes` and normal 200/206/416, ETag and If-Range. **Progressive:** Jellyfin's MP3 conversion from the offset (clamped to `duration − 5s`), `audio/mpeg`, `Accept-Ranges: none`, Range ignored. Both add `X-Party-Playback-Mode` and `X-Party-Base-Position-Ms`. `HEAD` never starts an encode. Creates no personal playback session or report. Room end, membership revocation, and entry replacement close open streams. Room audio has its own bounded limits, independent of personal playback: direct 16 total / 2 per member, progressive 8 total / 1 per member. |
| `DELETE /party/rooms/{roomId}` | Host only. Ends the room for all members and guests and disconnects event streams; returns `204`. |
| `PUT /party/rooms/{roomId}/settings` | Host only. `{revision, name?, membersCanAdd?, membersCanControl?, guestAudio?, visibility?, guestAcknowledgement?, guestLinkMinutes?}`; `name` is 1–40 trimmed characters without control characters. `membersCanControl` (default true) governs non-host member playback writes. `guestAudio` is the phone-listening opt-in (see [Guest phone listening](#guest-phone-listening)); setting it true needs the room to end up public. Returns the snapshot. `visibility` is described in [Changing visibility](#changing-visibility). |
| `POST /party/rooms/{roomId}/invite` | Host only. Optional `{revision}`; a stale revision returns `409`. Rotates the **member** invite, bumps the room revision, and returns `{invite, revision}`. The old invite can no longer admit new members; current members stay. The public link is rotated separately. |
| `DELETE /party/rooms/{roomId}/queue/{entryId}` | `{revision}` removes a queue entry. The host can remove any entry; a member only their own. Removing the current entry stops playback (`entryId:null`, paused, position `0`) and is host only. Returns the snapshot. |
| `PUT /party/rooms/{roomId}/queue/{entryId}/position` | Host only. `{revision, index}` moves an entry to a zero-based index. Returns the snapshot. |
| `DELETE /party/rooms/{roomId}/members/{memberId}` | The host **removes and bars** another member or guest; any non-host member may use the literal `me` to leave. `revision` is required in a private room and optional and ignored in a public room (removing someone is moderation, not an optimistic edit). The host leaves by ending the room. A removed person cannot rejoin that room until the host lifts the ban; the ban is on the Jellyfin account (member) or the guest identity (guest), not just the session or cookie, and its open event and audio streams close. Returns `204`. |
| `GET /party/rooms/{roomId}/joined` | Host only. Everyone who has joined the room, including people who left or were removed. See [Joined list](#joined-list-and-bans). |
| `DELETE /party/rooms/{roomId}/joined/{joinedId}/ban` | Host only. Lifts the ban on one joined person. No `revision`. Returns `204`; an unknown `joinedId` is `404`, a person who is not barred `409 conflict`. |
| `PUT /party/rooms/{roomId}/host` | Host only. `{revision, memberId}` transfers host control to another current **member** (a guest target is `400 invalid_request`) and returns the snapshot; the playback anchor is unchanged. |

**Server-side auto-advance.** The server, not any client, moves the room
on. While `playing`, when the projected position (`positionMs` at
`anchoredAt`, advanced to now) reaches the current entry's captured
`durationMs`, the server sets the next entry current at position `0`, still
playing, bumps the revision and publishes the usual revision event (open
audio for the old entry closes). At the end of the queue it keeps the last
entry current, sets `playing:false` and `positionMs` to the entry's end
(clients show “Ended”). An entry with no captured duration uses a generous
30-minute fallback, correctable by any listener's `ended:true` hint on the
playback write. A per-room timer is cancelled and re-armed on every
playback or queue change and stopped when the room ends; a paused room
never advances. The host leaving the page therefore never stalls the room.
Duplicate tracks are preserved as separate entries (entry identity is the
room entry ID). Only the single `POST …/queue` and guest `POST …/guest/queue`
routes refuse a song that is already current or waiting; seeds, queue
batches, reorders, playback picks and `ended` advances never refuse or
reject duplicates for that reason.

### Restart behaviour

Rooms persist in SQLite (hashes only, exactly as held in memory; no plaintext
invite, token or cookie is ever stored). Every committed room change is
written through, coalesced by a short debounce (creation, bans and link
changes flush immediately); a graceful stop (`SIGTERM`)
flushes synchronously before exit, so no accepted write is lost. A hard kill
(`SIGKILL`) can lose only the last coalesced window (250 ms debounce plus one
in-flight transaction, which is atomic).

At startup the server restores live rooms before serving any Party route
(member routes answer `503 unavailable` until restore finishes). Expired
rooms and expired/idle guest sessions are dropped; a room whose host session
is gone ends. Every restored room's `revision` increases by one, so clients
holding the pre-restart revision refetch; every seat starts **offline** until
its event stream reconnects. A restored guest cookie keeps working (and
still respects bans and expiry); guest search tokens do not survive and are
simply re-minted by the next search.

Playback downtime rule: a short outage (at most 2 minutes, measured to the
graceful stop) continues as if nothing happened — the anchor projects to now
and the server catches up through entries that ended meanwhile. A longer
outage restores the room **paused** at the position projected at the stop:
a party never plays into the void while the server was down. Ending a room
deletes its persisted rows; an ended, expired or purged room is the generic
`404 not_found`, indistinguishable from one that never existed.

Room audio bounds its negotiation work separately from admitted streams. One
member may have 3 negotiations (the `/audio` route and the pre-admission phase
of `/stream`) in flight, and the server has a global cap of 32; excess returns
`429 rate_limited` with `Retry-After`. A resolved plan is cached for 12 s per
member, entry, and sorted format list. Any room or membership change invalidates
the cache, and a plan is never shared across members; the live visibility and
session checks still run before each stream. A malformed Range that the upstream
answers with a full `200` returns `416` with `Content-Range: bytes */length`,
not the whole file.

### Member snapshot

```json
{
  "id": "room_AbC",
  "name": "Listening room",
  "visibility": "public",
  "revision": 7,
  "host": true,
  "you": "mem_h",
  "members": [
    { "id": "mem_h", "name": "Alex", "host": true, "online": true, "kind": "member" },
    { "id": "mem_g", "name": "Sam", "host": false, "online": true, "kind": "guest" }
  ],
  "settings": { "membersCanAdd": true, "membersCanControl": true, "guestAudio": false },
  "limits": { "members": 8, "entries": 500 },
  "context": null,
  "entries": [],
  "playback": { "entryId": null, "playing": false, "positionMs": 0, "anchoredAt": "…", "serverTime": "…" },
  "guest": { "expiresAt": "2026-12-10T20:00:00Z", "joined": 1, "max": 6 }
}
```

- `visibility` is always present (`"private"` or `"public"`).
- `members` is ordered by join time, guests included. Each has an opaque `id`,
  `name`, `host`, `online` (at least one open event stream) and `kind`
  (`"member"` or `"guest"`, always present). Members and guests see the same
  list, so a guest has the same view of who is in the room as a member.
- A **member's name** is the display name the person chose in their profile
  (`GET /preferences/profile`); only when there is none is it their Jellyfin
  name. It is captured when the member creates or joins the room (rejoin to pick
  up a change). **Signed-in members** see the profile name, or the Jellyfin name
  when there is none. **Guests** see only profile names: a member without one is
  shown as **`Listener`** in everything a guest receives (the guest snapshot's
  `members`, the join and session responses, events), so a Jellyfin username (often
  an email address) never reaches a guest. A **guest's name** is the name
  they gave (see [Names](#names)). Clients show a **Guest** tag for `kind:"guest"`
  and render names in a bidi-isolated element (`<bdi>` or `dir="auto"`).
- `guest` appears only for the **host** of a **public** room. `expiresAt` is the
  public link's expiry; a link whose `expiresAt` has passed admits nobody and
  must be rotated. `joined` counts current guests; `max` is the guest cap (6).
  The invite is never included.
- `settings` is `{membersCanAdd, membersCanControl, guestAudio}`
  (`membersCanAdd` and `membersCanControl` default `true`; when
  `membersCanAdd` is `false` only the host may add songs, members and guests
  alike get `403 forbidden`; when `membersCanControl` is `false` non-host
  playback writes get `403 forbidden` before entry/visibility/audio checks).
  `guestAudio` is the host's phone-listening switch: `true` from the moment
  a guest link is created (and `false` in a private room), until the host
  turns it off. It governs **guests** hearing the room on their own devices.
- `context` is the member-only sanitized play context (`kind` allowlist, bounded
  `id`/`title`/`href`, root-relative `href` only) or `null`. It is set by a
  queue seed or batch and persisted across restarts; it is never included in a
  guest snapshot.
- `limits` is `{members, entries}` (currently 8 and 500); guests count toward the
  8 members. `entries` is ordered; an entry has `id`, `addedBy` (member ID, or
  `null` after that person left), `addedByName`, and `track` (a Track DTO when
  visible to the requesting member, otherwise `null`). `playback` contains
  `entryId`, `playing`, `positionMs`, `anchoredAt` and `serverTime`. Positions
  are measured at `anchoredAt`; only advance the estimate while `playing` is
  true. Each member negotiates and plays the current entry through the room audio
  routes with their own session: direct when their device can play the original,
  otherwise a Jellyfin-converted MP3 from the projected offset. A member whose
  device can do neither gets `415 unsupported_media` without affecting the room.
- A known member with an outdated write revision gets `409 conflict` and must
  refresh. Unknown rooms, non-members reading a room, and invalid invites return
  `404 not_found`. Snapshot and edit responses return `503 projection_building`,
  `502`, or `404` when the catalog or upstream is unavailable; a `track: null`
  entry means only that the track is not visible to that member. A member holds
  at most 4 live event streams across all rooms (64 total). There is no room
  directory.

## Room visibility

| `visibility` | Who can join | Audio |
| --- | --- | --- |
| `private` (default) | Signed-in Jellyfin users with the room's member invite | Each member's own Jellyfin session |
| `public` | Anyone holding the room's **public link**. A signed-in Jellyfin user who opens it joins as a **member** with every member right. A person without a Jellyfin session joins as a **guest**. | Members: their own Jellyfin session. Guests: their own device through the guest audio routes (`guestAudio` defaults **on** when the link is created; the host switches it off to keep guests on the host's speaker). |

Behaviour after joining is identical for members and guests (a Jam): everyone
hears the room on their own device, sees who is here, the current song and
the queue with who added each song, can **add** songs (host-library search;
the single-add routes refuse a duplicate of a current-or-waiting song, batch
edits preserve duplicates, at most 500 entries), **remove songs they added**,
and **write playback** when `membersCanControl` is on (play, pause, seek, skip,
pick a song; last writer wins by revision). Reordering stays host-only, as do room
settings, members, invites, host transfer and ending the room. Guests reach
this only through the guest routes below: never any library, catalog (beyond
the bounded guest search of at most 20 string results), artwork, download,
history or recommendation route, and never any member Party route; `partyAccess`
still refuses a guest seat on member routes. Guest audio still needs no
Jellyfin service account and is authorised solely by the guest room cookie
(see [Guest phone listening](#guest-phone-listening)).

A private room never admits a guest: every guest route answers a private room
exactly as it answers an unknown one (`404 not_found`). The member invite stays
valid in a public room.

### Public link

A public room has one public link; opening it works for both kinds of person.

```
https://music.example/party?room=room_AbC&guest=1#pg_3q2-7wZ0n2h1m5fVJpQeVwTmM0Qm0Yb0b1H5eE2xT7M
```

- The invite is 256 random bits with the prefix `pg_`. The server keeps only its
  SHA-256, in SQLite, so the link survives a restart (still hash-only, still
  subject to its expiry). It is in the URL **fragment**, which browsers never send to
  a server; the page keeps it in memory and removes it from the address bar. It
  is never in a path, query, snapshot, event or log. The origin is
  `MUSIC_PUBLIC_ORIGIN`.
- `guest=1` marks a public link. A client holding a Music session follows it with
  `POST /party/rooms/{roomId}/join` (member); a client without one uses
  `POST /party/rooms/{roomId}/guest/join` (guest). The server accepts the public
  invite on the member route and the guest route only while the room is public
  and the link is unexpired.
- The link expires at `min(room expiry, now + guestLinkMinutes)`. Expiry blocks
  **new** joins only: current members and guests stay until the room ends or
  they idle out (guests, 10 minutes). Rotate the link to lock a removed person
  out of a fresh cookie jar.
- `guestInvite`, `guestUrl` and `guestExpiresAt` are returned **only** to the host
  by create, by changing visibility to public, and by rotate.

### Capabilities

`GET /party/capabilities` needs no session and returns every key. The values are
fixed by the server (there is no setting):

```json
{
  "guestRooms": true,
  "guestAudio": { "host": true, "room": true, "service": false },
  "maxGuests": 6,
  "maxEntries": 500,
  "minGuestLinkMinutes": 15,
  "guestLinkMinutes": 120,
  "maxGuestLinkMinutes": 240
}
```

`guestRooms` is always `true`: public rooms are a per-room host choice, not a
server switch. `guestAudio.room` is always `true` (the host switch above is
per room, on from link creation); `guestAudio.service` stays `false` — there is no
service account. `guestLinkMinutes` is the default link lifetime and `maxGuests`
the per-room guest cap. `Cache-Control: private, no-store`.

### Create a room

`POST /party/rooms` accepts, besides the optional `name`:

```json
{
  "name": "Listening room",
  "visibility": "public",
  "guestLinkMinutes": 120,
  "guestAcknowledgement": true,
  "source": "queue",
  "queue": {
    "trackIds": ["trk-101", "trk-102"],
    "currentIndex": 0,
    "positionMs": 0,
    "playing": true,
    "context": { "kind": "playlist", "id": "pl-3f9a1c2b7d4e", "title": "Late Night", "href": "/playlist/pl-3f9a1c2b7d4e" }
  }
}
```

- `source` is `"queue"` (default) or `"radio"`; `"radio"` requires Live Radio to
  be available (`503 unavailable` otherwise) and keeps a seeded queue paused
  (no auto-advance) while the room plays the station. A member snapshot on a
  radio room shows `source:"radio"` and its caller-specific
  `radioListeningAllowed`; a guest snapshot shows `radioListeningAllowed:false`
  and `guestAudio.enabled:false`.
- `queue` is optional. Omitting it (or `null`) creates the empty, paused room as
  before. When present, `trackIds` is required and may contain 1–500 valid track
  IDs (an empty array is allowed); every track is validated against the host's
  live visibility before any room is created, and any hidden/unknown track is
  `404 not_found` with no room, invite, public link or host-cap slot consumed.
  Validation errors are `400 invalid_request` (bad `queue`/`trackIds`/`context`
  or over 500 IDs), `400 invalid_id` (malformed track ID), `400 invalid_range`
  (`currentIndex` out of bounds or negative `positionMs`) or `400
  invalid_request` (`playing:true` without a current entry, or `currentIndex:null`
  with `playing:true` or nonzero `positionMs`).
- Seeded entries are attributed to the host, preserve duplicate track IDs as
  separate entries, and appear with resolved `track` DTOs in the create response.
  `currentIndex` defaults to `0` for non-empty `trackIds` and may be `null` for
  no current entry only with `playing:false` and `positionMs:0`; `positionMs`
  defaults to `0` and is clamped to the selected track's duration; `playing`
  defaults to `false`. The anchor and context are stored, and a playing queue
  arms the auto-advance timer before the response.
- `context` is sanitized to the play-context allowlist and length bounds below;
  a missing or invalid-kind context becomes `null`. It is stored in the room
  and persisted across restarts (member snapshots only).
- `visibility` is `"private"` (default) or `"public"`; anything else is `400
  invalid_request` with `field:"visibility"`.
- For a **public** room `guestAcknowledgement` must be the boolean `true`, or the
  request is `400 guest_ack_required`. The client shows: “This is a private
  gathering of people I know. I won't post this link publicly. I'm responsible
  for the music I share.” For a private room `guestLinkMinutes` and
  `guestAcknowledgement` are `400 invalid_request`.
- `guestLinkMinutes` is an integer from 15 to 240 (default 120), clamped to the
  room's remaining lifetime; outside the range it is `400 invalid_request` with
  `field:"guestLinkMinutes"`.
- The removed fields `access` and `audio` are refused with `400 invalid_request`
  (`field:"access"` or `"audio"`): an older client fails loudly rather than
  silently getting a private room.
- The default name of a public room is `Listening room`; of a private room, the
  host's display name plus `'s room`. Neither shows the Jellyfin name when a
  profile name exists.
- A public room counts against the host's 2-room cap and the 16-room cap. At most
  **8 public rooms** may be live at once; beyond that `503 unavailable`.

`201` for a private room: `{room, invite}`. For a public room:

```json
{
  "room": { "...": "member snapshot" },
  "invite": "bWVtYmVyLWludml0ZQ",
  "guestInvite": "pg_3q2-7wZ0n2h1m5fVJpQeVwTmM0Qm0Yb0b1H5eE2xT7M",
  "guestUrl": "https://music.example/party?room=room_AbC&guest=1#pg_3q2-7wZ0n2h1m5fVJpQeVwTmM0Qm0Yb0b1H5eE2xT7M",
  "guestExpiresAt": "2026-12-10T20:00:00Z"
}
```

### Changing visibility

The host can change visibility while the room is open. Three equivalent routes
exist; all need the host seat, `Origin` and `X-CSRF-Token`, and none needs a
`revision` for a visibility change alone (a `revision` may be sent and is
ignored): changing who can enter is not an optimistic edit, so room drift never
blocks the host. A non-host member is `403 forbidden`, a non-member `404`.

| Route | Effect |
| --- | --- |
| `PUT /party/rooms/{roomId}/settings` with `visibility` | `"private"` or `"public"`. With other settings in the same body, `revision` is required and checked as usual. Setting the value the room already has is a no-op `200`. To go public it needs `guestAcknowledgement:true` (`400 guest_ack_required` otherwise) and takes an optional `guestLinkMinutes`; the `200` body is the room snapshot **plus** `guestInvite`, `guestUrl` and `guestExpiresAt`, the only settings response that carries them. |
| `POST /party/rooms/{roomId}/guest` | Makes a private room public. Body `{guestAcknowledgement:true, guestLinkMinutes?}`. `201 {guestInvite, guestUrl, guestExpiresAt, revision}`. Already public: `409 conflict`. |
| `DELETE /party/rooms/{roomId}/guest` | Makes a public room private. No body. `204`. Already private: `409 conflict`. |

Going public is subject to the 8-public-room cap (`503 unavailable`).

**public → private** ends every guest session at once: each guest is removed,
their cookies stop working (`401 guest_session_expired` with
`"reason":"private"`) and their streams close after a final
`event: end` frame carrying that reason (see [Guest events](#public-rooms-and-guests)).
Members stay, including members who joined through the public link. The public
link stops working. Bans on guests persist, so a later switch back to public does
not readmit a barred person.

**private → public** mints a new link; nothing from an earlier public period
admits anyone.

| Route | Request and result |
| --- | --- |
| `POST /party/rooms/{roomId}/guest/invite` | Host only, public room. Optional `{guestLinkMinutes?}`. Rotates the public link: `200 {guestInvite, guestUrl, guestExpiresAt, revision}`. The old link admits nobody; **current guests and members stay**. A private room: `409 conflict`. |

A `revision` in any of these bodies must be an integer, else `400`, and is
ignored.

## Public rooms and guests

A **guest** is an ephemeral, room-scoped principal with no Jellyfin session. It
reaches only the routes in this section; every member route ignores its cookies
and every guest route ignores the member cookie.

### Guest identity (remembered device)

A guest gives a display name **once**. After the first successful join, the
browser holds a long-lived **identity** cookie and returns to any public room with
one tap.

**Cookie.** `__Host-music_guest_id=<value>`; `Secure`, `HttpOnly`,
`SameSite=Lax`, `Path=/`, no `Domain`, `Max-Age` 180 days. The value is exactly
43 base64url characters (256 random bits, minted only by the server; the server
never adopts a value a client supplies). The server keeps only its SHA-256, with
the chosen name, in SQLite (`party_guest_identity`: hashed id, name, created,
last seen). It is separate from the short room session cookie. Only the guest
routes below read it; **no other route accepts it**.

**Lifetime.** Sliding: 180 days from last use; a join or `GET …/identity` renews
the stored time and re-sends the cookie. A row idle for more than 180 days is
purged (on use and by the periodic sweep). At most **5000** identities are kept;
when full the least recently used is evicted. New identities are minted only at a
successful join and are limited to 5/hour per source and 200/hour in total; over
the limit the join still succeeds but with `remembered:false` and no cookie.

| Route | Request and result |
| --- | --- |
| `GET /party/guest/identity` | Needs only the identity cookie. `200 {"name":"Sam"}` for a live identity (and renews it), else `404 not_found` with one body for a missing, malformed, unknown or expired cookie (a stale cookie is cleared). The response says nothing about any room and nothing about whether the identity is barred anywhere. Limited to 30/min per source. |
| `PUT /party/guest/identity` | Exact `Origin`. `{name}`: changes the remembered name (the rules in [Names](#names)). The name also changes on every seat this identity holds in a live room; a collision in any of those rooms is `409 name_taken` and nothing changes. `200 {"name":"Sam"}`; no identity `404`, bad name `400 invalid_name`. 20/min per source. |
| `DELETE /party/guest/identity` | Exact `Origin`. **Forget me.** Deletes the stored identity, clears the cookie, and closes this identity's seats in every live room. `204`; always `204`, even with no identity. Rooms keep their own record of who joined until they end. 20/min per source. |

`Origin` is the CSRF defence of these cookie-only routes: a request without the
exact deployment origin is `403 forbidden`.

### Guest routes

No Jellyfin session is used or accepted. Every unsafe guest request needs exact
`Origin`.

**Room session cookie.** `__Host-music_guest=<token>`; `Secure`, `HttpOnly`,
`SameSite=Lax`, `Path=/`, no `Domain`, `Max-Age` = the session's remaining life.
The token is 256 random bits; the server keeps only its SHA-256, in SQLite, so a
live guest cookie stays valid across a restart (while still respecting bans and
expiry). The
cookie is distinct from `__Host-music_session` and from the identity cookie.

**CSRF.** `csrfToken` comes from the join and session responses only. It is an
HMAC of the token under a label that differs from the member CSRF's, so neither
token validates on the other's routes. Unsafe guest requests after join send it
in `X-CSRF-Token`.

**Lifetime.** Absolute: the room's expiry (at most 4 hours). Idle: 10 minutes,
refreshed by every authenticated guest request and every SSE heartbeat. A guest
holds one session per browser; joining another room replaces it, and an identity
holds at most one seat in a room.

| Route | Request and result |
| --- | --- |
| `POST /party/rooms/{roomId}/guest/join` | `{invite, name?}`; no CSRF (no session yet). Creates the guest and sets the room cookie (and the identity cookie when the identity is new). `200 {room, guest}`. Idempotent for a valid room cookie of the same room (returns the current state, no second seat, the `name` is not changed). |
| `GET /party/rooms/{roomId}/guest/session` | `200 {roomId, memberId, name, csrfToken, expiresAt}` to recover after a reload. |
| `GET /party/rooms/{roomId}/guest` | `200` guest snapshot. |
| `GET /party/rooms/{roomId}/guest/events` | SSE, same format as the member stream. |
| `DELETE /party/rooms/{roomId}/guest/session` | Leave. Needs Origin and CSRF. Frees the seat, clears the room cookie (the identity stays), `204`. A missing or expired session is also `204` and clears the cookie. |
| `GET /party/rooms/{roomId}/guest/entries/{entryId}/audio` and `GET\|HEAD …/stream` | Guest phone listening, only while the host switch is on; otherwise `409 in_person_only` for a valid guest, exactly as before. See [Guest phone listening](#guest-phone-listening). |
| `GET /party/rooms/{roomId}/guest/search?q=…&limit=…` | Jam search. Cookie only (a safe read). `q` is 2–80 characters (`400 invalid_request` field `q`); `limit` defaults to 20 and is clamped to at most 20 (`400` field `limit` when not a positive integer). Runs with the **host seat's** upstream session and visibility. `200 {items:[{token,title,artist,album,durationMs}]}` — `artist`/`album` are explicit `null` when unknown, and `token` is an opaque room-scoped `gt_…` id. Rate limited to 30/min per guest session and 120/min per room (`429 rate_limited` with `Retry-After`). |
| `POST /party/rooms/{roomId}/guest/queue` | `{token, revision}` (Origin + guest CSRF). Resolves the token server-side to a host-visible track (`404 not_found` for unknown, expired or foreign-room tokens) and appends it like a single member add: the duplicate rule (`409 already_queued`, field `token`), the 500-entry cap (`409 conflict`), `membersCanAdd` (`403 forbidden` when off) and the revision rule (`409 conflict`) all apply. Returns the guest snapshot. |
| `DELETE /party/rooms/{roomId}/guest/queue/{entryId}` | `{revision}` (Origin + guest CSRF). Removes an entry only if this guest added it and it is not the current entry (`403 forbidden` otherwise; unknown entry `404 not_found`, stale revision `409 conflict`). Returns the guest snapshot. |
| `PUT /party/rooms/{roomId}/guest/playback` | `{entryId, playing, positionMs, revision, audioFormats?, ended?}` (Origin + guest CSRF). Exactly the member playback semantics above, except a guest requires `membersCanControl` (else `403 forbidden` before entry/visibility/audio work, including `ended`), with the playable check run through the host seat's session; returns the guest snapshot. |

**Search tokens.** Each search result mints a fresh `gt_…` token (256 random
bits, kept only as its SHA-256, per room). A token resolves only inside the
room that minted it, expires with the room, and is reusable until then (the
duplicate rule stops a second copy landing). At most 200 tokens live per
room; minting past the cap evicts expired tokens, then the oldest. A token
never carries or reveals a Jellyfin, library, album, artist or track
identifier — those stay server-side. Guest queue and playback writes share
one per-session budget of 60/min (`429 rate_limited` with `Retry-After`),
separate from the 60/min read budget; bans, idle/absolute expiry and the
room revision bound them exactly as they bound `leave`.

`join` request and response:

```json
{ "invite": "pg_3q2-7wZ0n2h1m5fVJpQeVwTmM0Qm0Yb0b1H5eE2xT7M", "name": "Sam" }
```

```json
{
  "room": { "...": "guest snapshot, see below" },
  "guest": {
    "memberId": "mem_g",
    "name": "Sam",
    "csrfToken": "b3JpZ2luYWw",
    "expiresAt": "2026-12-10T22:00:00Z",
    "remembered": true
  }
}
```

- `name` is required the first time. When the browser's identity cookie is live,
  `name` may be **omitted** (or empty) and the remembered name is used: this is
  the one-tap **Join as Sam**. A `name` that differs from the remembered one
  changes it (**Not you? Change name**), on this seat and, where the name is free,
  on the identity's seats in other live rooms. An identity holds one seat per room:
  a join in a room where it already sits replaces that seat. With neither a `name` nor a live
  identity the request is `400 invalid_name`, whatever the invite.
- `guest.expiresAt` is the **session** expiry (the room's), not the link's.
- `guest.remembered` is `true` when the browser now holds a live identity, `false`
  when the server declined to mint one (limits above); in that case the guest is
  in the room but will be asked for a name again.
- A banned identity cannot rejoin even with a **fresh room cookie**: the room
  checks the identity first. A banned person who also clears or forgets the
  identity cookie is a new person to the server; rotate the link. A fresh
  landing that presents the link is answered nothing like a removal, though:
  it shows the same join prompt as any other landing (the remembered name, or
  the name field), and only the join attempt itself gets the generic `404`
  above — the dead-link screen is byte-identical for a banned browser, an
  unknown or private room and a wrong, rotated or expired invite. The
  `removed` wording is only for a guest that has just lost a seat it held.

Join checks run in this order, so a response never reveals whether an invite
is valid to someone who does not hold it: `Origin`; the source's failure
budget; body shape; name syntax; room, link, ban and invite; the valid-invite
budget; caps; name uniqueness. A bad `name` is `400 invalid_name` whatever the
invite; `room_full` and `name_taken` are only reachable with a valid invite. The
body is read under a 10 s deadline and is at most 16 KiB. A private room, a
room that has ended and an unknown room are one answer.

**Join limits.** Failed attempts and valid-invite attempts are counted apart, so
a stranger who guesses cannot use up what a guest holding a real link needs.
A *failed attempt* is any join that does not present a valid invite: a wrong,
expired or missing invite, an unknown or private room, a barred identity or
browser, a malformed body or an invalid name. Each is charged to the source
(10/min), to the source + room pair (6/min) and to a process-wide ceiling
(300/min) that gates only other failing requests. A source over its own budget
gets `429 rate_limited` (`Retry-After: 60`) for everything for the rest of the
window, including a request with the real link; other sources are unaffected. The
room key is derived from the room ID as written, never from whether the room
exists, so a real and an unknown room give the same status, body and
`Retry-After`. A valid invite is charged only for what it does: 20/min and 60/h
per source for attempts that reach the cap and name checks (a new seat, a full
room, a taken name). A browser that already holds a seat re-joins for free (it
is limited by the 60/min guest read budget). A "source" is the client address:
the TCP peer, or the `X-Forwarded-For` address when the peer is a trusted proxy,
and an IPv6 address counts as its `/64`.

#### Names

The stored name is Unicode NFC, trimmed, with inner whitespace collapsed, and
1–24 characters. Refused with `400 invalid_name`:

- control and Unicode format characters (so no newlines, zero-width characters or
  bidi controls), and `<` or `>`;
- characters that render blank or are default-ignorable: the Hangul fillers
  (U+115F, U+1160, U+3164, U+FFA0), Braille blank (U+2800), the Khmer inherent
  vowels (U+17B4, U+17B5), the combining grapheme joiner (U+034F) and every other
  `Other_Default_Ignorable_Code_Point`;
- variation selectors, except U+FE0E and U+FE0F (so emoji such as `❤️` work);
- private-use and unassigned code points;
- a combining mark with no visible base (a name cannot start with one), and more
  than **2** combining marks on one base.

Right-to-left text such as `أحمد` is allowed. **Clients must render names in a
bidi-isolated element** (`<bdi>` or `dir="auto"`) so a name cannot reorder the
text around it.

*Reserved and unique names* are compared on a **skeleton**, not the raw text: NFKC;
look-alike Latin letters from Cyrillic, Greek and Armenian, plus `0 1 3 5 @ $ | I l`,
folded to one letter; lower case; combining marks (`Mn`) removed; and spaces,
dashes, underscores, `.`, `'` and `·` dropped. Reserved (any spelling that has
the same skeleton): `host`, `system`, `you`, `admin`, `owner`. So `ｈｏｓｔ`
(fullwidth), `Ηοst` (Greek), `Hоst` (Cyrillic), `h0st`, `H.o.s.t` and `Ho St`
are all `host`; `Host DJ`, `Ghost` and `Hosts` are not. A guest's name is unique
among the **guests currently in that room**, by skeleton, so `José`,
`Jose`, `JOSÉ` and `Ѕam` / `Sam` collide; the same identity rejoining keeps its
own name. A guest who leaves, idles out, is forgotten (**Forget me**) or is
removed **releases the name**: a later `Ann` is someone else. A ban is never
keyed by name; it stays on the removed person's identity and room cookie, so a
barred person cannot get back in by choosing another name. A guest name is **not** compared with member names: the list shows a
**Guest** tag, and a guess can never confirm who is signed in. The response
carries the normalized name. A client check is only a convenience; the server
decides.

### Guest snapshot

A separate DTO; it is never a filtered member snapshot.

```json
{
  "id": "room_AbC",
  "name": "Listening room",
  "visibility": "public",
  "revision": 7,
  "you": "mem_g",
  "members": [
    { "id": "mem_h", "name": "Alex", "kind": "member", "host": true, "online": true },
    { "id": "mem_g", "name": "Sam", "kind": "guest", "host": false, "online": true }
  ],
  "limits": { "members": 8, "guests": 6, "entries": 500 },
  "permissions": { "add": true, "controlPlayback": true },
  "entries": [
    { "id": "entry_x", "title": "Song", "artist": "Artist", "durationMs": 214000,
      "by": "Sam", "mine": true }
  ],
  "playback": {
    "entryId": "entry_x", "playing": true, "positionMs": 12345,
    "anchoredAt": "2026-12-10T18:00:00Z", "serverTime": "2026-12-10T18:00:12Z"
  },
  "guestAudio": { "enabled": false, "mode": "host", "message": "Playing on the host's speaker." }
}
```

- `members` is the same current list members see (names and the Guest tag, in join
  order), the caller included. A member with a profile name appears under it; a
  member without one appears as `Listener` (never the Jellyfin name). IDs are
  opaque room member IDs, never Jellyfin identifiers. The host is the entry with
  `host:true`; when its `online` is false the UI says the host is away. The room
  keeps its state and advances itself (see [Server-side
  auto-advance](#party-rooms-development-contract)); a late joiner projects
  the same anchor and starts in step.
- `entries` are the queue in order, as display strings captured from the adding
  member's view when the song was added. `artist` is `null` when unknown.
  `by` is the adder's display name (the same name the People list
  shows) and `mine` is true only for the caller's own songs, so a guest can
  remove them again after a reload. They carry **no** track, album, artist or
  genre IDs, no art, no member ID, no favorite or play state. A track that later becomes invisible keeps its captured
  strings until removed.
- `permissions` mirrors the room settings: `add` is `settings.membersCanAdd` and
  `controlPlayback` is `settings.membersCanControl`; a guest with
  `controlPlayback:false` gets `403 forbidden` on guest playback writes,
  including `ended`, before any entry/visibility/audio work.
- `playback` is the same anchor as the member snapshot. `guestAudio.enabled`
  mirrors the host's opt-in. While it is `false`, `mode` is `"host"`, the
  message is the speaker line above and the guest page has no audio element.
  While it is `true`, `mode` is `"room"` and the page offers Listen on this
  phone (see [Guest phone listening](#guest-phone-listening)).
- The snapshot never contains the invite, a token, a Jellyfin user or server
  identifier, a library identifier, an identity, or the joined list.

### Guest phone listening

Music is a proxy: it is authenticated with Jellyfin, and in Party it does not
matter whether the client is public or private — the authentication is between
that client and this service. A guest therefore needs no Jellyfin account and
no separate service account. When (and only when) the host of a **public** room
turns `settings.guestAudio` on, a guest with a live room session may listen to
the room on their own device through these routes:

| Route | Request and result |
| --- | --- |
| `GET /party/rooms/{roomId}/guest/entries/{entryId}/audio?formats=…&positionMs=…` | Negotiates the guest's playback path for an entry. Same JSON as the member route (`{entryId, mode, contentType, basePositionMs, durationMs, streamUrl}`) with `streamUrl` on the guest stream route. `formats`/`positionMs` mean exactly what they mean for members; omitted formats are the legacy MP3/AAC, present (even empty) is explicit. `415 unsupported_media` for this guest's formats only. |
| `GET\|HEAD /party/rooms/{roomId}/guest/entries/{entryId}/stream?formats=…&positionMs=…` | The audio bytes. **Direct:** the original with the normal 200/206/416 range contract. **Progressive:** Jellyfin's MP3 conversion from the offset. Both carry `X-Party-Playback-Mode` and `X-Party-Base-Position-Ms`; `HEAD` never starts an encode. |

Rules, all server-enforced:

- **Authorisation is the guest room cookie alone** (a safe `GET`/`HEAD` needs
  no CSRF token; the cookie is `SameSite=Lax`, there is no CORS, and every
  response is `Cache-Control: private, no-store`). The identity cookie and the
  member cookie authorise nothing here.
- **Only the current and next entries are streamable**, named by their opaque
  room entry ID — the same ID the guest snapshot already carries. No other
  entry, and never a track ID: anything else (unknown, past, queued later, a
  track/album/artist ID) is the one generic `404 not_found`. While the opt-in
  is off, every guest audio request by a valid guest is `409 in_person_only`,
  whatever entry it names, exactly as before this feature.
- **The bytes come from the host's upstream session** (the room host seat's
  Jellyfin session, resolved server-side), under the same rendition policy as
  members: direct when the guest browser's declared formats include the
  original and a range probe proves it seekable, otherwise Jellyfin's MP3
  conversion at the requested offset. No personal playback session, report or
  history entry is created for a guest. A track the host cannot see is a
  `404`; a host session that has expired fails cleanly (`503 unavailable` or
  the generic `404`), never with upstream text.
- **Caps.** Per guest: 2 admitted streams and 20 negotiations a minute.
  Per room: 12 admitted guest streams. Process-wide: 32 admitted guest
  streams, apart from member room audio. Over a cap is `503 unavailable`
  (admission) or `429 rate_limited` with `Retry-After` (negotiations).
  Progressive streams start one Jellyfin encode each; the caps are the
  bandwidth fairness bound.
- **Revocation is immediate.** The stream closes (and later requests fail) on
  guest kick/ban, guest leave, idle/absolute session expiry, room end, the
  host switching the room private, the host turning `guestAudio` off, and the
  entry ceasing to be current or next. A guest whose session has ended gets
  the usual guest `401` answers; a still-seated guest asking for a stale
  entry gets `404`.
- **No upstream identifier reaches a guest.** No Jellyfin URL, token, user,
  library, track, album or artist ID appears in a guest audio response, header
  or log — entry IDs only. Direct guest streams forward no `ETag` (and ignore
  `If-Range`), so even a validator cannot carry an upstream identity back.
  Logs name rooms and seats by opaque room/guest IDs only, as elsewhere.
- **The client aligns once.** The guest page resolves the current entry at
  the room's projected position when the guest taps Listen (and again on a
  track change, loading the next entry it pre-resolved), then plays without
  mid-stream sync corrections. The host's switch defaults **on** on every
  public period (`makePublic` sets it; `makePrivate` clears it with the
  link), and only the host's settings write (`{revision, guestAudio}`)
  turns it off — or back on.

**Guest events.** `GET …/guest/events` (`GET` only; `HEAD` and other methods are
`405 method_not_allowed`) sends `event: revision` with a JSON integer, then
`: keepalive` every 15 s. Every wake-up revalidates the session and the room. The
stream closes when the guest is removed, leaves, idles out, the room becomes
private, the room ends or expires, or the server stops.

When a guest session ends for one of those server-side reasons, the stream's
last frame is an `end` event holding only the reason, sent before the stream
closes:

```
event: end
data: {"reason":"private"}
```

| `reason` | Cause |
| --- | --- |
| `"private"` | The host made the room private. |
| `"ended"` | The room ended or expired (including the session reaching the room's expiry). |
| `"idle"` | The guest session idled out (10 minutes). |
| `"removed"` | The host removed this guest. |
| `"restart_or_unknown"` | The server is stopping. The room and this guest session persist, so the client reconnects after the restart and carries on. A stream that closes with no `end` frame at all (a lost server, a network drop) carries no reason; a client that did not leave, forget or replace its own session reads that case as restart-or-unknown. |

Member streams in the same room get **no** `end` event: closing a room or
removing a member still ends them silently, exactly as before. A guest that was
not connected learns the same reason from its next `401`, as
[Guest errors](#errors) describes. A voluntary leave, forget or replacement by
the guest's own browser ends its stream without an `end` frame and records no
reason.

A guest holds at most 2
streams; 32 guest streams in total; beyond that `503 unavailable`. Guest streams
are counted apart from the 64 member streams. Connects are limited to 12/min per
guest session and 60/min per source (the source is charged only for a connect
the session limit allowed); over a limit the response is `429 rate_limited` with
`Retry-After: 60`. A native `EventSource` does not retry after a non-200 answer,
so a client that gets `429` or `503` reopens the stream itself, after
`Retry-After`, with a backoff.

### Joined list and bans

The room keeps a record of everyone who joined, member or guest, for the life
of the room. Only the host reads it (the current member list is the
snapshot's `members`, seen by everyone).

`GET /party/rooms/{roomId}/joined` (host only; a non-host member is `403
forbidden`, a non-member `404`) returns:

```json
{
  "revision": 9,
  "joined": [
    {
      "id": "jn_8c2fQ0pZ",
      "kind": "member",
      "name": "Alex",
      "host": true,
      "present": true,
      "online": true,
      "memberId": "mem_h",
      "firstJoinedAt": "2026-12-10T18:00:00Z",
      "lastSeenAt": "2026-12-10T18:20:00Z",
      "removed": false
    },
    {
      "id": "jn_Tn5kA1uM",
      "kind": "guest",
      "name": "Sam",
      "host": false,
      "present": false,
      "online": false,
      "memberId": null,
      "firstJoinedAt": "2026-12-10T18:05:00Z",
      "lastSeenAt": "2026-12-10T18:12:00Z",
      "removed": true
    }
  ]
}
```

- `id` is an opaque per-room ID, stable while the room lives. It is not a Jellyfin
  ID, an identity or a cookie hash.
- `present` is whether the person has a seat now; `online` whether that seat has an
  open event stream (or admitted audio stream); `memberId` is the current seat,
  else `null`. `lastSeenAt` is the time of the last connect, disconnect, leave or
  removal; for an online person it is the server time.
- `removed` marks a person the host removed and barred. A removed **member** is
  barred by Jellyfin account, so a fresh login does not help; a removed **guest**
  is barred by identity and by room cookie, so a fresh room cookie does not help.
- The list is ordered by `firstJoinedAt`. It keeps at most **64** people; the
  oldest person who is neither seated nor barred is dropped first, then the
  oldest barred one (a barred person recently removed always holds).
- `DELETE …/joined/{joinedId}/ban` lifts a ban: the person may rejoin with a valid
  link or invite. Lifting clears **every** key the ban was held under — for a
  guest, the identity key, the recorded room-cookie hashes and their
  guest-end ring entries (see [Errors](#errors)) — so the same browser, with
  the same identity and room cookies and nothing cleared by hand, rejoins at
  once, and its stale room cookie then reads exactly like one the server
  never issued. The name a banned record still carries is no reservation: it
  never blocks the person's own rejoin. Lifting needs no `revision`.
- A guest who has chosen **Forget me** keeps their record in this list (with the
  name they used) until the room ends: it is the host's history of the room.

### Presence and revision

Whether a guest is online is visible state (`members[].online`), but it is **not
room content**. A guest opening its first event stream or closing its last one
does **not** change `revision`. Presence never makes a revision-checked host edit
`409`, and it never makes a client refetch because a revision moved.

Instead the server sends a separate SSE event to every open stream in the room,
guest and member alike:

```
event: presence
data: 42
```

`data` is a monotonic integer counter of presence changes. The event is
**coalesced**: the first change after a quiet period is sent at once, further
changes within 2 s are folded into one trailing event, and the last change is
always announced. A guest that reconnects 30 times produces at most two events.
`presence` means "online flags may have changed"; room content did not. A client
that wants fresh `online` dots refetches its snapshot at most every few seconds
after one (or ignores the event and shows the flags it last fetched); one that
does not listen for `presence` stays correct, with online flags refreshed by the
next revision change or snapshot fetch. A `presence` event is never a signal to
treat the room as changed, and no client should refetch more than once per
event. Membership changes (a person joining, leaving or being removed) are room
content and **do** move `revision`. A **member's** presence still moves
`revision`, as before. The `presence` event is sent for guest presence.

### Errors

| Status | Code | When |
| --- | --- | --- |
| 400 | `invalid_request`, `invalid_name` (`field:"name"`), `guest_ack_required` | Bad JSON, missing `invite`, name rules, an unknown `visibility`, a removed field, a public room without the acknowledgement |
| 401 | `guest_session_expired` | No cookie, unknown, expired, idle, left, the room became private, or room ended. A live guest session survives a server restart, so a restart alone is not an answer here. When the presented cookie is one this server issued and its session ended for a known cause, the body also carries `error.reason`: `"private"`, `"ended"`, `"idle"` or `"restart_or_unknown"` (removed below). A missing, malformed or never-issued cookie, a cookie whose session was left or replaced by its own browser, and any cookie after the ring entry expires get the same body with **no** `reason`. The response clears the room cookie. |
| 401 | `guest_removed` | The host removed this browser's session while the room is live; `error.reason` is `"removed"`. The cookie is kept, so the removal sticks; it is cleared when the room ends. If the ban itself has been evicted (see the bounded joined list) while the ring entry remains, the code falls back to `guest_session_expired` with `"reason":"removed"` and the cookie is cleared. |
| 403 | `forbidden` | `Origin` is not exactly the deployment origin, the CSRF token is missing or wrong, `membersCanAdd` is off for a queue add, `membersCanControl` is off for a playback write or non-host replace batch, `source` is supplied by a non-host, or a guest/member tries to remove an entry that is not theirs (or, for a guest, the current entry) |
| 404 | `not_found` | Unknown, ended or private room; no live link, expired or wrong invite; barred identity or browser; session belongs to another room; unknown, expired or foreign guest search token; a track the host (guest routes) or caller (member routes) cannot see. One body for all. |
| 405 | `method_not_allowed` | Any method but `GET` on `…/guest/events` (`Allow: GET`) |
| 409 | `room_full` | 8 members or the guest cap reached (valid invite only) |
| 409 | `name_taken` | Another guest currently in this room uses that name (valid invite only), or a rename collides |
| 409 | `in_person_only` | Any guest audio request while the host's phone-listening switch is off |
| 409 | `already_queued` | Single queue add (member field `trackId`, guest field `token`) of a song already current or waiting; batches, seeds, reorders and playback writes preserve duplicates |
| 409 | `conflict` | Visibility or link state does not allow the change (already public, already private, rotate on a private room, no ban to lift); a stale room `revision` on any queue/playback write; a stale `ended` hint naming a song that is no longer current |
| 413 | `body_too_large` | Over 16 KiB |
| 429 | `rate_limited` | See limits; includes `Retry-After`. On `join`, also for a source over its failure budget; on `events`, for too many connects |
| 503 | `unavailable` | Global guest-session cap, the 8-public-room cap, or the server is stopping |

**Why a session ended.** The server keeps a tiny in-memory ring of ended guest
sessions — at most 128 entries, each keyed only by the SHA-256 of the room ID
and of the cookie token, each expiring 10 minutes after the session ended (the
host removes the oldest entry first when full). It is what lets a guest that
polls after its seat is gone still read `"reason":"private"` or `"ended"`
instead of guessing. It is checked only for the exact cookie presented, so it
reveals nothing to a caller without a valid guest session cookie: an unknown
cookie on an ended or private room gets the generic `401` body with no
`reason`, the same body a missing cookie gets. The ring holds no room ID, token, seat ID or
name in usable form, and neither channel ever carries one: the `end` frame's
data is exactly `{"reason":"…"}` and the `401` body adds only `reason` to the
usual fields. Lifting a guest's ban deletes that person's ring entries for
their recorded room cookies, so a browser let back in is not told `"removed"`
again by its stale cookie on the next landing; a ban that was instead evicted
from the bounded joined list keeps the fallback above.

The ring itself is in-memory only and empties on a restart. On a graceful stop,
live guest streams receive `event: end` with `"restart_or_unknown"` and requests
served by that stopping instance carry the same reason; live guest sessions are
persisted, so after the restart the same cookie reconnects normally (an expired
or idle session dropped at restore is indistinguishable from a never-issued one
and gets the generic `401` with no `reason`). Clients should read a guest stream
that closed with no `end` frame (and no voluntary leave of their own) as
restart-or-unknown — and simply reconnect.

### Caps and rate limits

All limits are fixed by the server.

| Resource | Limit |
| --- | --- |
| Guests per room | 6; members including guests: 8 |
| Public rooms live | 8 |
| Guest sessions, process-wide | 64 |
| Guest end-reason ring | 128 entries (room+token hashes only), 10 min TTL |
| Guest event streams | 2 per guest, 32 in total |
| Public link | 15–240 minutes, default 120, never beyond the room |
| Guest session | idle 10 min, absolute = room expiry (≤ 4 h) |
| `join`, failed attempts | per source 10/min; per source + room 6/min; process-wide 300/min (gates failing requests only). A source over its budget is refused for the window, even with the real link. |
| `join`, valid invite | per source 20/min and 60/h (new seats, `room_full`, `name_taken`); a browser that already holds a seat re-joins free of this |
| `events` connects | per guest session 12/min; per source 60/min |
| `session` + snapshot + a repeat `join` by a seated browser | 60/min per guest session |
| Guest search (`…/guest/search`) | 30/min per guest session; 120/min per room; at most 20 results; 200 live tokens per room (expire with the room) |
| Guest queue/playback writes (`…/guest/queue`, `…/guest/playback`) | 60/min per guest session (shared bucket, apart from reads) |
| Guest audio negotiations (`…/guest/entries/{id}/audio`) | 20/min per guest session |
| Guest audio streams (admitted) | 2 per guest, 12 per room, 32 process-wide (apart from member room audio) |
| Joined list | 64 people per room; bans are the last to be dropped |
| Remembered identities | 5000 rows, 180 days idle; new ones 5/h per source and 200/h in total |
| `GET /party/guest/identity` | 30/min per source |
| `PUT`/`DELETE /party/guest/identity` | 20/min per source |
| Rate-limit state | 4096 buckets in total; the soonest-to-expire are evicted first |

The client address is the TCP peer, or the `X-Forwarded-For` address only when
the peer is a configured trusted proxy. IPv6 addresses are reduced to their `/64`
for every per-client limit (sign-in and Quick Connect included). Behind a
TLS-terminating proxy without `MUSIC_TRUSTED_PROXIES` every client would share one
set of limits; with an `https` `MUSIC_PUBLIC_ORIGIN` and an empty list the server
**logs a warning at startup** (it still starts).

### Headers and privacy

Every response carries `Cache-Control: private, no-store`,
`Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff` and
`Cross-Origin-Resource-Policy: same-origin`. There is no CORS. The invite, room
cookie and identity cookie are never in a URL path or query, never logged, and
never stored in plaintext on the server; the page keeps the fragment in memory
and removes it from the address bar. Logs name rooms and seats by opaque ID and
never carry a name, invite, token, cookie or body; a client address appears only
as a keyed hash. Guests can never reach `/library`, `/search`, `/tracks`,
`/albums`, `/artists`, `/genres`, `/art`, `/playlists`, `/playback`,
`/recommendations`, `/history`, `/downloads`, `/preferences`, or any member Party
route: those routes accept only `__Host-music_session`.

## Devices (Play on)

> **Contract changelog.** v1 (2026-12-11): initial Devices contract — device
> registry, presence, account playback state, remote commands with acks,
> claim/take-over, transfer with proof-before-fence, server queue authority.
> v1.1 (2026-12-11): device naming — the client derives a coarse base label;
> the server stores `name`/`baseName`/`nameCustom` with a stable duplicate
> ordinal (`<baseName> (2)`, …); `kind` is `phone|tablet|computer`.
> v1.2 (2026-12-11): `set_volume` payload documented as `{value}` (the form
> all implementations dispatch; the v1 `{value0to100}` was a doc error).
> v1.3 (2026-12-11): rename removed. Names are purely client-derived
> (`<Browser> on <Platform>`, installed apps `Music on <Platform>`) plus a
> stable server ordinal; `PUT /devices/{deviceId}` no longer exists (405),
> and `nameCustom`/`baseName` are no longer exposed in DTOs. A row renamed
> by an older build reverts to its derived name on re-registration. A new
> registration forgets an away duplicate of the same label+kind unseen for
> at least 24h (ghost collapse).
> v1.4 (2026-12-11): the transfer proof deadline is adaptive — a target that
> shows liveness while still loading (heartbeat, or a non-audible state
> report naming the transfer) extends it by one 10 s window at a time,
> capped by the 30 s transfer window (`expiresAt`, unchanged). The payload's
> `proofDeadline` is the initial deadline; the extension is server-internal
> and needs no client change. Clients additionally retry failed state
> reports (transport/5xx/timeout only) and reconcile a persistent
> server/local split from the active player; both are client behaviour
> against this unchanged contract, described in `docs/ARCHITECTURE.md`.
> v1.5 (2026-12-12): a device can never forget itself — `DELETE
> /devices/{deviceId}` refuses with `403 forbidden` when the caller's own
> session holds a live client on the target row (another session of the
> same account may still forget it). Clients treat a heartbeat/state
> `404` (or a full snapshot whose `you` is null while the tab holds a
> registered client) as "the server lost this client record" and
> re-register with the same `browserKey`, which reuses the same row and
> device id; registration failures retry with bounded backoff except a
> register-route 404/405, which means an older server without Devices.
> Any later change to this section adds a line here first.

One account has **one active player**; every other signed-in device is a
controller. The server is the authority for the queue, the current entry,
the play/pause anchor, and shuffle/repeat/autoplay. A device is a browser
profile (its stable `music.deviceId`); a *client* is one tab/PWA instance of
that device. Only the active client owns an audible stream, a Jellyfin play
session and history events. Opening the app never takes over; explicitly
playing different content on a second device claims a new epoch and fences
the old player. Tapping a track on a controller takes over **on that
controller**; “Play next / Add to queue” targeting the active device is a
queue command (below). Guests are never devices: every route here needs the
member session cookie only, never a guest cookie. A device inside a Party
room reports `mode:"party"` and is inert for personal playback (I8).

Auth is exactly like every other authenticated route: session cookie, exact
`Origin` and `X-CSRF-Token` on every mutation (the token comes only from
`GET /auth/state`), 16 KiB body cap, canonical error envelope, no CORS. An
unknown or other-account device id is always `404 not_found`. No new
environment variables.

### Routes

| Route | Request and result |
| --- | --- |
| `POST /devices/register` | Mutation. `{browserKey, name, kind, standalone, clientId?, mode?, capabilities?}` upserts the device row for this account and registers this client. Returns `200 {deviceId, clientId, name, kind, epoch, revision, serverTime}`. `browserKey` is the existing `music.deviceId` (required, 8–128 chars of `[A-Za-z0-9._-]`); only its SHA-256 is stored. `name` is the client-derived base label (see [Naming](#device-naming)); `kind` is `phone\|tablet\|computer` (validated; omitted stores `unknown`); `standalone` says whether the client runs as an installed PWA. `clientId` is the tab's `sessionStorage` id if it has one, else the server mints one. `mode` is `controller\|party` (default `controller`). `capabilities` is `{supportsVolume?: boolean, readyForAudio?: boolean}`. |
| `POST /devices/me/heartbeat` | Mutation. `{clientId, name?, kind?, standalone?, mode?, audiblePlaying?, capabilities?, epoch?, revision?}` refreshes this client's liveness (and its client-derived label, under the naming rules). Returns `200 {serverTime, epoch, revision, fenced}`; `fenced:true` means this client claimed a player epoch that is no longer current (it must silence personal audio). An unknown client is `404` — the server has lost this tab's client record (session rotation, prune, restart); clients answer a heartbeat/state `404` by re-registering (v1.5). |
| `POST /devices/me/unregister` | Mutation. `{clientId}` drops the client (presence only; the device row stays). `204`. Unknown client is also `204`. |
| `GET /devices` | Session. The snapshot (below). Optional `?clientId=` sets `you`. |
| `GET /devices/me/events?clientId=…` | Session, `GET` only (SSE). Sends `snapshot` first, then `revision`, `command`, `command_result`, `presence` and `position` events; `: keepalive` every 15 s. |
| `POST /devices/me/claim` | Mutation. `{clientId, mode:"adopt"\|"replace", playing?, positionMs?, queue?, currentEntryId?, shuffle?, repeat?, autoplayContinuation?, context?, baseEpoch?}` becomes the active player and returns `200` snapshot fields `{epoch, revision, serverTime, playback, activeDeviceId, activeClientId}`. See [Claim](#claim-and-take-over). |
| `POST /devices/me/state` | Mutation, active player client only. A state report (below); returns `200 {revision, epoch, serverTime, historySegmentId}`. |
| `POST /devices/me/command-result` | Mutation, target client only. `{clientId, commandId, status, epoch, revisionApplied?, audible?, volume0to100?, reason?}` settles a command without a full state report (volume, blocked, failed, unsupported). Returns `200 {commandId, status, revision, epoch}`. |
| `POST /devices/commands` | Mutation. Dispatches one command (below). `202 {commandId, status:"pending", epoch, revision, expiresAt, replayed:false}`. |
| `GET /devices/commands/{commandId}` | Session. `200 {commandId, kind, targetDeviceId, status, epoch, revision, baseEpoch, baseRevision, pendingEpoch, expiresAt, settledAt, reason}` (`pendingEpoch`/`settledAt`/`reason` nullable; `pendingEpoch` is set only while a transfer is pending). Unknown or another account's id is `404`. |
| `POST /devices/commands/{commandId}/cancel` | Mutation. Cancels a pending transfer (the only cancellable kind). Returns the command object; anything else is `409 conflict`. |
| `POST /devices/transfer` | Mutation. `{commandId, targetDeviceId, baseEpoch, baseRevision, play?}`; `202 {commandId, transferId, status:"pending", epoch, pendingEpoch, expiresAt}`. `transferId` equals `commandId`. |
| `PUT /devices/{deviceId}` | Removed in v1.3 — there is no rename route. `PUT` on a device id is `405`. Device names are purely derived (see [Naming](#device-naming)); `DELETE` (Forget) remains. |
| `DELETE /devices/{deviceId}` | Mutation. Forgets the device: row deleted, its clients/streams closed; if it was active, playback falls to idle with the queue retained (`playing:false`, position clamped, epoch and revision bump). `204`. A device can never forget itself: when the caller's own session holds a live client on the target row the answer is `403 forbidden` and the row survives (v1.5); another session of the same account may still forget it. |

### Snapshot and DTOs

```json
{
  "revision": 231, "epoch": 14, "serverTime": "2026-12-11T18:04:22Z",
  "you": { "deviceId": "dev_A1", "clientId": "cli_9f" },
  "activeDeviceId": "dev_B2", "activeClientId": "cli_77",
  "pendingTransfer": null,
  "devices": [
    { "id": "dev_A1", "name": "This iPhone",
      "kind": "phone", "standalone": true, "thisDevice": true,
      "online": true, "away": false, "lastSeenAt": "2026-12-11T18:04:20Z",
      "isActivePlayer": false, "mode": "controller", "clients": 1,
      "capabilities": { "supportsVolume": false, "readyForAudio": true },
      "volume0to100": null, "volumeUpdatedAt": null }
  ],
  "playback": {
    "entryId": "ent_7Kp2", "playing": true, "positionMs": 41200,
    "anchoredAt": "2026-12-11T18:04:20Z", "durationMs": 213000,
    "shuffle": true, "repeat": "off", "autoplayContinuation": true,
    "ended": false, "historySegmentId": "seg_3dK",
    "queue": [ { "entryId": "ent_7Kp2", "trackId": "trk-118", "title": "…",
                 "subtitle": "…", "durationMs": 213000, "source": "album" } ],
    "context": { "kind": "album", "id": "alb-3", "title": "…", "href": "/album/alb-3" }
  }
}
```

- `you` is `null` on a bare `GET /devices`. `pendingTransfer` is `null` or
  `{commandId, targetDeviceId, pendingEpoch, expiresAt, blocked}`.
- A device row: `name` is the effective display name — the last
  client-derived label plus its stable ordinal, e.g. `Safari on iPhone`
  or `Chrome on Mac (2)`. There is no custom-name state and no
  `baseName`/`nameCustom` on the wire (v1.3). `kind` is the stored
  picker kind, `standalone` the last reported installed-PWA flag.
  `thisDevice` is true only for the caller's device. `online`
  means a client heartbeat is fresh (≤45 s, or ≤90 s while that client
  reports audible playback). Devices seen within 7 days but not online are
  listed with `away:true`; older rows are swept and omitted. `mode` is
  `party` when any online client reports party mode, else `player` for the
  active device, else `controller`. `capabilities.supportsVolume` is
  `true`, `false`, or `null` (never reported). Volume is per-device, never
  account state. `lastSeenAt` is the server time of the freshest client
  proof (or the persisted last-seen).
- `playback` is `null` until something has ever claimed, and afterwards
  always present (an idle account keeps its queue). `positionMs` is true at
  `anchoredAt`; extrapolate only while `playing`, clamped to `durationMs`.
  `entryId` is `null` when nothing is loaded. `queue` entries are thin:
  `entryId` (stable for the entry's life, server-minted when absent),
  `trackId` (an app `trk-…` id), display `title`/`subtitle`, `durationMs`,
  and `source`. `context` is the sanitized play context or `null`.
  `historySegmentId` names the current continuous listen (below).

### Device naming

Browsers cannot read a real device name, so the **client derives a coarse
label** by feature detection (browser family x platform form factor) and
sends it as `name` on register and heartbeat, with `kind`
(`phone|tablet|computer`) and `standalone`. The server **never receives or
stores a User-Agent string** or any other fingerprint: `name` is validated
(1-40 trimmed chars, letters/digits/space/hyphen/parentheses only, no
control/format characters - a long UA-like string fails with `400
invalid_name`, `field:"name"`), and `kind` outside the enum is `400
invalid_request` with `field:"kind"`.

The label contract (client `devices/identity.ts`, proven by a corpus of
real UA strings in `frontend/tests/devices-identity.unit.ts`):

- Tab/window: `<Browser> on <Platform>` - e.g. `Chrome on Mac`,
  `Safari on iPhone`, `Firefox on Linux`, `Samsung Internet on Android
  phone`. Chrome/Edge/Opera/Brave/Vivaldi/Arc/Samsung Internet/Firefox/
  Safari and the iOS variants (CriOS/FxiOS/EdgiOS/OPiOS) are distinguished
  by family tokens and, on Chromium, the UA Client Hints brand list with
  GREASE decoy brands skipped. Brave additionally uses its
  `navigator.brave.isBrave()` probe (bounded timeout, awaited before first
  registration). Arc and modern Vivaldi deliberately send Chrome-identical
  brands and are indistinguishable from Chrome - they correctly read
  `Chrome on ...`.
- Installed PWA: `Music on <Platform>` (standalone), whatever the browser.
- Platform word: Mac, Windows, Linux, ChromeOS, iPhone, iPad (including
  iPadOS desktop-class UAs that report Macintosh with touch points),
  iPod touch, `Android phone`/`Android tablet`, or an Android model name
  when the client hints provide one. `kind` follows the form factor.
- A browser update must never rename a device: versions are never read,
  only family/form-factor tokens, so the label is stable across releases.

There is **no rename**: names are not editable by the user, in Settings or
anywhere else (the `PUT` route was removed in v1.3). Detection is the
naming; if it is wrong, the fix is in the detector, proven by the corpus.

Server rules:

- Stored per device row: `baseName` (last client-derived label, internal
  only), `name` (effective display name), and a stable `nameOrdinal`.
- First registration: if the account already has another device row with
  the same `baseName`, the new row gets the lowest unused ordinal for that
  base and displays `<baseName> (2)`, `(3)`, ... (ordinal 1 displays the
  bare base). The ordinal is assigned once and kept afterwards, even if an
  earlier device is removed; a later new registration reuses the lowest
  unused ordinal. Concurrent registrations are serialised, so ordinals
  stay unique (proven by a `-race` test).
- Later registrations/heartbeats of the **same** device always re-derive
  `name` from the latest label: drift (Brave probe landing, Android model
  arriving, installing the PWA sharing storage: `Chrome on Mac` to
  `Music on Mac`) updates the same row in place - never a duplicate row.
  A row renamed by a pre-v1.3 build reverts to its derived name here.
- Ghost collapse: a **new** registration forgets away rows with the same
  label+kind unseen for at least 24 hours (cleared storage / a fresh
  profile recreating the same device), never the active player and never
  an online row. Recently seen duplicates (two live Chrome profiles) are
  untouched and keep their ordinals.
- Names render in `<bdi>`/`dir="auto"` like Party names. Two tabs of one
  profile are one device with two clients; two profiles of one browser are
  two devices sharing a label (ordinals); different browsers on the same
  machine are different devices (`Chrome on Mac`, `Safari on Mac`, ...).

### Presence

Registration and every heartbeat prove liveness; an open SSE stream alone
does not. A client that has not heartbeated within the window above counts
as gone even if its socket lingers. The persisted `lastSeenAt` is touched
at most every 5 minutes per device; the in-memory value drives `online`.
At most **16** device rows per account (registering a 17th evicts the
oldest-unseen row that is neither active nor this one; if none is evictable,
`409 conflict`), **4** live clients per device, **8** event streams per
account and **64** process-wide (counted apart from Party streams).
Re-registering a known `browserKey` for the same account reuses the row (and
re-derives its name); the same browser under another account is a separate row.

### Epoch, revision and ordering

`revision` is monotonic per account and bumps on every accepted state
change. `epoch` bumps only when the active player changes (claim, completed
transfer, forget of the active device). Clients apply a snapshot only if
its `revision` is greater than the last applied (equal is a dup, lower is
stale). Every command carries `baseEpoch` (strict), `baseRevision`, and an
expiry; queue edits additionally require `baseRevision` to equal the current
revision (`409 conflict` otherwise — refetch the snapshot). Transport
commands check `baseRevision` loosely: an absolute intent (`play`, `pause`,
`seek`) issued against an older revision in the same epoch still applies to
the current entry. A `commandId` is applied at most once per account: a
replay returns `200 {commandId, status:<logged>, replayed:true, …}` without
re-dispatching, whatever the logged outcome. Pending commands expire and are
never executed late; a late ack settles nothing.

### Claim and take-over

`POST /devices/me/claim` is synchronous and always happens **before** the
claiming client starts audible playback. It requires a registered, online,
non-party client; a party-mode client gets `409 device_in_party`.

- `mode:"adopt"` (the default): keep the server queue/current entry; anchor
  at the projected position (or `positionMs` if given, clamped), set
  `playing` from the body (default: unchanged). This is “press Play here” on
  the same music, and the first claim after a forget.
- `mode:"replace"`: replace queue/current/flags from the body (missing
  fields keep the account values; a supplied queue seeds shuffle/repeat/
  autoplay from the claiming device). Entries without `entryId` get one
  minted; entries are validated (visible track, ≤500 entries, ≤64 KiB
  stored) — a hidden track is `404`, a malformed entry `400`.
- Either mode: `epoch` bumps, the previous player (another device, or a
  sibling client of the same device) is fenced with reason `taken_over`
  (or `replaced_client` for a sibling), and a new `historySegmentId` is
  minted only when the mode is `replace` with a different entry, or the
  claim starts audible playback of a different entry than the segment's.
  Opening the app, restoring a paused queue, and registering/heartbeating
  never call claim and never take over.

### State reports

`POST /devices/me/state` is accepted only from the active device **and**
client, with `epoch` equal to the current epoch (else `409 stale_epoch`);
any other caller is `403 forbidden` (filters you out) or `404` for an
unknown client. All fields after the identity are optional pointers — only
the ones present change:

```json
{ "clientId": "cli_77", "deviceId": "dev_B2", "epoch": 14,
  "origin": "local", "appliedCommandId": "cmd_x", "revisionApplied": 231,
  "audible": true, "blocked": false, "newHistorySegment": false,
  "entryId": "ent_7Kp2", "playing": true, "positionMs": 41200,
  "shuffle": true, "repeat": "off", "autoplayContinuation": true,
  "ended": false, "context": { "kind": "album", "id": "alb-3", "title": "…", "href": "/album/alb-3" },
  "queue": [ { "entryId": "…", "trackId": "trk-…", "title": "…", "subtitle": "…", "durationMs": 1, "source": "album" } ],
  "correction": false }
```

- `origin` is `local`, `remote` or `auto`. `appliedCommandId` names the
  pending command this report settles; `revisionApplied` is the revision
  the player applied (for server-applied queue/flag commands, a report with
  `revisionApplied` ≥ the command's revision settles it).
- A report with `correction:true` (pure drift) re-anchors position without
  bumping `revision`; the server broadcasts a `position` event instead.
- **Account events.** A change made on one device is announced to every other
  open device stream of the same account as `event: account` with
  `data: {"kind": …}`. Kinds: `favorite-track` (`trackId`, `favorite`),
  `favorite-album` (`albumId`, `favorite`), `playlists`, `profile`,
  `appearance`, `library`. They are sent only after a successful (2xx) change,
  never to another account, and carry `origin` (the `clientId` named in the
  request's `X-Music-Client` header) so the tab that made the change can skip
  its own echo. The payload is a hint: the client patches the likes it was
  told about and re-reads the rest quietly (no loading state).
- **The playback record is the raw anchor.** `playback.positionMs` is the
  position **at `anchoredAt`** (never pre-advanced) and `playback.serverTime`
  is the server clock when the record was built. A controller projects
  `positionMs + (serverTime − anchoredAt) + (its own time since receipt)`
  while `playing`, clamped to `durationMs`, and re-anchors on every `position`
  event. A record without `serverTime`, or one that pre-advances the position,
  makes controllers show a wrong clock (it once rendered as 0:00).
- Queue order is server authority: a report's `queue` is honoured only when
  the server queue is empty (a legacy/mirror client seeding) or no field
  conflicts — otherwise the server queue wins and the player adopts it from
  the next snapshot. Natural advance (entry change + `playing`) and
  `newHistorySegment:true` mint a fresh `historySegmentId`; a transfer keeps
  the segment (below).
- `blocked:true` means the browser refused audible start (autoplay policy):
  the client stays the epoch holder, paused at the reported position, and
  controllers show “Tap Play on …”. A blocked report that names a transfer
  command leaves the transfer pending (below).

### Commands

Dispatch (`POST /devices/commands`):

```json
{ "commandId": "cmd_9fK", "kind": "seek", "targetDeviceId": "dev_B2",
  "issuedByDeviceId": "dev_A1", "baseEpoch": 14, "baseRevision": 231,
  "payload": { "positionMs": 64000 } }
```

`commandId` is client-minted and unique per account. `targetDeviceId` may be
omitted for transport kinds (defaults to the active device).
`issuedByDeviceId` may be omitted (the caller's registered device is used).
Kinds and payloads (no `toggle` anywhere — absolute intents only):

| `kind` | Payload | Applied by |
| --- | --- | --- |
| `play` | `{}` | Player, confirmed by its state report |
| `pause` | `{}` | Player, confirmed by its state report |
| `next` / `previous` | `{}` | Player (it knows playability; its report sets the new current entry) |
| `seek` | `{positionMs}` | Player |
| `play_entry` | `{entryId}` | Player loads that queue entry |
| `set_volume` | `{value}` | Player element only; capability-gated (below) |
| `set_shuffle` | `{value}` | **Server** (flag + upcoming order), dispatched to the player |
| `set_repeat` | `{value:"off"\|"all"\|"one"}` | **Server** flag, dispatched |
| `set_autoplay` | `{value}` | **Server** flag, dispatched |
| `queue_add` | `{trackId, at:"end"\|"next"}` | **Server** (strict revision); track must be visible (`404`) |
| `queue_remove` | `{entryId}` | **Server** (strict revision); removing the current entry loads the next upcoming one (or none, paused) |
| `queue_move` | `{entryId, index}` | **Server** (strict revision) |
| `queue_clear_upcoming` | `{}` | **Server** (strict revision) |

Rules, checked in order under the account lock: replay of a seen
`commandId` returns the logged outcome; target must exist for this account
(`404`), be online (`409 device_away`), and not be party-mode
(`409 device_in_party`); `baseEpoch` must equal the current epoch (`409
stale_epoch`; claim/transfer create epochs instead); transport kinds must
target the active device (`409 device_not_active`); `set_volume` to a device
known not to support it is logged `unsupported` and answered `422
unsupported_on_device`. A pending seek/`set_volume` to the same target is
settled `superseded` when a newer one is dispatched. **Acks:** the player
must settle within **5 s** (`expiresAt` = issue + 5 s), by state report or
command-result; on expiry the status becomes `expired` and a
`command_result` event is broadcast. Rate limits: 60 commands/min/account,
20/min/device; over-limit is `429 rate_limited` with `Retry-After`.

Command statuses: `pending`, `applied`, `rejected`, `blocked`, `failed`,
`expired`, `unsupported`, `superseded`, `cancelled`. For server-applied kinds the
dispatch response's `revision` is already the new revision; the player still
owes an ack and adopts the server queue on any later snapshot.

### Transfer (proof before fence)

`POST /devices/transfer` mints `pendingEpoch = epoch + 1` and dispatches a
`transfer` command to the target with the projected anchor. The old player
keeps its epoch and keeps playing. The target must report proof within
**10 s** — a state report (or command-result with `audible:true`) naming the
command (or carrying `pendingEpoch`) — that it is audibly playing (or, for a
paused transfer, loaded paused). The deadline is adaptive: while the target
is still loading, its heartbeat or a non-audible state report naming the
transfer extends the proof deadline by 10 s, capped at the transfer's
`expiresAt` (issue + 30 s); a silent target still expires at the original
deadline. Only then does the server commit:
`epoch = pendingEpoch`, active device/client become the target's, the
segment is **kept**, and the old device is fenced (`kind:"fence"`,
`payload:{reason:"transfer", newEpoch, recordHistory:false}` — its stop is
the no-history stop, so the listen counts once). If the target reports
`blocked`, the transfer stays pending until `expiresAt` (issue + 30 s) for a
tap on the target; the controller may cancel
(`POST /devices/commands/{commandId}/cancel`), which fences the *target's*
pending load and leaves the old player untouched. If the target fails
(`failed` result, unplayable current entry, or the 10 s proof deadline), the
transfer settles `failed`/`expired`, the pending epoch is discarded, and the
old device keeps playing — a transfer never auto-skips the entry the user
chose. Transferring to the already-active device, an away device
(`409 device_away`), or a party device (`409 device_in_party`) is refused up
front. The target negotiates its own stream; renditions never travel.

### SSE events

All `data` payloads are JSON. `snapshot` data is the snapshot DTO (with
`you` set). `revision` data is the new revision integer. `command` data is
the full command envelope `{commandId, kind, targetDeviceId, epoch,
issuedByDeviceId, baseEpoch, baseRevision, expiresAt, payload}` (a `fence`
command's `epoch` is the new epoch; a `transfer` command's is the pending
epoch). `command_result` data is
`{commandId, kind, targetDeviceId, status, revision, epoch, reason}`.
`presence` data is a monotonic integer counter (online flags may have
changed; refetch or ignore). `position` data is
`{positionMs, anchoredAt, serverTime, epoch, revision}` from a correction
report. Every wakeup revalidates the local session; a revoked session
closes the stream. Connects are limited to 12/min per client.

### History ownership

The server mints `historySegmentId` when a continuous listen starts audibly
under an epoch. `POST /history/events` events **may** carry an optional
`historySegmentId` (validated like other ids when present); it is stored
with the event and echoed nowhere else. The primary single-count guarantee
is unchanged: events are idempotent by `eventId` per account. A transfer
keeps the segment and fences the old device with `recordHistory:false`, so a
continuous listen produces one `start` and the eventual `complete`/`skip`
from whichever device ends it. The active player vanishes ⇒ the state stays
(`active · away` is derived from presence, never by rewriting `playing`);
no auto-transfer happens — a controller tap (“Play on this device”, a
transfer, or a claim) moves it.

### Limits

| Resource | Limit |
| --- | --- |
| Device rows per account | 16 (7-day retention sweep) |
| Live clients per device | 4 |
| Event streams | 8 per account, 64 process-wide; 15 s keepalive, 3 s write deadline |
| Queue | 500 entries, 64 KiB stored JSON |
| Commands | 60/min/account, 20/min/device; ack 5 s (transfer proof 10 s, extended by target liveness to at most the blocked-transfer window 30 s) |
| Command log | pruned at 24 h / 1000 rows per account |
| Heartbeats | client-driven (30 s visible / 60 s audible); `lastSeenAt` persisted ≤1/5 min |

Logs are structured `connect.*` lines (register, claim, transfer, fence,
command settled, forget) with opaque `dev_…` ids, epoch/revision and result
only — never titles, positions, tokens, cookies or bodies.

## Session and account lifecycle

- Session cookie: `__Host-music_session`, `Secure`, `HttpOnly`,
  `SameSite=Lax`, `Path=/`, no `Domain`. The session token is 256 bits; SQLite
  stores only its SHA-256. Absolute TTL 30 days, idle TTL 7 days. Rotate on
  every login.
- Quick Connect pre-auth cookie: `__Host-music_qc`, same attributes, 10-minute
  lifetime, single flow.
- Party guests use two other cookies, `__Host-music_guest` (room session) and
  `__Host-music_guest_id` (remembered device); see
  [Public rooms and guests](#public-rooms-and-guests). Neither is a Music session
  and no route outside the guest routes accepts them. The room cookie alone
  authorises the guest audio routes; the identity cookie never does.
- `accountKey` is an opaque value for the current server + user pair. The
  client broadcasts it across tabs; a change means purge account-scoped UI and
  re-bootstrap.
- On login, logout, account switch, or `session_revoked`, every tab clears
  in-memory object URLs, app-owned artwork copies, catalog caches, the queue,
  and playback state for the old account. Downloaded audio remains namespaced
  and inaccessible until the same account signs in; Settings offers “Remove
  downloads”. No tab may keep playing the previous account's audio. This is
  the same purge rule in `docs/ARCHITECTURE.md` and `docs/FIXTURES.md`.
- Authenticated responses never include the Jellyfin access token.

## Authentication

### `GET /auth/state`

The only source of the CSRF token. Safe to call before login; never fails
because Jellyfin is down.

```json
{
  "authenticated": true,
  "csrfToken": "hJ7...",
  "accountKey": "acct_9f2c...",
  "expiresAt": "2027-01-07T10:00:00Z",
  "user": { "id": "usr1", "name": "Anurag" },
  "server": { "id": "srv1", "name": "Jellyfin", "version": "12.4.0" },
  "library": { "id": "lib-music", "name": "Music", "trackCount": 24, "albumCount": 6 },
  "quickConnectEnabled": true,
  "oidc": { "enabled": false, "providerName": "SSO" }
}
```

`oidc.enabled` tells the client to offer external sign-in; `providerName` is
the admin-configured button label (default `SSO`). Existing local password and
Quick Connect sign-in remain available whenever OIDC is enabled.

When unauthenticated: `authenticated:false`, `csrfToken:null`,
`accountKey:null`, `expiresAt:null`, `user:null`, `library:null`. `server` is
`null` if it cannot be reached; `quickConnectEnabled` is then `false`.
An optional `jellyfinWebUrl` exposes only the explicitly configured public
Jellyfin Web page. It lets a listener sign in on Jellyfin Web, including
through its configured SSO, and authorize Music's Quick Connect code.
An authenticated response can have `library:null` while the visible catalog
is building. Catalog reads then return `503 projection_building` with
`Retry-After`; the client can retry without signing in again.

### `POST /auth/password`

```json
{ "username": "anurag", "password": "…", "deviceId": "music-5f0c…" }
```

`deviceId` must match `^[A-Za-z0-9._-]{8,64}$` and be stable for the browser
profile; it only feeds the per-device rate limit. The server never sends it to
Jellyfin: each sign-in registers its own random Jellyfin device, so two sessions
of one account (two tabs, two profiles) never share an upstream token and
signing out of one cannot revoke the other. Success is `200 {"authenticated":true}` with
`Set-Cookie: __Host-music_session=…`. It does not return the CSRF token. The
client then calls `GET /auth/state` to bootstrap user, library, and CSRF.

Before creating the session, the server rechecks `/Users/Me` and the account
policy: not disabled, media playback enabled, and the selected library visible.
A failed policy check revokes the upstream token and returns the generic login
denial.

All credential and policy denials return the same `401 invalid_credentials`;
do not reveal whether the username exists, whether the account is disabled,
whether remote access is denied, or whether the device needs approval. Server
and rate-limit failures are separate: `429 rate_limited`, `502
server_unreachable`, `503 server_starting`, `504 server_timeout`.

### `POST /auth/quick-connect/start`

```json
{ "deviceId": "music-5f0c…" }
```

`201` and `Set-Cookie: __Host-music_qc=…`:

```json
{
  "flowId": "qc_8f2a…",
  "code": "482913",
  "expiresAt": "2026-12-08T10:10:00Z"
}
```

`flowId` is at least 128 bits of randomness. The `qc` cookie is a separate
256-bit browser secret, stored only as a hash and bound to the flow. The
Jellyfin Quick Connect secret stays server-side. Flows expire after 10 minutes,
are single-use, and are rate-limited per IP and device. `409
quick_connect_disabled` when the server disabled it. A completion retry after
the 10-minute lifetime, or after the resulting app session was deleted, returns
`410 expired` and clears the flow cookie. Completing on a browser that already
holds a different app session replaces it.

### `GET /auth/quick-connect/{flowId}`

Requires the matching `qc` cookie. Returns
`{ "state": "pending", "expiresAt": "…" }`; `state` is `pending`,
`authorized`, `expired`, or `disabled`. This polls Jellyfin server-side and
never changes the session cookie. A missing or mismatched cookie is `403
forbidden`; an unknown flow is `404 not_found`.

### `POST /auth/quick-connect/{flowId}/complete`

Requires the matching `qc` cookie and `state:"authorized"`. Completion is a
single transaction keyed by the flow and is idempotent: the flow row stores the
completed result, so a retry after a lost response returns `200
{"authenticated":true}` and does not mint a second Jellyfin token or app
session. If the session cookie was also lost, follow the recovery sequence
below.

Before creating the session, recheck `/Users/Me` and account policy. Exchanges
the held secret for a Jellyfin token, stores it encrypted, sets the session
cookie, deletes the `qc` cookie, and returns success. Failures: `403
forbidden` for a missing/mismatched cookie, `409 conflict` if not authorized,
`410 expired`, `404 not_found`. No response returns the CSRF token.

**Lost-response and concurrent completion.** After a transport error or timeout
on complete, the client MUST call `GET /auth/state` before retrying. If it is
authenticated, stop; do not retry. If it is unauthenticated, retry the
**original flow** complete once with the same `qc` cookie. Start a new flow only
on `403`, `404`, `409`, or `410`. Concurrent completions for one flow both return
`200`, but exactly one transaction creates the session and upstream token; the
flow row keeps the completed result and a short-lived encrypted session handle
so a retry can return the same result. No path creates a second app session for
the same flow.

### Single sign-on (OIDC)

Buzz can use one external OpenID Connect provider (for example Pocket ID) for
sign-in while Jellyfin remains the source of identity, tokens, catalog, and
audio. Password login, Quick Connect, and Jellyfin's own SSO path remain
available. There is no local OIDC user database.

OIDC uses Authorization Code + PKCE S256 with discovery and JWKS verification
(HTTPS required; HTTP only for loopback development), exact issuer, audience,
expiry, and nonce validation. A short-lived encrypted `__Host-music_oidc`
cookie (`Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/`, 10 minutes) carries
state, nonce, verifier, flow mode, and safe return path. The client secret and
the linked Jellyfin credential are encrypted at rest with the store key and
are never returned by any endpoint. Login and link flows are rate-limited.

- `GET /auth/oidc/start?redirect=/radio` starts an OIDC login. `redirect` is
  optional and must be a safe in-app path (default `/`). It redirects to the
  issuer, or to `/setup?oidc_error=oidc_unavailable` when OIDC is off.
- `GET /auth/oidc/callback` completes login: verifies the flow, exchanges the
  code, requires an allowed verified email or group claim, resolves the
  encrypted `(issuer, subject)` link to a Jellyfin account, then authorizes a
  fresh Jellyfin Quick Connect device using that link credential and the
  user's Jellyfin ID. The fresh token is stored in the new app session and
  `__Host-music_session` is set. Errors redirect to
  `/setup?oidc_error=<code>` (or `/settings?oidc_error=<code>` for linking).
  Login error codes: `oidc_unavailable`, `oidc_cancelled`, `oidc_state`,
  `oidc_failed`, `oidc_denied`, `oidc_not_linked`, `oidc_relink`,
  `oidc_quick_connect_disabled`. A linked Jellyfin credential that Jellyfin
  rejects is removed and reported as `oidc_relink`.
- `GET /auth/oidc/link` (session) returns
  `{"enabled":true,"providerName":"Pocket ID","linked":true,"email":"…","linkedAt":"…"}`;
  `linked:false` and empty email/time when no link matches the current issuer
  and Jellyfin account.
- `POST /auth/oidc/link/start` (session, CSRF, Origin) returns
  `{"url":"https://issuer/authorize?…"}` and sets the flow cookie. On callback,
  the flow must match the current browser session. Buzz creates a separate
  Jellyfin Quick Connect device authorized by the current session, exchanges
  it for a dedicated encrypted link credential, and stores `(issuer, subject)`
  against the Jellyfin account. A second subject for the same account replaces
  the link and revokes the old credential; a subject linked to another account
  returns `oidc_link_conflict`. Quick Connect must be enabled in Jellyfin;
  otherwise link start returns `409 quick_connect_disabled`. A successful link
  redirects to `/settings?oidc=linked#sign-in`; a conflicting subject redirects
  to `/settings?oidc_error=oidc_link_conflict#sign-in`.
- `DELETE /auth/oidc/link` (session, CSRF, Origin) removes all links for the
  current Jellyfin account across issuers, revokes their Jellyfin devices best
  effort, and returns `204`.
- `GET /auth/oidc/settings` (Jellyfin administrator session) returns the
  public configuration; `PUT /auth/oidc/settings` (administrator session, CSRF,
  Origin) updates it. The current Jellyfin account is rechecked through
  `/Users/Me` (`Policy.IsAdministrator`); non-admins get `403 forbidden`.

```json
{
  "enabled": true,
  "providerName": "Pocket ID",
  "issuerUrl": "https://auth.example.test",
  "clientId": "buzz",
  "clientSecretSet": true,
  "scopes": "openid profile email groups",
  "allowedEmails": ["owner@example.test"],
  "allowedGroups": ["infrastructure-admins"],
  "redirectUrl": "https://music.example.test/api/v1/auth/oidc/callback",
  "quickConnectEnabled": true
}
```

PUT accepts the same fields without `clientSecretSet`, `redirectUrl`, and
`quickConnectEnabled`, plus write-only `clientSecret` and `clearClientSecret`.
An omitted or empty `clientSecret` preserves the stored secret; `clearClientSecret`
removes it. Enabling requires issuer URL, client ID, at least one allowed email
or group, and `openid` in scopes; `groups` is required when group allowlists are
set. Saving an enabled configuration fetches and validates the issuer discovery
document. Email matching requires `email_verified:true`; group names match
case-insensitively. `redirectUrl` is derived from `MUSIC_PUBLIC_ORIGIN` and must
match the exact callback URL registered with the provider.

### `POST /auth/logout`

Requires session CSRF. Revokes the Jellyfin token, deletes the app session,
clears both cookies, and returns `204`. If upstream logout fails, still return
`204` and log a redacted warning. If the local session row cannot be deleted,
return `500 internal` and keep the cookies so the client can retry; the server
never reports success while the session remains valid. The client broadcasts the
logout to all tabs and purges account-scoped caches. The server deletes only
the session row and revokes the upstream token; listening history, feedback,
resume position, and recommendation state for that account remain stored until
an explicit clear/delete action.

## Appearance preferences

`GET /preferences/appearance` returns the signed-in account's appearance:
the palette pair plus the theme mode, for example
`{"day":"mono","night":"mono","mode":"system","modeSet":true}`. An account
that has never saved a choice has no stored row: Mono is the default in both
palette slots and `system` is the default mode. A saved pair (including an
explicit `classic`) is returned and kept unchanged.

- `mode` is `system`, `light`, or `dark` (default `system`): the account's
  theme mode, synced across its devices like the palettes. `system` follows
  each device's own light/dark setting.
- `modeSet` is `false` until the account has explicitly saved a mode (a
  palette-only write does not set it), and `true` thereafter. It exists for
  the one-time browser migration below; clients do not send it.

`PUT /preferences/appearance`
accepts any subset of `day`, `night`, and `mode` and returns the complete
saved appearance. At least one field is required; allowed palette values are
`classic`, `mono`, `ocean`, and `lilac`, allowed mode values are `system`,
`light`, and `dark`. Invalid values (including `modeSet` or any other field)
return `400 invalid_request` with `field` naming the offending field; a
missing session returns `401 unauthenticated`. Writes use the normal
session, Origin, and CSRF checks (`403 forbidden` when they fail). Omitted
fields keep their saved value — including `modeSet`, which only a supplied
`mode` sets — so a day choice on one device does not overwrite a night or
mode choice on another. Concurrent writes to the same field use the last
committed value. There is no revision on this route: last write wins per
field, as before.

The server stores appearance by Jellyfin server and user, independently of
devices, sessions, or the selected library.

**Migration seed.** Browsers that recorded a theme mode locally before it
synced (`localStorage` key `music-theme`) carry unused accounts forward: on
a signed-in load where the server reports `modeSet:false`, a client that
finds a valid legacy local value saves it once with `PUT {"mode": …}` and
then stops using the local key. With no legacy value the account stays on
`system` (still `modeSet:false` until the person picks a mode in Settings).
Stored palette pairs are never changed by the seed.

**Signed-out appearance.** Nothing in this API is reachable signed out, and
the signed-out app (sign-in page, Quick Connect, guest pages) always shows
System mode with the Mono pair; an account's saved mode/palettes apply only
once it has signed in.

## Profile name

An account can choose a **profile name** that Music shows instead of the raw
Jellyfin sign-in name. It is a per-account app preference, stored by Jellyfin
server and user like the palettes, independent of devices and sessions.
Jellyfin stays authoritative for identity and permissions: the profile name
is display text only, is never used for authorization, and `GET /auth/state`
keeps returning the Jellyfin name in `user.name`. It is only ever returned to
its owner by this route. Party is the one place it is shown to others: a member
appears to other members and to guests under the profile name when there is one;
with none, other signed-in members see the Jellyfin name and guests see `Listener` (see
[Member snapshot](#member-snapshot)). The server reads the saved name with
`Store.DisplayName(userID) (string, bool)`; `ok` is false when the account has
none or the lookup fails, and Party then uses the Jellyfin name. The name was
validated when it was saved, so Party only isolates it for display; it is never
an authorization input.

`GET /preferences/profile` returns the saved name, or `null` when there is none:

```json
{"displayName": null, "revision": 0}
```

`PUT /preferences/profile` saves it and returns the complete saved state. The
request:

```json
{"displayName": "  Harsh   K ", "revision": 0}
```

The response (`200`), with the name in its stored form:

```json
{"displayName": "Harsh K", "revision": 1}
```

Clear it with `{"displayName": null}`; the response is
`{"displayName": null, "revision": 2}`. `revision` in the request is
optional: when present it must equal the saved revision or the write changes
nothing and returns `409 conflict`; omitting it is last write wins. `revision` is `0` until the
first write and increases by one on every committed write, including a clear.
`displayName: null`, `""`, or a value that is only white space clears the name,
so the client falls back to the Jellyfin name. Every other field is an error.

The server stores this form: Unicode NFC, runs of white space collapsed to one
U+0020, no leading or trailing space, 1–40 code points. It refuses (rather
than silently strips) control characters, Unicode format characters (zero
width, bidirectional marks and isolates, soft hyphen), line and paragraph
separators, variation selectors other than the emoji pair U+FE0E/U+FE0F,
other default-ignorable code points, blank-glyph letters (Hangul fillers,
Braille blank, Khmer inherent vowels, the combining grapheme joiner),
private-use, surrogate and unassigned code points, a combining mark with no
visible base, and more than three marks on one base. Because the zero-width joiner is
a format character, emoji built with it (for example a family) are refused;
single emoji, skin-tone and flag sequences are accepted.

| Status | When |
| --- | --- |
| `400 invalid_request` | Body is not an object with `displayName`, an unknown field, a wrong type, or a negative or non-integer `revision`. |
| `400 invalid_name` | Over 40 code points, or a refused character. Includes `field: "displayName"` and a displayable `message`. |
| `401 unauthenticated` | No Jellyfin session (a guest cookie is not one). |
| `403 forbidden` | Missing or wrong `Origin` or `X-CSRF-Token`. |
| `409 conflict` | `revision` does not match the saved revision. Read `GET` again. |
| `413 body_too_large` | Body over 16 KiB. |

Clearing listening history does not reset the profile name, and signing out
keeps it, as with the palettes: `Store.ClearUserData` and the logout purge leave
the `profile_preferences` and `appearance_preferences` tables alone.

## Library refresh

The server keeps a bounded copy of each account's library (the projection) and
answers every read from it. It asks Jellyfin to rebuild that copy **no more
often than the account's refresh interval**, however many requests arrive.
There is no 60-second timer and no refresh per request. The interval is a
per-Jellyfin-account preference stored like the palettes and the profile name,
independent of devices and sessions.

`GET /preferences/library` returns the saved interval and the state of the copy.
Everything in it comes from the server's cache; reading it never contacts
Jellyfin for the copy:

```json
{
  "refreshMinutes": 15,
  "revision": 0,
  "lastRefreshedAt": "2026-12-10T09:55:00Z",
  "nextRefreshAt": "2026-12-10T10:10:00Z",
  "refreshing": false
}
```

- `refreshMinutes` is a whole number from `1` to `1440`; the default is `15`
  until the account saves one. `revision` is `0` until the first write and
  increases by one on every committed write.
- `lastRefreshedAt` is when the cached copy was built (`null` before the first
  build finishes). `nextRefreshAt` is the earliest time the next automatic
  refresh may start: `lastRefreshedAt` plus the interval, or later while a failed
  build is backing off. It is `null` while a build is running or before the
  first build. An idle server starts no timer: the refresh runs when the first
  request after `nextRefreshAt` arrives, and that request is still served from
  the cached copy.
- `refreshing` is true while a rebuild is running.

`PUT /preferences/library` saves it and returns the complete state:

```json
{"refreshMinutes": 45, "revision": 0}
```

`revision` is optional and works as in the profile name: when present it must
equal the saved revision or the write changes nothing and returns `409
conflict`. Saving never starts a refresh; the new interval applies to the next
decision. Raising it postpones the next refresh; lowering it lets the refresh
happen sooner only if that much time has already passed since the last build.

`POST /library/refresh` (no body) starts one immediate rebuild, ignoring the
interval and any failure backoff, and answers `202` with the same JSON
(`refreshing: true`) without waiting for the build. If a rebuild is already
running none is added. It is limited to **one request per account every 30
seconds**: a second one answers `429 rate_limited` with `Retry-After: 30`.
Read `GET /preferences/library` again to see the new `lastRefreshedAt`; a
client may re-read a few times while `refreshing` is true.

The first sign-in of an account builds the copy once. After a restart the saved
snapshot is reused, and it is refreshed only when it is already older than the
interval.

| Status | When |
| --- | --- |
| `400 invalid_request` | Body is not an object with `refreshMinutes`, an unknown field, a non-integer or out-of-range value (`field: "refreshMinutes"`), or a bad `revision`. |
| `401 unauthenticated` | No Jellyfin session. |
| `403 forbidden` | Missing or wrong `Origin` or `X-CSRF-Token` (PUT and POST). |
| `409 conflict` | `revision` does not match. Read `GET` again. |
| `413 body_too_large` | Body over 16 KiB. |
| `429 rate_limited` | `POST /library/refresh` again within 30 seconds. |

## Library projection and visibility

The server builds a bounded projection of the selected music library from
albums and tracks the current user can see. It is a rebuildable index for
stable artist/genre IDs, sorting, and filters, not a canonical catalog.

- Scan `/Items` pages with `includeItemTypes=MusicAlbum,Audio`,
  `recursive=true`, `fields=AlbumArtists,ArtistItems,Genres,ProductionYear,DateLastSaved,MediaSources`,
  and bounded page sizes. Cap the projection at 50,000 tracks; set
  `truncated:true` beyond that.
- Source names are selected exactly as follows: album artist is the first
  non-empty `AlbumArtists[].Name`, falling back to the first non-empty
  `ArtistItems[].Name`; track artist is the first non-empty `ArtistItems[].Name`,
  falling back to the album artist. Never split a name on comma, slash,
  ampersand, or `feat.`; use Jellyfin arrays. Drop empty names; never invent
  “Unknown Artist”.
- Normalize each selected name with Unicode **NFKC**, trim ends, collapse
  Unicode `White_Space` runs to one U+0020, then Unicode lowercase (`strings.ToLower`
  after NFKC). Preserve punctuation and diacritics. Display names keep the
  trimmed source form; when normalized keys collide, choose the lexicographically
  smallest UTF-8 display name, then the source item ID.
- `artistKey` is the normalized name. `artistId` is `art-` plus the first 12
  lowercase hex characters of
  `SHA-256("artist" || 0x00 || libraryId || 0x00 || artistKey)`.
  `genreKey` uses the same normalization; `genreId` is `gen-` plus the first 12
  lowercase hex characters of
  `SHA-256("genre" || 0x00 || libraryId || 0x00 || genreKey)`.
  Fixture aliases in `fixtures/seed/library.json` are stable test IDs, not the
  production hash.
- Include album artists and track artists. A track row uses its track artist,
  falling back to the album artist; artist detail uses album-artist membership
  for albums and track-artist-only credits for “appears on”. Keep display names
  and source IDs server-side.
- Do not use `/Persons` IDs as app artist IDs. Do not assume
  `AlbumArtists[].Id` equals a person ID. Album/track membership and names come
  from the projection.
- Sort artists and genres by `normalizedName`, then app ID, before paging.
  Never page a Jellyfin response whose order is not controlled.
- Artist artwork is a deterministic album-cover fallback from the artist's
  visible albums; it is resolved by the same opaque artist ID.
- Before any ID read, mutation, media request, filter, or seed, verify:
  item type, membership in the selected music library, and visibility to the
  current Jellyfin user. A failed check is `404 not_found`; an explicit
  upstream denial is `403 item_forbidden`.

If the projection is still building, catalog routes return `503
projection_building` with `Retry-After`. If it is stale, serve the stale
projection with `projection.state:"stale"` and refresh in the background. A
projection is stale only once it is older than the account's refresh interval
(see [Library refresh](#library-refresh)); a request alone never causes a
refresh before that.

## Library and catalog

### `GET /library`

```json
{
  "library": {
    "id": "lib-music",
    "name": "Music",
    "trackCount": 24,
    "albumCount": 6
  },
  "projection": {
    "state": "ready",
    "truncated": false,
    "artistCount": 6,
    "genreCount": 4,
    "updatedAt": "2026-12-08T09:55:00Z"
  },
  "syncedAt": "2026-12-08T09:55:00Z"
}
```

`projection.state` is `building`, `ready`, or `stale`. If no music library
exists: `200` with `library:null`, `projection:null`, and
`reason:"no_music_library"`. If the account sees several Music libraries there
is no error and nothing to choose: the server projects one by a fixed rule (the
library named exactly `Music`, ignoring case and surrounding space, otherwise
the first in Jellyfin's view order) and reports it in `library` (`id`, `name`),
here and in `GET /auth/state`. The same views always give the same library;
other Music libraries are not shown, and the library's name is whatever Jellyfin
calls it. Library `id`s, and every artist, album, track and genre `id` derived
from them, belong to the chosen library, so a change in which library is chosen
(for example a library named `Music` appearing) changes those ids at the next
refresh. The former `409 multiple_music_libraries` response no longer exists.

### `GET /albums`

Query: `offset`, `limit`, `sort=title|artist|year|added|played`, `order=asc|desc`,
`artistId`, `genreId`, `decade` (e.g. `1990`), `favorite=true`, `q`.

```json
{
  "items": [
    {
      "id": "alb-1",
      "title": "Glass Meridian",
      "artist": { "id": "art-1", "name": "Aster Vale" },
      "year": 2024,
      "genres": [{ "id": "gen-1", "name": "Ambient Pop" }],
      "trackCount": 4,
      "durationMs": 830000,
      "favorite": false,
      "artUrl": "/api/v1/art/alb-1?w=320&v=tag-alb-1",
      "addedAt": "2026-06-01T00:00:00Z",
      "played": true,
      "playCount": 12
    }
  ],
  "offset": 0,
  "limit": 60,
  "total": 6,
  "hasMore": false,
  "syncedAt": "2026-12-08T09:55:00Z"
}
```

`artistId` and `genreId` are opaque app IDs. The server resolves them against
the projection; it never passes a client-controlled Jellyfin artist ID.

`addedAt` (here and on every album and track DTO) is the library-added date
from Jellyfin's `DateCreated`; an album with none takes its newest track's date
and a track with none takes its album's. When Jellyfin gives no date at all the
value is `null`, never `0001-01-01`: show nothing, and treat it as unknown. With
`sort=added` an item with no date sorts after every dated item in both
directions.

### `GET /albums/{albumId}`

```json
{
  "id": "alb-1",
  "title": "Glass Meridian",
  "artist": { "id": "art-1", "name": "Aster Vale" },
  "year": 2024,
  "genres": [{ "id": "gen-1", "name": "Ambient Pop" }],
  "trackCount": 4,
  "durationMs": 830000,
  "favorite": false,
  "artUrl": "/api/v1/art/alb-1?w=640&v=tag-alb-1",
  "addedAt": "2026-06-01T00:00:00Z",
  "discCount": 1,
  "tracks": [
    {
      "id": "trk-101",
      "title": "Glass Meridian",
      "artist": { "id": "art-1", "name": "Aster Vale" },
      "album": { "id": "alb-1", "title": "Glass Meridian" },
      "discNumber": 1,
      "trackNumber": 1,
      "durationMs": 214000,
      "genres": [{ "id": "gen-1", "name": "Ambient Pop" }],
      "favorite": false,
      "played": false,
      "playCount": 0,
      "lastPlayedAt": null
    }
  ],
  "moreByArtist": [],
  "similar": []
}
```

`tracks` is ordered by `(discNumber, trackNumber, title, id)`. `moreByArtist`
and `similar` are album summaries, maximum 24 each. Verification failures follow the
visibility guard.

### `GET /artists`

Query: `offset`, `limit`, `sort=name`, `order`, `q`, `genreId`,
`albumArtists=true`. Jellyfin 12 exposes no artist sort on `/Persons`; the
projection supplies deterministic name order. Returns artist summaries:

```json
{
  "id": "art-1",
  "name": "Aster Vale",
  "albumCount": 1,
  "trackCount": 4,
  "genres": [{ "id": "gen-1", "name": "Ambient Pop" }],
  "artUrl": "/api/v1/art/art-1?w=320&v=tag-alb-1"
}
```

By default the list contains every artist with at least one visible track,
including track-level credit strings such as `A feat. B` that own no album
(`albumCount: 0`). `albumArtists=true` keeps only artists with
`albumCount > 0`, and also leaves out a **joined credit**: a name that joins
several people with `;` ("A; B"; Jellyfin returns such a tag as one artist item)
when every person it names is itself in the album-artists list, compared after
trimming, collapsing spaces and lower-casing, in any order. A credit naming
someone who is not listed (not an album artist, or not in the library) stays, so
nobody disappears. Only `;` splits: `&`, `,` and `feat.` occur inside real
names. The joined artist keeps its id, its artist page, its search hit and the
joined display credit on its albums and tracks; only this filtered list omits
it, and no artist id changes. `total`, `hasMore`, paging, search and sort apply
to the filtered set; the hiding does not depend on `q` or `genreId`. It accepts `true` or `false` in any case (absent or empty is
`false`); any other value, or the parameter repeated, is `400 invalid_request`
with `field: "albumArtists"`. The Library → Artists page sends it, so it lists
album artists only. Search, artist detail, track artist links and
`projection.artistCount` on `/library` are unchanged: that count is every artist
in the projection, so it can exceed the filtered list's `total`.

### `GET /artists/{artistId}`

```json
{
  "id": "art-1",
  "name": "Aster Vale",
  "artUrl": "/api/v1/art/art-1?w=640&v=tag-alb-1",
  "albumCount": 1,
  "trackCount": 4,
  "genres": [{ "id": "gen-1", "name": "Ambient Pop" }],
  "albums": [],
  "appearsOn": []
}
```

`albums` is ordered newest first, then title and album ID; `appearsOn` is
ordered by year, title, album ID and may be empty.

### `GET /genres`

Query: `offset`, `limit`, `q`. Returns a deterministic, paginated list:

```json
{
  "items": [
    { "id": "gen-1", "name": "Ambient Pop", "albumCount": 3, "trackCount": 12 }
  ],
  "offset": 0,
  "limit": 60,
  "total": 4,
  "hasMore": false,
  "syncedAt": "2026-12-08T09:55:00Z"
}
```

`GET /genres/{genreId}` returns the same fields plus `albums`, up to 100,
ordered by title then album ID.

### `GET /tracks`

Query: `offset`, `limit`, `sort=title|artist|album|added|played|duration`,
`order`, `artistId`, `genreId`, `decade`, `favorite=true`, `albumId`, `q`.

```json
{
  "items": [
    {
      "id": "trk-101",
      "title": "Glass Meridian",
      "artist": { "id": "art-1", "name": "Aster Vale" },
      "album": { "id": "alb-1", "title": "Glass Meridian" },
      "discNumber": 1,
      "trackNumber": 1,
      "durationMs": 214000,
      "genres": [{ "id": "gen-1", "name": "Ambient Pop" }],
      "favorite": false,
      "played": false,
      "playCount": 0,
      "lastPlayedAt": null,
      "addedAt": "2026-06-01T00:00:00Z"
    }
  ],
  "offset": 0,
  "limit": 60,
  "total": 24,
  "hasMore": false,
  "syncedAt": "2026-12-08T09:55:00Z"
}
```

`favorite=true` is the Liked Songs query. There is no separate likes table.
Jellyfin does not expose a favorite timestamp, so the default sort is title
A–Z; do not label it “recently liked”. A track `artist` is the first track
artist, falling back to the album artist; it is `null` only when both are
absent.

### `GET /tracks/{trackId}`

Returns one track object in the same shape. `404 not_found` when absent,
invisible, or the wrong type.

### `GET /search?q=…&type=all|songs|albums|artists|genres&limit=12`

`q` is 1–120 characters after trimming. `limit` defaults to 12 per group when
omitted and is capped at 20 per group.
When `type` is not `all`, only that group is populated; the others are empty
arrays and `top` is `null`.

Literal matches rank above typo matches. A typo match allows one inserted,
omitted, substituted, or swapped adjacent character in one word of at least
four characters. Multiword queries match consecutive words in one catalog
field; the last word may be an exact prefix. Scoped `q` lists apply the same
typo matching, with literal results first and the requested sort within each
group. Filtering and pagination still apply to the session's visible catalog.

```json
{
  "query": "aster",
  "partial": false,
  "groups": {
    "top": {
      "type": "artist",
      "id": "art-1",
      "title": "Aster Vale",
      "subtitle": "Ambient Pop",
      "artUrl": "/api/v1/art/art-1?w=320&v=tag-alb-1"
    },
    "songs": [],
    "albums": [],
    "artists": [],
    "genres": []
  }
}
```

Artist and genre results use the same opaque IDs as lists, detail, filters,
and artwork. A Jellyfin hint that does not resolve to the projection is
dropped. `partial:true` means an offline index answered a truncated result;
the UI must label it.

## Artwork

### `GET|HEAD /art/{itemId}?w=320&v={tag}`

Session-bound. `itemId` is an app album/track ID, or an opaque artist ID. The
server resolves the type and visibility; artist art is a deterministic
album-cover fallback. `w` is one of `160`, `320`, `640`, `1024`; default `320`.
`v` is the image tag, used for conditional refresh.

Returns JPEG, PNG, or WebP only; never SVG. `Cache-Control: private, no-store`,
`ETag`, `X-Content-Type-Options: nosniff`. `If-None-Match` may return `304`.
`404` when no art exists; the client renders the generated fallback.

No HTTP cache and no service-worker cache store this protected URL. The client
fetches the bytes and keeps an account-scoped app-owned copy in IndexedDB or
OPFS, keyed by `server + user + item + tag + size`. Copies expire after 30 days
or when the tag changes, and are purged on logout or account switch. The
service worker is network-only for `/api/v1/*`.

## Favorites and Liked Songs

`Liked Songs` is a permanent Library destination at `/library/liked`, backed by
`GET /tracks?favorite=true`. It is deep-linkable and keeps its own sort and
scroll state. Offline, it is read-only: cached rows render, but the heart is
disabled with “Connect to change”. An empty library shows “No liked songs yet”.

### `PUT|DELETE /tracks/{trackId}/favorite`

Returns the updated track so the client can reconcile every cache:

```json
{
  "favorite": true,
  "track": {
    "id": "trk-101",
    "title": "Glass Meridian",
    "artist": { "id": "art-1", "name": "Aster Vale" },
    "album": { "id": "alb-1", "title": "Glass Meridian" },
    "discNumber": 1,
    "trackNumber": 1,
    "durationMs": 214000,
    "genres": [{ "id": "gen-1", "name": "Ambient Pop" }],
    "favorite": true,
    "played": false,
    "playCount": 0,
    "lastPlayedAt": null,
    "addedAt": "2026-06-01T00:00:00Z"
  }
}
```

Both favorite routes apply the visibility guard before writing. On success,
the client updates the track cache, its album detail, Liked Songs, the Home
`liked` shelf, and invalidates recommendation results that used the old state.
It broadcasts the change to other tabs. On failure, it restores the previous
heart and leaves caches unchanged. There is no local likes table.

### `PUT|DELETE /albums/{albumId}/favorite`

Returns `{ "favorite": true, "album": { …album summary… } }`. The client
reconciles the album card, album detail, artist page, Liked Songs if album
favorites are shown, and the Home shelf. Same write-through and rollback rule.

## Playlists (Phase 1.5)

Playlists are Jellyfin user data, written through. Jellyfin owns membership,
order, visibility, and sharing; the app keeps no playlist membership table and
does not seed playlists. A playlist created in Music appears in Jellyfin Web,
and one created or edited in Jellyfin Web appears in Music after a refresh.
Reads may be cached; writes are never queued locally.

All playlist routes require the session; mutations require an exact `Origin`
and `X-CSRF-Token`. Create is **private by default**: the app always sends
`IsPublic:false` explicitly because Jellyfin's create DTO defaults to public.
Public is opt-in through Edit playlist, with a warning.

Only upstream playlists whose item `MediaType` is `Audio` are exposed; an empty
media type is accepted for older servers, and a video or other playlist is
omitted from the list and resolves as `404 not_found`. Jellyfin filters
playlist entries by the caller's item visibility before returning them, which
is why a playlist's `trackCount` can exceed the returned `total`.

### Playlist IDs and ownership

- Playlist ID: `pl-` + the first 12 lowercase hex characters of
  `SHA-256("playlist" || 0x00 || serverId || 0x00 || jellyfinPlaylistId)`.
  Validate as `^pl-[0-9a-f]{12}$`. The selected library is not part of the
  hash, so one Jellyfin playlist keeps one app ID when the library selection
  changes. Fixtures use runtime IDs, not readable aliases.
- Entry ID: `ple-` + the first 12 lowercase hex characters of
  `SHA-256("playlist-entry" || 0x00 || playlistAppID || 0x00 || jellyfinPlaylistItemID)`.
  Validate as `^ple-[0-9a-f]{12}$`.
- No response contains a Jellyfin playlist ID, `PlaylistItemId`, or upstream
  URL. A raw Jellyfin ID is `400 invalid_id`; a malformed app ID is also
  `400 invalid_id`.
- Resolve playlist IDs against the current user's visible playlists (bounded
  500) and cache the map for 30 s. Resolve entry IDs from the playlist's
  current items; never cache an entry ID across a mutation.
- `owner` is `editable` when Jellyfin `CanDelete` is true (owner or
  administrator), and `shared` otherwise. The UI labels them **Editable** and
  **Shared**; it never prints a Jellyfin user's display name.
- `canDelete` is true exactly when `owner` is `editable`. `canEdit` equals
  `canDelete` in Phase 1.5: a Jellyfin-shared or public playlist is read-only
  here. There is no per-user sharing UI and no shared editing.
- `isPublic` is Jellyfin `OpenAccess`. It is authoritative on create, update,
  and detail. A list may return the cached value or `null` when the server has
  not read that playlist's DTO; a list never performs one upstream read per
  playlist just for this field.

### `GET /playlists`

Query: `offset`, `limit` (default 60, capped at 100), `sort=name|created`
(default `name`), `order=asc|desc`, `art=0|1` (default `0`).

```json
{
  "items": [
    {
      "id": "pl-3f9a1c2b7d4e",
      "name": "Late Night",
      "trackCount": 12,
      "owner": "editable",
      "canEdit": true,
      "canDelete": true,
      "isPublic": null,
      "artUrls": [
        "/api/v1/art/alb-2?w=320&v=tag-alb-2",
        "/api/v1/art/alb-3?w=320&v=tag-alb-3"
      ],
      "updatedAt": "2026-12-09T10:00:00Z"
    }
  ],
  "offset": 0,
  "limit": 60,
  "total": 1,
  "hasMore": false,
  "syncedAt": "2026-12-09T10:00:00Z"
}
```

- `trackCount` is Jellyfin `ChildCount`; it counts every playlist entry,
  including entries the current user cannot see in the selected library, so it
  may exceed the detail `total`. It is the sidebar and card count.
- `updatedAt` is `DateLastSaved`, falling back to `DateCreated`.
- `isPublic` is `true`/`false` when the server has the playlist DTO cached,
  otherwise `null`. The client omits a privacy label when it is `null`.
- `artUrls` is up to four distinct album-art URLs in playlist order, used for
  the 2×2 mosaic. With `art=0` it is `[]`. With `art=1` the server reads the
  first four items of at most 24 playlists per request, four at a time under a
  2 s aggregate budget; a card that misses the budget returns `[]` and the
  client draws its generated mosaic fallback. An empty playlist returns `[]`.
  The list read, including enriched art, is cached for 30 s per account.
- Ordering is the requested key, then app playlist ID. `name` sorts by
  normalized name ascending by default; `created` sorts by `DateCreated`
  descending by default.
- Shared and public playlists appear with `owner:"shared"`, `canEdit:false`,
  and `canDelete:false`. Their detail stays read-only.

### `POST /playlists`

```json
{
  "name": "Late Night",
  "trackIds": ["trk-101", "trk-102"],
  "isPublic": false
}
```

- `name` is required: 1–100 characters after trimming, without control
  characters.
- `trackIds` is optional, default `[]`, at most 500 entries. Each must be a
  visible `Audio` track; duplicates are preserved in the given order. An empty
  array creates an empty playlist.
- `isPublic` is optional; omitted means `false`. The app sends `false`
  explicitly. Only an explicit `true` is public.
- More than 100 IDs is written as one empty create followed by chunks of 100
  in order. If a chunk fails, the server attempts a compensating delete once
  on a detached context and logs a cleanup failure. Compensation is best
  effort, so a failed cleanup can leave a partial playlist behind; the create
  request itself returns the original failure.
- `201` returns the new `PlaylistSummary` with `owner:"editable"`,
  `canEdit:true`, `canDelete:true`, `isPublic` equal to the request,
  `trackCount` equal to the upstream count or the accepted IDs when the re-read
  fails or omits it, and `artUrls` from up to four accepted tracks. The server
  re-reads the created item and falls back to the accepted name, IDs, caller
  ownership, and current timestamps when that read fails. The client then
  fetches detail for entry IDs and revision.
- Errors: `400 invalid_request` for a bad name, `400 invalid_id` for a
  malformed track ID, `404 not_found` for an absent or invisible track (the
  whole create is rejected), `413 body_too_large` for more than 500 IDs or a
  body over 16 KiB, `502`/`504` upstream. A validation error before the
  upstream create changes nothing; a failure after creation is followed by
  best-effort compensation.

### `GET /playlists/{playlistId}`

Query: `offset` (default 0, capped at 10000), `limit` (default 100, capped at
100). Entries are returned in playlist order.

```json
{
  "id": "pl-3f9a1c2b7d4e",
  "name": "Late Night",
  "trackCount": 12,
  "durationMs": 2880000,
  "owner": "editable",
  "canEdit": true,
  "canDelete": true,
  "isPublic": false,
  "revision": "rev-9a2c1f0b3d4e",
  "artUrls": [
    "/api/v1/art/alb-1?w=320&v=tag-alb-1",
    "/api/v1/art/alb-2?w=320&v=tag-alb-2"
  ],
  "tracks": [
    {
      "id": "trk-101",
      "entryId": "ple-7c2a9f0b1d3e",
      "position": 0,
      "title": "Glass Meridian",
      "artist": { "id": "art-1", "name": "Aster Vale" },
      "album": { "id": "alb-1", "title": "Glass Meridian" },
      "discNumber": 1,
      "trackNumber": 1,
      "durationMs": 214000,
      "genres": [{ "id": "gen-1", "name": "Ambient Pop" }],
      "favorite": false,
      "played": false,
      "playCount": 0,
      "lastPlayedAt": null,
      "addedAt": "2026-06-01T00:00:00Z"
    }
  ],
  "offset": 0,
  "limit": 100,
  "total": 12,
  "hasMore": false,
  "unavailableCount": 0,
  "syncedAt": "2026-12-09T10:00:00Z"
}
```

- Each entry is a full Track DTO plus `entryId` and `position`. `position` is
  the absolute zero-based index in the visible playlist, not the page offset.
  `addedAt` is the library-added date, not a playlist-add time; Jellyfin does
  not expose one.
- `total` is the visible entry count. `unavailableCount` counts only returned
  entries this app cannot render (a non-audio entry or one missing from the
  visible-library projection). Entries Jellyfin filters out are absent, not
  counted, so `trackCount` may be larger than `total`. Hidden titles and
  metadata are never returned. `durationMs` sums visible entries and is `0`
  for an empty playlist. The detail page uses `total` for its `N songs` meta
  and never shows `trackCount` and `total` together.
- `isPublic` and `revision` are authoritative here. `revision` is `rev-` plus
  the first 12 lowercase hex characters of
  `SHA-256(name || 0x00 || isPublic || 0x00 || appEntryIDs-in-order)` over the
  entries returned to this caller, in order; entries Jellyfin filters out do
  not affect this caller's revision. Encode the name as UTF-8, the boolean as
  ASCII `true` or `false`, and the entry IDs as their UTF-8 bytes separated by
  `0x00`.
- A cached detail response refreshes each track's favorite, played, play count,
  and last-played fields from the current projection at response time, so the
  30 s read cache does not delay a heart or a completed play.
- `404 not_found` for an absent or invisible playlist; `403 item_forbidden`
  only when Jellyfin explicitly denies it; a revoked upstream token returns
  `401 session_revoked`. A non-audio playlist is treated as absent.
- An external edit can change `entryId` values. Always use the entry IDs from
  the latest detail response; never keep one across a mutation.

### `PUT /playlists/{playlistId}`

Rename and/or change visibility. Owner only.

```json
{ "name": "Late Night", "isPublic": false, "revision": "rev-9a2c1f0b3d4e" }
```

- At least one of `name` and `isPublic` is required. `name` follows the create
  rule. `revision` is optional; omit it for last-write-wins, or send the
  revision from the last detail read for optimistic concurrency.
- `200` returns the updated `PlaylistSummary` with the new name, `isPublic`,
  `updatedAt`, and the same `owner`/`canEdit`/`canDelete`. It does not return a
  new `revision`; re-read the detail before another revision-bearing edit.
- A supplied stale revision returns `409 conflict` and changes nothing.
- The server serializes writes per playlist. If a rename is lost to Jellyfin's
  known update race, it re-reads once after 750 ms and retries once; a name
  that still reverts returns `409 conflict`.

### `DELETE /playlists/{playlistId}`

Query: `?revision=rev-…` optional. Owner only. Returns `204`. Deleting a
playlist removes the playlist, not its tracks.

- A shared or public playlist that the caller does not own returns
  `403 forbidden`, even when it is visible.
- Jellyfin may reject a race with an upstream 401. The app verifies its own
  session is still valid, then returns `403 forbidden`. It never maps this to
  `session_revoked`, never clears the session, and never purges caches.
- An absent or invisible playlist returns `404 not_found`; a revoked access
  after the read may also be `404` rather than revealing existence.
- A supplied stale revision returns `409 conflict`.

### `POST /playlists/{playlistId}/tracks`

```json
{ "trackIds": ["trk-103"], "position": 2, "revision": "rev-9a2c1f0b3d4e" }
```

- Owner only. `trackIds` is required, 1–100 entries; duplicates are allowed and
  preserved. Each must be a visible `Audio` track.
- `position` is optional, 0-based over visible entries; omit to append.
  `0` inserts at the top, `total` appends. An out-of-range position is
  `400 invalid_request`. A positional add requires the returned entries to be
  the whole playlist: when Jellyfin filtered entries or the upstream
  `trackCount` differs from that count, it returns `409 conflict` and changes
  nothing. Append without `position` stays allowed.
- `revision` is optional; a supplied mismatch returns `409 conflict`.
- A playlist is capped at 500 entries. An add that would exceed the cap
  returns `400 invalid_request` and changes nothing.
- `200` returns `{ "added": 1, "trackCount": 13 }`. Entry IDs and order can
  change; re-read the detail before another entry edit.
- `403 forbidden` for a shared or public playlist; `404 not_found` for an
  absent/invisible playlist or track.

### `DELETE /playlists/{playlistId}/tracks/{entryId}`

Query: `?revision=rev-…` optional. Removes one visible entry and returns
`204`. One entry per request; duplicates are removed by `entryId`, so the
right occurrence is removed.

- `404 not_found` also means the entry ID is stale after an external edit.
  Clients must treat that as “refresh this playlist”, not an error toast.
- `403 forbidden` for a shared or public playlist, `409 conflict` for a stale
  revision. There is no request body.

### `PUT /playlists/{playlistId}/tracks/{entryId}/position`

```json
{ "index": 0, "revision": "rev-9a2c1f0b3d4e" }
```

- Owner only. `index` is 0-based over visible entries and must be less than
  `total`; an out-of-range index is `400 invalid_request`.
- Jellyfin interprets `index` over the entries returned to the caller and
  applies it to its own linked-child order; the app passes it through. This is
  only unambiguous when the returned entries are the whole playlist: when
  entries are hidden from the caller or the upstream count differs, the move
  returns `409 conflict` and changes nothing. Edit the order in Jellyfin
  instead.
- `404 not_found` for a stale entry ID (refresh the playlist), `403 forbidden`
  for a read-only playlist, `409 conflict` for a stale revision or an
  incomplete visible order.

### `GET /playlists/{playlistId}/suggestions?limit=12&exclude=…`

Songs that fit this playlist and this listener, with the same item shape as
`GET /recommendations/similar?include=tracks`. Every item always carries its
full `track` object so a row can be added without another read.

```json
{
  "items": [
    {
      "type": "track",
      "id": "trk-106",
      "title": "Salt Glass",
      "subtitle": "Brine Harbor · Tidal Notions",
      "artUrl": "/api/v1/art/alb-2?w=320&v=tag-alb-2",
      "reason": "Fits “Morning Drive”.",
      "signals": ["More from Brine Harbor", "Shared genre: Ambient Pop"],
      "track": { "id": "trk-106", "title": "Salt Glass", "…": "Track DTO" }
    }
  ],
  "generatedAt": "2026-12-10T10:00:00Z"
}
```

- **Access** is exactly the detail route's: a playlist this account cannot read
  is `404 not_found` (or `403 item_forbidden`), and the route reads the
  playlist the same way, so the seed is only the playlist's tracks that this
  account can see. A track hidden from this account never seeds the ranking
  and never appears in a result. A playlist with no visible track returns
  `items: []`. The client offers the section only on playlists the account
  can edit; the route does not require edit rights because it changes nothing.
- `limit` defaults to 12 and is capped at 20; `0`, negative, or non-numeric is
  `400 invalid_request`. `exclude` is an optional comma-separated list of up to
  100 track IDs (`400 invalid_request` above that, `400 invalid_id` for a
  malformed ID). The client's **Refresh** sends the IDs it has already shown,
  so the answer is the next set rather than the same one. The result is
  deterministic for a fixed playlist, library, listening state, and
  `exclude`: no random exploration slot is used.
- **Ranking** is local. The playlist is summarised as a content centroid (the
  same TF-IDF space as Related) over at most 120 evenly spaced tracks, plus the
  artists and genres it already holds. The caller's own taste profile and
  own-session co-listening add a small personal term, and repeated skips of a
  song take it out (one skip barely matters). Results exclude the playlist's
  tracks, anything passed in `exclude`, and tracks or albums marked
  `less_like_this`; they cap each artist at two and each album at two, with MMR
  diversity. Only this account's profile is read; no other account's history,
  profile, or playlist taste influences the answer.
- `reason` is `Fits “{playlist name}”.` (`Fits this playlist.` if the name is
  empty). `signals` are computed texts, at most three: `Similar to songs in
  this playlist`, `More from {artist}`, `Shared genre: {genre}`, and the
  personal ones Related already uses (`Fits your listening`, `Because you play
  {artist}`, `New to you`). An item with no computed signal is dropped.
- An account with no taste profile yet is ranked from the playlist alone.
- Cost is bounded for a 500-track playlist (sampled centroid, 96–160 candidate
  pool); measured p50 ≈ 4 ms on a 2,325-track library. The ranked IDs are
  cached for 30 s per account, playlist, `limit`, and `exclude` set and are
  dropped by any playlist mutation; track DTOs are rebuilt on every response so
  favorite state is current. The decision log records the rendered items once
  per computation under surface `playlist`, never a cache hit.
- Errors are the playlist read errors below plus `400 invalid_request` /
  `invalid_id` as described.

### Save queue

There is no separate save-queue endpoint. The queue is client state; the
server does not own it. **Save** sends `POST /playlists` with `trackIds` set to
the current track followed by the upcoming items in queue order. The
already-played prefix is not included. The list is capped at 500; when the
queue is longer the dialog disables Save with
“This queue is too long to save (500 max).” Duplicates are preserved. The name
is prefilled client-side and sent explicitly, and the request is private
unless the user later opts in. Response, caps, and errors are the create
contract. Playback position, shuffle state, repeat mode, and played history
are not stored on the playlist.

### Caps, caching, and concurrency

| Limit | Value |
| --- | --- |
| Playlist name | 1–100 trimmed characters |
| Tracks per playlist | 500 |
| `trackIds` on create | 500 |
| `trackIds` on add | 100 |
| Detail page | 100 entries |
| Suggestions | 12 default, 20 cap; 100 `exclude` IDs; ranked IDs cached 30 s |
| List page | 60 default, 100 cap |
| Visible playlists scanned for ID resolution | 500 |
| Art enrichment per list request | 24 playlists, 2 s aggregate, 4 concurrent reads |
| Read cache | 30 s in-memory LRU per account; list includes art; detail refreshes favorite/play state; invalidate on any mutation |
| Request body | 16 KiB |

- Serialize writes per playlist with a keyed mutex. Jellyfin 12.2 had a rename
  race when a rename landed within about 0.5 s of an entry change; re-read and
  retry once as described on `PUT`.
- `revision` protects multi-tab edits. A missing revision is accepted as
  last-write-wins; a supplied mismatch is `409 conflict`.
- Server and client keep only read caches. Never add a SQLite playlist or
  membership table. The client broadcast channel `playlists` invalidates the
  list and the open detail in other tabs.
- Offline reads may render the last cached list/detail read-only. Create, add,
  remove, reorder, rename, visibility, and delete are disabled with
  “Connect to change”. Never queue a playlist mutation locally.
- Optimistic add/remove/move applies immediately; on failure roll back and show
  a toast. On success reconcile with a re-read. Disable reordering while
  `trackCount !== total` or `unavailableCount > 0`, with an inline explanation;
  a `409 conflict` on a positional edit refreshes the playlist and shows an
  inline note rather than an error that suggests the user retry the move.

### Playlist errors

| Status | Code | When |
| --- | --- | --- |
| 400 | `invalid_request` | Bad name, out-of-range position, stale/malformed revision, total over 500 |
| 400 | `invalid_id` | Malformed `pl-`/`ple-`, or a raw Jellyfin ID |
| 403 | `forbidden` | Visible playlist the caller cannot edit or delete (shared, public, not owner) |
| 403 | `item_forbidden` | Jellyfin explicitly denies the item |
| 404 | `not_found` | Playlist, entry, or track absent, invisible, or stale entry ID |
| 409 | `conflict` | Revision mismatch, a rename reverted after retry, or a positional add/move while the playlist has entries not returned to the caller |
| 413 | `body_too_large` | More than 500 create IDs, more than 100 add IDs, or body over 16 KiB |
| 502 | `server_unreachable`, `server_bad_response` | Jellyfin down or malformed playlist response |
| 503 | `projection_building` | Track projection not ready; honor `Retry-After` |
| 504 | `server_timeout` | Jellyfin timeout |

## Playback

Music prefers a direct source supported by the browser profile. If no such
source is available and Jellyfin permits audio transcoding, Music starts
a progressive MP3 stream from Jellyfin without waiting for a completed
rendition. No local encoder is required.

### `POST /playback/start`

```json
{
  "trackId": "trk-101",
  "positionMs": 0,
  "requestId": "req_7f3c…",
  "audioFormats": ["mp3", "aac-mp4", "flac", "opus-ogg"]
}
```

`audioFormats` is optional. Absent preserves the legacy MP3 and AAC profile;
an empty list requests a compatible stream. Recognized values are `mp3`,
`aac-adts`, `aac-mp4`, `alac-mp4`, `flac`, `opus-ogg`, `vorbis-ogg`,
`opus-webm`, and `pcm-wav`. Unknown values are ignored.
`preferCompatible: true` selects the MP3 path after a browser decoder rejects
the original. Reusing the same `requestId`, track, position and compatible
parameters returns the active play session. Changing the track, stream mode
or absolute position replaces the active session and stops its report.

```json
{
  "trackId": "trk-101",
  "playSessionId": "ps_4c1…",
  "mediaSourceId": "src-1",
  "streamUrl": "/api/v1/tracks/trk-101/stream?ps=ps_4c1…",
  "durationMs": 214000,
  "playMethod": "DirectPlay",
  "rangeSupported": true,
  "serverTimeMs": 1765188000000,
  "timebase": {
    "id": "tb_8a2d…",
    "startedAt": "2026-12-08T10:00:00Z",
    "basePositionMs": 0
  },
  "replaced": false
}
```

The play session is bound to the app session, track, selected `mediaSourceId`,
and one stable timebase. It cannot be reused for another track or source.
`mediaSourceId` is an opaque app identifier; the Jellyfin media source ID stays
on the server.
`DirectPlay` returns `rangeSupported: true` for native byte seeking.
`Transcode` returns `rangeSupported: false`; the audio element's elapsed time
starts at zero, and the displayed and reported position adds
`timebase.basePositionMs`. Seek and restart a converted stream by calling
`/playback/start` at the desired absolute position, with `preferCompatible`
to stay on that stream type. Near the end, Jellyfin may start encoding up to
five seconds from the end; the base reports the effective start, which the
player uses to calculate the remaining local seek. `415 unsupported_media`
means no playable or convertible source is available. An invisible or
wrong-type track returns `404 not_found`.

### `GET|HEAD /tracks/{trackId}/stream`

Session-bound audio. The URL is opaque; do not construct it. `ps` is required
and must match the app session, track, and source; missing, foreign, or replaced
sessions return `403 forbidden` or `409 playback_replaced`.

- Direct `200` full body with `Accept-Ranges: bytes`, `Content-Length`, `ETag`, and
  `Content-Type: audio/*`.
- `206` with `Content-Range: bytes start-end/total`, exact `Content-Length`,
  and the same strong `ETag`.
- `416` with `Content-Range: bytes */total`, `Accept-Ranges: bytes`, and no
  body.
- `HEAD` mirrors `GET` status and headers with no body.
- `If-Range` mismatch returns `200` full; an invalid range returns `416`.
- Converted streams return `200 audio/mpeg` and `Accept-Ranges: none`.
  A byte-range request never turns a progressive conversion into `206`.
  Bytes are sent as Jellyfin produces them; download manifests and verified
  files are separate.
- Reconnect a valid direct stream with the same `ps`. A direct `403`/`409`
  or an interrupted progressive stream uses `/playback/start` at the saved
  position with the same logical `requestId`. A progressive `HEAD` does
  not start an encoder.

### `POST /playback/progress`

```json
{
  "playSessionId": "ps_4c1…",
  "sequence": 7,
  "positionMs": 42000,
  "isPaused": false
}
```

`sequence` starts at 1 and MUST increase per play session. `positionMs` may
decrease on a backward seek; only the sequence is monotonic. An exact duplicate
of the last accepted sequence, position, and paused state is idempotent
(`204`); any other equal or lower sequence is `409 conflict`. A missing or foreign
`playSessionId` is `403 forbidden`; a replaced session is `409
playback_replaced`. A `positionMs` above the maximum (progress and stop) is
`400 invalid_range`. Throttle to at most once every 10 seconds while playing
and on pause/track change.

### `POST /playback/stop`

```json
{
  "playSessionId": "ps_4c1…",
  "sequence": 8,
  "positionMs": 214000,
  "completed": true
}
```

Idempotent: repeated stops return `204` and never double-count a play. Stop on a
replaced session also returns `204` and has no effect on the new session; stream
and progress on a replaced session return `409 playback_replaced`. A missing or
foreign `playSessionId` returns `403 forbidden`. A delayed stop with an explicit
sequence older than accepted progress still ends the session but preserves the
newer position. `completed` is true only at
natural end or within the last 5 seconds. The server records one playback report
per session: progress updates the latest position, stop finalizes it, and a
replacement closes the previous session. Do not also call `/UserPlayedItems`
for the same completion.

## Recommendations and history

### `GET /home`

```json
{
  "generatedAt": "2026-12-08T10:00:00Z",
  "revision": "cat-2026-12-08T09:55:00Z",
  "continue": {
    "type": "track",
    "id": "trk-103",
    "trackId": "trk-103",
    "albumId": "alb-1",
    "title": "Low Tide Letters",
    "subtitle": "Aster Vale · Glass Meridian",
    "artUrl": "/api/v1/art/alb-1?w=320&v=tag-alb-1",
    "positionMs": 96000,
    "durationMs": 246000
  },
  "shelves": [
    {
      "id": "because-artist-art-1",
      "kind": "because_artist",
      "title": "Because you played Aster Vale",
      "reason": "Because you played Aster Vale.",
      "signals": ["2 plays in the last 30 days", "Shares Ambient Pop"],
      "dismissible": true,
      "seeAll": "/artist/art-1",
      "items": [
        {
          "type": "album",
          "id": "alb-2",
          "title": "Tidal Notions",
          "subtitle": "Brine Harbor",
          "artUrl": "/api/v1/art/alb-2?w=320&v=tag-alb-2"
        },
        {
          "type": "album",
          "id": "alb-3",
          "title": "Lantern Hours",
          "subtitle": "Cinder Lantern",
          "artUrl": "/api/v1/art/alb-3?w=320&v=tag-alb-3"
        },
        {
          "type": "album",
          "id": "alb-4",
          "title": "Quiet Geometry",
          "subtitle": "Dove Static",
          "artUrl": null
        },
        {
          "type": "album",
          "id": "alb-5",
          "title": "Orchard Static",
          "subtitle": "Ember Orchard",
          "artUrl": "/api/v1/art/alb-5?w=320&v=tag-alb-5"
        }
      ]
    }
  ],
  "fallback": { "label": "All albums", "href": "/library/albums" }
}
```

`continue` is `null` when nothing is in progress; do not emit an empty
continue shelf. When non-null, it has the full shape above; `albumId` and
`artUrl` can be null. `positionMs` is track-relative and `id` equals
`trackId`. `shelves` never
contains `kind:"continue"`. `reason` is a string for shelves with computed
evidence (including `recently_played`) and `null` for state shelves without one.
`items` has 4–24 entries: the state shelves (`recently_added`,
`recently_played`, `liked`) carry up to 24 items, and the personalized and
`genres` shelves carry up to 16. A shelf appears once it has four eligible
items. Maximum 7 shelves. No duplicates across shelves; the earlier shelf
wins. The example above is one four-card shelf. `fallback`
is always present, and a cold-start or empty Home shows it even when `shelves`
is empty.

Shelf kinds and their evidence:

| `kind` | Items | Reason and signals |
| --- | --- | --- |
| `recently_added` | tracks | `reason:null`; newest album-added first, then album ID, disc, track number, title, and track ID. |
| `recently_played` | tracks | `Played recently.` and `Played recently`; newest play first by event time, then event ID descending. Skip events are ignored and a track appears once. |
| `liked` | tracks | `reason:null`; favorites sorted by title. Omitted below four favorites or when a hidden item removes it. |
| `because_artist` | albums | `Because you played {artist}.` plus a 30-day completed-play count and the shared genre actually computed, e.g. `Shares Ambient Pop`. |
| `more_like` | tracks | `More like “{newest played track}”.`; `signals` are the strongest computed contribution texts. |
| `rediscover` | tracks | `Back into your library.`; signals `Not played in at least 3 months` and `From tracks you played before`. |
| `top_artists` | tracks | `Your top artists this month.`; signal is the real 30-day play count, e.g. `12 plays in the last 30 days`. |
| `new_for_you` | tracks | `New for you.`; signals `Added in the last 30 days` and `Fits your listening`. |
| `genres` | genres | `reason:null`; every genre with at least one visible album. |

`more_like`, `rediscover`, `top_artists`, and `new_for_you` require the
taste profile and at least five starts. They are omitted, never fabricated, when a track or the
required four eligible items do not exist. The hyphenated shelf IDs are
`more-like`, `top-artists`, and `new-for-you`; `rediscover` matches its kind.
Shelf `signals` on personalized shelves are computed facts for the items shown;
do not reuse a canned string that the engine did not derive.

### `GET /recommendations/similar?trackId=…&exclude=…&limit=10&include=tracks`

Seed-based neighbours. `exclude` is an optional comma-separated list of up to
100 track IDs (active queue and recent history). `limit` defaults to 10 and is
capped at 10. `include` is optional; the only accepted value is `tracks`; any
other value is `400 invalid_request`. Candidate retrieval and ranking are local
and explainable: the fixed seed scorer contributes genre, era, album artist,
track artist, favorite, and completion evidence; the hybrid layer adds content
similarity, own-session co-occurrence, and the stored per-user profile. A
missing genre, album artist, or track artist is neutral: it does not exclude a
candidate by itself. A candidate with no computed signal is dropped rather than
given an invented reason. Both similar and next apply the same exclusions: seed
and its album, the current queue, the last 10 distinct played tracks, tracks
with history in the past six hours, and tracks or albums marked
`less_like_this`. Results cap each album at one track and each artist at two.
When a profile exists, similar and next keep the fixed seed scorer's top five
in their existing order and use the profile only to re-rank the tail; the
surface never displaces a proven top-five seed match with a weaker personal
one. Retrieval is bounded to 30 candidates (`limit × 3`, capped at 30) so the
request path stays within its latency budget. Both endpoints return this shape:

```json
{
  "items": [
    {
      "type": "track",
      "id": "trk-106",
      "title": "Salt Glass",
      "subtitle": "Brine Harbor · Tidal Notions",
      "artUrl": "/api/v1/art/alb-2?w=320&v=tag-alb-2",
      "reason": "More like “Glass Meridian”.",
      "signals": ["Shared genre: Ambient Pop"]
    }
  ],
  "generatedAt": "2026-12-08T10:00:00Z"
}
```

All fields are required; only `artUrl` may be null. `generatedAt` is a
UTC timestamp. `reason` and `signals` describe each result, not the response
as a whole. Return `items: []` when no candidate qualifies.

`signals` are computed contribution texts. `Often played through` appears only
when the track has at least two completes and a completion rate of at least
0.5; one complete is described as `You usually finish this`, not as a repeat.
A missing genre or year removes only that explanation; it never fabricates a
signal or blocks an otherwise supported candidate.

With `include=tracks`, every item also carries a full `track` object in the
same shape as a Track DTO, used by the desktop **Related** tab so a row can be
played or queued without an extra `/tracks/{id}` fetch:

```json
{
  "items": [
    {
      "type": "track",
      "id": "trk-106",
      "title": "Salt Glass",
      "subtitle": "Brine Harbor · Tidal Notions",
      "artUrl": "/api/v1/art/alb-2?w=320&v=tag-alb-2",
      "reason": "More like “Glass Meridian”.",
      "signals": ["Shared genre: Ambient Pop"],
      "track": {
        "id": "trk-106",
        "title": "Salt Glass",
        "artist": { "id": "art-2", "name": "Brine Harbor" },
        "album": { "id": "alb-2", "title": "Tidal Notions" },
        "discNumber": 1,
        "trackNumber": 2,
        "durationMs": 232000,
        "genres": [{ "id": "gen-1", "name": "Ambient Pop" }],
        "favorite": false,
        "played": true,
        "playCount": 3,
        "lastPlayedAt": "2026-12-07T18:00:00Z",
        "addedAt": "2026-05-01T00:00:00Z"
      }
    }
  ],
  "generatedAt": "2026-12-08T10:00:00Z"
}
```

Without `include`, the response is byte-for-byte the previous shape: no
`track` key. `include=tracks` is additive and changes no other field. If a
ranked candidate disappears between ranking and DTO construction, omit that
item rather than returning `track:null`; the panel simply shows fewer rows.
The Related panel asks for `limit=8` and passes the active queue in `exclude`
(existing cap 100). `GET /recommendations/next` does not accept `include` in
Phase 1.5.

### `GET /recommendations/next?seedTrackId=…&exclude=…&limit=10`

Queue continuation with the same item shape and the same exclusion set as
similar. `exclude` is optional and capped at 100. The client appends these
only when the queue is exhausted.

### `POST /recommendations/feedback`

```json
{
  "feedbackId": "fb_2c9…",
  "shelfId": "because-artist-art-1",
  "itemId": "alb-2",
  "action": "less_like_this"
}
```

`action` is `less_like_this` or `dismiss_shelf`. `feedbackId` makes the write
idempotent: a repeated ID returns `204` without a second effect. Feedback lasts
30 days and is stored locally; it is never sent to a third party.

### `POST /history/events`

```json
{
  "events": [
    {
      "eventId": "evt_7f3c…",
      "trackId": "trk-101",
      "albumId": "alb-1",
      "artistId": "art-1",
      "event": "complete",
      "positionMs": 214000,
      "source": "album",
      "at": "2026-12-08T10:04:00Z"
    }
  ]
}
```

`event` is `start`, `complete`, or `skip`; `source` is `album`, `search`,
`queue`, `shelf`, or `download`. `eventId` is required and deduplicated;
re-sending an event is a no-op. Maximum 50 events per request. Returns `204`.
The client flushes on track change and reconnect. `at` is optional; the server
uses its clock when absent. There is no history-clear UI or endpoint in
Phase 1. Signing out clears the client's account-scoped caches and the session,
but the server keeps this account's listening history, feedback, resume
position, and derived recommendation state. Only an explicit account
deletion/clear action removes them; no such UI or route ships yet. Never claim
that logout deletes history.

## Client queue model (Phase 1.5)

The queue, shuffle, repeat, volume, and play context are client state. There is
no queue API. One `<audio>` element lives above the router; every control
changes that element through the player store. A route change never creates a
second element or restarts audio. Party member snapshots carry a server-side
copy of the sanitized play context and accept it in queue seeds/batches; the
same sanitizer applies to Devices play context (see [Play context](#play-context)).

### Play context

```json
{
  "kind": "playlist",
  "id": "pl-3f9a1c2b7d4e",
  "title": "Late Night",
  "href": "/playlist/pl-3f9a1c2b7d4e"
}
```

`kind` is one of `album`, `playlist`, `search`, `shelf`, `songs`, `liked`,
`artist`, `genre`, `download`, `similar`, or `queue`. `id` and `href` are
optional. The Now Playing crumb shows `title`, falling back to `Queue`.
Context is stored with the queue JSON and restored with it; a stale `href` may
404, which is a normal route state. Server-side sanitization (Devices and
Party) keeps only those kinds (an unknown kind makes the context `null`),
bounds `title` and `href` to 200 runes and `id` to 128 characters of
`[A-Za-z0-9_-]`, and keeps `href` only as a root-relative app path (absolute,
protocol-relative, whitespace/control-character and backslash values are
dropped). Party stores the sanitized context with the room (persisted) and
shows it only to members, never to guests.
Callers set:

| Source | kind | title | href |
| --- | --- | --- | --- |
| Album | `album` | album title | `/album/{id}` |
| Playlist | `playlist` | playlist name | `/playlist/{id}` |
| Search | `search` | `Search` | `/search` |
| Home shelf | `shelf` | shelf title | `seeAll` or none |
| Downloads | `download` | `Downloaded` | `/library/downloads` |
| Related / Play similar | `similar` | `Similar to “<track>”` | none |
| Queue / track | `queue` | `Queue` | `/queue` |

`replaceUpcoming(tracks, context?)` replaces only the items after the current
index, keeps the current track, stream, and position, clears shuffle restore,
and does not call `/playback/start`. Play similar and Related “Play all” use it
when the seed is current; otherwise they start a new queue.

With no current item, **Play next** and **Add to queue** make the first added
song the current, not-playing item instead of starting playback. A later
explicit Play starts it, and the queue survives a reload in that paused state.
Stored play-context `href` values are kept only when they are root-relative app
paths; absolute, protocol-relative, control-character, or backslash-smuggling
values are dropped. The context title still renders.

### Shuffle

`shuffle` is device-local (`localStorage` key `music.shuffle`, default false),
not account data and not synced. Turning it on keeps the current track and the
already-played prefix, and randomizes only the upcoming items. The queue shows
the shuffled order; what is visible is what plays. Keep a snapshot of the prior
upcoming items; turning shuffle off restores that order only if the upcoming
set has not been manually edited since. Manual add/remove/move clears the
snapshot. Appended items (autoplay continuation or explicit add) stay appended
in arrival order; never insert them into random positions.

### Repeat

`repeat` is `off`, `all`, or `one`, device-local (`music.repeat`, default
`off`).

- `off`: natural end advances; with no next item, autoplay continuation runs
  when enabled, otherwise playback stops.
- `all`: natural end wraps to index 0 of the current order and keeps playing;
  autoplay continuation does not run. Do not reshuffle on wrap.
- `one`: natural end replays the current track from 0; manual Next still
  advances; autoplay continuation does not run.

`next()` always advances. `previous()` is unchanged. With repeat `one` and no
upcoming item, Next is disabled because repeat one only affects the natural
end. Repeat one records a new history `start` per loop in Phase 1.5; the
resulting play-count inflation is accepted and noted, not hidden.

### Volume

`volume` (0–1, default 1), `muted` (default false), and `volumeBeforeMute`
(default 1) are device-local (`music.volume`, `music.muted`,
`music.volumeBeforeMute`). Apply them to the single `<audio>` element on
attach and on change. Slider step is 1 (0–100). Moving to 0 sets muted; moving
up unmutes; mute toggles and restores the last non-zero volume. Do not route
audio through Web Audio: iOS Safari ignores `HTMLMediaElement.volume`. On
coarse pointers hide the volume slider but keep a 44 px mute button; treat a
desktop-set 0 as muted and restore to 1 on unmute.

### Party room lease

While a Party room lease is active, shuffle, repeat, seek, and personal
transport are inert with `aria-disabled` and the copy “Party Room is
controlling playback.” Volume stays enabled because it is local output. The
personal queue is not mirrored into the room and the room queue is not merged
into it. On release, the saved device-local shuffle and repeat state resumes.
No new component may access the `<audio>` element directly.

### Saving the queue

Save uses the current track plus the upcoming items, capped at 500, and calls
`POST /playlists`; see [Save queue](#save-queue). Already-played items are not
saved. Playback does not change while saving.

## Downloads (Phase 2)

Track and album manifests and rendition bytes require a Jellyfin account
with content downloads enabled. A visible source can be played without
permission to download it; the download endpoints then return
`403 item_forbidden`.

Downloads are not part of the Phase 1 vertical slice. The routes are the Phase 2
contract; do not stub them as working features. Until the pinned real Jellyfin
gate passes, Phase 2 prototype downloads are limited to direct-playable
sources; `contentType` reflects the actual rendition, and the AAC/M4A artifact
path is gated, not promised.

### `GET /downloads/tracks/{trackId}`

The track and album manifest routes accept repeated or comma-separated
`audioFormats` tokens (`mp3`, `aac-adts`, `aac-mp4`, `alac-mp4`, `flac`,
`opus-ogg`, `vorbis-ogg`, `opus-webm`, `pcm-wav`) naming what the device can
play offline. The server stores the original bytes unchanged when the device
can play the original (for example Opus/OGG), otherwise a Jellyfin-converted
MP3 when the device declares MP3 and the source supports transcoding.
`contentType` is the original type or `audio/mpeg` for a conversion, and the
file response matches it. An absent parameter keeps the legacy behaviour
(direct MP3/AAC only); an explicit empty parameter means the device declares no
playable direct format. `415 unsupported_media` means neither an original the
device can play nor an MP3 conversion is available. Clients should request the
manifest before creating a download job, so an unsupported track shows an
inline reason and leaves no failed job behind.

`200` when ready:

```json
{
  "state": "ready",
  "trackId": "trk-101",
  "renditionId": "rnd_9f2c…",
  "title": "Glass Meridian",
  "artist": { "id": "art-1", "name": "Aster Vale" },
  "albumId": "alb-1",
  "disc": 1,
  "no": 1,
  "durationMs": 214000,
  "art": {
    "id": "alb-1",
    "version": "tag-alb-1",
    "url": "/api/v1/art/alb-1?w=640&v=tag-alb-1"
  },
  "bytes": 8123456,
  "sha256": "9f2c…",
  "etag": "\"trk-101-9f2c\"",
  "contentType": "audio/mpeg",
  "url": "/api/v1/downloads/renditions/rnd_9f2c…/file"
}
```

`art` is nullable when the album has no cover. `202` while an artifact is
preparing: `{ "state": "preparing", "trackId": "trk-101", "retryAfterMs": 1500 }`.
A visible track with no eligible source returns `415 unsupported_media`. An
absent or hidden track returns `404 not_found`. A track whose artifact
preparation exhausts the server's retry budget returns `502 server_bad_response`.
When preparation capacity is full, the server returns `202 preparing` without
starting work or counting an attempt. Honor `retryAfterMs`.

Both manifest routes reject a browser-reported cross-site request before any
preparation work: a `Sec-Fetch-Site` value other than empty, `same-origin`,
`same-site`, or `none` returns `403 forbidden`. A ready track manifest rechecks
the live library and item visibility; a track hidden since the catalog read is
`404 not_found`.

### `GET /downloads/albums/{albumId}`

```json
{
  "state": "complete",
  "albumId": "alb-1",
  "title": "Glass Meridian",
  "artist": { "id": "art-1", "name": "Aster Vale" },
  "year": 2024,
  "art": {
    "id": "alb-1",
    "version": "tag-alb-1",
    "url": "/api/v1/art/alb-1?w=640&v=tag-alb-1"
  },
  "tracks": [
    {
      "trackId": "trk-101",
      "renditionId": "rnd_9f2c…",
      "disc": 1,
      "no": 1,
      "title": "Glass Meridian",
      "artist": { "id": "art-1", "name": "Aster Vale" },
      "durationMs": 214000,
      "bytes": 8123456,
      "sha256": "9f2c…",
      "etag": "\"trk-101-9f2c\"",
      "contentType": "audio/mpeg",
      "url": "/api/v1/downloads/renditions/rnd_9f2c…/file"
    }
  ],
  "missing": []
}
```

`tracks` is ordered by `(disc, no, title, trackId)`. Duplicate disc/track
positions are preserved and ordered by title then track ID; do not drop either.
`state` is `complete` when every available track is ready, or `partial` when
some tracks are permanently unavailable. `missing` is an array of
`{trackId, disc, no, title, durationMs, reason:"unavailable"}` in the same order;
those rows stay in the album UI, disabled. Before a ready manifest is returned,
the server rechecks the live album and every ready track in bounded batches; a
track hidden since the catalog read becomes a `missing` row and the manifest is
`partial`. `202` with
`{state:"preparing", albumId, retryAfterMs}` while artifacts are still being
generated. The client persists the manifest only after `state` is `complete` or
`partial`.
A transient preparation failure stays retryable while preparation is pending;
exhaustion returns `502 server_bad_response` for the request. It does not mark
that track permanently unavailable in the album.

### `GET|HEAD /downloads/renditions/{renditionId}/file`

Session-bound bytes. Returns `200` or `206` with exact `Content-Length`,
`Accept-Ranges: bytes`, a strong `ETag`, `X-Music-SHA256`, and
`Cache-Control: private, no-store`. Supports `Range` and `If-Range`; a
mismatched `If-Range` returns `200`, and an unsatisfiable range returns `416`
with `Content-Range: bytes */total`. `409 rendition_preparing` with
`Retry-After` while the artifact is not ready; `404` if the track is
unavailable or hidden. `410 track_unavailable` means that rendition no longer
matches the selected source; fetch a fresh manifest for the affected track.

The account download policy and app session are checked live on every request.
The first non-zero Range part and every manifest recheck the library and item
visibility live; later parts may reuse a 30 s per-(app session, track, source,
validator) authorization result. That cache only skips the visibility checks,
never the account policy. The digest is produced when the artifact is prepared
and served from metadata; the client verifies it after assembling the parts,
and the file route does not re-hash the bytes.

The client validates every `206` before writing: `Content-Range` start/end and
total match the request and manifest length, `Content-Length` equals the range
length, and the `ETag` matches the manifest. Any mismatch aborts that track; a
`416` or stale manifest is refreshed and only the affected track is
invalidated.

## Health

`GET /healthz` and `GET /readyz` are **root-relative** (`/healthz`, `/readyz`),
unauthenticated, and never under `/api/v1`.

`/healthz` returns `200 {"status":"ok"}` for process liveness only. `/readyz`
returns `200 {"status":"ok","checks":{"database":"ok","jellyfin":"ok"}}` or
`503 {"status":"degraded","checks":{"database":"ok","jellyfin":"unreachable"}}`.
Neither route returns a URL, version detail, or token.

## Not exposed

The app never exposes `/Users/New`, `/Users/{id}/Policy`, `/Library/*`,
`/Plugins`, `/Auth/Keys`, `/System/*` administration, delete/refresh routes, a
generic URL proxy, or an arbitrary `parentId` passthrough. There is no
"call any Jellyfin endpoint" route. The session cookie is the entire
authorization boundary for the app API.

## Fixture boundary

The contract is the boundary; there are no shared generated types.

- **Frontend fixture app:** `fixtures/app` is a small HTTP server that
  implements `/api/v1` exactly. The frontend dev server proxies `/api` to it so
  the browser stays same-origin and cookies/CSRF behave as in production.
  `VITE_API_MODE=fixture` selects it; it is not an in-process object mock.
- **Backend fake Jellyfin:** `backend/internal/jellyfin/fake` is an `httptest`
  HTTP server. Backend tests point `MUSIC_JELLYFIN_URL` at it and assert the
  exact upstream query parameters, headers, visibility, and media ranges.
- **Canonical seed:** `fixtures/seed/library.json`, validated by
  `docs/fixtures.schema.json`. It contains 6 artists, 6 albums (one multi-disc),
  24 tracks, 4 genres, 2 users, 2 favorites per user, a duplicate disc/track
  position, a hidden album and hidden track for user B, a missing-art album,
  a long title, a non-Latin title, and enough candidates for similar and next.
- **Stable aliases:** `lib-music`, `art-1`…`art-6`, `alb-1`…`alb-6`,
  `trk-101`…`trk-124`, `gen-1`…`gen-4`, `usr-a`, `usr-b`. They are fixture
  aliases, not production hashes.
- **Separate fake upstream IDs:** `fakeUpstream` in the seed maps app IDs to
  `person-*`, `jf-album-*`, `jf-track-*`, `jf-source-*`, and `jf-user-*`.
  Fake Jellyfin person IDs deliberately differ from app `art-*` IDs, so a test
  fails if the code assumes `/Persons` IDs. No upstream ID appears in an app
  response.
- **Phase 0 parity:** schema + seed validate; both HTTP fixtures load the same
  seed and emit the same stable app IDs; scenario expectations are asserted.
- **Phase 1 composed parity:** frontend calls the Go API, Go calls fake
  Jellyfin; the frontend fixture app is not in that path. The real handler,
  projection, visibility guard, and playback state machine are exercised.
- **Review gate:** an independent reviewer checks both HTTP fixtures against
  this document and `docs/FIXTURES.md` and signs off before Phase 1 product
  features start. After that, change this file first, then both
  implementations.

## Radio integration contract

The integrated station is served at `/radio`. Station JSON and events use
`/api/v1/radio/`; live media uses `/radio/live/`. These prefixes belong to the
Radio subsystem. Within them the existing Radio wire contract applies: the
initial `GET /api/v1/radio/state` snapshot, SSE `events`, playback negotiation,
session-bound media, votes, and artwork. Every URL returned by the
station, including playlist segment URLs, stays on the Music origin and in
the Radio namespace.

`GET /api/v1/radio/availability` returns the current `{enabled, public}` booleans
without creating a session or revealing station content. It is available
when the station is disabled, has `Cache-Control: no-store`, and lets the
Music shell omit station navigation on deployments without Radio.

The station can be disabled. When enabled, anonymous access is off by default:
every station request then requires a valid Music session, including stream
negotiation, artwork, playlists, segments, events, and mutations. The HTML
route may show a sign-in prompt; it carries no private station payload.
Turning public access on permits standalone Radio listeners. Their station
session and CSRF token authorize neither Music nor station administration.
The initial station state can establish a listener session. Station access
does not change the existing authorization rules for Music, Devices or Party.

`GET /api/v1/radio/settings` and `PUT /api/v1/radio/settings` are available
only to a signed-in Jellyfin administrator when the station is enabled.
Both return `{public}`. `PUT` takes `{"public":true|false}` and requires the
Buzz session's normal CSRF and origin checks. The value persists across
restarts. Turning it off cancels active anonymous requests, including live
audio and events; signed-in listeners stay connected.

`GET /api/v1/radio/tracks/{trackID}/library-track` requires a Buzz session
even when Radio is public. For a current or recently aired station track
that also exists in the listener's visible library, it returns
`{id, favorite}` with the app track ID and current library favorite.
Unknown, unaired, or invisible tracks return `404 not_found`. The response
is `private, no-store` and never includes an upstream ID. Buzz uses the
existing `/api/v1/tracks/{id}/favorite` endpoint to add or remove this
track from Liked Songs, including the existing recommendation update.
Station votes are separate from library favorites. Buzz does not expose the
legacy station likes or reactions endpoints.

### Radio as a Party source

The host can switch a Party's listening source with
`PUT /api/v1/party/rooms/{roomId}/settings` and `{revision, source}`. Valid
sources are `queue` (the default for existing rooms) and `radio`. Apply the
existing settings authorization and revision checks. Switching to Radio
requires an enabled station; otherwise the current source stays in effect.

Party snapshots include `source` and the caller-specific
`radioListeningAllowed`. A guest Party session does not authorize Radio
listening, even when the station can be reached through an independent public
Radio session.

Selecting Radio pauses the existing Party music queue at its current position,
closes queue audio streams, and suspends queue auto-advance. Party queue
transport writes are rejected while Radio is selected. Returning to `queue`
restores the same queue and paused position. Radio listeners only control their
own audio; a Party source change does not control the station or its votes.

### Radio on another device

Station-capable Music clients advertise `capabilities.supportsStation` when
registering and on heartbeat. `/devices/me/claim` accepts `mode: "adopt"` and
`station: {kind: "station", playing: false}` to select Radio on explicit
local intent. A selected station is returned separately as `station`; the
existing personal playback record remains frozen and paused. Station
selection is not restored after server restart.

An existing Devices transfer derives its source from the active lease. For
Radio, the command contains the station selection and pending proof window
without personal queue fields, position, or stream credentials. The target
opens its own live stream, or selects the station paused without starting
audio. It proves ownership with the selected client, pending epoch, command
ID, `station`, and `audible` fields on `/devices/me/state`. Only matching
proof fences the source. Blocked, cancelled, expired, or superseded attempts
leave the source selected. Station transport commands never change the
station program.
