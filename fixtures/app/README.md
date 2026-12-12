# Fixture app

A small Node HTTP server that implements the app's `/api/v1` contract from
`docs/API.md` on top of the canonical shared seed at
`fixtures/seed/library.json`. It has no npm dependencies.

```sh
node fixtures/app/server.mjs
```

Defaults to `127.0.0.1:4310`. `FIXTURE_HOST`, `FIXTURE_PORT`, and `FIXTURE_SEED`
override them. The frontend's `npm run dev:fixture` proxies the same origin to
this server.

## Seed boundary

The server does not carry a catalog of its own. `seed.mjs` loads and validates
the shared seed and exposes it as in-memory app records. `model.mjs` derives the
API DTOs and scenario behavior; `media.mjs` synthesises deterministic PNG
artwork and silent MP3 audio so the fixture has no binary media to commit.

The seed's app IDs (`art-*`, `gen-*`, `alb-*`, `trk-*`, `usr-*`, `lib-music`)
are served directly for catalog identity. `fakeUpstream` is treated as the
upstream mapping only: playback returns an opaque `src-*` alias, and no
`person-*`, `jf-*`, or upstream item ID is exposed as an app identity.

Fixture-only auth details, derived from the seed users:

- username: the user's `username` if present, otherwise the lowercased display
  name with spaces replaced by `-` (`Demo A` → `demo-a`, `Demo B` → `demo-b`);
- password: `fixture` unless the seed or `FIXTURE_PASSWORD` sets one;
- Quick Connect uses the seed scenario flow (`qc-flow-1`, `482913`) for the
  first start, auto-authorizes after one second, and is idempotent.

## Behavior notes

- Cookies are `__Host-music_session` and `__Host-music_qc`, `Secure`,
  `HttpOnly`, `SameSite=Lax`, `Path=/`. The browser needs HTTPS or a secure
  localhost context. `FIXTURE_INSECURE_COOKIE=1` omits `Secure` for raw HTTP
  clients; browsers reject `__Host-` cookies without `Secure`, so do not use it
  for browser verification.
- Unsafe methods require an exact `Origin` matching the forwarded host/proto.
  Session-bound unsafe methods also require `X-CSRF-Token` from
  `GET /auth/state`.
- `FIXTURE_PROJECTION_BUILDING=1` makes catalog routes return
  `503 projection_building` with `Retry-After`.
- `createFixtureServer(model)` exposes `revokeUser(userId)` for the
  `session_revoked` scenario; this is a programmatic test control, not an HTTP
  route.
- Audio is generated MP3 frames; `trk-124` remains unsupported and returns
  `415 unsupported_media`, matching the seed. Artwork is generated PNG and
  `alb-4` has no art.
- Home mirrors the Go limits: `recently_added` / `recently_played` / `liked`
  carry up to 24 items, `because_artist` and `genres` up to 16, then removes
  any `type:id` already used by an earlier shelf. A shelf with fewer than four
  items after dedup is omitted.
- Similar and next exclude the seed, its album, the request's `exclude` set
  and the current user's last 10 distinct history tracks before ranking.
- Continue carries `type`, `id`, required `trackId`, nullable `albumId`, title,
  subtitle, art URL, position, and duration.
- `mediaSourceId` is an opaque app alias (`src-*`); the upstream
  `jf-source-*` value is never returned to the client.

## Contract check

```sh
node fixtures/app/test/contract.mjs
```

The script starts a server on an ephemeral localhost port, logs in both users,
and checks Home dedup/minimum, continue wire shape, visibility, search,
artwork, favorites, recommendation DTO and exclusions, empty recommendations,
direct/replaced playback, missing/foreign/replaced progress and stop,
sequence and paused-state idempotency, Quick Connect cookie and lost-response
recovery, downloads, and revocation. It uses only Node built-ins and asserts
the canonical seed's exact Home and recommendation scenarios.

## Public rooms and guests

`party.mjs` implements the room-visibility and guest contract in `docs/API.md`
([Room visibility](../../docs/API.md#room-visibility), [Public rooms and
guests](../../docs/API.md#public-rooms-and-guests)) for the frontend:
capabilities, private (default) and public rooms, the one public link (a signed-in
user joins it as a member, anyone else as a guest), the guest join/session/
snapshot/events/leave routes, the remembered-device identity cookie
(`__Host-music_guest_id`, `GET/PUT/DELETE /party/guest/identity`), the host's
joined list, remove/ban/lift, visibility changes, caps, cookies, CSRF and error
codes. There is no server switch: public rooms are a per-room host choice.
Identities live in memory (the Go service keeps them in SQLite, so they survive a
restart there). Profile names set through `PUT /preferences/profile` are what
other members see; guests see them too, and a member without one appears to guests
as `Listener` (never the sign-in name). `options.partyMaxGuests` is a test hook for the
guest cap; `options.partyRateLimit=false` (or `FIXTURE_PARTY_RATE_LIMIT=0`, which
the Playwright configs set) disables the join limiter for tests that make many
joins from one address. `options.partyMaxRooms` and
`options.partyMaxPublicRooms` (or `FIXTURE_PARTY_MAX_ROOMS` /
`FIXTURE_PARTY_MAX_PUBLIC_ROOMS` when run as a server, which the Playwright
configs set) raise the total and public room caps for long browser runs whose
specs leave rooms open; the defaults stay at the production 16 and 8. Differences from the Go service: the fixture has no
per-host room cap, a private room's default name is `Party room` (Go: the host's display name plus `'s room`), host audio is not admitted as presence, idle expiry uses the
wall clock (10 minutes) and identities do not expire on a fake clock. The contract
test is `test/party-guest-contract.mjs` (imported by `test/contract.mjs`).
