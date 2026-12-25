# Operations

This guide covers the production container, its data, health probes, backups,
rollout, and rollback. It does not deploy the service, change DNS or the
reverse proxy, or touch a live Jellyfin server. Those are separate,
owner-authorized steps.

The proposed origin for a future private `l3b` deployment is:

```text
https://buzz.example
```

It has no trailing slash, path, query, or fragment. Set
`MUSIC_PUBLIC_ORIGIN` to that exact value. Any other deployment must use its
own exact HTTPS origin and the same rules.

## Runtime shape

Music is one Go process with the SvelteKit build embedded in the binary. It
uses one writable data directory and one writer per SQLite database. Jellyfin is the only
required upstream; there is no separate database, queue, worker, or local
encoder.

The production image runs as the unprivileged `nonroot` user (UID/GID
65532) from a shell-less Distroless base. The container listens on port 8090,
publishes no host port, and should be reached only through the HTTPS reverse
proxy. Personal listening requires Jellyfin sign-in. Radio can optionally
admit anonymous station listeners without granting them a Music session.

Fixture mode is for development only. The production image excludes fixture
data, reports, and tests, so `MUSIC_FIXTURES=1` is not a production testing
mode.

## Production configuration

All configuration is read from the environment, and only a few values are
needed. Flags are not used by the container entrypoint. Everything else (limits,
timeouts, cache sizes, the recommendation tuning, the Jellyfin Web address, the
Music library) is a constant or derived.

| Variable | Required | Meaning |
| --- | --- | --- |
| `MUSIC_JELLYFIN_URL` | Yes for a real station | Jellyfin base URL. HTTP or HTTPS, with no credentials, query, or fragment. A path prefix is allowed. Redirects are refused. |
| `MUSIC_PUBLIC_ORIGIN` | Yes | Exact browser origin used for mutation `Origin` checks and for public Party links. Only scheme and host are accepted. The default derived from a container `MUSIC_ADDR` is not a production origin, so set this explicitly. |
| `MUSIC_ADDR` | Override only | The binary defaults to `127.0.0.1:8090`; the image sets `0.0.0.0:8090`. An empty host (`:8090`) is rejected. |
| `MUSIC_DATA_DIR` | Override only | The binary defaults to `./data`; the image sets `/data`. |
| `MUSIC_TRUSTED_PROXIES` | Behind a proxy | Comma-separated IPs or canonical CIDRs of the reverse proxies allowed to supply `X-Forwarded-For`. Leave empty for direct connections. Use the exact proxy addresses where possible; do not trust the entire client network. With an `https` origin and no value the service **starts with a warning**: every client would share one set of rate limits. |
| `MUSIC_FIXTURES` | Development only | Development fixture upstream. Leave unset in production. |
| `MUSIC_FIXTURE_SEED` | Development only | Seed path for fixture mode. Requires `MUSIC_FIXTURES=1`; mutually exclusive with `MUSIC_JELLYFIN_URL`. Leave unset in production. |

### Single sign-on (OIDC)

A Jellyfin administrator can configure one external OpenID Connect provider,
such as Pocket ID, under **Settings → Sign-in**. Configuration is stored in
`music.db`; no environment variable or restart is required. Register Buzz as a
confidential (or public PKCE) client with the exact callback URL shown in
Settings, and enable `openid`, `profile`, `email`, and `groups` scopes as
needed. At least one allowed email or group is required before enabling.

Users link their Pocket ID account from **Settings → Account** after signing
in with Jellyfin. Linking and OIDC sign-in use Jellyfin **Quick Connect** to
mint independent Jellyfin devices/tokens, so Quick Connect must stay enabled
in Jellyfin and the reverse proxy must forward the exact `Host` and
`X-Forwarded-Proto` matching `MUSIC_PUBLIC_ORIGIN`. Each OIDC login gets its
own Jellyfin token; signing out does not revoke the stored link credential,
while **Unlink** revokes it. Password login, Quick Connect, and Jellyfin Web
SSO remain available. The OIDC client secret and link credentials are stored
encrypted in `music.db`; back up `music.db` together with `secret.key` and
`token.key`.

### Radio station

Set `MUSIC_RADIO_ENABLED=1` to enable the station. Jellyfin administrators
can turn anonymous listening and voting on or off under **Settings → Playback → Public Radio**,
without a restart. Radio is private by default and this choice is saved in
`music.db`. The station stores its data in `radio/` under
`MUSIC_DATA_DIR`, separately from `music.db`.

On a real upstream, set `MUSIC_RADIO_JELLYFIN_API_KEY_FILE` to the path of the
mounted station credential and `MUSIC_RADIO_JELLYFIN_LIBRARY_ID` to the intended
library ID, or explicitly set it to `all` for all audio. Prefer a dedicated
library for public Radio. `MUSIC_RADIO_JELLYFIN_USER_ID` optionally scopes
that catalog to a Jellyfin user. Radio uses the same `MUSIC_JELLYFIN_URL` and
scheme as Buzz. `MUSIC_RADIO_CROSSFADE_FFMPEG` is an optional helper path
when deploying with FFmpeg.

For a disposable preview, combine `MUSIC_RADIO_ENABLED=1` with
`MUSIC_FIXTURES=1` and the fixture seed. It requires no real station
credential. The station state, SSE and media always require a connection.

To migrate an existing standalone station, rehearse against a copy of its
station data directory. For the cutover, gracefully stop its writer before
copying the station data under `MUSIC_DATA_DIR/radio/` with the correct
ownership. Keep the station database and its identity files together.
The Music database stays where it is. Verify the restored station program,
confirmed Next and votes before redirecting the old public page. Browser
cookies from the old hostname will not follow the redirect; old guest
listeners receive new sessions on the Music hostname. Keep the stopped
standalone data and route configuration available for rollback.

Derived, not configurable: the **Jellyfin Web** address for the Quick Connect
shortcut is `MUSIC_JELLYFIN_URL` plus `/web` when that URL is HTTPS (an internal
`http://` name is no use to a browser, so there is no shortcut for it). The
**Music library** is selected automatically: the account's only Music library is
used. An account that can see several picks the one named exactly `Music`
(ignoring case), otherwise the first in Jellyfin's view order; the choice is
fixed for the same views, nothing is asked of the person signing in, and the
library's name appears in the app. To make a different library the one in use,
name it `Music` or reorder the libraries in Jellyfin.

Malformed addresses, origins, proxy lists, booleans, or incompatible fixture
settings stop startup with a message that names the relevant variable.

**Removed.** An earlier version read more variables: `MUSIC_JELLYFIN_WEB_URL`,
`MUSIC_LIBRARY_ID`, `MUSIC_RECO_MODE`, `MUSIC_RECO_EXPLORATION`,
`MUSIC_RECO_HALF_LIFE_DAYS`, `MUSIC_HISTORY_RETENTION_DAYS`, `MUSIC_PARTY_GUESTS`,
`MUSIC_PARTY_GUEST_LINK_MINUTES`, `MUSIC_PARTY_MAX_GUESTS` and
`MUSIC_PARTY_GUEST_AUDIO`. The current release also retires
`MUSIC_RADIO_PUBLIC`, `MUSIC_RADIO_JELLYFIN_ALLOW_HTTP`, and
`MUSIC_RADIO_JELLYFIN_ALL_AUDIO`. If you previously used the last one, set
`MUSIC_RADIO_JELLYFIN_LIBRARY_ID=all` before upgrading. Buzz ignores removed
and unknown `MUSIC_*` variables and logs their names, never values,
except the test and deploy helpers (`MUSIC_E2E_*`, `MUSIC_REQUIRE_*`,
`MUSIC_CREDIT_*`, `MUSIC_IMAGE`). The server rejects command-line arguments.

A production environment looks like this:

```dotenv
MUSIC_PUBLIC_ORIGIN=https://buzz.example
MUSIC_JELLYFIN_URL=http://jellyfin:8096
MUSIC_TRUSTED_PROXIES=192.0.2.0/24
```

`MUSIC_JELLYFIN_URL=http://jellyfin:8096` is acceptable only because the
container shares a private Docker network with Jellyfin. Use an HTTPS URL when
Jellyfin is reached across an untrusted network. The image contains public CA
roots; if Jellyfin uses a private CA, mount that CA bundle read-only at
`/etc/ssl/certs/ca-certificates.crt` or terminate HTTPS at a trusted proxy.
There is no insecure-TLS switch.

`MUSIC_PUBLIC_ORIGIN` must match the origin the browser sends. A trailing slash
is normalized away, but paths, query strings, fragments, and embedded
credentials are rejected. Do not let the reverse proxy rewrite the browser's
`Origin` header.

Set `MUSIC_TRUSTED_PROXIES` to the proxy peer address seen by Music before
exposing it behind a proxy. Recheck this address after recreating the proxy.
Only a configured peer can supply client IPs for Jellyfin's remote-access
policy and Music's login rate limits. An IPv6 client is limited as its whole
`/64`, since one subscriber normally owns all of it. The rate-limit table is
bounded (4096 buckets; the soonest-to-expire are evicted first), so a flood of
source addresses cannot grow memory. Music serves plain HTTP, so an `https`
public origin always means a TLS-terminating proxy in front, so set
`MUSIC_TRUSTED_PROXIES`: the service logs a warning at startup when the origin is
`https` and the list is empty (it still starts), because Party joins would then
share one set of limits.

### Party rooms: private and public

Every Party room is **private** (the default: only signed-in Jellyfin users with
the invite) or **public** (anyone with the room's link). There is no server
switch; the host chooses per room, and a private room has no guest surface at all.
Read `docs/ARCHITECTURE.md` (Party rooms) before relying on public rooms.

What a public room does: the host acknowledges that the link is for a private
gathering and gets one link. A signed-in Jellyfin user who opens it joins as a
normal member (own audio). A person without a Jellyfin account opens the same
link, picks a name **once**, and joins as a guest (search behind opaque tokens,
queue add/delete-own, and shared playback subject to the host's
`membersCanAdd`/`membersCanControl` switches); the browser remembers the name
for 180 days ("Join as Sam", **Forget me**). Audio for guests plays on the
host's device when **Listen on their phones** is off; the switch is on from link
creation, and the current and next songs stream to a guest's own phone through
Music (the host's upstream Jellyfin session, authorised by the guest room
cookie alone, capped at 2 streams per guest, 12 per room and 32 process-wide).
Guests never receive a Jellyfin session, library data or a Jellyfin account name
(a member appears to guests under their profile name, or as "Listener" when
they have none). The host sees everyone who joined, can remove and bar a person
(a Jellyfin account, or a guest's remembered device), lift the bar, rotate the
link, turn member add or playback control off, and switch the room back to
private, which ends every guest session at once. A separate public guest origin
is not implemented.

Fixed bounds (not configurable): 8 public rooms, 6 guests and 8 people per room,
500 queue entries per room, 64 guest sessions, 32 guest event streams (2 per
guest), guest phone-listening on from link creation with at most 2 audio
streams per guest, 12 per room and 32 in total (20 audio negotiations a minute
per guest), guest session idle 10 minutes, room lifetime 4 hours, link lifetime
15 to 240 minutes (default 120), 64 people in a room's joined list, 5000
remembered devices for 180 days idle.
Join limits count failed attempts (a wrong, expired or missing link, an unknown or
private room, a bad body or name, a barred device) apart from valid ones: a source
may fail 10 times a minute (6 against one room) before it is refused for the
window, with a global ceiling of 300 failures a minute that only ever refuses
*failing* requests, so a flood cannot lock out a guest who holds the link.
Valid-link attempts (a seat, a full room, a taken name) are limited to 20/min and
60/h per source. A new remembered device is minted at most 5 times an hour per
source and 200 an hour in total (past that a guest still joins, and is asked for a
name again next time). Guest event stream connects are limited to 12/min per guest
and 60/min per source. At a party, guests commonly share one home address: that is
why the valid-link limits are generous and the failure limits only bind a source
that is actually guessing. Public rooms also count toward the global 16-room and
per-host 2-room caps.
These limits can only tell clients apart if Music knows each client's address:
the proxy must set `X-Forwarded-For` and its address must be in
`MUSIC_TRUSTED_PROXIES`. A trusted proxy that forwards no `X-Forwarded-For` makes
every client one source, so a few failed guesses refuse everyone for the window.
Startup cannot detect that (it only warns about an empty list), so confirm it in
the drill below by joining from two devices on different networks and checking
the `ip_hash` in the `party.guest.join` log lines differs.

A guest connecting or disconnecting its event stream does **not** change the
room revision, so it cannot make the host's edits conflict. Presence is sent as a
separate, coalesced `presence` event instead (see `docs/API.md`). In a public
room, removing someone, lifting a bar, changing visibility and rotating the link
need no revision, so a host action never fails with `409` because of presence
churn. A bar on a guest lasts for the room and covers the remembered device and
the browser's room cookie; **rotating the link is the real control** against
someone who clears both.

Reachability is unchanged. The link points at `MUSIC_PUBLIC_ORIGIN`, so a
guest's phone must resolve that name, reach port 443, and trust its certificate;
`__Host-` cookies need HTTPS. Test with a phone on the guest network before the
event. Do **not** publish the main origin to make a link work; a separate guest
origin is a later phase.

**Remembered devices** live in SQLite (`party_guest_identity`: the SHA-256 of a
256-bit cookie value, the chosen display name, created and last-seen times). The
raw value is never stored or logged. Idle rows are purged at startup and hourly;
the table is in the backup like the rest of `music.db` and can be emptied at any
time (`DELETE FROM party_guest_identity`) with no effect but asking returning
guests for a name again.

**Room persistence.** Live rooms are written through to SQLite
(`party_rooms` and its child tables: members, entries, joined/ban records and
live guest sessions — hashes only, never a plaintext invite, link or cookie;
`party_rooms` also stores the `members_can_control` flag and sanitized
member-only `context_json` as additive columns on older databases).
A graceful restart (the normal deploy path) flushes synchronously, and the
next start restores rooms, queues, playback, members, guests, bans and links
before serving Party routes; a short outage continues playing seamlessly,
a long one (over 2 minutes) restores paused. Ending a room deletes its rows;
expired rooms/sessions are purged at restore and by the sweep, so the tables
stay bounded by the live-room caps (16 rooms). A hard kill (`SIGKILL`) loses
at most the last 250 ms debounce window plus one atomic write. The tables
are in the normal `music.db` backup (already a secret) and an older binary
ignores them on rollback.

**Turning guests off.** There is no switch. A host can end a room or make it
private at any time. An operator who wants no public rooms at all blocks
`/api/v1/party/rooms/*/guest*` and `/api/v1/party/guest/*` at the proxy. A
restart no longer ends rooms: to clear persisted rooms, end them from the
app or delete their rows from the six `party_*` room tables while stopped.

**Logs.** Guest events are structured lines named `party.guest.*` (`join`,
`leave`, `removed`, `made_public`, `made_private`, `link_rotated`,
`member_unbanned`, `guest_unbanned`) with the room ID, member ID and a keyed hash
of the client IP. Idle and expired guests are swept silently. They never carry
guest names, invites, tokens, cookies, identities or request bodies. Do not enable
request logging that records bodies, cookies or the URL fragment on the Party
routes.

**Drills.** After a deploy, verify with a second browser profile: create a public
room and join with the link as a guest; confirm `/api/v1/library` and
`/api/v1/auth/state` do not recognise the guest; reload and use **Join as** (no
name prompt); rotate the link and confirm the old one is rejected while the guest
stays; remove and bar the guest and confirm the same browser cannot rejoin, then
lift the bar; make the room private and confirm the guest is ended and the link is
dead; turn **Listen on their phones** on, join as a guest and confirm a guest
can tap Listen and hear the current song on their phone (and that turning it
off, kicking the guest and making the room private each stop it); restart the
service mid-party and confirm the room, queue and playback position survive,
the guest cookie still works without rejoining, a banned guest stays banned,
and the log shows `party rooms restored`; check the
startup log for the ignored-variable line and the proxy warning.

### Devices (Play on)

Signed-in devices of one account can control one shared playback: the
server keeps the queue, current entry, position anchor and
shuffle/repeat/autoplay per account (`account_playback`), a registry of
browser-profile devices (`devices`: hash of the browser's `music.deviceId`,
the client-derived name with its duplicate ordinal, kind, last seen), and a
per-account command idempotency log (`connect_command_log`). Presence is
runtime state re-derived from heartbeats and the per-account event stream;
after a restart every device starts away and re-proves liveness, while
epoch/revision/queue/history segment survive (personal state is durable by
design, as Party rooms now are). Behavior and the JSON are in
[API.md, Devices (Play on)](API.md#devices-play-on).

Fixed bounds (not configurable, and **no new environment variables**): 16
device rows per account kept (7-day retention sweep), 4 live clients per
device, 8 event streams per account and 64 process-wide apart from Party
streams, a 500-entry queue, 60 commands a minute per account (20 per
device), a 5 s ack deadline (10 s transfer proof, 30 s blocked-transfer
window), and a command log pruned at 24 h / 1000 rows. Device names come
from the client (`name`/`kind`/`standalone` on register and heartbeat; the
server never receives a User-Agent string): duplicates get a stable ordinal
(`This iPhone (2)`). Names are purely derived — there is no rename feature
and no rename route. The legacy `name_custom` / `base_name` columns stay in
the schema (additive-only migrations; no destructive migration on deploy)
but are no longer read for naming and no production path writes a custom
value: label updates always rewrite `name_custom` to 0 with the derived
display name, so a row renamed by an older build reverts to its derived
name on its next registration. A new registration also forgets an away
duplicate of the same label+kind unseen for at least 24 hours (ghost
collapse for cleared storage), never an online or recently seen row. **No Web Push wake** and no group
playback: an away device is listed greyed with its last-seen time and is
controllable only when online; a vanished active device stays marked away
until someone taps “Play on this device” (no auto-transfer). Guests are
never devices, and a device in a Party room reports party mode and refuses
personal commands.

**Logs.** Structured `connect.*` lines (`register`, `claim`, `transfer`,
`fence`, `command`, `forget`, `unregister`) with opaque `dev_…`
ids, epoch/revision and the result only — never titles, positions, tokens,
cookies or bodies.

**Drills.** After a deploy, sign in as one account from two browser
profiles: register both (same suggested name on purpose — confirm the
second shows the `(2)` ordinal) and confirm neither took over on open;
press Play on the first, then from the second pause, seek and press Next
and confirm each lands within a second; confirm Settings offers no rename
for either device and both keep their detected names across a reload;
transfer playback
to the second (the first fences silent, one continuous listen in history —
no duplicate start) and try a transfer to a closed tab (refused as away,
the player keeps playing); stop the active device's tab and confirm it
shows away with playback not rewritten to paused; restart the service and
confirm the queue/epoch survive and devices reappear as they heartbeat;
check the `connect.*` lines name no track and no token. Physical-phone
interruptions (installed-PWA background/lock-screen behavior) remain
owner-verified on real devices; automation here is fixture-only.

**Rollback.** The three tables above and the additive
`history_events.segment_id` column are ignored by an older binary, exactly
like the `rec_*` tables; no data directory change is needed to roll back,
and rolling forward again reuses the same rows.

### Library refresh

How often Music reads the library from Jellyfin is **not** an environment
variable. Each Jellyfin account sets it in **Settings → Library** (1–1440
minutes, default 15) and it is stored in the data directory's SQLite database
(`library_preferences`, additive; no migration step). Music never rebuilds an
account's library copy from Jellyfin more often than that interval, however many
people or requests there are: reads come from its saved copy, an idle account
costs nothing, and a restart reuses the saved snapshot instead of rescanning
(it refreshes only when the snapshot is already older than the interval). Plan
Jellyfin load from the intervals your accounts choose, one full music scan per
account per interval at most. **Refresh now** in Settings is limited to one per
account every 30 seconds. If someone reports that new albums take too long to
appear, lower their interval or have them press **Refresh now**; do not add
polling. Behaviour and the JSON are in
[API.md, Library refresh](API.md#library-refresh).

### Recommendations

Recommendations are local and per account. The ranker is the full per-user
hybrid, fixed in the build (it is not configuration): Home gets the per-user
ranker, and similar/next keep the fixed scorer's top five and re-rank the tail. It
may add `more_like`, `rediscover`, `top_artists`, and `new_for_you` shelves after
five starts and four eligible items. The taste half-life (90 days) and the
exploration fraction (0.05) are constants. The other modes (`heuristic`, `off`)
exist for tests only.

The background manager rebuilds profiles from new history in its own goroutine
and stages the write: derived stats and co-occurrence are replaced first and
the profile row last, so the row is the commit marker a later process loads.
Failures back off from 30 s to 30 min; the next success clears the backoff.
History reads and persistence have per-phase budgets (5 s and 10 s), and a
request never waits for a rebuild. Co-occurrence is capped at 32 edges per item
and 6000 total, with a decayed distance-weighted score. Home reuses a
per-projection LibraryView and a bounded 1500-track profile candidate set;
similar/next take repeat statistics from the profile and fall back to the
newest 1000 history events when no profile exists. The first request after a
restart may omit the hybrid Home shelves and serve similar/next from the fixed
scorer until the profile is ready.

The decision log stores exactly the items each surface rendered, with the
listener's own profile version, score, and signals, plus a later
`started`/`completed`/`skipped` outcome within 10 minutes. `rec_decision` has a
`created_at` index for the 90-day purge. Expired feedback is purged on the same
sweep. A `New for you` card claims “Fits your listening” only when the ranker
computed a positive profile contribution for a rendered item. Profile,
statistics, and co-occurrence remain until an explicit clear/account deletion;
sign-out deliberately keeps them. The store exposes `ClearRecommendationData`
for that action, but no HTTP route or UI ships yet. `music.db` therefore
contains listening history and recommendation state even when the browser
cache was cleared.

The recommendation surfaces also include **playlist suggestions**
(`GET /playlists/{id}/suggestions`, the collapsed *Suggested songs* section on
an editable playlist). They use the listener's profile and the playlist's own
tracks. Each computed answer is logged once to the decision log under
surface `playlist`.

If a listener's offline queue flushes later with old timestamps, or events are
imported, the profile detects those late events (they arrive with a higher
insertion order than anything it has counted but an older timestamp) and
rebuilds from the whole retained history instead of skipping them. The first
rebuild after upgrading from a build without this check does the same once, to
record its watermark; it is logged as one `recommendation profile rebuilt in
full` line and costs about as much as a feedback-triggered rebuild.

Recommendation-only problems are fixed by rolling the image back; the additive
`rec_*` tables and the history are untouched by a rollback, and there is no
configuration that changes the ranker.

## Data directory

Mount one persistent directory at `/data`. It contains:

| Path | Contents |
| --- | --- |
| `music.db` | SQLite database for sessions, encrypted Jellyfin tokens, history, recommendation profiles/statistics/decisions, playback state, and download-rendition records. WAL mode creates `music.db-wal` and `music.db-shm` alongside it. |
| `secret.key` | 32-byte key used for session CSRF tokens. Generated on first start. |
| `token.key` | 32-byte AES-GCM key used to encrypt Jellyfin access tokens in SQLite. Generated on first start. |
| `artifacts/` | Server-prepared, cached MP3 renditions referenced by download records. |
| `.ready-*` | Short-lived readiness probe files; they are created and removed by the process. |

The directory and files must be writable by UID/GID 65532. A named volume is
the simplest option because Docker seeds its ownership from the image; Docker
creates the volume root as mode `0755`. For a bind mount, prepare it before the
first start and use the tighter mode:

```sh
sudo install -d -o 65532 -g 65532 -m 0700 /srv/buzz/data
```

Music creates `music.db`, `secret.key`, and `token.key` as `0600`. SQLite may
create `music.db-wal` and `music.db-shm` as `0644`. The directory, not the
individual files, is the main host-side confidentiality boundary; use a
`0700` bind mount if that matters.

Do not mount the Docker socket, the Jellyfin media library, or an unrelated
application directory into this container. Jellyfin remains the owner of the
music files. Run exactly one Music container per data directory; SQLite has a
single writer, and a second process on the same directory will cause lock and
corruption risk.

`artifacts/` is pruned by the download lifecycle: startup and a 15-minute
janitor enforce a 512 MiB total cap and a 256 MiB playback-rendition cap,
expire unused downloads after 30 days and playback renditions after 7 days, and
make room only when enqueuing (reusing a sweep under 5 s old). Monitor `/data`
growth anyway and keep the backup set large enough for it. Client-side
downloads in the browser's OPFS are not stored here and are not covered by a
server backup; server cleanup never removes a completed browser download.

The keys and database belong together. A database without its matching keys
cannot decrypt stored Jellyfin tokens, and sessions will fail after restore.
Treat any backup containing `token.key` and `secret.key` as a secret.

## Build the production image

Run the source checks first, then build once from the clean checkout. Use the
same Node 24 and Go 1.26 versions documented in the repository. The Dockerfile
matches `make build` by copying `frontend/build/` into
`backend/internal/web/dist/` for the Go embed, and then verifies the
`200.html` fallback before compiling.

```sh
(cd frontend && npm ci)
make test
make build
docker build --pull -t registry.example/buzz:$(git rev-parse --short HEAD) .
```

The Dockerfile uses BuildKit cache mounts for npm and Go module/build caches
(BuildKit is the default in current Docker). It uses `node:24-alpine`,
`golang:1.26-alpine`, and a Distroless `nonroot` runtime. The application
payload is only `/music` and an empty `/data`; source, fixture data, reports,
tests, keys, and local databases are excluded by `.dockerignore` and never
enter the final image.

Record the image identity before deploying:

```sh
docker image inspect --format 'id={{.Id}} user={{.Config.User}} entrypoint={{json .Config.Entrypoint}} env={{json .Config.Env}}' \
  registry.example/buzz:<tag>
```

Expected properties are `user=nonroot:nonroot`, `entrypoint=["/music"]`, and
environment values for `MUSIC_ADDR=0.0.0.0:8090` and `MUSIC_DATA_DIR=/data`.
There must be no `MUSIC_PUBLIC_ORIGIN`, Jellyfin credential, fixture variable,
or data file baked into the image.

After pushing, pin the manifest digest in the deployment:

```sh
docker push registry.example/buzz:<tag>
docker image inspect --format '{{index .RepoDigests 0}}' registry.example/buzz:<tag>
```

Use the digest printed by `docker push` if the local `RepoDigests` field is
still empty, and use `registry.example/buzz@sha256:...` in Portainer, never
a floating tag.

### Image content check

A shell-less image can still be inspected without starting the app:

```sh
docker create --name music-image-check registry.example/buzz:<tag>
docker export music-image-check | tar -tf - | sort
```

The listing should contain the Distroless runtime, `/music`, and an empty
`/data`. Fail the release if it contains fixture data, reports, test files,
`music.db`, `secret.key`, or `token.key`:

```sh
if docker export music-image-check | tar -tf - |
  grep -Eq '(^|/)(fixtures|docs)/|(^|/)(music\.db|secret\.key|token\.key)$'; then
  echo "unexpected file in the Music image" >&2
  exit 1
fi
docker rm music-image-check
```

### Disposable container check

This check proves the image starts, the embedded UI responds, and the data
volume is writable without contacting Jellyfin. It is not a production test.
Use a named volume so the image's `/data` ownership is preserved.

```sh
docker volume create music-check-data
docker run --rm -d --name music-check \
  --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  --tmpfs /tmp:rw,noexec,nosuid,nodev,size=64m,mode=1777 \
  -e MUSIC_PUBLIC_ORIGIN=https://music.example \
  -p 127.0.0.1:18090:8090 \
  -v music-check-data:/data \
  registry.example/buzz:<tag>

curl -fsS http://127.0.0.1:18090/healthz
curl -sS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:18090/
curl -sS http://127.0.0.1:18090/readyz
```

With no Jellyfin configured, `/healthz` and `/` should return 200, while
`/readyz` should return 503 with `jellyfin:"unreachable"`. That is the expected
degraded state, not a production-ready result. Clean up with:

```sh
docker rm -f music-check
docker volume rm music-check-data
```

## Health and verification

The service has two root-relative probes:

| Probe | Success | Meaning |
| --- | --- | --- |
| `GET /healthz` | `200 {"status":"ok"}` | The HTTP process is alive. It does not check SQLite or Jellyfin. |
| `GET /readyz` | `200 {"status":"ok","checks":{"database":"ok","jellyfin":"ok"}}` | SQLite answered a readiness query and Jellyfin answered its ping. |
| `GET /readyz` (degraded) | `503` with `status:"degraded"` and `checks.database` / `checks.jellyfin` set to `unavailable` or `unreachable` | Report the failing dependency; do not route traffic as ready. |

The image deliberately has no Docker `HEALTHCHECK`: the runtime has no shell
or HTTP client. Probe from the host, the reverse proxy, or an external monitor:

```sh
curl -fsS https://buzz.example/healthz
curl -fsS https://buzz.example/readyz
```

If the reverse proxy keeps the service behind its private source gate, run
these probes from the LAN/VPN or from an allowed monitoring host. Do not add a
public bypass just to make a monitor green.

`/readyz` can return 200 while the first catalog projection is still building.
Wait for the station to be usable before browser checks, and test real
playback separately:

- Password sign-in and Quick Connect both complete.
- The browser has a secure `__Host-music_session` cookie and no upstream token
  appears in responses or the console.
- Direct playback works; when Jellyfin permits it, a compatible MP3 fallback
  prepares and plays with seeking.
- Liked Songs writes through to Jellyfin.
- A downloaded track/album survives a reload and offline relaunch in Chromium.
- No layout shift or player restart occurs across route changes.

The README's verification limits still apply. This packaging does not turn the
prototype into a claim of physical-iPhone, background-audio, or every-format
verification.

## Caddy and access

Keep Music behind the existing private reverse-proxy gate unless the owner
explicitly makes it public. The container must not publish a host port. A Caddy
host route is enough:

```caddyfile
@music host buzz.example
handle @music {
    reverse_proxy music:8090 {
        flush_interval -1
    }
}
```

Place this in the existing site block according to the private/public routing
policy. Preserve the request path and the browser's `Origin` header. Do not
strip `/api` or `/healthz`; do not rewrite `Origin`; do not add response
buffering for audio. `flush_interval -1` keeps long audio responses flowing.

The service does not trust `X-Forwarded-For`. Login and Quick Connect rate
limits use the TCP peer address; behind Caddy that is the proxy address, so
login attempts for a given username share one limit across users, and Quick
Connect is limited per device and peer. This is a known prototype limitation,
not a setting. Do not add a forwarded-header trust switch that the binary does
not implement.

Cookies are `__Host-music_session` and `__Host-music_qc`, both `Secure`,
`HttpOnly`, `SameSite=Lax`, and `Path=/`. HTTPS termination at Caddy is
therefore required for production sign-in; a plain-HTTP browser origin will
not behave correctly even if the container is healthy.

## Portainer stack

Use the stack environment to select the verified image and to supply
configuration. The example below is an operator template, not a deployment
instruction. It publishes no host port and uses the external `l3b` network.

```yaml
services:
  music:
    image: ${MUSIC_IMAGE:?Set the verified Music image digest}
    pull_policy: never
    container_name: music
    restart: unless-stopped
    stop_grace_period: 20s
    read_only: true
    cap_drop: [ALL]
    security_opt: [no-new-privileges:true]
    labels:
      com.centurylinklabs.watchtower.enable: "false"
    tmpfs:
      - /tmp:rw,noexec,nosuid,nodev,size=64m,mode=1777
    environment:
      MUSIC_PUBLIC_ORIGIN: https://buzz.example
      MUSIC_JELLYFIN_URL: http://jellyfin:8096
      MUSIC_TRUSTED_PROXIES: ${MUSIC_TRUSTED_PROXIES:?Set the Caddy address on the l3b network}
    volumes:
      - /srv/buzz/data:/data
    networks: [l3b]

networks:
  l3b:
    external: true
```

Before deploying, only when authorized:

1. Create `/srv/buzz/data` with UID/GID 65532 and mode `0700`.
2. Push the image and record its digest. Pre-pull that exact digest on the
   Docker host.
3. In Portainer, set `MUSIC_IMAGE` to the digest and the remaining stack
   variables. Keep `pull_policy: never` so a recreate uses the verified image.
4. Do not add a host port. Let Caddy reach `music:8090` on `l3b`.
5. Deploy, then check `docker logs music` and both probes. If the stack is not
   authorized, stop here; this repository makes no production change.

If using a named volume instead of the bind mount, mount it at `/data` and let
the image initialize its ownership. The Music library is selected
automatically and the Quick Connect **Open Jellyfin Web** shortcut is derived
from `MUSIC_JELLYFIN_URL` when that is HTTPS, so neither needs a setting.

## Backups

A stopped snapshot is the safest backup. It captures the database (including
WAL/SHM files when present), both keys, and `artifacts/` at one point in time.
The container receives `SIGTERM`; the app shuts down HTTP and closes SQLite.
Give it at least 20 seconds.

With a bind mount:

```sh
docker stop --time 20 music
sudo install -d -m 0700 /data/backups/music
sudo tar --numeric-owner -C /srv/buzz \
  -czf "/data/backups/music/music-$(date -u +%Y%m%dT%H%M%SZ).tar.gz" data
sudo chmod 0600 /data/backups/music/music-*.tar.gz
docker start music
```

Verify that the archive contains the database and both keys before deleting
older backups:

```sh
tar -tzf /data/backups/music/music-<timestamp>.tar.gz |
  grep -E 'data/(music\.db|secret\.key|token\.key)$'
```

Optionally fold the WAL before archiving when the service is stopped and
`sqlite3` is available:

```sh
sqlite3 /srv/buzz/data/music.db 'PRAGMA wal_checkpoint(TRUNCATE);'
```

Do not copy only `music.db` while the service is running. Recent writes may
still be in `music.db-wal`; copying the database without the WAL can lose them.
If a live backup is unavoidable, use SQLite's online backup and capture the
keys and artifacts in the same quiet maintenance window:

```sh
sqlite3 /srv/buzz/data/music.db \
  ".backup '/data/backups/music/music-live.db'"
```

That database backup is consistent for SQLite, but it is not atomic with a
copy of `secret.key`, `token.key`, or `artifacts/`. Prefer the stopped snapshot
for a complete restore set.

For a named volume, stop the container and run a throwaway helper with the
volume mounted read-only:

```sh
docker run --rm \
  -v music-data:/data:ro \
  -v /data/backups/music:/backup \
  alpine:3.21 \
  sh -c 'umask 077; tar -C /data -czf "/backup/music-$(date -u +%Y%m%dT%H%M%SZ).tar.gz" .'
```

Copy the archive off the host; a backup on the same disk is not a recovery
plan. Encrypt it at rest because it contains the token-encryption key and the
session database. Never commit a backup or place it in Git.

### Restore

Stop the service, preserve the current data directory, restore the archive,
and fix ownership before starting. Do not restore into a directory while the
container is running.

```sh
docker stop --time 20 music
sudo mv /srv/buzz/data \
  "/srv/buzz/data.before-restore-$(date -u +%Y%m%dT%H%M%SZ)"
sudo tar --numeric-owner -xzf /data/backups/music/music-<timestamp>.tar.gz \
  -C /srv/buzz
sudo chown -R 65532:65532 /srv/buzz/data
sudo chmod 0700 /srv/buzz/data
docker start music
```

Before starting, if `sqlite3` is available, run `PRAGMA integrity_check;` on
the restored `music.db` and expect `ok`. After starting, check `/readyz`,
sign in again if the keys and database came from different points in time, and
verify the account's history, resume position, and downloads. If the keys were
lost, sessions and encrypted upstream tokens cannot be recovered; users must
sign in again, but the database still contains their history, resume position,
and download records. Jellyfin remains the authority for favorites.

## Rollout and rollback

This repository does not currently run a production deployment or CI release
job. Build the image from the exact source commit, test it in a disposable
instance, and promote the same digest.

### Preflight

1. Build and run `make test` and `make build` from a clean checkout.
2. Build the image and inspect its user, entrypoint, environment, and contents.
3. Run the disposable container check from this guide.
4. Test the changed feature against a disposable Jellyfin 12.x instance or the
   synthetic test setup. Do not use household credentials or media in
   automated tests.
5. Record the candidate digest and the previous production digest.

The production image excludes fixture data, so fixture mode cannot be used as
a production preflight. Use a test build or a disposable Jellyfin instance.

### Rollout

1. Take and verify a backup before changing the image.
2. Push the candidate and pre-pull its digest on the Docker host.
3. In Portainer, update `MUSIC_IMAGE` to the candidate digest and redeploy the
   existing stack. Do not edit the running container in place.
4. Watch `docker logs music` for `listening` and configuration errors. Check
   `/healthz`, then `/readyz`, then the browser flows affected by the release.
5. Confirm the running image digest matches the tested digest.

### Rollback

1. Set `MUSIC_IMAGE` back to the previous digest and redeploy. Preserve the
   data directory and keys.
2. Check `/readyz` and a browser sign-in/playback path. A process that starts
   is not proof that the schema and encrypted sessions are usable.
3. If the previous binary cannot read the current schema, restore the backup
   taken before rollout. Do not point an older binary at a newer database and
   hope it migrates down.

A rollback leaves the additive `rec_*` tables, the history (including the
additive `history_events.segment_id` column), the `party_guest_identity`
table, the Party room tables (`party_rooms`, `party_room_members`,
`party_room_entries`, `party_room_joined`, `party_room_joined_cookies`,
`party_room_guest_sessions`, with additive `members_can_control` and
`context_json` columns on `party_rooms`), the Devices tables (`devices`, `account_playback`,
`connect_command_log`), and the appearance mode columns
(`appearance_preferences.mode`/`mode_set`, which default to System/unset on
existing rows) in place; an older binary simply ignores tables and columns
it does not know. Do not delete the data directory as a rollback shortcut.

This prototype creates tables with `CREATE TABLE IF NOT EXISTS` and does not
record a schema version. A binary rollback is only safe when the older binary
understands the current tables and columns. For any release that changes
storage, restore the pre-rollout backup rather than guessing.

## Troubleshooting

| Symptom | Likely cause and action |
| --- | --- |
| `MUSIC_ADDR must name a host and port; refusing an all-interface shorthand` | `MUSIC_ADDR` was set to `:8090` or has no host. Use `0.0.0.0:8090` in the container. |
| `MUSIC_PUBLIC_ORIGIN must contain only scheme and host` | Remove a path, trailing path segment, query, fragment, or credentials. Use exactly `https://buzz.example`. |
| `MUSIC_FIXTURES` or `MUSIC_FIXTURE_SEED` errors | Fixture variables are set in production, or the image has no seed. Unset both and use a disposable test instance for fixture work. |
| `ignoring configuration that is no longer used variables=…` (info) | The environment still sets variables listed under **Removed** (or an unknown `MUSIC_*` name). They have no effect; remove them from the stack at leisure. |
| `MUSIC_PUBLIC_ORIGIN is https but MUSIC_TRUSTED_PROXIES is empty` (warning) | Set `MUSIC_TRUSTED_PROXIES` to the proxy address Music sees; until then every client shares one set of rate limits. The service runs. |
| `create data directory: permission denied`, `read-only file system`, or `unable to open database file` | `/data` is missing, not writable by UID 65532, or the root filesystem is read-only without a volume. Fix ownership and mount `/data`. |
| `/readyz` returns 503 with `jellyfin:"unreachable"` | Check `MUSIC_JELLYFIN_URL`, the `l3b` network, DNS for `jellyfin`, Jellyfin health, and TLS trust. `/healthz` can still be 200. |
| `/readyz` returns 503 with `database:"unavailable"` | Check `/data` permissions and free space. Do not run a second container on the same data directory. |
| Login returns 403 `forbidden` / "Request origin is not allowed" | `MUSIC_PUBLIC_ORIGIN` does not match the browser's scheme and host, or the proxy rewrote `Origin`. Use the exact HTTPS origin and preserve the header. |
| Login returns 401 after a restore or key change | `secret.key` and `token.key` do not match the restored database. Restore both keys from the same backup; users otherwise need to sign in again. |
| `429 rate_limited` | Login is limited to 10 attempts per 5 minutes per username and peer address. Behind the proxy, all users share the proxy peer. Wait for the window; do not bypass the limit. |
| `429 rate_limited` from a Party audio route | A member already has 3 negotiations in flight, or the server has 32. Honor `Retry-After` and do not retry in a loop; admitted streams do not consume these slots. |
| Playlist reorder is disabled or absent | The playlist contains songs Jellyfin hides from this account, so a positional edit is ambiguous. Add new songs at the end or change the order in Jellyfin. A `409 conflict` on a move refreshes the page and shows an inline note. |
| Download manifest returns `403 forbidden` with a cross-site request | Start the manifest from the Music origin. A browser-reported cross-site `Sec-Fetch-Site` is refused before any preparation work, even with a valid same-site cookie. |
| `database is locked` or API failures after a deploy | A second Music process is using the same data directory, or an old container was not stopped. Keep one writer. |
| `secret.key must contain 32 bytes` / `token.key must contain 32 bytes` | A key file is truncated or was replaced by a non-key file. Restore the matching key from backup. |
| `/healthz` works but `/` is 404 | The embedded UI is absent. Rebuild with `make build`/the Dockerfile and verify `frontend/build/200.html`; the image must not contain a stale empty `dist`. |
| Browser gets its UI but audio is slow or stalls through the proxy | Check Caddy response buffering and use `flush_interval -1`; verify Jellyfin's direct-play/transcode response separately. `/readyz` does not prove audio. |
| `exec format error` at container start | The image architecture does not match the Docker host. Build for the host or use the correct manifest. |
| `pull access denied` or a recreate uses an old image | `MUSIC_IMAGE` is not a digest, was not pre-pulled, or `pull_policy: never` was used without the image. Pre-pull the recorded digest and redeploy. |
| Quick Connect says disabled | Enable Quick Connect in Jellyfin and check the configured Jellyfin user/server. The app cannot enable it. |
| `no space left on device` | SQLite, WAL, or `artifacts/` filled the volume. Free space, preserve the data directory, and take a backup before pruning anything manually. |

## Release checklist

- [ ] `make test` and `make build` pass; the frontend build contains
      `200.html`.
- [ ] The image builds from the exact commit with Node 24 and Go 1.26, and the
      embedded UI responds from `/`.
- [ ] The image runs as `nonroot:nonroot`, listens on `8090`, and publishes no
      host port.
- [ ] The image contains no fixture data, reports, tests, database, or key files.
- [ ] `/data` is writable by UID/GID 65532; only one container uses it.
- [ ] `MUSIC_PUBLIC_ORIGIN` is exactly `https://buzz.example` and
      `MUSIC_DATA_DIR=/data`, `MUSIC_ADDR=0.0.0.0:8090`.
- [ ] `MUSIC_JELLYFIN_URL` and `MUSIC_TRUSTED_PROXIES` are set correctly, and
      the startup log shows no proxy warning. Removed variables (see
      **Production configuration**) are gone from the stack or reported once as
      ignored.
- [ ] A stopped, complete backup includes `music.db`, `music.db-wal` if
      present, `secret.key`, `token.key`, and `artifacts/`; its integrity has
      been checked.
- [ ] `/healthz` and `/readyz` return 200, and real sign-in/playback/download
      checks pass in the affected browser flows.
- [ ] The previous image digest and a rollback/restore path are recorded.
- [ ] DNS, Caddy, and Portainer changes are separately authorized; this
      packaging task makes none of them.
