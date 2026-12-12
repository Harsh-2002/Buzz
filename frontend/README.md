# Music frontend

SvelteKit PWA for the Go/Jellyfin music service. The app renders at 320 px
through wide desktop, reserves artwork/player/navigation geometry, and runs
against the HTTP fixture app through the Vite same-origin proxy.

## Scope

Built here:

- Home, Search, Library, Queue, Now Playing, Settings, sign-in, and detail
  routes.
- `/library/albums`, `/library/artists`, `/library/genres`, `/library/songs`,
  `/library/liked`, and `/library/downloads`.
- Password and Quick Connect auth, catalog/search, favorites, recommendations,
  direct playback, queue continuity, Media Session, and the PWA shell.
- Track and album downloads: OPFS audio/artwork, an IndexedDB journal,
  progress/pause/resume/retry, partial albums, deduplication, reference-safe
  removal, and account namespaces.
- Offline cold relaunch playback from downloaded files, including seek, disc
  order, missing-track skipping, and local artwork.

Phase 2 prototype limits:

- Downloads are limited to direct-playable MP3 sources. There is no hidden
  transcode and no lossless claim.
- Chromium is verified. Physical iOS/Android devices, background audio, and a
  real Jellyfin server are not.
- The fixture app and the production preview are test harnesses, not proof of
  the composed Go executable.

## Commands

```sh
# Fixture app (from the repository root, second terminal)
node fixtures/app/server.mjs

# Frontend against the fixture app
cd frontend
npm ci
npm run dev:fixture

# Gates
npm run check
npm run build
npm run test:unit
npm test
npm run test:preview
```

`npm run dev:fixture` sets `VITE_API_MODE=fixture`, which adds Vite dev-server
proxies for `/api`, `/healthz`, and `/readyz` to
`http://127.0.0.1:4310`. Override the target with `FIXTURE_API_TARGET`. The
proxy exists only in the dev/preview server configuration; a production build
contains no fixture switch or mock catalog.

`npm test` starts the fixture app and Vite, then runs the Phase 1 and Phase 2
browser checks. `npm run test:unit` runs the Node unit checks, including the
CSS guard that fails when a `:hover` rule sits outside a hover-capable media
query. `npm run test:preview` builds the production app, serves it with `vite preview`,
and runs the cold-relaunch offline test with the real service worker. Set
`MUSIC_E2E_ORIGIN` to run the same test against an already running embedded Go
origin; that mode starts no fixture or Vite web servers.

```sh
MUSIC_E2E_ORIGIN=http://127.0.0.1:8090 npm run test:preview
```

## Download storage

- Audio is written to OPFS under an account-derived directory in 2 MiB
  checkpoints. Each checkpoint has an explicit `Range` start/end, strict
  `Content-Range`/total/`Content-Length` checks, an exact ETag and content
  type, and is closed before its durable offset is journaled in IndexedDB.
  A legal full `200` restarts at zero and is rebuilt in the same bounded
  checkpoints. Resuming uses `If-Range` and truncates any uncommitted tail
  beyond the last journaled offset.
- Album and track manifests, jobs, part offsets, and artwork metadata live in
  IndexedDB. Jobs are journaled before work starts; an interrupted
  `downloading` job is reset to `queued` on the next launch and resumes only
  from a durable checkpoint. Journal writes resolve only after their IndexedDB
  transaction completes, so a route change or reload after the download is
  acknowledged cannot drop the queued job. The final file is copied only after the complete
  part passes the SHA-256 check.
- Completed track records are shared by individual and album manifests. A
  mark-and-sweep pass removes a blob only when no manifest or active job still
  references its rendition. Removing an album therefore keeps an individually
  downloaded song, and removing that song keeps the album.
- Account keys namespace OPFS and IndexedDB. Signing out revokes object URLs
  but leaves files in place; another account cannot see them. Settings offers
  “Remove downloads” for the current account.
- Web Locks provide a per-account job lock and a per-rendition lock across
  tabs. A localStorage lease is a fallback where Web Locks is unavailable.
- Download status uses a reserved status line and progress row so
  queued/preparing/downloading/failed/completed changes do not resize rows.

## API status handling

Download manifests may return `202 preparing`; the client waits for
`retryAfterMs`. A rendition file may return `409 rendition_preparing` with
`Retry-After`; the client waits and retries the same range. `410
track_unavailable` and `416` invalidate only the affected track, refresh its
manifest, and retry. `415 unsupported_media` fails that download with a clear
message. `404` is shown as unavailable, and `502 server_bad_response` remains
retryable. Range, ETag, content-type, length, total, and SHA-256 mismatches
never produce a verified record. Completed sibling tracks are preserved.

Playback start sends the formats the browser reports it can play. If Jellyfin
transcodes, the player receives the stream as it is encoded and seeks by
restarting it at the desired position. A `415` shows a
persistent playback alert with Jellyfin's message and a **Retry** action; it is
not sent to the transient notification stack. The alert sits above the player
on every route except Now Playing, where it uses the panel instead, so track
metadata and transport controls never move.

## Fixture routes

The fixture app implements the Phase 1 surface in `docs/API.md`, including
auth state, password sign-in, Quick Connect, library/catalog, search, artwork,
favorites, direct playback with Range, progress/stop sequencing, Home,
recommendations, history, and the Phase 2 download manifests behind the same
contract. It reads the canonical seed and scenario expectations from
`fixtures/seed/library.json`. A single unsupported download returns `415
unsupported_media`; an album keeps it as a disabled `missing` row.

## Composed executable run

The same Playwright cases can run against a built fixture-mode Go executable.
This mode starts no Vite server and no Node fixture app; it requires an already
running origin and uses the executable's synthetic credentials by default
(`Demo A` / `fixture-usr-a`).

```sh
# From the repository root, after the embedded UI has been built.
make build
MUSIC_FIXTURES=1 MUSIC_FIXTURE_SEED="$PWD/fixtures/seed/library.json" \
  MUSIC_DATA_DIR="$(mktemp -d)" MUSIC_ADDR=127.0.0.1:8090 \
  MUSIC_PUBLIC_ORIGIN=http://127.0.0.1:8090 ./backend/music

# Second terminal.
cd frontend
MUSIC_E2E_ORIGIN=http://127.0.0.1:8090 npx playwright test
```

`MUSIC_E2E_USERNAME`, `MUSIC_E2E_PASSWORD`, `MUSIC_E2E_SECOND_USERNAME`, and
`MUSIC_E2E_SECOND_PASSWORD` override the fixture accounts. Quick Connect in
this mode exposes a random code;
the test verifies the code and pending state, then cancels it because approving
the flow requires a separate Jellyfin client. Password login covers the rest of
the product cases. Without `MUSIC_E2E_ORIGIN`, `npm test` remains independently
runnable with the Vite proxy and `fixtures/app` webServers.

The repository's own `make build` output has not yet been produced here. A
temporary composed fixture-mode build from the current Go backend plus this
frontend build was exercised for Phase 2 evidence; rerun the commands above
against the final embedded executable before treating it as a release gate.

## Verification notes

`npm test` proves shell geometry (320, 390, 599, 600, 768, 1023, 1024, 1280,
1440), same-origin fixture auth, route continuity, catalog/Liked/Search
rendering, stable previous search results, track/album downloads, dedup,
partial multi-disc ordering, 202/409/410/416/415 handling, digest rejection,
retry, reference-safe removal, and account isolation. The unsupported-format
case intercepts only the target track's `playback/start` response so it stays
a real `415 unsupported_media` in both fixture and composed runs. With
`MUSIC_E2E_ORIGIN`, a composed-only case plays `trk-124` through the
transcoding fallback, checks the app reports `Transcode`, verifies the stream
is seekable `audio/mpeg`, seeks, and confirms the queue stays anchored to that
track.

`npm run test:preview` proves a production build with the service worker
installed, then a cold offline reload, local-art rendering, local playback,
seek, disc/track order, a reload with paused-position restore, and skipping a
missing downloaded track.

The download suite also kills a page during a blocked second range, relaunches,
checks that the resume starts at the 2 MiB durable checkpoint rather than zero,
retains the completed first track, and finishes the album. A separate case
feeds a legal full `200` response through bounded checkpoints.

A temporary composed fixture-mode build (current Go backend plus this frontend
build) passed the earlier download, Phase 1 product, shell, and cross-account
cases. After the bounded-checkpoint change, the crash-relaunch and legal-full-
`200` cases and the `MUSIC_E2E_ORIGIN` preview cold-relaunch case also passed
against that embedded build. The Go login rate limit (10 attempts per 5 minutes
per IP/account) prevents one unbroken multi-group run; restart the fixture-mode
server between groups.

`node fixtures/app/test/contract.mjs` separately proves the fixture HTTP
contract: Home dedup and four-card minimum, continue wire shape, similar/next
DTO exclusions and empty results, direct playback Range behavior, missing/
foreign/replaced session errors, paused-state sequence idempotency, Quick
Connect cookie and lost-response recovery, favorites, downloads, and
revocation.

Neither fixture nor preview tests prove a real Jellyfin server, the composed Go
executable, a physical device, or production PWA behavior.
