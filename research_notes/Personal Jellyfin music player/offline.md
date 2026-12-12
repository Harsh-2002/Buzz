# Offline and Weak-Network Media Reliability for a Svelte PWA Streaming from a Go Jellyfin Gateway

Scope: browser-platform behaviour only — service-worker range playback and seeking, storage quota/eviction, user-initiated downloads (single track and whole album), album/track download modelling and deduplication, resumable/validated downloads, account isolation and logout, reconnect and iOS background/offline limits. No deployment and no code. All sources are official browser/standards documentation unless marked otherwise; vendor bug trackers and practitioner write-ups are labelled.

## Key Question 1: How do service workers interact with HTTP Range requests and media seeking, and where does it break?

### Takeaway
A service worker may only sit in front of media if it either (a) passes `Range` through untouched to a server that answers `206`, or (b) parses `Range` itself and synthesises a correct `206 Partial Content` from a complete cached response. It cannot cache media "as it streams", and Safari will not play at all from a source that answers `200` to a range probe.

### Cited Findings
- `Range` requests are used by media elements to fetch chunks on demand instead of the whole file; a service worker that re-issues `fetch(event.request)` used to silently drop the `Range` header. Chromium 87+ and recent Safari preserve it; as of October 2020 Firefox had not, and the article points to the WPT `fetch/range/sw.https.window.html` dashboard as the current check. — [web.dev: Handle range requests in a service worker](https://web.dev/articles/sw-range-requests)
- A safe pattern in browsers with the old bug is to not call `event.respondWith()` at all when `event.request.headers.has('range')`, letting the browser's own networking handle it. — [web.dev](https://web.dev/articles/sw-range-requests)
- Serving a range from cache is possible in all browsers but requires parsing `Range` and returning a `206` with only the requested bytes; Workbox's `workbox-range-requests` implements this. — [web.dev](https://web.dev/articles/sw-range-requests); [Workbox: Serving cached audio and video](https://developer.chrome.com/docs/workbox/serving-cached-audio-and-video)
- Media elements must opt into CORS with `crossorigin="anonymous"`, "even for same-origin URLs", for the cache-first strategy to work. — [Workbox: Serving cached audio and video](https://developer.chrome.com/docs/workbox/serving-cached-audio-and-video)
- Runtime caching of media during playback does **not** produce a usable cache entry: "only partial content is fetched from the network during playback", so the asset must be added to the cache ahead of time (`precache`, `cache.add()`, or `warmStrategyCache`). — [Workbox](https://developer.chrome.com/docs/workbox/serving-cached-audio-and-video)
- Workbox 7's `RangeRequestsPlugin` hooks `cachedResponseWillBeUsed`, calls `createPartialResponse()` only when the request has a `Range` header, converts the cached response to a `Blob` and returns `originalBlob.slice(start, end)` as a `206` with `Content-Length` and `Content-Range` set; an existing `206` is passed through and an unsatisfiable range returns `416`. — [Context7: Workbox `RangeRequestsPlugin.ts` / `createPartialResponse.ts`](https://github.com/googlechrome/workbox/blob/v7/packages/workbox-range-requests/src/createPartialResponse.ts)
- Safari requires servers serving audio/video to support `Range`; it probes with `Range: bytes=0-1` and a `200` response breaks playback. — [Phil Nash: Service workers: beware Safari's range request](https://philna.sh/blog/2018/10/23/service-workers-beware-safaris-range-request) (practitioner, widely cited; matches the WebKit change referenced by web.dev)
- `Range` is a CORS-safelisted request header only when it specifies a single byte range in the form `bytes=[0-9]+-[0-9]*`; multi-range values trigger a preflight. — [MDN: CORS-safelisted request header](https://developer.mozilla.org/en-US/docs/Glossary/CORS-safelisted_request_header); [MDN: Range](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Range)

### Inferences
- Cache-first media in a service worker is viable only for **complete, explicitly stored** files. A "cache whatever plays" strategy yields partial/absent entries and cannot support offline seek.
- Synthesising `206` means constructing a new response per range request from a `Blob` slice of the full cached body, not streaming from disk. Because Blob slicing can be reference-based, the cost may be far lower than a full copy, but every seek still allocates a new Body and the whole object stays resident until the last reference drops; this needs measurement on large lossless tracks. Chunked/OPFS storage avoids the question (see KQ8).
- Because `crossorigin` changes the request mode, the Go gateway must send permissive CORS for media even when the PWA is same-origin; otherwise cached media playback fails while direct playback works — an easy-to-miss regression.
- If the gateway transcodes on the fly, its `Content-Length`, `ETag` and `Accept-Ranges` may differ per request. Any offline design must key downloads to a **stable rendition artifact**, not to a transcoding URL.

### Gaps
- No current (2026) first-party statement on Firefox's `Range`-through-service-worker behaviour was found; the only official source is a 2020 article saying it was unfixed. Needs a WPT run, not a doc read.
- The exact memory behaviour of Workbox's range plugin on large files is not documented by Google; the Blob-slice inference above is from reading the implementation, not a published measurement.
- Jellyfin's own `Range`/`ETag`/`Accept-Ranges` behaviour on `/Audio/{id}/universal` was not verified here (out of scope for browser docs) and must be measured against the gateway.

## Key Question 2: How much can we store, and when will the browser delete it?

### Takeaway
Quotas are large and per-origin, not per-user: Chromium allows an origin up to 60% of disk, Firefox 10%/10 GiB best-effort, Safari roughly 60% for browser apps and installed Home Screen web apps on iOS 17+/macOS 14+. Default storage is best-effort and LRU-evictable; only `navigator.storage.persist()` opts out, and Safari additionally wipes script-writable storage after seven days of Safari use without interaction — except for installed web apps.

### Cited Findings
- Storage is managed **per origin**, and quotas/eviction apply to the whole origin even across paths. — [MDN: Storage quotas and eviction criteria](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)
- Two modes: best-effort (default, evictable) and persistent (only removed by the user). `navigator.storage.persist()` requests persistent mode. — [MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria); [MDN: StorageManager.persist()](https://developer.mozilla.org/en-US/docs/Web/API/StorageManager/persist)
- Chromium: origin may use up to **60% of total disk** in both modes; the browser itself caps total use at **80%** of disk. — [MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)
- Firefox: best-effort is the smaller of **10% of disk** or a **10 GiB group limit** per site; persistent allows up to 50% of disk (capped 8 TiB). — [MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)
- Safari (macOS 14 / iOS 17+): ~**60% of disk per origin** for browser apps and for sites saved to Home Screen/Dock; ~15% for embedded WebViews; overall cap 80% of disk for browser apps. Earlier Safari gave ~1 GiB then prompted in 200 MB increments. — [MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)
- Eviction is LRU by origin on storage pressure and skips persistent origins; when an origin is evicted, **all** of its data goes, not part of it. — [MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)
- Safari proactively deletes script-writable storage (IndexedDB, localStorage, sessionStorage, Media keys, **service worker registrations and cache**) after **seven days of Safari use without user interaction** on the site. Cookies set by the server are exempt. — [WebKit: Full Third-Party Cookie Blocking and More](https://webkit.org/blog/10218/full-third-party-cookie-blocking-and-more/)
- Web apps added to the Home Screen "are not part of Safari and thus have their own counter of days of use… We do not expect the first-party in such a web application to have its website data deleted", and WebKit calls deletion there a bug. — [WebKit](https://webkit.org/blog/10218/full-third-party-cookie-blocking-and-more/)
- An installed iOS PWA gets a **separate storage container**; nothing is shared between the PWA and mobile Safari. — [web.dev: Storage for the web](https://web.dev/articles/storage-for-the-web)
- Chromium grants `persist()` automatically based on heuristics — site engagement, installed/bookmarked, notifications permission — without prompting; Firefox prompts the user; Safari auto-approves or denies based on interaction history with no prompt. — [web.dev: Persistent storage](https://web.dev/articles/persistent-storage); [MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)
- Chrome incognito reduces an origin's quota to roughly 5% of disk and clears data when the session ends; quotas are also reduced if "clear cookies and site data on close" is enabled. — [web.dev: Storage for the web](https://web.dev/articles/storage-for-the-web)
- `navigator.storage.estimate()` reports usage/quota across IndexedDB and Cache API; over-quota writes throw `QuotaExceededError`. — [web.dev](https://web.dev/articles/storage-for-the-web); [MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)
- Chromium shipped the Storage Buckets API in Chrome 122, letting a site create buckets the browser may evict independently. — [Chrome for Developers: New in Chrome 122](https://developer.chrome.com/blog/new-in-chrome-122); [Storage Buckets explainer](https://developer.chrome.com/docs/web-platform/storage-buckets)

### Inferences
- A downloaded library of 500 tracks at ~8 MB (AAC/MP3) is ~4 GB; at ~40 MB (FLAC) it is ~20 GB. Both fit desktop Chromium and modern Safari quotas but will collide with the device's free space on a 64/128 GB phone, so a user-set cap plus LRU pruning inside the app is mandatory, not optional.
- Because eviction is all-or-nothing per origin, a single oversized download can wipe the app shell's cache too — the app shell must be re-fetchable, and download state must live in IndexedDB/OPFS metadata that can be rebuilt from the server.
- The seven-day Safari rule does not threaten installed PWAs, but it does threaten anyone using the app in a Safari tab. The product decision "install to Home Screen for offline" is therefore load-bearing, not cosmetic.
- Safari tab vs installed PWA having separate storage means a user who downloads in a tab and later installs the app sees an empty library. The UI must detect standalone mode and explain it.

### Gaps
- No WebKit documentation was found describing the exact criteria by which Safari grants or denies `persist()`. MDN says it is interaction-based; whether a granted persistence also exempts an origin from the seven-day ITP wipe is not stated anywhere official. Treat the installed-PWA exemption as the only reliable Safari guarantee.
- Real-world quota on iOS is not published beyond "about 60% of disk"; the 200 MB incremental prompt behaviour is described as pre-iOS-17 and unverified on current releases.

## Key Question 3: What are the viable user-initiated download paths, per platform?

### Takeaway
There is no single download API. Chromium has `showSaveFilePicker()` writing straight to the user's filesystem; everybody else needs either an `<a download>` + Blob (memory-heavy, lands in the Files/Downloads area) or app-managed storage (OPFS/Cache Storage) with no user-visible file. On iOS, a Blob download inside an installed PWA is a UX dead end and Web Share is the practical escape hatch.

### Cited Findings
- `showSaveFilePicker()` shows a save dialog and returns a `FileSystemFileHandle`; it requires transient user activation and throws `SecurityError` if not called from a user gesture. — [MDN: Window.showSaveFilePicker()](https://developer.mozilla.org/en-US/docs/Web/API/Window/showSaveFilePicker)
- MDN labels `showSaveFilePicker()` "Limited availability… not Baseline" and "Experimental"; a Chromium-only capability summary is widely repeated by practitioners. — [MDN](https://developer.mozilla.org/en-US/docs/Web/API/Window/showSaveFilePicker); [MDN browser-compat note via monge.univ-eiffel mirror](https://monge.univ-eiffel.fr/~forax/MDN/en-US/docs/Web/API/Window/showSaveFilePicker.html)
- Files written through a handle go to a temporary/swap file and only replace the target when the stream is closed; `createWritable({keepExistingData:true})` copies the existing file first, and `mode:"exclusive"` prevents concurrent writers. — [MDN: FileSystemFileHandle.createWritable()](https://developer.mozilla.org/en-US/docs/Web/API/FileSystemFileHandle/createWritable)
- OPFS is the recommended store for file-based content and is available in every modern browser; Cache Storage is recommended for app resources, IndexedDB for other data. — [web.dev: Storage for the web](https://web.dev/articles/storage-for-the-web)
- On iPhone, a web download created via a Blob URL and `<a download>` lands in the **Files app → Downloads**, not Photos. — [dev.to: On iPhone, a web download lands in Files, not Photos](https://dev.to/woshiliyana/on-iphone-a-web-download-lands-in-files-not-photos-53a0) (practitioner); [Apple Support: Where to find downloads](https://support.apple.com/en-us/102440)
- Opening an attachment inside an iOS **Home Screen PWA** is described as a dead end with no way back without relaunching; the suggested mitigation is `navigator.share({files})` (Save to Files / open in another app) instead of navigating. — [multica issue #9552](https://github.com/multica-ai/multica/issues/9552) (practitioner bug report, not vendor documentation)
- Background Fetch is the API designed for long downloads that survive losing connectivity, tab closure or navigation; it is flagged "Limited availability… not Baseline" and "Experimental". — [MDN: Background Fetch API](https://developer.mozilla.org/en-US/docs/Web/API/Background_Fetch_API)
- Background Sync cannot be used for long-running downloads because the service worker must stay alive for the fetch and the browser will terminate it. — [MDN: Background Fetch API](https://developer.mozilla.org/en-US/docs/Web/API/Background_Fetch_API)

### Inferences
- The only path that produces a durable, user-owned file without doubling storage is Chromium's save picker. Everywhere else, "download" means "copy into origin storage", and the user cannot see it outside the app.
- A Blob-based download requires the entire track in memory before the save starts; on a phone with a 20 MB FLAC this is tolerable, on a 200 MB DJ set it is not. The picker path avoids this because bytes stream to disk.
- On iOS the honest product framing is "Available offline inside the app", not "Download file". A "Save to Files" action should use Web Share with a File, and even then only from a user gesture.
- An album download is not a different transport: it is one manifest plus N independent track jobs sharing the same downloader. The UI should show album progress derived from those tracks (and their bytes), while still exposing per-track status; see KQ9.
- Background Fetch being Chromium-only means the cross-platform contract must be "downloads progress while the app is open; they resume when it is next opened", with no promise of completion while backgrounded.

### Gaps
- No Apple or WebKit documentation was found stating whether `<a download>` works inside a standalone iOS Home Screen web app, or where the file lands. The evidence is a practitioner issue report; this needs a device test.
- `navigator.share({files})` availability and File-support nuances in iOS standalone mode were not verified against Apple documentation in this pass.

## Key Question 4: How do we resume interrupted downloads and prove the bytes are correct?

### Takeaway
Resume is a client-side protocol, not a browser feature: request `Range: bytes=N-` with `If-Range: <strong ETag>`, accept either `206` (append) or `200` (start over), persist the committed offset only after the chunk is durably written, and verify length plus a digest at the end. No browser offers a resumable "download manager" API that survives app closure on iOS.

### Cited Findings
- `If-Range` makes a range request conditional on a validator: if it matches, the server returns `206` with the requested part; if not, the **full resource** with `200`. — [MDN: If-Range](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/If-Range)
- `If-Range` may use either `Last-Modified` or `ETag`, **not both**, and a weak ETag (`W/…`) must not be used. Its canonical use case is resuming a download with a guarantee the resource has not changed. — [MDN: If-Range](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/If-Range)
- Writes through `createWritable()` are only reflected in the target file when the stream is closed (temporary/swap file semantics). — [MDN: createWritable()](https://developer.mozilla.org/en-US/docs/Web/API/FileSystemFileHandle/createWritable)
- `Cache.put()`/`cache.add()` and IndexedDB writes can throw `QuotaExceededError`; callers must catch it and free space. — [web.dev: Storage for the web](https://web.dev/articles/storage-for-the-web)
- `Range` on a cross-origin fetch is safelisted only for a single `bytes=N-M` form; anything else preflights. — [MDN: CORS-safelisted request header](https://developer.mozilla.org/en-US/docs/Glossary/CORS-safelisted_request_header)

### Inferences
- Because `If-Range` fails closed to a full `200`, the client must handle a mid-flight validator change by truncating its partial file and restarting; treating `200` as "append" would corrupt the file.
- Because Chromium's writable stream commits only on `close()`, a crash during a large write loses the whole stream, not just the tail. Safer: write fixed-size chunk files (e.g. 4 MB parts) into OPFS, record each part's completion in IndexedDB, and concatenate/stream at play time — or accept restart-on-crash for the picker path.
- "Committed offset" must mean "bytes durably written", so update metadata after the write resolves, not before. Otherwise a kill between metadata write and data write yields a file with a hole that plays as garbage.
- Integrity should be checked against a digest the server supplies for the exact rendition. The browser gives no built-in integrity for `<audio src>` or Cache Storage; `Subresource Integrity` applies to `<script>`/`<link>`, so this must be app code (`crypto.subtle.digest`) plus a server-provided hash.
- Since the gateway transcodes, an `ETag` on the transcoded URL may change when FFmpeg settings or the source file change. The stable key should be `(itemId, source mtime/size, codec, bitrate, container)` and the URL should be content-addressed or versioned so a completed download can be revalidated cheaply.
- Album downloads should resume at **track granularity**: finished tracks are skipped (optionally revalidated by size/ETag), the one interrupted track resumes at its committed byte offset, and the album remains `partial` until every track verifies. A changed validator invalidates only that track, not the album.

### Gaps
- The research did not confirm whether Jellyfin or a Go proxy emits strong `ETag`s and `Accept-Ranges` for `/Audio/{id}/universal`; if it does not, the design must add its own stable downloadable rendition endpoint. This is the single biggest unknown for resume correctness.
- No official documentation was found for a browser API that resumes a download after the PWA process is killed on iOS; the conclusion that it must be app-level is an inference from the absence of Background Fetch/Sync on Safari.

## Key Question 5: How do we isolate accounts and clean up on logout?

### Takeaway
Browsers give **no** per-user storage partitioning inside an origin. Cache names, IndexedDB databases and the OPFS root are shared by every account that uses the same origin and profile, so isolation must be implemented as namespacing plus an explicit purge, and cache reads must be gated on the current session because cached responses bypass server authorization.

### Cited Findings
- Quotas and eviction are per origin, and the same origin serving several "sites" (paths) shares one bucket. — [MDN: Storage quotas and eviction criteria](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)
- `Clear-Site-Data: "cache"` clears the HTTP cache; `"storage"` clears localStorage, sessionStorage, IndexedDB, service worker registrations, Web SQL, FileSystem API data and plugin data; `"cookies"` clears cookies and HTTP auth credentials; `"*"` clears everything listed. — [MDN: Clear-Site-Data](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Clear-Site-Data)
- The documented `"storage"` list does **not** name the Cache Storage API, and `"cache"` is described as the HTTP cache (possibly including pre-rendered pages, bfcache, script caches). — [MDN: Clear-Site-Data](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Clear-Site-Data)
- Clearing `"storage"` unregisters service workers for the origin. — [MDN: Clear-Site-Data](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Clear-Site-Data)
- Installing an iOS PWA creates a storage container separate from Safari, so the two do not share downloads or sessions. — [web.dev: Storage for the web](https://web.dev/articles/storage-for-the-web)
- Storage Buckets (Chromium 122+) allow independent eviction per bucket, but not per end-user account. — [Chrome for Developers: New in Chrome 122](https://developer.chrome.com/blog/new-in-chrome-122)

### Inferences
- Namespacing convention: cache names `media:<userId>:<renditionId>`, IndexedDB object stores keyed by `userId`, OPFS directory `/users/<userId>/…`. A user switch must not be able to `match()` another user's cache by URL alone.
- Do **not** rely on `Clear-Site-Data` for logout: it may not purge Cache Storage, and `"storage"` unregisters the service worker, destroying offline capability for every other account on that device. App-level purge (`caches.delete` for that user's cache names, IDB range delete, OPFS directory removal) is the correct tool.
- The privacy hazard is real: if the service worker serves `/media/<id>` cache-first without checking who is logged in, a second user on the same phone can play the first user's downloaded library. Cache lookups must be keyed by the active session, and the SW must fall through to network/401 when the session does not match.
- Because quota is shared, one account's downloads can evict another's. A per-user cap plus a global cap is needed, and eviction must delete metadata and bytes together or the library shows phantom entries.
- Because one track can be pinned by an individual download and by one or more album manifests, deletion must be reference-aware: remove the pin or manifest, then sweep blobs no longer referenced by anything. Stored refcounts drift after a crash; recomputing membership from manifests is safer.
- In private/incognito windows the whole question is moot — data is discarded at session end — so the UI should detect and warn rather than pretend downloads are durable.

### Gaps
- Whether any current browser actually clears Cache Storage in response to `Clear-Site-Data: "storage"` is not stated in MDN's directive list; the spec text was not read in this pass. Treat it as unreliable and purge explicitly.
- No official guidance was found on multi-account isolation patterns for Cache Storage; the namespacing approach is an engineering inference, not a documented best practice.

## Key Question 6: What breaks on iOS in the background, and how should reconnect behave?

### Takeaway
`<audio>` playback can continue with the screen locked, and Media Session gives lock-screen metadata and controls, but everything else stops: no Background Sync, no Background Fetch, service workers are killed, JS is suspended, and iOS 26 has an open WebKit regression where an installed PWA's audio element fails to play after the app is reopened. Reconnect must therefore be foreground-driven: snapshot on resume, SSE reconnect with backoff, and resume playback from a persisted position.

### Cited Findings
- Media Session supplies metadata (title, artist, album, artwork) to lock screens/notifications and action handlers for hardware and OS media keys. — [MDN: Media Session API](https://developer.mozilla.org/en-US/docs/Web/API/Media_Session_API)
- Media Session handlers must be installed after a user gesture because mobile user agents may block autoplay. — [MDN: Media Session API](https://developer.mozilla.org/en-US/docs/Web/API/Media_Session_API)
- WebKit bug 295518, "REGRESSION (iOS 26): Audio Element Fails to Play on Reopen in PWA (Add to Home Screen)": reopen an installed PWA, call `play()`, the promise resolves but no sound is produced; works in Safari, fails only in standalone mode; reported against iOS 26 beta, confirmed still present in the production release and 26.1 beta 2, priority P2, severity Critical, status NEW. A duplicate (bug 300990, video stuck on first frame after reopen) was filed. — [WebKit Bugzilla 295518](https://bugs.webkit.org/show_bug.cgi?id=295518)
- A related WebKit bug covers `AudioContext` going silent after a PWA returns from background even after `resume()`. — [WebKit Bugzilla 291892](https://bugs.webkit.org/show_bug.cgi?id=291892), referenced from [295518](https://bugs.webkit.org/show_bug.cgi?id=295518)
- Background Sync cannot keep a service worker alive for a long fetch; the browser terminates it. — [MDN: Background Fetch API](https://developer.mozilla.org/en-US/docs/Web/API/Background_Fetch_API)
- Background Fetch is the only API that continues a download across loss of connectivity, tab close or navigation, and it is experimental/limited availability. — [MDN: Background Fetch API](https://developer.mozilla.org/en-US/docs/Web/API/Background_Fetch_API)
- A practitioner write-up reports that on recent iOS, when an `<audio>` element plays to its natural end and nothing else is playing, WebKit closes the app's audio session, and that setting `loop = true` avoids the close; the same write-up notes a workaround of resetting `src` before replay. — [dev.to: Getting my iPhone music app to keep playing on the lock screen](https://dev.to/amsyeung/getting-my-iphone-music-app-to-keep-playing-on-the-lock-screen-91f) (practitioner; not Apple-confirmed)
- `Cache.put`/IndexedDB/OPFS writes fail with `QuotaExceededError` when the origin is full; the app must catch and prune. — [web.dev: Storage for the web](https://web.dev/articles/storage-for-the-web)

### Inferences
- Playback should use a plain `<audio>` element (or `HTMLAudioElement` via `new Audio()`), not Web Audio, precisely because the Web Audio path is the one with the documented background/regression problems; any crossfade/EQ must be optional and degrade to plain playback on iOS.
- Set `loop = true` on the element and manage track advance in JS (`ended` handler) rather than letting the element end naturally — this both avoids the audio-session close described above and gives the app a chance to pick the next track from the offline store.
- On `visibilitychange` → hidden / `pagehide`, persist `{trackId, position, queue, mode}` synchronously (IndexedDB write may not complete; use `localStorage`/in-memory snapshot flushed on next start, or `navigator.sendBeacon` to the gateway for server-side "now playing" only).
- On resume: fetch a fresh snapshot over HTTP (or reconnect SSE), reconcile program/queue/votes, then restore playback position for the local track. Do not trust the last SSE event as current state.
- Reconnect policy: exponential backoff with jitter, cap around 30 s, immediate retry on `online` and on `visibilitychange` → visible. Because iOS suspends the socket, a "connected" flag is meaningless after backgrounding; always re-snapshot.
- "Offline" must mean "the bytes for this track are in OPFS/Cache and the UI is driven by local metadata". The live station (SSE, voting, next-track) cannot function offline, so the app needs two explicit modes — Live and Offline — rather than pretending the station works without a network.
- Do not promise background downloads on iOS. The only honest UX is "queued; continues when you reopen the app", with progress persisted per chunk.

### Gaps
- No official Apple statement was found that `<audio>` background playback is *supported* in an installed Home Screen web app; the evidence is long-standing practitioner reports plus the existence of the iOS 26 bug, which implies the capability is expected to work. This needs device verification on current iOS.
- Whether the iOS 26 audio-on-reopen bug is fixed in the iOS version shipping in December 2026 is unknown; the bug's last recorded activity is December 2025 and it was still NEW. Re-check Bugzilla and test on device before committing to "installed PWA" as the offline story.
- The `loop = true` workaround is practitioner-reported, not documented by WebKit, and may have side effects (a looping track that the app fails to advance).

## Key Question 7: What does the acceptance matrix look like?

### Takeaway
Chromium desktop/Android can meet the full offline brief today. Safari desktop is close but lacks the save picker and Background Fetch. iOS in a Safari tab loses storage after seven days of non-use; iOS as an installed PWA is the only durable iOS target, and it carries an open audio-on-reopen regression in iOS 26.

Legend: ✅ supported / reliable · ⚠️ partial, version- or device-dependent · ❌ not available · ❓ not verified by an official source in this pass.

| Capability | Chromium (desktop/Android) | Firefox | Safari macOS | iOS Safari tab | iOS Home Screen PWA |
|---|---|---|---|---|---|
| SW preserves `Range` to network | ✅ 87+ ([web.dev](https://web.dev/articles/sw-range-requests)) | ❓ (2020: not fixed) ([web.dev](https://web.dev/articles/sw-range-requests)) | ✅ ([web.dev](https://web.dev/articles/sw-range-requests)) | ✅ | ✅ |
| SW synthesises `206` from Cache Storage | ✅ ([Workbox](https://developer.chrome.com/docs/workbox/serving-cached-audio-and-video)) | ✅ | ✅ | ✅ | ✅ |
| Runtime-cache media during playback | ❌ only 206 fetched ([Workbox](https://developer.chrome.com/docs/workbox/serving-cached-audio-and-video)) | ❌ | ❌ | ❌ | ❌ |
| Explicit full-file download into origin storage | ✅ | ✅ | ✅ | ✅ | ✅ |
| `navigator.storage.persist()` | ✅ auto-heuristic ([web.dev](https://web.dev/articles/persistent-storage)) | ✅ prompts user ([web.dev](https://web.dev/articles/persistent-storage)) | ⚠️ auto, criteria undocumented ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)) | ⚠️ same | ⚠️ same, but PWA exempt from 7-day wipe ([WebKit](https://webkit.org/blog/10218/full-third-party-cookie-blocking-and-more/)) |
| Storage survives 7 days of non-use | ✅ | ✅ | ✅ | ❌ ITP wipe ([WebKit](https://webkit.org/blog/10218/full-third-party-cookie-blocking-and-more/)) | ✅ expected exempt ([WebKit](https://webkit.org/blog/10218/full-third-party-cookie-blocking-and-more/)) |
| Per-origin quota | 60% disk ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)) | 10%/10 GiB best-effort ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)) | ~60% (macOS 14+) ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)) | ~60% (iOS 17+) ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)) | ~60% (iOS 17+) ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)) |
| OPFS | ✅ ([web.dev](https://web.dev/articles/storage-for-the-web)) | ✅ | ✅ | ✅ | ✅ |
| `showSaveFilePicker()` | ✅ ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Window/showSaveFilePicker)) | ❌ ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Window/showSaveFilePicker)) | ❌ ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Window/showSaveFilePicker)) | ❌ | ❌ |
| `<a download>` / Blob save | ✅ | ✅ | ✅ | ✅ → Files app ([dev.to](https://dev.to/woshiliyana/on-iphone-a-web-download-lands-in-files-not-photos-53a0)) | ⚠️ UX dead end reported ([multica #9552](https://github.com/multica-ai/multica/issues/9552)) ❓ |
| Background Fetch | ⚠️ experimental ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Background_Fetch_API)) | ❌ | ❌ | ❌ | ❌ |
| Background Sync | ✅ | ❌ | ❌ | ❌ | ❌ |
| Resume via `Range`+`If-Range` | ✅ ([MDN](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/If-Range)) | ✅ | ✅ | ✅ | ✅ |
| MSE for audio | ✅ ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/MediaSource)) | ✅ | ✅ | ⚠️ iPhone: only `ManagedMediaSource`, iOS 17.1+ ([forasoft](https://forasoft.com/learn/video-streaming/articles-streaming/media-source-extensions-mse), practitioner) | ⚠️ same |
| Media Session / lock-screen controls | ✅ ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Media_Session_API)) | ⚠️ ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Media_Session_API)) | ✅ ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Media_Session_API)) | ✅ | ✅ |
| Background/lock-screen audio | ✅ | ✅ | ✅ | ⚠️ works, but 7-day storage caveat | ⚠️ iOS 26 reopen regression open ([WebKit 295518](https://bugs.webkit.org/show_bug.cgi?id=295518)) |
| Per-account isolation | ❌ app-level only ([MDN](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)) | ❌ | ❌ | ❌ | ❌ |

### Inferences
- The matrix supports a tiered product claim: "Full offline library" on Chromium and Safari desktop, "Offline library (install required)" on iOS, "Streaming only, with a 7-day cache" in an iOS Safari tab.
- MSE should not be on the critical path: iPhone needs `ManagedMediaSource`, and audio-only MSE buys little over a progressive file in OPFS. Keep it as an optional path for gapless/crossfade later.
- The two columns that decide scope are "iOS Safari tab" and "iOS installed PWA"; everything else is comfortably capable.

### Gaps
- Firefox's OPFS/SW-range/Media Session cells are marked ✅/❓ from general availability claims, not from version-specific official compatibility tables read in this pass. If Firefox is a supported target, run the compatibility tables and a device test.
- No official source was found for Media Session support quality on Firefox (metadata vs action handlers); MDN still labels the API "Limited availability".
- `ManagedMediaSource` on iPhone is sourced from practitioner comparisons, not Apple documentation.

## Key Question 8: Which architecture alternatives are defensible?

### Takeaway
Four shapes are defensible; the strongest default for a Go Jellyfin gateway plus Svelte PWA is a hybrid: OPFS for explicit downloads played via a Blob URL, plus an optional Cache-Storage range layer for "recently played" transparency. Cache-Storage-only and MSE-only both have failure modes that hit exactly the iOS/weak-network cases this project cares about.

### Cited Findings
- Cache Storage is the documented place for network resources/app shell; OPFS is the documented place for file-based content; IndexedDB for other data. — [web.dev: Storage for the web](https://web.dev/articles/storage-for-the-web)
- OPFS and Cache Storage are both async, available from window/workers/service workers, and counted against the same origin quota. — [web.dev: Storage for the web](https://web.dev/articles/storage-for-the-web)
- Serving media from Cache Storage requires a complete entry plus manual `Range` handling and `crossorigin` on the element. — [Workbox](https://developer.chrome.com/docs/workbox/serving-cached-audio-and-video)
- `MediaSource` is "not Baseline"; `MediaSourceHandle` cannot be transferred into or via a service worker. — [MDN: MediaSource](https://developer.mozilla.org/en-US/docs/Web/API/MediaSource)
- iPhone Safari has no classic `MediaSource`; `ManagedMediaSource` (iOS 17.1+) is the only route. — [forasoft: MSE 2026 player guide](https://forasoft.com/learn/video-streaming/articles-streaming/media-source-extensions-mse) (practitioner); [Stack Overflow: MediaSource vs ManagedMediaSource on iOS](https://stackoverflow.com/questions/77805371/audio-stream-on-safari-ios-does-not-play-mediasource-vs-managedmediasource)
- `If-Range` gives a clean resume/validation semantic; `200` means "start over". — [MDN: If-Range](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/If-Range)
- `Clear-Site-Data` exists for logout but its documented `"storage"` set excludes Cache Storage and unregisters service workers. — [MDN: Clear-Site-Data](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Clear-Site-Data)
- Storage Buckets (Chromium) allow independent eviction, not per-user isolation. — [Chrome for Developers](https://developer.chrome.com/blog/new-in-chrome-122)

### Alternatives (with trade-offs)

**A. Service-worker Cache Storage with synthesised `206` (Workbox `RangeRequestsPlugin` or hand-rolled).**
Pros: transparent — the same `<audio src="/media/…">` works online and offline; no Blob lifecycle; standard Workbox recipe; `createPartialResponse` handles `Content-Range`, `Content-Length` and `416`.
Cons: only complete pre-fetched entries work; `crossorigin` and correct CORS are required; cache keys are origin-global, so account isolation is manual; a crash mid-download leaves a partial entry that must be detected and discarded; each seek builds a fresh 206 body from a Blob slice, whose memory/copy behaviour on large files is undocumented.
Best for: "last N played tracks" and app-shell-adjacent media; not for a 20 GB library.

**B. OPFS file + `getFile()` + `URL.createObjectURL(file)` as the `<audio src>`.**
Pros: the media stack seeks natively inside a disk-backed Blob — no service-worker range code, no 206 synthesis, no `crossorigin` requirement for same-origin; byte-exact; plays offline with the SW only serving the app shell.
Cons: you own the download protocol (chunked fetch, offsets, validation, quota, pruning); one object URL per playing track must be revoked; OPFS is not user-visible, so "download" means "inside the app"; iOS storage is wiped if the app is used as a Safari tab.
Best for: explicit user downloads and the primary offline library.

**C. OPFS (or Cache) + MSE/`ManagedMediaSource` chunk feed.**
Pros: finest control (gapless, crossfade, adaptive bitrate, encrypted media later); can start playing before the file is complete.
Cons: `MediaSource` is not Baseline; iPhone needs `ManagedMediaSource`; `MediaSourceHandle` cannot cross a service worker; you must produce fragmented MP4/WebM and manage `SourceBuffer` eviction; substantially more code for an audio-only product.
Best for: a later phase if gapless/crossfade becomes a requirement, or if the gateway already emits HLS/fMP4.

**D. No app-managed media store: rely on the browser HTTP cache plus `<a download>`.**
Pros: almost no code; the browser's own cache handles repeat plays; downloads are user-visible files on desktop/Android.
Cons: no control over eviction or offline availability; HTTP cache is not a library; iOS PWA download UX is poor; cannot show "downloaded" state reliably; no resume beyond what the browser does.
Best for: a "streaming-first" MVP where offline is explicitly out of scope.

**E. Server-rendered offline bundle (single archive the user imports).**
Pros: one file, easy to move between devices, digest-verifiable.
Cons: no partial download/resume inside the app, double storage during import, poor UX on iOS, and the PWA still needs a parser/unpacker.
Not recommended except as an export/backup feature.

### Inferences
- Recommended: **B as the offline library, A as an optional transparent recent-tracks cache, C deferred.** Concretely: explicit download → chunked `fetch` with `Range`/`If-Range` → OPFS `/users/<id>/blobs/<renditionId>/part-N` → digest check → metadata in IndexedDB; an album is a manifest document listing ordered `renditionId`s and shared art, never a second copy of the audio; playback → `getFile()` → object URL → `<audio>`; service worker serves only the app shell and, if enabled, a small Cache-Storage range layer for the last few tracks. A per-album Web Lock stops two tabs downloading the same album (see KQ9).
- The Go gateway should expose a **stable downloadable rendition** per track (original file or a pre-transcoded AAC/MP3 artifact) with `Content-Length`, strong `ETag`, `Accept-Ranges: bytes` and an app digest. This single decision removes most of the resume/validation risk and decouples offline from Jellyfin's transcoder.
- Account isolation belongs in the storage key, not in the browser: `userId` in every cache name, OPFS path and IDB key, plus a session check before any cache read, plus an explicit purge routine on logout and on user switch.
- The iOS story should be "install to Home Screen, then download", with a visible warning that a Safari tab's library expires after seven days and that the iOS 26 audio-on-reopen bug may require an app relaunch. Do not promise background downloading.
- Reconnect should be snapshot-first, SSE-second, with backoff and a hard rule that backgrounding invalidates the connection state. This aligns with the project's existing "push shared state, reconcile after reconnect" rule.

### Gaps
- No measured comparison of OPFS-Blob playback vs Cache-Storage-206 playback on iOS (startup latency, seek latency, memory) was found; the recommendation is architectural, not benchmarked.
- The cost of `getFile()` on a multi-hundred-MB OPFS file (whether it copies or references) is not documented by browser vendors; this determines whether B scales to FLAC-sized tracks on phones and needs a device measurement.
- Whether an installed iOS PWA can exceed the ~60% quota or prompt for more is undocumented for current iOS; the design must assume a hard ceiling and prune.

## Key Question 9: How should track-level and album-level downloads be modelled, deduplicated and recovered?

### Takeaway
Model an album as an **ordered manifest over shared track blobs**, not as a folder of duplicate files: one verified blob per rendition, any number of album manifests and individual pins referencing it, album progress derived from per-track state, and recovery driven by a persisted job journal plus per-track resume.

### Cited Findings
- The Web Locks API lets scripts in different tabs or workers of the same origin coordinate: a named lock is held for the duration of an async callback, other requests for the same lock queue, and locks are origin-scoped. — [MDN: Web Locks API](https://developer.mozilla.org/en-US/docs/Web/API/Web_Locks_API)
- `URL.createObjectURL()` creates a blob URL that must be released with `revokeObjectURL()`; it is deliberately unavailable in service workers because of leak potential. — [MDN: URL.createObjectURL()](https://developer.mozilla.org/en-US/docs/Web/API/URL/createObjectURL_static)
- Quota and eviction are per origin and all-or-nothing; downloads across albums and individual tracks share one budget. — [MDN: Storage quotas and eviction criteria](https://developer.mozilla.org/en-US/docs/Web/API/Storage_API/Storage_quotas_and_eviction_criteria)
- `If-Range` answers a changed validator with a full `200`, which is the only safe signal to restart a single track. — [MDN: If-Range](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/If-Range)
- Installed Home Screen web apps are expected to keep their storage, unlike a Safari tab subject to the seven-day wipe. — [WebKit: Full Third-Party Cookie Blocking and More](https://webkit.org/blog/10218/full-third-party-cookie-blocking-and-more/)
- On iOS 26 an installed PWA's audio element can fail silently after the app is reopened; the bug was still open at its last recorded activity. — [WebKit Bugzilla 295518](https://bugs.webkit.org/show_bug.cgi?id=295518)

### Inferences

**Records and keys.** Keep four kinds of record, all namespaced by `userId`:
- `rendition` — `{renditionId, bytes, sha256, blobPath, state, verifiedAt}`. `renditionId` must identify the **bytes**, not the song: `(itemId, source mtime/size, codec, bitrate, container)` or a server-supplied content key. Two downloads of the same track at different bitrates are two renditions.
- `album` — `{albumId, title, albumArtist, year, discCount, artId, tracks:[{disc, no, title, duration, renditionId, trackArtist?}]}`. This is the manifest; it holds no audio.
- `pin` — `{kind:"album"|"track", targetId, renditionId?}`: the user's explicit intent to keep something offline. Album pins point at the manifest; track pins name the rendition they keep. Pins, not files, are what the UI toggles.
- `job` — `{jobId, scope, targetId, state, tracks:{renditionId → {state, committedBytes, attempts, error}}, createdAt, updatedAt}`. This is the journal that survives relaunch.

**Status vocabulary.** Per track: `queued → downloading → verifying → complete`, with terminal `failed` (retryable or fatal), `cancelled`, and `unavailable` (server 404/410). Album status is **derived, never stored independently**: `queued`, `downloading`, `partial(n/m)`, `complete`, `failed(k)`. Storing an album-level "complete" flag invites drift after a crash; deriving it from verified tracks makes the UI self-correcting. If a track is permanently `unavailable`, the album settles at `partial(n-1/m)` and says which track is missing rather than retrying forever.

**Progress.** Compute album percentage by **bytes**, not track count — a 12-minute track outweighs a 40-second interlude — and show both "7 of 12 tracks" and the byte percentage. Per-row progress uses `committedBytes / totalBytes`; never show a track as complete before its digest verifies.

**Order and metadata.** Order comes only from the manifest: sort by `(disc ?? 1, track ?? 0, title)`. Storage enumeration has no musical meaning, so disc and track numbers must be stored explicitly, including multi-disc sets ("2-03") and gaps in numbering. Keep album artist, year and per-track artist (compilations), because the offline album view must look identical to the online one. Artwork belongs to the manifest: fetch the front cover once at download start, store a grid thumbnail and a larger now-playing image under `art/<albumId>/<hash>`, and reference it by `artId`. Downloading art lazily on first offline render is the classic way to get a grey grid in airplane mode.

**Deduplication.** One blob per `renditionId`; albums, individual tracks and compilations all reference it. Dedup on bytes (or the server's content key), never on title, track number or ISRC alone — a remaster, a different bitrate and a different master are distinct renditions and must not be merged. Deleting an album removes its manifest and pin, then **mark-and-sweep**s renditions that no remaining manifest or track pin references. Sweeping is safer than decrementing stored refcounts, which drift when a tab dies mid-delete. Deleting a track that an album still references must keep the blob.

**Partial albums and resume.** A partial album is usable: play the available tracks, show missing ones disabled (or skip them on advance, per setting), and label the album "7 of 12 offline". "Resume" revalidates every complete track cheaply (size + `ETag` HEAD), re-downloads only changed ones, and resumes the interrupted track at `committedBytes` with `If-Range`. A validator change restarts **that track only**. Never mark the album complete to "fix" a stuck partial.

**Recovery after relaunch.** Write the journal before each transition and update `committedBytes` after each chunk is durably written. On boot, any `downloading`/`verifying` row with no live lock owner becomes `interrupted`; recompute committed bytes from the part files (take the minimum of recorded and actual size so a short write cannot leave a hole) and resume. Hold `navigator.locks.request("dl:" + userId + ":" + albumId, {ifAvailable:true})` for the duration of an album job so a second tab shows "downloading in another tab" instead of racing. Create an object URL only for the track currently loaded, and revoke it on track change and on unload; one URL per rendered row leaks.

**Acceptance after relaunch.** These are the checks that decide whether the feature is real, run offline with the network disabled and the app cold-started:

| # | Scenario | Expected |
|---|---|---|
| 1 | Cold start offline, library tab | Album grid renders from the local snapshot with artwork; no blocking spinner waiting for `/api`. |
| 2 | Open a downloaded album offline | Correct disc/track order, titles, durations; "12 of 12 offline" badge. |
| 3 | Play, seek, advance offline | Audio starts from local bytes, seek works, next track advances through the album without network. |
| 4 | Kill mid-track, relaunch offline | Resumes at the persisted position (within a few seconds), not at 0:00. |
| 5 | Kill during album download, relaunch | Shows `partial(n/m)`, resumes the interrupted track, does not re-download completed tracks. |
| 6 | Track downloaded first, then its album | Storage growth ≈ the remaining tracks, not a second copy of the first. |
| 7 | Delete album, keep the individually saved track | Track still plays; its blob survives the sweep. |
| 8 | Delete the individual track while the album remains | Album still plays it; blob survives because the manifest references it. |
| 9 | Logout / switch account | The other account sees no albums, art or playable cached URLs. |
| 10 | Re-encoded source (validator changed) | Only that track re-downloads; no corrupt or silent playback. |
| 11 | Quota exhausted mid-album | Job pauses with a clear quota message; no track is shown complete; retry after pruning succeeds. |
| 12 | iOS installed PWA, relaunch | Audio plays (watch WebKit 295518); if it does not, the app surfaces a retry rather than a dead play button. |

### Gaps
- No standard cross-vendor album/rendition identity exists; the mapping from Jellyfin fields (`AlbumId`, `ParentIndexNumber`, `IndexNumber`, image tags) to this schema was not verified here and must be checked against the gateway's API.
- Whether `navigator.locks` behaves correctly in an iOS standalone PWA across suspend/resume was not verified; it is Baseline, but the lock-holder dying with the process is exactly the case to test.
- There is no browser primitive for an atomic multi-file commit, so album atomicity is an application protocol (journal + per-track verify + derived status), not a guarantee the platform provides.
- Whether OPFS supports a uniform rename/move across Safari and Chromium was not verified; the design above deliberately avoids depending on it by using part files plus completion markers.
- Acceptance timings (start latency, seek latency after cold start) have no published targets for this stack and need device measurement before they become pass/fail thresholds.
