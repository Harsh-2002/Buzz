# AGENTS.md

## Read first

1. `README.md`
2. `docs/ARCHITECTURE.md`
3. `docs/API.md`
4. `docs/PLAN.md`

Phase 0 fixture parity passed independent review. Phase 1 implementation may
proceed under `docs/PLAN.md`; composed verification is still required for its
exit. The canonical schema and seed are `docs/fixtures.schema.json` and
`fixtures/seed/library.json`.

## Ownership

- Backend agents own `backend/**`. Frontend agents own `frontend/**`.
- Never edit the other side's files. Do not import across the boundary.
- Shared files — `docs/API.md`, `docs/ARCHITECTURE.md`, `docs/PLAN.md`,
  `README.md`, `AGENTS.md`, root `Makefile`, `Dockerfile`, `compose.yaml`, CI —
  require parent approval.
- Change `docs/API.md` before either implementation when the contract changes.
  Then update both fixtures and both sides together.
- One agent per file set. Do not let parallel agents write the same files.

## Contract and fixtures

- `docs/API.md` is the authority for paths, JSON, errors, cookies, CSRF, and
  status codes.
- The frontend owns `fixtures/app`, an HTTP server implementing `/api/v1`,
  and runs it through the same-origin dev proxy. It is not an in-process mock.
- Backend tests own `backend/internal/jellyfin/fake`, an HTTP fake Jellyfin,
  via `MUSIC_JELLYFIN_URL`.
- Shared seed JSON lives under `fixtures/seed/**` and needs parent approval.
- The schema is `docs/fixtures.schema.json`; the seed is
  `fixtures/seed/library.json`. Do not fork either into a side fixture. Stable
  app aliases and fake upstream IDs are documented in `docs/FIXTURES.md`.
- Fake Jellyfin artist/person IDs deliberately differ from app `art-*` IDs; a
  test must fail if the code assumes `/Persons` IDs.
- Keep the seed IDs: `lib-music`, `art-1`…`art-6`, `alb-1`…`alb-6`,
  `trk-101`…`trk-124`, `gen-1`…`gen-4`, `usr-a`, `usr-b`.
- A fixture that disagrees with the document is a bug in the fixture.

## Product invariants

- Jellyfin owns identity, catalog, favorites, and audio. Do not create a second
  catalog or a local likes list.
- Artist IDs are app-owned opaque `art-*` values from the visible-library
  projection; never use `/Persons` IDs. Genre IDs are opaque `gen-*` values
  mapped server-side to verified names.
- Verify item type, library membership, and current-user visibility before every
  ID read, mutation, stream, filter, or seed.
- Liked Songs is the permanent `/library/liked` route backed by
  `GET /tracks?favorite=true`, written through to Jellyfin.
- Personal recommendations must have a reason and signals. If the reason cannot
  be computed, omit the shelf.
- Recommendations are local and explainable. No cloud profile, telemetry, or
  Spotify-parity claim.
- One `<audio>` element. Route changes must not restart playback.
- Queue and player state are continuous across routes and reloads. No autoplay
  on launch.
- Prefer direct play. When Jellyfin permits transcoding, stream a compatible
  MP3 as Jellyfin encodes it. Show playback failures in the player.
  A playback fallback does not make a track downloadable.
- A stream `ps` is bound to the app session, track, source, and timebase.
  Progress/stop writes are sequenced and idempotent.
- Downloads are ordered manifests over shared renditions. One blob per
  rendition; album status derives from verified tracks.
- Validate every 206 start/end/total/length/ETag. A stale validator refreshes
  the manifest and invalidates only the affected track. Hold per-account album
  and per-rendition locks.
- Offline advance skips unavailable tracks and leaves their rows visible and
  disabled. Never silently reorder an album.
- Reserve artwork, title, progress, player, and navigation geometry. A transfer
  or recommendation update must not shift the page.
- Keep previous search results visible while the next query loads.

## Security

- Never expose a Jellyfin token, API key, cookie, password, Quick Connect
  secret, or full upstream URL to the browser, logs, or error bodies.
- Cookie is `__Host-music_session` (`Secure`, `HttpOnly`, `SameSite=Lax`,
  `Path=/`). Mutations require exact `Origin` and `X-CSRF-Token`.
- Server URL is deployment config, not browser input. Do not add a generic
  Jellyfin proxy or arbitrary URL fetch.
- Reject SVG artwork; validate image bytes and dimensions. Do not let the HTTP
  cache or service worker cache protected art URLs; store account-scoped
  app-owned copies with expiry and logout purge.
- Bound JSON, image, and request bodies. Stream audio; do not buffer it in
  memory. Allowlist upstream response headers and refuse redirects.
- Never commit credentials, tokens, media, databases, generated builds, or
  `.env` files. Keys under the data directory are secrets.

## Verification

- Use fixtures for automated checks. The owner explicitly authorized the
  private Music preview to connect to the household Jellyfin for manual testing.
  Never use household credentials or media in automated fixtures.
- Use a pinned disposable Jellyfin 12.x instance with generated sine tones and
  synthetic metadata, two non-admin users, and two tabs for the production gate.
- Use the microsandbox for dependency installs and integration tests when the
  host should stay clean; delete the sandbox when finished.
- Backend: `gofmt -l .`, `go vet ./...`, `go test ./...`, `go test -race ./...`.
- Frontend: `npm ci`, `npm run check`, `npm run build`.
- Browser: Playwright for routes, box checks, stable search, queue continuity,
  reduced motion, forced buffering/pause/disconnect, offline fixtures, and
  CLS/INP measurements.
- Do not claim live Jellyfin, physical iOS, background audio, or durable offline
  storage without the corresponding test. Emulation and fixture-only runs are
  not production proof.
- A failed CLS, INP, or resize gate is a release blocker.

## Git

- Do not commit or push unless the owner asks.
- Do not force-push or rewrite shared history.
- Keep changes scoped. Do not overwrite unrelated work.
