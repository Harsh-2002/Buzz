# Buzz

A Jellyfin music player and live radio station in one app. Buzz runs as one Go
service with an embedded SvelteKit PWA for phones and desktops.

**Status: The prototype includes track and album downloads, a local hybrid
recommendation engine, desktop playlists, Related tracks, and invite-only Party
Rooms. Automated checks use synthetic fixtures; physical-device, real-library,
and background-audio release checks are still pending.**
Both HTTP fixtures load the shared [synthetic library](fixtures/seed/library.json).

## What it is

- **Jellyfin owns the library.** Identity, catalog, favorites, playback
  sessions, and audio come from one Jellyfin server. The app stores a session
  and a private listening history, not a second catalog.
- **Browse and search everything.** Home, Search, and Library with albums,
  artists, genres, and songs; real URLs, filters, and back/forward state.
- **Liked Songs is the personal graph.** Hearts write through to Jellyfin
  favorites. Liked Songs is a permanent, deep-linked Library destination at
  `/library/liked`, never a separate list.
- **Recommendations are local and explainable.** A per-user, decaying taste
  profile, content similarity, own-session co-occurrence, and bounded
  exploration rank similar tracks, queue continuation, and Home shelves with a
  visible reason. Artists and genres use app-owned opaque IDs from a bounded
  visible-library projection, not `/Persons` IDs. No cloud profile or
  telemetry.
- **Listening together is private by default.** Party Rooms synchronize a shared
  queue for signed-in Jellyfin listeners, with host controls and per-member
  audio negotiation, and grant no extra catalog permissions. A host can make one
  room **public**: anyone with its link can follow it, a signed-in Jellyfin user
  as a normal member and a person without an account as a listen-only guest who
  is remembered by name on that device. A guest has no Jellyfin session or
  catalog; the host can also turn on phone listening so guests hear the room's
  current and next songs on their own devices (off by default).
- **Play on any of your devices.** Signed-in devices of one account see each
  other in **Devices** (“Play on …”): one device plays audibly, the others
  are remotes — pause, seek, change track, edit the shared queue, and move
  playback between devices with the listen counted once. Opening the app
  never steals playback; explicitly playing elsewhere takes over.
- **Tune in to live Radio.** Listen and vote in Buzz, move the station to
  another device with Play on, or choose it as the source for a Party. Operators
  can optionally open `/radio` to listeners without a Jellyfin account.
- **Desktop playlists are Jellyfin data.** Create, rename, reorder, and share
  playlists without an app-side membership table; reordering is offered only
  while every entry is visible to the listener. Related tracks and a two-pane
  Now Playing complete the desktop workspace.
- **Downloads are first-class in Phase 2.** Single tracks and complete albums
  are stored for offline replay. Downloads shows the durable transfer queue,
  transfer progress, and retry actions; navigation shows active jobs at a
  glance. Offline playback preserves album order and skips unavailable tracks.
- **The shell feels installed.** A persistent player, centered Now Playing
  artwork, System/Light/Dark appearance, stable search results, and safe-area
  handling. Music plays browser-compatible originals and streams a compatible
  MP3 from Jellyfin while it encodes. Offline download support is separate.
- **One calm design system.** Spacing, type, rows, cards, menus and layers
  come from shared tokens and components (see
  [Design tokens](docs/ARCHITECTURE.md#design-tokens)): rem-based text that
  scales with large type, 64 px rows, 44 px targets, and two layout
  breakpoints (600 and 1024 px).
- **Day and night can look different.** In Settings → Appearance, pick Classic,
  Mono, Ocean, or Lilac for each. Miniature players preview the colors. The two
  palettes and the System, Light, or Dark mode follow your account across
  devices (System is the default and follows each device); the sign-in page
  always uses System with Mono.

## Runtime shape

```text
browser (SvelteKit PWA, same origin)
        │  __Host-music_session cookie + X-CSRF-Token
        ▼
Go service ── SQLite (sessions, encrypted token, catalog cache, history,
        │      feedback, recommendation profile/decisions)
        │
        └── Jellyfin HTTP(S) (catalog, audio, favorites, playback)
```

One executable, one data directory, one SQLite writer. Jellyfin is the only
required upstream.

## Documentation

| File | Purpose |
| --- | --- |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Runtime boundaries, auth, playback, recommendations, downloads, PWA shell, verification limits |
| [docs/API.md](docs/API.md) | Phase 1 HTTP contract with concrete JSON, nullability, errors, cookie/CSRF, visibility guard, HTTP fixture boundary; Phase 2 download routes |
| [docs/PLAN.md](docs/PLAN.md) | Phases, parallel ownership, acceptance budgets, browser and device matrix |
| [docs/OPERATIONS.md](docs/OPERATIONS.md) | Container build, private deployment, backup and rollback |
| [docs/FIXTURES.md](docs/FIXTURES.md) | Stable fixture aliases, normalization, fake upstream IDs, scenarios, parity gates |
| [docs/fixtures.schema.json](docs/fixtures.schema.json) | Canonical JSON Schema for the shared seed |
| [fixtures/seed/library.json](fixtures/seed/library.json) | Single synthetic seed for both Phase 0 HTTP fixtures |
| [AGENTS.md](AGENTS.md) | Rules for agents working in this repository |
| [reports/Personal Jellyfin music player.md](<reports/Personal Jellyfin music player.md>) | Research synthesis and design rationale |

## Planned layout

```text
backend/    Go service, Jellyfin client, projection, auth, catalog, playback,
            recommendations, downloads
frontend/   SvelteKit app, player, offline store, service worker
fixtures/   HTTP fixture app and shared fixture JSON
docs/       API, architecture, plan
reports/    Research only; not shipped
```

Backend and frontend may be built in parallel after `docs/API.md` is reviewed.
The frontend runs against a fixture **app HTTP server**; the backend tests
against a fake **Jellyfin HTTP server**. Both are checked against the document
in the parity gate before Phase 1 features start.

## Non-goals for the first release

- No public social features: no public profiles, chat, voting, or public room
  directory. Party Rooms are invite-only and require Jellyfin sign-in, except
  the opt-in, default-off, listen-only guest links described in
  `docs/API.md` (guests get no Jellyfin session or catalog, and hear audio
  only for the current/next entry while the host's phone-listening opt-in —
  also default-off — is on).
- No Jellyfin administration, library scanning, or metadata editing.
- No separate Music account or identity provider. Use Jellyfin username and
  password, or authorize Quick Connect in Jellyfin. This includes signing in to
  Jellyfin Web through its configured SSO provider before approving the code.
- No third-party recommendation service, analytics, or telemetry.
- No claim of Spotify-level similarity, offline permanence, or verified iOS
  background playback.
- No local encoder or download conversion. When Jellyfin cannot supply a
  compatible playback rendition, the player shows an error and a retry action.

## Verification status

`make test` is the committed repository gate: Go tests with the required shared
seed, the Node fixture-app contract (including Home/recommendation parity), and
the frontend type check. `make build` embeds the built UI but is not a browser
test.

The committed Playwright configuration defines one project, Chromium/Desktop
Chrome. Fixture-mode specs run against `fixtures/app`; composed specs run only
when `MUSIC_E2E_ORIGIN` points at the embedded Go service with its synthetic
Jellyfin fixture. No committed project runs WebKit or a real Jellyfin library.
WebKit and household-library checks reported during development used local,
uncommitted configuration and are not reproducible from this repository; they
are not release evidence.

Offline/download specs use the fixture app or a local preview build and
synthetic media; large-catalog pagination uses fixture-only response overrides.

A disposable Jellyfin 12.4.0 API preflight recorded password sign-in for two
non-admin users, Quick Connect approval and recovery, catalog and disc order,
independent favorites, direct-play Range/HEAD and playback reports, and MP3
download manifests and bytes. It also found that Jellyfin's ETag can stay
unchanged when a file is overwritten with the same size and modification time.
That preflight is not a committed browser suite and does not approve
production.

Authenticated listening with a household library, physical iPhone or Android,
background/lock-screen audio, and durable iOS storage remain unverified. See
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md#verification-limits) for the exact
limits and the tests that must replace them.

The Phase 1.5 desktop features (playlists, Related tracks, device-local queue
state, and two-pane Now Playing) are implemented. Committed specs under
`frontend/tests/` exist for them in fixture or composed mode where they do not
require a real library; those suite results, not this README, are the evidence.
Physical-device and real-library verification remain pending.

## Run the composed prototype locally

From a disposable development checkout, install the frontend dependencies
with `npm ci` in `frontend/`, then run `make build` from the root. Run the
embedded player against the synthetic Jellyfin fixture:

```sh
MUSIC_FIXTURES=1 MUSIC_FIXTURE_SEED="$PWD/fixtures/seed/library.json" \
  MUSIC_DATA_DIR="$(mktemp -d)" ./backend/music
```

Open `http://127.0.0.1:8090` and sign in as `Demo A` with the synthetic
password `fixture-usr-a`. The browser uses the Go API on the same origin;
the Go service contacts the local fake Jellyfin over HTTP.

With that binary running, use
`MUSIC_E2E_ORIGIN=http://127.0.0.1:8090 npm test -- tests/phase1.spec.ts`
from `frontend/`. Restart the fixture binary with a fresh temporary data
directory before running `tests/shell.spec.ts` the same way. The two suites
sign in repeatedly as the same test user and would otherwise hit the Go
API's login rate limit. See [frontend setup](frontend/README.md) for browser
prerequisites and standalone fixture mode.

`MUSIC_ADDR` defaults to `127.0.0.1:8090`. If the browser uses a different
origin, set `MUSIC_PUBLIC_ORIGIN` to that exact scheme and host (including
port, if applicable). A configured `MUSIC_JELLYFIN_URL` and fixture mode
are mutually exclusive. The Music library is selected automatically, and the
**Open Jellyfin Web** shortcut on the Quick Connect code screen is derived from an
HTTPS `MUSIC_JELLYFIN_URL`. Music does not use the Jellyfin OIDC client secret or
change its redirect settings. The whole configuration surface is five variables
plus the development-only fixture pair; see [Operations](docs/OPERATIONS.md#production-configuration).

## Docker and production

The multi-stage `Dockerfile` builds the SvelteKit app, embeds it in the Go
binary, and runs it as nonroot (uid 65532) on port 8090. Set
`MUSIC_JELLYFIN_URL`, `MUSIC_PUBLIC_ORIGIN`, and `MUSIC_TRUSTED_PROXIES`
(behind a proxy), and bind-mount a writable `/data` owned by uid 65532.
Health is `GET /healthz` (liveness) and `GET /readyz` (database and Jellyfin
readiness); see [Operations](docs/OPERATIONS.md) for deployment and backup.

## Development rules

- Use a disposable Jellyfin instance and generated test tones; never the
  household library.
- Use the microsandbox for dependency installs and integration tests when the
  host should stay clean.
- From the repository root, `make test` runs the Go tests with the required
  shared seed, the app HTTP fixture contract checks, and the frontend type
  check. `make build-frontend` builds the frontend; `make build` embeds it
  in `backend/music`.
- Phase 0 scaffold and HTTP fixtures may start after plan/API approval; Phase 1
  product features wait for the parity gate.
- Never commit credentials, tokens, cookies, media, databases, or generated
  builds.
- Do not commit or push without the owner's instruction.
