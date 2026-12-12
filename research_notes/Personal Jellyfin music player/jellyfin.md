# Jellyfin API, Authentication, and Scoped Media Proxy for a Personal Music PWA

**Scope:** official Jellyfin API and source, authentication trust, password and Quick Connect flows, third-party/client limits, optional auth providers, a session-scoped Go proxy for audio/Range and images, and search/catalog behavior for a standalone Go + Svelte music PWA with Jellyfin as the source of truth.

**Evidence date:** 8 December 2026. The official stable OpenAPI document reports Jellyfin API **12.4.0** and 294 paths. Jellyfin **12.0** was released 7 September 2026.

**Method and limits:** Context7 was consulted for Jellyfin; it exposed the Jellyfin server source and API documentation entries, but the primary evidence here is the official OpenAPI document, official Jellyfin documentation, official Jellyfin source, public plugin repositories, and read-only inspection of the standalone Radio checkout. No requests were made to a live Jellyfin server. Behaviour that depends on the server version or configuration is marked as a gap rather than asserted.

## 1. What is the current official Jellyfin API and authentication contract?

### Takeaway

For a new third-party client, the supported contract is HTTPS to the Jellyfin base URL, a **stable per-installation `DeviceId`**, and the modern `Authorization: MediaBrowser Client="…", Device="…", DeviceId="…", Version="…", Token="…"` header. Password login is `POST /Users/AuthenticateByName` with `{"Username":"…","Pw":"…"}`; it returns an access token plus `ServerId` and the user. Jellyfin 12.0 removed the legacy `/emby/` and `/mediabrowser/` routes and disables deprecated authorization by default, so a new app must not build on those.

### Cited Findings

- The official stable OpenAPI document is titled **Jellyfin API**, version **12.4.0**, with 294 paths. Its only security scheme is `CustomAuthentication`, described as an API key in the `Authorization` header; the same header also carries a user access token, and Jellyfin’s code distinguishes `IsApiKey` from a user token. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json); [AuthorizationContext.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Server.Implementations/Security/AuthorizationContext.cs)
- `POST /Users/AuthenticateByName` takes `AuthenticateUserByName` with `Username` and `Pw`, and returns `AuthenticationResult` containing `User`, `SessionInfo`, `AccessToken`, and `ServerId`. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- The authorization header parser accepts the scheme name `MediaBrowser` (case-insensitive) and comma-separated quoted key/value components including `DeviceId`, `Device`, `Client`, `Version`, and `Token`. Legacy `Emby` scheme, `X-Emby-Authorization`, `X-Emby-Token`, `X-MediaBrowser-Token`, and `api_key` are gated by `EnableLegacyAuthorization`, except that the `ApiKey` query parameter is still read unconditionally in current source. — [AuthorizationContext.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Server.Implementations/Security/AuthorizationContext.cs)
- Jellyfin 12.0’s official release notes say support for the legacy `/emby/` and `/mediabrowser/` addresses has been removed and “the deprecated way of signing in is now disabled, including on existing servers.” They warn that very old third-party clients will stop working. — [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/)
- The same release notes say `GetItems` is now asynchronous and applies `recursive` when filters are requested, limited to requests that include `includeItemTypes`; the same query can return a different result set than on 10.11. — [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/)
- The release notes mark `GetArtists` and `GetAlbumArtists` obsolete and direct clients to `GetPersons`; `UserDto.HasPassword` is obsolete and “no longer provides useful information”; `GET /QuickConnect/Initiate` was removed as an alias, so clients must use `POST`. — [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/)
- Jellyfin’s session code requires non-empty `App`, `DeviceId`, `DeviceName`, and `AppVersion` for a new session. When a user logs in again with the same `DeviceId`, `GetAuthorizationToken` logs out and deletes the existing device session for that user/device before creating a new token. — [SessionManager.cs](https://github.com/jellyfin/jellyfin/blob/master/Emby.Server.Implementations/Session/SessionManager.cs)
- `POST /Sessions/Logout` reports the session ended and invalidates the current token. Password changes revoke the user’s other tokens and keep the caller’s current token. — [SessionController.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Controllers/SessionController.cs); [UserController.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Controllers/UserController.cs)
- `AuthenticationResult` returns no refresh token or expiry. Jellyfin access tokens are device tokens; the OpenAPI exposes no refresh-token exchange. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- An API key is not a scoped user credential: when `AuthorizationContext` recognises an API key, `CustomAuthenticationHandler` assigns the `Administrator` role (`authorizationInfo.IsApiKey` → `UserRoles.Administrator`). — [CustomAuthenticationHandler.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Auth/CustomAuthenticationHandler.cs); [AuthorizationContext.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Server.Implementations/Security/AuthorizationContext.cs)
- `UserPolicy` exposes `MaxActiveSessions` (default `0`, meaning no cap in `UserPolicy`), `EnableRemoteAccess` (default true), and `LoginAttemptsBeforeLockout`. The session manager enforces the cap by counting all active sessions for the user and rejecting a new login when the count is at or above a positive cap. — [UserPolicy.cs](https://github.com/jellyfin/jellyfin/blob/master/MediaBrowser.Model/Users/UserPolicy.cs); [SessionManager.cs](https://github.com/jellyfin/jellyfin/blob/master/Emby.Server.Implementations/Session/SessionManager.cs)
- Jellyfin’s user docs say failed-login lockout defaults to 3 attempts for non-admin users and 5 for administrators, with `-1` disabling lockout; unlocking is a manual administrator action. — [Managing Users](https://jellyfin.org/docs/general/server/users/adding-managing-users)
- The official reverse-proxy docs warn that Jellyfin sometimes sends authentication information in the URL (for example an `api_key` parameter), so full request URLs must not be logged. They also require the proxy’s IP to be listed under **Known Proxies** before Jellyfin will trust `X-Forwarded-For`, `X-Forwarded-Proto`, and `X-Forwarded-Host`. — [Jellyfin reverse-proxy docs](https://jellyfin.org/docs/general/post-install/networking/reverse-proxy/)

### Inferences

- Use a **dedicated non-administrator Jellyfin user** and a **user access token**, never an API key. The API key’s administrator role makes it unsuitable for a personal app that logs in as a user.
- Persist a random `DeviceId` per app installation (for example `music-<uuid>`), not per browser session and not per login. A stable ID avoids accumulating Jellyfin devices, prevents hitting `MaxActiveSessions`, and lets an administrator approve the device once.
- Always send `Client`, `Device`, `DeviceId`, and `Version` even on the login request. They are not decorative: the session manager requires them, and Quick Connect requires them.
- Treat `/System/Info/Public.Id` and `AuthenticationResult.ServerId` as the server identity. Pin the expected server ID after first login and refuse a token whose `ServerId` differs; this prevents accidentally accepting a token from a different Jellyfin server.
- After login, validate the token with `GET /Users/Me` and inspect `User.Policy` (at minimum `IsDisabled`, `EnableMediaPlayback`, and the library/device restrictions) rather than trusting only the login response.
- There is no refresh flow to implement. On a 401/403 from Jellyfin, discard the stored token, clear the app session, and ask the user to authenticate again. Do not retry the same token in a loop.
- Do not log `Authorization`, `Cookie`, `Set-Cookie`, query strings, or full upstream URLs. Log the route name, status, duration, and a redacted item ID only.

### Gaps

- The exact HTTP status Jellyfin returns for “maximum sessions”, “account disabled”, “remote access forbidden”, and “device not allowed” is not documented in the OpenAPI response list; the source throws `SecurityException` after earlier checks. Verify each case against a disposable 12.x instance.
- The OpenAPI marks `/Audio/{itemId}/stream` as having no security requirement, while `/Audio/{itemId}/universal` requires authentication. It is not clear from the spec alone whether a header-only token is sufficient on every stream path, or whether some paths still expect `ApiKey` in the query. Verify with a disposable server; never compensate by putting the token in a URL.
- The household Jellyfin version and whether it has legacy authorization enabled are unknown. The research deliberately made no live request, so the app must detect the server version and fail closed on unsupported versions.

## 2. How do password login, Quick Connect, and optional auth providers work, including third-party limits?

### Takeaway

Password login delegates to the Jellyfin user’s configured authentication provider (normally the built-in provider, optionally LDAP). Quick Connect is a separate **device-authorization** flow: the new client gets a secret and a short user-facing code; an **already authenticated Jellyfin client** authorizes that code; the new client exchanges the secret for the same kind of access token. Quick Connect is the best fallback for LDAP, passwordless, or SSO-backed users, but it cannot bootstrap a brand-new app when no Jellyfin client is already signed in. I found no documented server-side cap on third-party Quick Connect clients; the real limits are the server toggle, the 10-minute request lifetime, `MaxActiveSessions`, device approval, login lockout, and Jellyfin 12.0’s removal of legacy auth.

### Cited Findings

- Jellyfin’s user docs say that under **Authentication Provider** the default is `default`, and “currently, the only other possibility is to have a LDAP server handle the login by installing the LDAP-Auth plugin.” — [Managing Users](https://jellyfin.org/docs/general/server/users/adding-managing-users)
- `UserManager.AuthenticateUser` resolves the user’s configured authentication provider, calls it, checks `IsDisabled`, `EnableRemoteAccess` against the remote endpoint, and parental schedule before allowing the session. — [UserManager.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Server.Implementations/Users/UserManager.cs)
- The official LDAP plugin authenticates Jellyfin users against LDAP and can optionally create users who do not yet exist. — [jellyfin-plugin-ldapauth](https://github.com/jellyfin/jellyfin-plugin-ldapauth)
- The community SSO plugin’s README states the project is archived and “100% alpha software”; it supports sign-in through an SSO provider and says it is for the Web UI or clients supporting Quick Connect. — [9p4/jellyfin-plugin-sso](https://github.com/9p4/jellyfin-plugin-sso)
- Jellyfin 12.0 targets .NET 10 and requires plugins to be retargeted and rebuilt; plugins built for 10.11 will not load. The release notes do not announce native OIDC support. — [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/)
- Quick Connect is enabled by default. An administrator disables it under **Dashboard → General → Enable Quick Connect on this server**. The official docs describe Device A displaying a 6-character code and Device B entering it under **Settings → Quick Connect**; Device B must already be authenticated. — [Quick Connect docs](https://jellyfin.org/docs/general/server/quick-connect)
- The official supported-client table lists Quick Connect login support for JellyCon, Jellyfin Android, Android TV, Media Player, Mobile (iOS), Roku, Web, WebOS, Xbox, Swiftfin iOS/tvOS; Jellyfin Kodi, MPV Shim, and Jellyfin Vue are marked as not supporting Quick Connect login. — [Quick Connect docs](https://jellyfin.org/docs/general/server/quick-connect)
- The server implementation generates a **6-digit numeric** code, despite the docs saying 6-character; `CodeLength = 6`, `Timeout = 10` minutes, and a 32-byte random secret. Requests are held in memory and expire after 10 minutes; after authorization the request is given one extra minute so the client can observe success. — [QuickConnectManager.cs](https://github.com/jellyfin/jellyfin/blob/master/Emby.Server.Implementations/QuickConnect/QuickConnectManager.cs)
- Quick Connect endpoints: `GET /QuickConnect/Enabled` (no auth), `POST /QuickConnect/Initiate` (no token, but requires client info), `GET /QuickConnect/Connect?secret=…` (no auth), `POST /QuickConnect/Authorize?code=…&userId=…` (requires an authenticated token), and `POST /Users/AuthenticateWithQuickConnect` with `{"Secret":"…"}`. `Initiate` returns 401 when Quick Connect is disabled; `Connect` returns 404 for an unknown secret. — [QuickConnectController.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Controllers/QuickConnectController.cs); [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- `QuickConnectResult` contains `Authenticated`, `Secret`, `Code`, `DeviceId`, `DeviceName`, `AppName`, `AppVersion`, and `DateAdded`. The secret is the value exchanged for the token, not the 6-digit code. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- On authorization, Quick Connect calls `SessionManager.AuthenticateDirect` with the authorizing user’s ID. `AuthenticateDirect` does not enforce a password, so it can work for an LDAP/SSO-backed user; it still enforces device access and `MaxActiveSessions`, but it does not repeat the disabled-user, remote-access, or parental-schedule checks that `AuthenticateUser` performs. — [QuickConnectManager.cs](https://github.com/jellyfin/jellyfin/blob/master/Emby.Server.Implementations/QuickConnect/QuickConnectManager.cs); [SessionManager.cs](https://github.com/jellyfin/jellyfin/blob/master/Emby.Server.Implementations/Session/SessionManager.cs)
- `GetAuthorizedRequest` does not delete the authorized secret after the first exchange; the secret remains usable until the 10-minute expiry window removes it. — [QuickConnectManager.cs](https://github.com/jellyfin/jellyfin/blob/master/Emby.Server.Implementations/QuickConnect/QuickConnectManager.cs)
- The server UI makes new devices subject to device approval when the user policy does not allow all devices; logins from new devices are blocked until approved. — [Managing Users](https://jellyfin.org/docs/general/server/users/adding-managing-users)
- `UserPolicy.MaxActiveSessions` defaults to `0` (unlimited), and a positive value is enforced by counting all active sessions for that user. — [UserPolicy.cs](https://github.com/jellyfin/jellyfin/blob/master/MediaBrowser.Model/Users/UserPolicy.cs); [SessionManager.cs](https://github.com/jellyfin/jellyfin/blob/master/Emby.Server.Implementations/Session/SessionManager.cs)
- Jellyfin 12.0 removed the obsolete `POST /Users/{userId}/EasyPassword` route and made `HasPassword` obsolete. — [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/)

### Inferences

- Offer **two login paths in the same UI**: username/password as the primary path, and “Use Quick Connect” as an explicit alternative. Do not silently fall back to Quick Connect after a wrong password; that hides credential errors and can confuse account-lockout behavior.
- The password path must be the bootstrap path for a new install. Quick Connect requires a second, already signed-in Jellyfin client; if the household has no such client, the user cannot complete Quick Connect. Document this plainly.
- For LDAP or SSO users, Quick Connect is the most provider-neutral path because authorization is delegated to a client that already passed the provider. Do not implement LDAP binds or OIDC directly in the music app.
- Do not use `HasPassword` to decide whether to show the password form. It is obsolete in 12.0. Show the password form, handle a 401, and offer Quick Connect.
- Do **not** expose the Quick Connect `Secret` to the browser. The Go server initiates the request, holds the secret, polls `/QuickConnect/Connect`, and exchanges the secret only after `Authenticated` is true. The browser only needs the 6-digit code and a pending/authorized/expired state.
- Poll at a polite interval (for example 2 seconds, backing off after the first minute). No official rate limit was found; do not hammer the endpoint. Cancel the UI flow on expiry or navigation; there is no server-side cancel endpoint, so the in-memory request simply expires.
- Treat the 6-digit code and the secret as sensitive. Do not put either in a URL that is logged, in a Referer, or in analytics. Do not reuse a code across users.
- Quick Connect gives the app the same full user token as password login. It is **not** a reduced-scope or read-only grant. The app’s own proxy must enforce its read-only music surface.
- Third-party support is a client implementation issue, not a server permission. The server accepts any non-empty `Client`/`Device`/`DeviceId`/`Version`; the official table simply records which clients implemented the UI. The app can implement Quick Connect, but it must test it against the target server version.
- Because `AuthenticateDirect` skips some checks, re-fetch `/Users/Me` after Quick Connect and reject disabled users or users without media playback permission. Do not assume the authorizing client’s policy view is still current.

### Gaps

- No official statement was found that Quick Connect works with every authentication provider. The implementation’s `AuthenticateDirect` suggests it can, but LDAP/SSO plugin compatibility with 12.x was not verified.
- The SSO plugin ecosystem is unstable: the original is archived, forks target different Jellyfin versions, and 12.0 required plugin rebuilds. No stable, official native OIDC flow was found in the 12.0 release notes.
- The exact status code and message for “maximum number of sessions” and “device not allowed” need a disposable test. The implementation throws `SecurityException`; the HTTP mapping is not documented in the endpoint response list.
- Quick Connect request-expiry behavior after a server restart is in-memory only; a restart loses pending requests. This is inferred from the `ConcurrentDictionary` implementation and should be confirmed if the app needs to survive restarts mid-flow.

## 3. What scoped media/session proxy and Range contract should the app expose?

### Takeaway

The browser should never receive a Jellyfin token, a Jellyfin URL containing `ApiKey`, or a generic proxy to Jellyfin. The Go server should hold the user token, expose a small same-origin music API behind its own `__Host-` session cookie, and proxy only allowlisted Jellyfin operations. For direct-play audio, Jellyfin’s static file path supports HTTP Range (`206`/`416`); for transcoded audio, Jellyfin explicitly sends `Accept-Ranges: none`, so the app must not pretend Range works. Critically, Jellyfin’s `PlaybackInfo` can return a `TranscodingUrl` with the access token in an `ApiKey` query parameter; that URL must be parsed server-side, stripped of the token, and never forwarded to the browser.

### Cited Findings

- `GET /Audio/{itemId}/universal` accepts `container`, `mediaSourceId`, `deviceId`, `userId`, `audioCodec`, `maxAudioChannels`, `transcodingAudioChannels`, `maxStreamingBitrate`, `audioBitRate`, `startTimeTicks`, `transcodingContainer`, `transcodingProtocol`, `maxAudioSampleRate`, `maxAudioBitDepth`, `enableRemoteMedia`, `enableAudioVbrEncoding`, and `enableRedirection`; it returns an audio stream, can return 302 for redirected remote media, and requires authentication. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- `GET /Audio/{itemId}/stream` and `/stream.{container}` accept `static`, `mediaSourceId`, `deviceId`, `audioCodec`, `audioBitRate`, `audioChannels`, `maxAudioChannels`, `startTimeTicks`, `playSessionId`, and related parameters; `static=true` requests the original file without encoding. The OpenAPI document marks these stream operations as having no security requirement, unlike `/universal`. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- For a static local file, Jellyfin returns `PhysicalFileResult` with `EnableRangeProcessing = true`. For a transcoded file, `GetTranscodedFile` sets the response header `Accept-Ranges: none` before returning a `FileStreamResult`. — [FileStreamResponseHelpers.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Helpers/FileStreamResponseHelpers.cs)
- `/Audio/{itemId}/universal` decides `isStatic` from the selected media source’s direct-play capability; when not static and the transcoding protocol is HLS, it returns an HLS master playlist; otherwise it delegates to the progressive audio stream helper. — [UniversalAudioController.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Controllers/UniversalAudioController.cs)
- `POST /Items/{itemId}/PlaybackInfo` returns `PlaybackInfoResponse` with `MediaSources` and `PlaySessionId`. Each `MediaSourceInfo` includes `SupportsDirectPlay`, `SupportsDirectStream`, `SupportsTranscoding`, `Container`, `MediaStreams`, `TranscodingUrl`, `TranscodingContainer`, and `TranscodingSubProtocol`. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- Jellyfin builds `TranscodingUrl` with `StreamInfo.ToUrl`, which appends `&ApiKey=<accessToken>` when an access token is supplied. `MediaInfoHelper` passes the caller’s token into that builder. — [StreamInfo.cs](https://github.com/jellyfin/jellyfin/blob/master/MediaBrowser.Model/Dlna/StreamInfo.cs); [MediaInfoHelper.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Helpers/MediaInfoHelper.cs)
- Jellyfin’s own reverse-proxy docs explicitly warn that authentication information can appear in the URL as `api_key`, and recommend censoring full request paths in logs. — [Jellyfin reverse-proxy docs](https://jellyfin.org/docs/general/post-install/networking/reverse-proxy/)
- Jellyfin’s transcoding docs describe the client as sending device profiles and the server choosing the best quality within the client’s capabilities; direct play delivers the file without transcoding, while transcode changes the media. — [Jellyfin transcoding docs](https://jellyfin.org/docs/general/post-install/transcoding/)
- HTTP Range semantics: a successful partial response is `206 Partial Content` with `Content-Range`; an unsatisfiable range is `416 Range Not Satisfiable`; `Accept-Ranges` advertises support. — [MDN Range requests](https://developer.mozilla.org/en-US/docs/Web/HTTP/Range_requests)
- Radio’s Jellyfin client is deliberately small and read-only: it sends GET only, keeps the credential in the `Authorization` header, refuses redirects, bounds JSON/image responses, validates base URLs and IDs, and never exposes the token through its API. — [Radio client.go](the standalone Radio checkout/backend/internal/jellyfin/client.go)
- Radio builds `/Audio/{id}/universal` URLs with a fixed device ID and fixed audio profile parameters, and uses a separate streaming client with a longer deadline and no redirects. — [Radio universal.go](the standalone Radio checkout/backend/internal/jellyfin/universal.go)
- Radio’s artwork route authenticates the app session, fetches the image through its Jellyfin client, validates the image bytes and dimensions, derives the MIME type from the bytes, and sets `Cache-Control: private` plus `X-Content-Type-Options: nosniff`. — [Radio artwork.go](the standalone Radio checkout/backend/cmd/radio/artwork.go); [Radio image.go](the standalone Radio checkout/backend/internal/jellyfin/image.go)

### Proposed Contract (inference from the cited API behaviour)

**Public app routes (same origin as the PWA):**

| Method | Route | Purpose |
| --- | --- | --- |
| `GET` | `/api/v1/healthz` | Process liveness only; no upstream detail. |
| `GET` | `/api/v1/readyz` | App DB + last upstream validation status; generic status only. |
| `GET` | `/api/v1/auth/state` | `{authenticated, server, user, quickConnectEnabled}`; no token. |
| `POST` | `/api/v1/auth/password` | `{username,password}`; sets app session cookie; generic errors. |
| `POST` | `/api/v1/auth/quick-connect/start` | Starts Jellyfin Quick Connect; returns `{code,expiresAt}`; secret stays server-side. |
| `GET` | `/api/v1/auth/quick-connect/status` | `{state:"pending"\|"authorized"\|"expired"\|"disabled"}`; no cookie change. |
| `POST` | `/api/v1/auth/quick-connect/complete` | Exchanges the held secret; sets app session cookie. |
| `POST` | `/api/v1/auth/logout` | Revokes the Jellyfin token via `/Sessions/Logout`, revokes app session, clears cookie. |
| `GET` | `/api/v1/me` | App user + upstream server summary. |
| `GET` | `/api/v1/library` | Music library/libraries found via `/UserViews`. |
| `GET` | `/api/v1/albums?offset=&limit=&q=&sort=` | Paged album summaries. |
| `GET` | `/api/v1/albums/{albumId}` | Album detail plus ordered tracks. |
| `GET` | `/api/v1/artists?offset=&limit=&q=` | Album artists via `/Persons`. |
| `GET` | `/api/v1/artists/{artistId}/albums` | Albums filtered by `albumArtistIds`. |
| `GET` | `/api/v1/search?q=&limit=` | Grouped tracks/albums/artists. |
| `GET` | `/api/v1/tracks/{trackId}` | Track metadata and user data. |
| `GET`/`HEAD` | `/api/v1/tracks/{trackId}/stream` | Session-bound audio; Range on direct play; `?startMs=` only for explicit transcode seek. |
| `GET`/`HEAD` | `/api/v1/art/{itemId}?size=` | Session-bound JPEG/PNG artwork; never SVG. |
| `PUT`/`DELETE` | `/api/v1/tracks/{trackId}/favorite` | Write-through to Jellyfin. |
| `POST`/`DELETE` | `/api/v1/tracks/{trackId}/played` | Write-through to Jellyfin. |
| `POST` | `/api/v1/playback/{trackId}/start` | Validate and forward playback start to Jellyfin. |
| `POST` | `/api/v1/playback/{trackId}/progress` | Forward position/pause state. |
| `POST` | `/api/v1/playback/{trackId}/stop` | Forward stop/completion. |

Use Jellyfin item IDs directly in these routes (validated as `^[A-Za-z0-9_-]{1,128}$`), or an app-side opaque ID that maps to one. IDs are opaque and not secrets; the session cookie is the authorization boundary. Do not create signed media URLs that embed the upstream token.

**Session and cookie contract:**

- Cookie: `__Host-music_session`, `Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/`, no `Domain`. The `__Host-` prefix requires HTTPS, a secure cookie, `Path=/`, and no `Domain`. Radio uses exactly this pattern for `__Host-radio` and derives CSRF from the session token. — [Radio auth.go](the standalone Radio checkout/backend/internal/auth/auth.go)
- App session token: 256 bits of randomness, returned once in the cookie; store only its SHA-256 hash in SQLite. Rotate on login. Use an absolute TTL (for example 30 days) and an idle TTL (for example 7 days), touching at most every few minutes.
- CSRF: mutations require `X-CSRF-Token` and an exact `Origin` match. Derive the CSRF token from the session token with a domain-separated HMAC and a persistent key, or store a hash; do not reuse the session token as the CSRF token.
- Login responses must not reveal whether a username exists. Map Jellyfin failures to a small app error set: `invalid_credentials`, `account_disabled`, `session_limit`, `device_not_allowed`, `server_unreachable`, `server_starting`, `unsupported_server`.
- Rate-limit password attempts per client IP and per username. A personal app exposed to the internet must not become a credential-stuffing relay or an easy way to trigger Jellyfin’s account lockout. Prefer private access (WireGuard/private DNS) as defense in depth.

**Upstream token storage:**

- Store the Jellyfin access token encrypted at rest with AES-256-GCM. Keep the key in a separate file with mode `0600` (or an OS keyring), and bind the ciphertext to `server_id`, `user_id`, and `device_id` as AAD. Never store the Jellyfin password.
- Never put the token in localStorage, IndexedDB, a cookie readable by JavaScript, a URL, a log line, an error body, or an analytics event.
- On logout: call `POST /Sessions/Logout`, delete the encrypted token, revoke all app sessions, and clear the cookie. If the upstream logout fails, still clear local state and report “signed out locally; upstream session may remain”.
- On a 401/403 from Jellyfin: clear the token and app sessions, mark the upstream as disconnected, and show a re-login screen. Do not retry in a loop.
- On app startup, do not block on Jellyfin. Serve the shell; validate the token lazily with `/Users/Me`; show a clear “Jellyfin unavailable” state if the request fails.

**Direct-play vs transcode contract:**

1. Call `POST /Items/{trackId}/PlaybackInfo` with the app’s `DeviceProfile` and `userId`. Inspect the first `MediaSourceInfo`.
2. If `SupportsDirectPlay` is true for the browser’s advertised container/codec, use the static stream path:
   `GET /Audio/{trackId}/stream?static=true&mediaSourceId=…&deviceId=…&userId=…` with the `Authorization` header. Do not return this URL to the browser.
3. If direct play is not possible, choose a transcode profile (for example MP3 or AAC stereo) and use `/Audio/{trackId}/universal`, or HLS only if the app implements playlist/segment proxying. Set `enableRedirection=false` and `enableRemoteMedia=false` unless remote media is explicitly wanted, so a 302 cannot leak or bypass the proxy.
4. If `PlaybackInfo` returns a `TranscodingUrl`, parse it server-side, remove `ApiKey` (and any `api_key`), validate the path is an allowed `/Audio/...` route, and re-issue the request with the header token. Never hand the raw URL to the browser.
5. For direct play, forward `Range`/`If-Range`, preserve `206`, `Content-Range`, `Content-Length`, `Accept-Ranges`, `ETag`, and `Last-Modified`, and stream the body. For transcode, set `Accept-Ranges: none` and do not forward a `206` claim.
6. For a transcode seek, the browser cannot rely on native Range. Implement an explicit `?startMs=` restart (server converts to `startTimeTicks`) or use HLS. A native `<audio>` seek bar will otherwise appear to work while the server ignores the range.

**Security rules for the proxy:**

- No generic reverse proxy. Implement a route/method allowlist in the Go client. The allowed upstream surface for this app is roughly: `/System/Info/Public`, `/Users/AuthenticateByName`, `/Users/AuthenticateWithQuickConnect`, `/QuickConnect/*`, `/Users/Me`, `/UserViews`, `/Items` (read and playback-info), `/Persons`, `/Search/Hints`, `/Audio/*` (GET/HEAD only), `/Sessions/Playing*`, `/Sessions/Logout`, `/UserFavoriteItems/*`, `/UserPlayedItems/*`, `/UserItems/*/UserData`. Never expose `/Users/New`, `/Users/{id}/Policy`, `/Library/*`, `/Plugins`, `/Auth/Keys`, `/System/*` administration, or delete/refresh routes.
- Never accept an upstream URL, host, path, or query string from the browser. Build URLs from validated IDs and fixed query parameters. Reject `..`, absolute URLs, control characters, and unexpected schemes.
- Do not follow redirects. Jellyfin can 302 to remote media; the app should treat that as an error or explicitly proxy the remote fetch, not forward the redirect.
- Strip hop-by-hop headers, upstream `Set-Cookie`, `Server`, and `X-Powered-By`. Do not forward the browser’s `Authorization` or `Cookie` upstream. Do not forward upstream `WWW-Authenticate` unless the app intentionally maps it.
- Bound JSON responses (for example 8 MiB), image responses (for example 8 MiB and a pixel cap), and request bodies (for example 16 KiB). Stream audio; do not read it into memory. Use `http.MaxBytesReader` for JSON.
- Use a normal JSON timeout (10–15 seconds), a separate image timeout, and an idle-based stream timeout. Do not copy Radio’s 90-second total stream timeout for full-length music: a long track on a slow link would be cut off. Use `ResponseHeaderTimeout` plus context cancellation / idle read deadlines, and cancel upstream when the browser disconnects.
- Separate concurrency limits for direct streams and transcodes. A few simultaneous transcodes can saturate a small Jellyfin host; return `429`/`503` with `Retry-After` rather than queueing unbounded work.
- Validate content types. For audio, accept only `audio/*`; for images, accept only JPEG/PNG/WebP that the server actually decoded/validated. Never proxy SVG from Jellyfin: SVG can carry script and is not needed for album art. Radio’s image path requests JPEG, validates dimensions/pixels, and derives MIME from decoded bytes; borrow that.
- Set `X-Content-Type-Options: nosniff`, `Content-Security-Policy` with `frame-ancestors 'none'`, `Referrer-Policy: no-referrer`, HSTS on HTTPS, and `Cross-Origin-Resource-Policy: same-origin`. Do not enable CORS unless the app is deliberately split across origins; if it is, allow only the exact dev origin and credentials.
- Access logs must log the route template and status, not the raw path/query. A `Range` request path is safe, but an upstream `ApiKey` query is not.
- The app’s own API is the scope boundary because Jellyfin user tokens have no OAuth-style scopes. Do not expose a “call any Jellyfin endpoint” escape hatch.

### Gaps

- The exact `/Audio/{id}/stream?static=true` behaviour with a header-only token on Jellyfin 12.4 is not documented in the OpenAPI security block; verify on a disposable instance.
- `PlaybackInfo`’s `TranscodingUrl` format can change; the app should parse it defensively and prefer constructing its own fixed `/Audio/...` request. Verify whether 12.4 returns the legacy lowercase `/audio/...` path and whether the `ApiKey` parameter is still present.
- HLS audio proxying needs a separate design: master playlist and segment URLs may include tokens or absolute URLs, and rewriting them correctly is more work than progressive streaming. Do not claim HLS support until tested.
- Browser codec support (FLAC, Opus, ALAC, AAC in MP4, MP3) varies; the app needs a capability probe and a tested transcode fallback.

## 4. What catalog and search contract should the Svelte PWA use?

### Takeaway

Use Jellyfin’s `/UserViews` to find the Music library, then `/Items` with fixed, server-built queries for albums, tracks, and search. Always send `userId`, `includeItemTypes`, `recursive=true`, an explicit `limit`, and the fields you actually need. Use `/Search/Hints` for fast typeahead, `/Persons` for album artists on 12.x, and Jellyfin’s image endpoints with cache tags. Do not mirror the whole catalog into a second source of truth; cache briefly and write favorites/played/progress back to Jellyfin.

### Cited Findings

- `GET /UserViews?userId=…` returns `BaseItemDtoQueryResult`; a Music library is a `CollectionFolder` with `CollectionType=music`. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- `GET /Items` accepts `userId`, `parentId`, `recursive`, `includeItemTypes`, `excludeItemTypes`, `searchTerm`, `sortBy`, `sortOrder`, `startIndex`, `limit`, `fields`, `filters`, `isFavorite`, `isPlayed`, `genres`, `years`, `artistIds`, `albumArtistIds`, `albumIds`, `ids`, `enableImages`, `imageTypeLimit`, `enableImageTypes`, `enableUserData`, and `enableTotalRecordCount`. It returns `BaseItemDtoQueryResult` with `Items`, `TotalRecordCount`, and `StartIndex`. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- `BaseItemDto` includes `Id`, `Name`, `SortName`, `Album`, `AlbumId`, `AlbumArtist`, `AlbumArtists[]`, `Artists[]`, `ArtistItems[]`, `AlbumPrimaryImageTag`, `ImageTags`, `RunTimeTicks`, `IndexNumber`, `ParentIndexNumber`, `ProductionYear`, `Genres`, `ProviderIds`, `MediaSources`, `UserData`, `Type`, `MediaType`, `CollectionType`, `ChildCount`, `RecursiveItemCount`, `DateCreated`, `PremiereDate`, `Container`, `HasLyrics`, and `Etag`. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- `UserItemDataDto` includes `PlaybackPositionTicks`, `PlayCount`, `IsFavorite`, `Played`, `LastPlayedDate`, and `PlayedPercentage`. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- `GET /Search/Hints` accepts `searchTerm`, `userId`, `includeItemTypes`, `excludeItemTypes`, `mediaTypes`, `parentId`, `startIndex`, `limit`, and returns `SearchHintResult` with `SearchHints` and `TotalRecordCount`. Each `SearchHint` has `ItemId`/`Id`, `Name`, `Type`, `MediaType`, `Album`, `AlbumId`, `AlbumArtist`, `Artists`, `RunTimeTicks`, `PrimaryImageTag`, and related fields. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- Jellyfin 12.0 marks `GetArtists` and `GetAlbumArtists` obsolete and says to use `GetPersons`; `GET /Persons` accepts `userId`, `parentId`, `searchTerm`, `personTypes`, `startIndex`, `limit`, `fields`, `enableImages`, `enableUserData`, and `enableImageTypes`, and returns `BaseItemDtoQueryResult`. — [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/); [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- `GET /Items/{itemId}/Images/{imageType}/{imageIndex}` accepts `maxWidth`, `maxHeight`, `width`, `height`, `quality` (0–100), `fillWidth`, `fillHeight`, `tag`, `format`, `percentPlayed`, `unplayedCount`, and `blur`; `ImageFormat` supports `Bmp`, `Gif`, `Jpg`, `Png`, `Webp`, `Svg`. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- `POST`/`DELETE /UserFavoriteItems/{itemId}` and `POST`/`DELETE /UserPlayedItems/{itemId}` return the updated `UserItemDataDto`. `GET /UserItems/{itemId}/UserData` returns it; `POST` updates it. — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- Jellyfin 12.0 changed `GetItems` to apply `recursive` when filters are requested, limited to requests with `includeItemTypes`; the release notes warn the same query can return a different result set. — [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/)

### Proposed App API and Query Mapping (inference)

**Library discovery:**

```
GET /UserViews?userId={userId}
→ find Items[] where CollectionType == "music"
```

If there are multiple music libraries, return them and let the user choose; use the chosen `Id` as `parentId`. If none, show an empty state and link to Jellyfin administration rather than creating a library.

**Album list:**

```
GET /Items
  ?userId={userId}
  &parentId={musicLibraryId}
  &recursive=true
  &includeItemTypes=MusicAlbum
  &sortBy=SortName
  &sortOrder=Ascending
  &startIndex={offset}
  &limit=100
  &enableImages=true
  &imageTypeLimit=1
  &enableImageTypes=Primary
  &enableUserData=true
  &fields=Genres,ProductionYear,ProviderIds,ChildCount,DateCreated
```

Map `Name` → title, `AlbumArtist`/`AlbumArtists[0].Name` → artist, `ProductionYear` → year, `ChildCount` → track count, and `ImageTags.Primary` or `AlbumPrimaryImageTag` → art tag. Use `TotalRecordCount` for the page count. Cap `limit` at 100–200 in the app; do not accept an unbounded client limit.

**Album tracks:**

```
GET /Items
  ?userId={userId}
  &parentId={albumId}
  &recursive=false
  &includeItemTypes=Audio
  &sortBy=ParentIndexNumber,IndexNumber
  &sortOrder=Ascending
  &enableUserData=true
  &fields=MediaSources,Genres,ProviderIds
```

Use `ParentIndexNumber` as disc number and `IndexNumber` as track number. `RunTimeTicks / 10_000` gives milliseconds (Jellyfin ticks are 10,000 per millisecond). If a track has no `ImageTags.Primary`, fall back to the album’s `AlbumPrimaryImageTag` and album ID for art.

**Albums by artist:**

```
GET /Items
  ?userId={userId}
  &recursive=true
  &includeItemTypes=MusicAlbum
  &albumArtistIds={artistId}
  &sortBy=ProductionYear,SortName
  &sortOrder=Ascending
  &limit=100
  &enableImages=true
  &imageTypeLimit=1
  &enableImageTypes=Primary
```

`albumArtistIds` is the documented filter. Use `artistIds` for track-level performer filtering if needed; do not conflate the two.

**Artist list (12.x):**

```
GET /Persons
  ?userId={userId}
  &parentId={musicLibraryId}
  &personTypes=AlbumArtist
  &startIndex={offset}
  &limit=100
  &enableImages=true
  &imageTypeLimit=1
  &enableImageTypes=Primary
  &enableUserData=true
```

`/Persons` has no `sortBy` parameter in the 12.4 spec; it exposes name filters (`nameStartsWith`, `nameLessThan`, `nameStartsWithOrGreater`) and default ordering. If the UI needs exact A–Z paging, either use the name filters or verify whether `/Items?includeItemTypes=MusicArtist` is still acceptable in 12.x. Do not build on the obsolete `/Artists` routes.

**Search:**

```
GET /Search/Hints
  ?userId={userId}
  &searchTerm={q}
  &includeItemTypes=Audio,MusicAlbum,MusicArtist
  &limit=10
```

Use hints for the quick search dropdown (they are lightweight and include `ItemId`/`Id`, `Type`, `Album`, `AlbumArtist`, and image tags). For a full search page, use `/Items` with `searchTerm`, `recursive=true`, `includeItemTypes=Audio,MusicAlbum,MusicArtist`, explicit `limit`, and `fields`. Deduplicate by type + ID; a hint and an item can describe the same album/track.

**Artwork:**

```
GET /Items/{itemId}/Images/Primary
  ?tag={imageTag}
  &maxWidth=300
  &maxHeight=300
  &quality=90
  &format=Jpg
```

Use the album ID and `AlbumPrimaryImageTag` when the track has no primary image tag. The `tag` enables strong caching. The app proxy should expose `/api/v1/art/{itemId}?size=300`, fetch upstream with the token, reject SVG, validate JPEG/PNG/WebP bytes and dimensions, and serve `Cache-Control: private, max-age=86400` with `nosniff`. Do not let the browser choose an arbitrary upstream `itemId` without validation; an authenticated user can only see items Jellyfin allows, but the app should still confirm the item is an album/track/artist.

**Write-through:**

- Favorite: `POST /UserFavoriteItems/{itemId}?userId=…` / `DELETE`; update local UI only after a successful response.
- Played: `POST /UserPlayedItems/{itemId}?userId=…` / `DELETE`.
- Playback progress: `POST /Sessions/Playing`, `/Sessions/Playing/Progress`, `/Sessions/Playing/Stopped` with `ItemId`, `PlaySessionId`, `MediaSourceId`, `PositionTicks`, `IsPaused`, and `PlayMethod` (`DirectPlay` or `Transcode`). — [Official OpenAPI stable spec](https://api.jellyfin.org/openapi/jellyfin-openapi-stable.json)
- Do not mark a track played locally and claim Jellyfin saved it. Jellyfin is the source of truth; if the upstream write fails, show the failure and keep the previous state.

**Caching:**

- Cache album/track metadata for a short TTL (for example 30–60 seconds) or key it by `Etag`/`DateLastSaved`; do not build a permanent second catalog.
- Cache artwork by `tag` with a private cache. Clear private caches on logout.
- Do not cache `/api/v1/*` responses in a shared cache; they are per-session. Use `Cache-Control: private, no-store` for auth and JSON, `private, max-age=…` for art, and `private, no-store` or a very short TTL for audio.
- If the app is offline, show the cached shell and an honest “library unavailable” state. Do not present stale metadata as current.

**PWA specifics:**

- Keep the PWA and API on one origin. The service worker should cache only the app shell and hashed static assets; use network-only for `/api/v1/*` and audio. If it intercepts media, it must correctly forward `Range` and return `206`; the web.dev guidance on service-worker range requests is the relevant reference. — [web.dev: Handle range requests in a service worker](https://web.dev/articles/sw-range-requests)
- Use the Media Session API for lock-screen metadata/artwork and play/pause/seek handlers. Keep the audio element same-origin so the session cookie is sent; do not put a Jellyfin token in the `src`.
- For iOS, background audio and lock-screen behavior need a physical-device test. Jellyfin 12.0’s release notes mention improved iOS background audiobook playback, but that is Jellyfin’s client, not proof for this PWA. — [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/)
- Installability needs HTTPS, a manifest with `name`, `short_name`, `start_url`, `scope`, `display`, `theme_color`, `background_color`, and 192/512 icons. Do not cache authenticated JSON in the service worker.

### Inferences

- `/Items` is the workhorse; `/Search/Hints` is the typeahead. Using `/Items` for every keystroke is wasteful and can return large payloads.
- Always set `recursive=true` and `includeItemTypes` explicitly because of the 12.0 `GetItems` change. Do not rely on server defaults.
- Prefer `ParentIndexNumber,IndexNumber` for album track order; `SortName` alone will reorder multi-disc albums incorrectly.
- Treat all Jellyfin text as untrusted. Svelte escapes text by default; do not use `{@html}` for titles, artist names, overviews, or lyrics. Sanitize or reject HTML if the UI ever renders rich descriptions.
- Reject SVG artwork upstream. Request `format=Jpg` and validate the decoded image; a malicious or unusual library image should not become an XSS vector.
- A separate app-side catalog database is not justified for v1. Jellyfin already provides search, sorting, paging, user data, and artwork tags. App SQLite should hold auth/session state and optional short-lived cache, not a canonical music catalog.

### Gaps

- The 12.4 spec still lists `/Artists` and `/Artists/AlbumArtists` even though the 12.0 release notes mark them obsolete. The replacement `/Persons?personTypes=AlbumArtist` returns person records; whether the returned IDs are always identical to the `AlbumArtists[].Id` values used by `/Items?albumArtistIds=` needs a disposable test.
- `/Persons` has no `sortBy` in the 12.4 spec, so exact alphabetical paging may require name filters or a different endpoint. Verify on 12.4.
- Jellyfin search ranking and matching semantics are not documented; `Search/Hints` may include plugin-provided results in 12.x. Test with accented names, punctuation, and non-Latin scripts.
- Whether Jellyfin marks a track played automatically on `/Sessions/Playing/Stopped`, or whether the app must also call `/UserPlayedItems`, needs verification. Do not double-count plays.
- The app’s proposed `/api/v1` routes and DTOs are a design inference, not a Jellyfin contract. They should be written into the app’s own `docs/API.md` before implementation.

## 5. Which Radio patterns are useful, and which are radio-specific?

### Takeaway

Borrow Radio’s small, security-focused patterns: one origin, a read-only Jellyfin client with the token in a header, no redirects, bounded responses, validated images, a `__Host-` session cookie with hashed tokens and CSRF, and private artwork caching. Do not borrow the shared-station machinery: the station clock, shared queue and votes, live HLS epochs, crossfade, listener presence, invite roles, or the server-owned API-key trust model.

### Cited Findings

- Radio’s architecture is one Go service with an embedded Svelte player and SQLite; the browser talks only to Radio, and Radio talks read-only HTTP(S) to Jellyfin. — [Radio architecture](the standalone Radio checkout/docs/ARCHITECTURE.md)
- Radio’s Jellyfin package is explicitly read-only: GET only, credential in the `Authorization` header, redirects refused, response sizes bounded, token never exposed through its API. — [Radio client.go](the standalone Radio checkout/backend/internal/jellyfin/client.go)
- Radio validates the base URL (HTTPS by default, HTTP only with explicit opt-in, no userinfo/query/fragment), validates IDs, caps page sizes, and refuses to inherit ambient proxy settings. — [Radio client.go](the standalone Radio checkout/backend/internal/jellyfin/client.go)
- Radio’s universal audio builder uses a fixed device ID and fixed AAC/MP3 profiles, and its response function uses a separate streaming client with a 90-second total deadline and no redirects. — [Radio universal.go](the standalone Radio checkout/backend/internal/jellyfin/universal.go)
- Radio’s auth package uses `__Host-radio` (`Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/`), 256-bit tokens, SHA-256 storage, CSRF derived with a domain-separated HMAC, a 30-day absolute TTL and a 7-day idle TTL. — [Radio auth.go](the standalone Radio checkout/backend/internal/auth/auth.go)
- Radio’s artwork route requires an app session, fetches through the Jellyfin client, validates image bytes/dimensions, derives MIME from bytes, and sets private cache plus `nosniff`. — [Radio artwork.go](the standalone Radio checkout/backend/cmd/radio/artwork.go); [Radio image.go](the standalone Radio checkout/backend/internal/jellyfin/image.go)
- Radio’s operations guide keeps the Jellyfin credential in a separate file, rejects a raw API key in an environment variable, requires HTTPS to Jellyfin unless explicitly allowed, and documents a trusted-proxy peer for forwarded client addresses. — [Radio operations](the standalone Radio checkout/docs/OPERATIONS.md)
- Radio’s API guide uses a single `__Host-` cookie, exact `Origin` plus `X-CSRF-Token` for mutations, `private, no-store` JSON, and a bounded JSON body. — [Radio API](the standalone Radio checkout/docs/API.md)
- Radio’s SSE route sets `text/event-stream`, `private, no-store`, `X-Accel-Buffering: no`, and `nosniff`; it is used for shared station state, not media. — [Radio sse.go](the standalone Radio checkout/backend/cmd/radio/sse.go)

### Inferences

**Borrow:**

- One origin for UI, API, and media. It avoids CORS, keeps the session cookie same-site, and makes `<audio>` requests carry the cookie naturally.
- The small read-only Jellyfin client shape: fixed base URL, GET/HEAD/POST allowlist, token in the header, no redirects, bounded JSON, validated IDs, no token in errors.
- The image proxy shape: authenticate, fetch, decode/validate, derive MIME, private cache, `nosniff`.
- The session shape: `__Host-` cookie, hashed tokens, CSRF HMAC, absolute + idle TTL, rotation on login.
- The operational shape: credential file with restrictive permissions, HTTPS-only upstream by default, explicit HTTP opt-in, exact trusted-proxy peer, no raw secrets in environment variables, no full URLs in logs.
- The frontend API client shape: same-origin `fetch`, `credentials: "same-origin"`, CSRF header on mutations, no token in JavaScript storage, typed error envelope.

**Do not borrow:**

- The station clock, shared program/queue, voting rounds, vote caps, scheduler, playout epochs, listener presence, and station status. A personal player is request-driven and has no shared timeline.
- AAC HLS segmentation, MP3 fallback handles, crossfade, audio preparation/caching, and listener fan-out. Those exist to serve one shared radio stream; a personal player should stream the selected track directly.
- Invite redemption, member/device roles, admin routes, audit, and moderation. A personal app needs one authenticated owner, not a station membership system.
- The API-key trust model. Radio is a server-owned station with a dedicated API key; the personal app authenticates a Jellyfin user and must use that user’s token, not an administrator-level key.
- The 90-second total stream timeout. It is tuned for Radio’s normalized track fetch; a full-length music stream needs an idle-based or much longer timeout.

### Gaps

- Radio’s code is a working reference, not a specification. Its Jellyfin behaviour was built against an earlier Jellyfin version; confirm 12.x behavior rather than copying assumptions.
- Radio’s frontend is a shared-radio player; its playback state, SSE reconciliation, and transport negotiation should not be transplanted into a request-driven music app without a new design.

## 6. What verification plan proves the contract and security properties?

### Takeaway

Verify in three layers: (1) unit tests against a fake Jellyfin with strict request assertions, (2) a disposable Jellyfin 12.x instance for auth, Quick Connect, Range, and catalog behavior, and (3) a browser/PWA pass for playback, seeking, session expiry, and mobile layout. Add a security/log audit and a deployment check for Known Proxies and HTTPS. The household server is not a test fixture.

### Cited Findings

- Jellyfin’s Quick Connect implementation uses a 10-minute in-memory request lifetime, a 6-digit numeric code, and a 32-byte secret; these are the values to assert in tests. — [QuickConnectManager.cs](https://github.com/jellyfin/jellyfin/blob/master/Emby.Server.Implementations/QuickConnect/QuickConnectManager.cs)
- Static files use `EnableRangeProcessing = true`; transcoded responses set `Accept-Ranges: none`. These are the expected proxy behaviours for `206` vs no-range. — [FileStreamResponseHelpers.cs](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Helpers/FileStreamResponseHelpers.cs)
- `TranscodingUrl` appends `ApiKey=<token>`; a test should assert that the token never appears in any browser-facing response. — [StreamInfo.cs](https://github.com/jellyfin/jellyfin/blob/master/MediaBrowser.Model/Dlna/StreamInfo.cs)
- Jellyfin 12.0 removed legacy auth and obsolete routes; a test should assert that the app uses `/Users/AuthenticateByName` and the modern header, and does not call `/emby/` or `/mediabrowser/`. — [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/)
- Jellyfin’s reverse-proxy docs require Known Proxies before forwarded headers are trusted; a deployment test should confirm the app’s outbound address is listed and that spoofed `X-Forwarded-For` from an untrusted peer is ignored. — [Jellyfin reverse-proxy docs](https://jellyfin.org/docs/general/post-install/networking/reverse-proxy/)
- Radio’s testable client uses `httptest` and asserts header/query construction, redirect refusal, bounded reads, and invalid-input rejection; the same style fits the new app. — [Radio client_test.go](the standalone Radio checkout/backend/internal/jellyfin/client_test.go)

### Test Matrix (inference)

**A. Unit tests with a fake Jellyfin (`httptest`)**

| Area | Assertions |
| --- | --- |
| Login | Exact `Authorization` header with escaped `Client`/`Device`/`DeviceId`/`Version`; JSON body `Username`/`Pw`; no token in URL; 401 maps to `invalid_credentials`; 403 maps to the right app error; 503 maps to `server_starting`. |
| Token validation | `/Users/Me` is called after login; `ServerId` mismatch is rejected; user ID not in the allowlist is rejected; disabled policy is rejected; token is not echoed in any response. |
| Session | Cookie is `__Host-`, `Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/`, no `Domain`; session token is stored only as a hash; CSRF fails without the header or with a wrong `Origin`; login rotates the session; logout clears the cookie. |
| Quick Connect | Disabled → `disabled`; start returns a 6-digit code and keeps the secret server-side; pending → authorized → complete; expired/404 → `expired`; secret/code never in browser JSON except the code; repeated completion does not create a second token. |
| Proxy allowlist | Only the documented methods/paths are reachable; arbitrary `parentId`, URL, host, path, query, and item ID are rejected; no `/Users/New`, `/Library`, `/Plugins`, `/Auth/Keys`, or delete routes. |
| Range | `Range: bytes=0-1023` → upstream receives it and app returns `206`, `Content-Range`, `Content-Length: 1024`, `Accept-Ranges: bytes`; suffix range works; invalid range → `416`; `HEAD` mirrors `GET` headers without a body; transcode → `Accept-Ranges: none` and no `Content-Range`. |
| Stream lifecycle | Browser disconnect cancels the upstream request; upstream 302 is not forwarded; upstream 401 clears the token; upstream 5xx maps to `502`/`503` without leaking the body; concurrent stream cap returns `429` with `Retry-After`. |
| Images | Non-image body rejected; oversized body rejected; oversized dimensions/pixels rejected; SVG rejected; JPEG/PNG MIME derived from bytes; `Cache-Control: private` and `nosniff` set. |
| Catalog query | Fixed `userId`, `parentId`, `includeItemTypes`, `recursive=true`, `limit`, `sortBy`, `fields`; pagination passes `startIndex`; search term is URL-encoded; `limit` is capped; no client-controlled upstream query string. |
| Logging | Token, password, Quick Connect secret, cookie, `Authorization`, and `ApiKey=` never appear in logs or error bodies. |

**B. Disposable Jellyfin 12.x integration (not the household server)**

Use a pinned Jellyfin 12.x container and a temporary music library with two albums and at least MP3 and FLAC tracks (generated test tones are fine; do not use household media).

1. **Password login:** create a non-admin user; log in; assert `AuthenticationResult.ServerId` equals `/System/Info/Public.Id`; call `/Users/Me`; log out and assert the token is rejected.
2. **Legacy rejection:** call `/emby/Users/AuthenticateByName` and `/mediabrowser/...`; assert 404. Send `X-Emby-Token` with legacy auth disabled; assert 401. Send the modern header; assert success.
3. **Quick Connect:** log in a second API client as the “already authenticated device”; `POST /QuickConnect/Initiate`; `POST /QuickConnect/Authorize?code=…&userId=…` from the second client; poll `/QuickConnect/Connect`; exchange at `/Users/AuthenticateWithQuickConnect`; assert a token and `ServerId`. Test disabled Quick Connect returns 401 on initiate, and an unknown secret returns 404. Do not wait 10 minutes; assert the expiry constant in unit tests or use a server clock injection if available.
4. **Max sessions:** set `MaxActiveSessions=1`; log in with device A; attempt device B; assert the documented failure; then verify that logging in again with device A’s same `DeviceId` replaces the old token rather than adding a session.
5. **Password change:** log in two devices; change the password from one; assert the other token is rejected and the current token still works (per the source behaviour).
6. **Range:** direct-play a file with `Range: bytes=0-1023`; assert `206`, `Content-Range`, and `Accept-Ranges: bytes`. Request an unsatisfiable range; assert `416`. Transcode to MP3/AAC; assert `Accept-Ranges: none` and no `Content-Range`.
7. **PlaybackInfo:** call `POST /Items/{id}/PlaybackInfo` with a browser-like `DeviceProfile`; inspect `MediaSources[0].TranscodingUrl`; assert it contains `ApiKey=` (documenting why the proxy must strip it); assert the app never returns it.
8. **Catalog:** `/UserViews` contains a `music` library; `/Items?includeItemTypes=MusicAlbum` returns albums; `/Items?parentId={albumId}&includeItemTypes=Audio` returns ordered tracks; `/Search/Hints` finds a track/album; `/Persons?personTypes=AlbumArtist` returns artists; favorite/played writes return updated `UserItemDataDto`.
9. **Known Proxies:** run the app proxy in front of Jellyfin; configure the app’s outbound IP as a Known Proxy; send a test `X-Forwarded-For`; assert Jellyfin’s session `RemoteEndPoint` reflects the client, not the proxy. Then remove the Known Proxy and assert the spoofed header is ignored. This is the critical check for `EnableRemoteAccess`.

**C. Browser/PWA verification**

- Login with password; reload; confirm the session persists via the `HttpOnly` cookie and no token is visible in `localStorage`, `sessionStorage`, IndexedDB, or JS-readable cookies.
- Quick Connect: show the code; complete it in a second Jellyfin client; confirm the app transitions to authenticated and the code/secret are not in the URL or console.
- Browse: library → albums → album tracks → artist; search typeahead and full results; empty library; multiple music libraries; long album/track names; non-Latin text; missing artwork.
- Playback: direct-play MP3/AAC/FLAC (as supported); confirm audio starts, pauses, seeks, and resumes; inspect the network panel for `206` on seek for direct play and `Accept-Ranges: none` for transcode; confirm a transcode seek restarts at the requested position or is visibly unsupported.
- Session: logout clears the cookie and revokes upstream; an expired/invalid app session shows login; an upstream 401 shows “Jellyfin session expired”; a second tab shares state without a token leak.
- PWA: install prompt/manifest; offline shell; service worker does not cache `/api/` or audio; Media Session metadata/artwork; mobile viewport; iOS physical-device background/lock-screen test separately (Playwright emulation cannot prove it).
- Security headers: `curl -I` confirms `Content-Security-Policy`, `Referrer-Policy`, `X-Content-Type-Options`, HSTS, and no CORS wildcard. `curl` the media route without a cookie; expect 401, not a public stream.

**D. Commands and checks**

```sh
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
```

For the frontend, use the project’s Svelte checks and build (`npm ci`, `npm run check`, `npm run build`) and the browser test runner chosen for the app. Radio’s project uses Playwright CLI fixtures and a disposable instance; the same approach fits, but the test must not touch production. — [Radio development guide](the standalone Radio checkout/docs/DEVELOPMENT.md)

**E. Operational checks**

- Jellyfin URL is HTTPS, certificate-valid, no userinfo/query/fragment; HTTP is allowed only for a loopback/private Docker network with an explicit opt-in.
- The app’s data directory contains the SQLite DB plus the token-encryption key with restrictive permissions; backups treat both as secrets.
- Jellyfin **Known Proxies** contains the app’s outbound address; the app trusts `X-Forwarded-For` only from its own reverse proxy; spoofed headers from clients are ignored.
- The app does not log full URLs, `Authorization`, cookies, passwords, Quick Connect secrets, or `ApiKey=`.
- Jellyfin outage: the app serves the shell and an honest unavailable state; it does not delete the stored token or claim the library is empty.
- Token revocation: after an upstream password change or admin device revoke, the app detects 401 and asks for re-login.

### Gaps

- No live verification was performed against the household Jellyfin, so its version, reverse-proxy setup, Known Proxies configuration, user policy, and library layout remain unknown.
- A disposable Jellyfin 12.x instance was not started for this research; the integration matrix is a plan, not executed evidence.
- Physical iPhone/Safari background audio, lock-screen controls, and PWA installation cannot be proven by desktop emulation; they require a device test.
- The exact status codes for Jellyfin session-cap, device-approval, and disabled-account failures remain undocumented; assert them in the disposable instance before relying on the error mapping.
