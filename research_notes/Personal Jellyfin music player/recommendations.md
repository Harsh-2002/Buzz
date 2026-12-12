# Personal Jellyfin music player — recommendation engine

**Date:** 8 December 2026
**Status:** design research, pre-implementation. No application code, no live Jellyfin instance, no library or household data was accessed.
**Scope:** the single-user recommendation engine behind `GET /api/v1/home`, `GET /api/v1/recommendations/similar`, `GET /api/v1/recommendations/next`, feedback/history, and the **Liked Songs** surface. It elaborates the recommendations and favorites sections of `docs/ARCHITECTURE.md` and `docs/API.md`; it does not replace those contracts.
**Not in scope:** UI layout and shelf presentation (see `frontend.md`), Jellyfin authentication/proxy details (see `jellyfin.md`), offline audio storage and cache eviction (see `offline.md`).
**Evidence standard:** official Jellyfin OpenAPI and current server source first; peer-reviewed ranking and evaluation papers for methods; every design choice that is not directly documented is labelled an inference.
**Contract baseline:** `docs/ARCHITECTURE.md` and `docs/API.md` as read on 8 December 2026. If those documents change, recheck this note before implementation.

**Decisions at a glance.**

| Area | Decision |
| --- | --- |
| Placement | Go ranking inside the existing service; SQLite for history and feedback; candidates come from the bounded local catalog projection, not per-request Jellyfin queries |
| Identity | App-owned `trk-*`, `alb-*`, `art-*`, `gen-*` IDs in the engine and API; Jellyfin source IDs stay server-side |
| Phase 1 score | Shared genre 0.40, era 0.20, same album artist 0.15, shared track artist 0.10, favorite 0.10, completion affinity 0.05 |
| Exclusions | Seed, active queue, last 10 tracks, anything in the last 6 hours, same album; two tracks per artist, one album per artist, prefer unheard |
| Liked Songs | `GET /api/v1/tracks?favorite=true`, Jellyfin only, title A–Z default, offline read-only in Phase 1; no local likes table |
| Autoplay | The client calls `GET /api/v1/recommendations/next` when the queue is exhausted; no launch autoplay and no separate Autoplay endpoint |
| First slice | Projection + history foundation, then Liked Songs, then similar/next, then Home shelves and feedback; deeper diversity and offline mutations are later |

---

## Key Question 1: What should the engine be, and what constraints decide its shape?

### Takeaway

Build a **deterministic, local, single-listener ranking engine** in the existing Go service. It reads the bounded catalog projection, scores candidates with the Phase 1 weights already documented in `docs/ARCHITECTURE.md`, applies shared exclusions and artist/album caps, and returns reason-and-signal shelves or queue items. It is not a separate service, a trained model, or a collaborative-filtering system.

### Cited Findings

- Jellyfin 12.0 makes the source of “more like this” and recommendation rows configurable per library; ListenBrainz is a shipped source that uses real listening data rather than tags alone — [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/).
- Music recommendation research treats cold start, automatic playlist continuation, and evaluation as grand challenges, and argues that listener needs depend on intrinsic, extrinsic, and contextual factors beyond simple user–item interactions — [Schedl et al., 2018](https://link.springer.com/article/10.1007/s13735-018-0154-2).
- Pure collaborative filtering cannot help in a cold-start setting because no user-preference information exists to form a basis for recommendations; content and heuristic baselines can — [Schein et al., SIGIR 2002](https://dl.acm.org/doi/10.1145/564376.564421).
- Session context and recent listening are more predictive of the next tracks than static, average long-term preferences; the finding is empirical, not an argument for copying the paper’s neural architecture — [CoSeRNN, RecSys 2020](https://dl.acm.org/doi/10.1145/3383313.3412248).
- Simple information-retrieval and Markov-chain methods are credible session-based music baselines; the IR-MC method outperformed its competitors in several scenarios — [Dynamic session-based music recommendation, UMUAI 2022](https://link.springer.com/article/10.1007/s11257-022-09343-w).
- Central collection of listening data raises privacy concerns, which motivates keeping personalization local; this is a design constraint, not a performance claim — [On-Device Recommender Systems survey, 2025](https://link.springer.com/article/10.1007/s41019-025-00308-8).
- The project’s bounded projection is a rebuildable index for stable artist/genre IDs and filters, not a second canonical catalog; ranking therefore operates on app-owned IDs — [Architecture: library projection and visibility](../../docs/ARCHITECTURE.md#library-projection-and-visibility).

### Inferences

**Placement is settled.** `docs/ARCHITECTURE.md` already says ranking runs in Go so it is testable, consistent across devices, and shared by Home, similar, and next. This document assumes that decision and does not add a second service, a model server, a vector database, or a browser-side ranking authority.

**Single-user means no collaborative filtering.** There is one active listener profile per installation, so user–user collaborative filtering has no neighbours. The engine does not use cross-user co-occurrence, matrix factorization, learned embeddings, a cloud profile, or “people like you.” Own-session co-occurrence is a sequential signal, not collaborative filtering.

**Two-stage shape.**

1. **Retrieval:** select a bounded candidate pool from the projection using shared genre, album artist, track artist, era, and favorites. Target 200–300 unique tracks; never scan the whole library per request.
2. **Reranking:** score with the Phase 1 weights, apply shared exclusions, artist/album caps, and the “prefer unheard” rule, then attach a reason and its signals.

**Authority boundaries.**

| Data | Authority | Engine treatment |
| --- | --- | --- |
| Catalog, artwork, availability | Jellyfin, through the bounded projection | App-owned IDs; no permanent second catalog |
| Favorites / Liked Songs | Jellyfin `IsFavorite`, surfaced by the projection and write-through routes | No app-side likes table; no local likes list |
| Play counts and resume position | Jellyfin for playback state; local history for recommendation signals | Do not pretend local history is Jellyfin play count |
| Artist and genre identity | App-owned `art-*` and `gen-*` IDs from the projection | Never expose `/Persons` IDs |
| Shelf feedback | Local SQLite | 30-day local preference; never sent to a third party |

**Non-goals.** No cloud dependency, no third-party recommendation API, no ListenBrainz call from the app, no analytics or telemetry, no LLM-generated reasons, no audio fingerprinting, no lyrics analysis, no social features, no cross-user popularity, and no claim of parity with commercial music services.

### Gaps

- The projection’s refresh cost and freshness on the owner’s library are unmeasured; the engine must define its stale-projection behavior before Phase 1.
- No live Jellyfin instance or household data was used; all endpoint behavior is from the official spec and source.
- No data exists on multi-device use; Phase 1 offline Liked Songs is deliberately read-only, so this does not affect the first release.
- The Phase 1 weights are documented as a starting hypothesis, not a validated model; they still need fixture tuning.

---

## Key Question 2: Which Jellyfin endpoints matter, and how are they used?

### Takeaway

The recommender does **not** call Jellyfin per Home, similar, or next request. The projection builder calls `/Items` and maps source records to app-owned IDs; the engine reads the projection. Jellyfin favorites are written through the app’s favorite routes. Jellyfin `/Items/{id}/Similar` and `/Items/{id}/InstantMix` are not used in Phase 1: Similar may be remote-configured, and InstantMix is a random genre selection.

### Cited Findings

- `GET /Items` accepts `userId`, `parentId`, `recursive`, `includeItemTypes`, `searchTerm`, `sortBy`, `sortOrder`, `startIndex`, `limit`, `fields`, `filters`, `isFavorite`, `isPlayed`, `genres`, `artistIds`, `albumArtistIds`, `albumIds`, `ids`, `enableImages`, `enableUserData`, and `enableTotalRecordCount`, and returns a `BaseItemDtoQueryResult` — [Jellyfin OpenAPI: GetItems](https://api.jellyfin.org/#tag/Items/operation/GetItems).
- `GET /UserViews?userId=…` returns the user’s libraries; a music library is a `CollectionFolder` with `CollectionType=music` — [Jellyfin OpenAPI: GetUserViews](https://api.jellyfin.org/#tag/Library/operation/GetUserViews).
- Jellyfin 12.0 makes the source of similar-item and recommendation data configurable per library, and ListenBrainz is one shipped source — [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/).
- `GET /Items/{itemId}/Similar` accepts `itemId`, `excludeArtistIds`, `userId`, `limit`, and `fields`, and returns similar items — [Jellyfin OpenAPI: GetSimilarItems](https://api.jellyfin.org/#tag/Library/operation/GetSimilarItems).
- `GET /Items/{itemId}/InstantMix` accepts `itemId`, `userId`, `limit`, `fields`, `enableImages`, `enableUserData`, `imageTypeLimit`, and `enableImageTypes`; Jellyfin 12.0 marks the music-genre instant-mix endpoints obsolete and says to use `GetInstantMixFromItem` — [Jellyfin OpenAPI: GetInstantMixFromItem](https://api.jellyfin.org/#tag/InstantMix/operation/GetInstantMixFromItem); [Jellyfin 12.0 release post](https://jellyfin.org/posts/jellyfin-release-12.0/).
- The current `MusicManager` implementation of `GetInstantMixFromGenreIds` queries `Audio` items by genre, `Limit = 200`, and `OrderBy = Random`; song/album/artist/playlist instant mixes all delegate to the seed item’s genres (a song also prepends the seed) — [MusicManager.cs, lines 60–98](https://github.com/jellyfin/jellyfin/blob/master/Emby.Server.Implementations/Library/MusicManager.cs#L60-L98).
- `POST /UserFavoriteItems/{itemId}` marks an item favorite; `DELETE /UserFavoriteItems/{itemId}` unmarks it; both accept `userId` and return `UserItemDataDto`. They set an absolute state, not a toggle — [UserLibraryController.cs, lines 220–290](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Controllers/UserLibraryController.cs#L220-L290).
- `POST /UserPlayedItems/{itemId}` marks played and accepts optional `datePlayed`; `DELETE /UserPlayedItems/{itemId}` marks unplayed; both return `UserItemDataDto` — [PlaystateController.cs, lines 72–162](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Controllers/PlaystateController.cs#L72-L162).
- When `Sessions/Playing/Stopped` arrives without `PositionTicks`, Jellyfin assumes the item was played, increments `PlayCount`, sets `Played`, and clears the resume position; when a position is present it calls `UpdatePlayState` instead — [SessionManager.cs, lines 1176–1198](https://github.com/jellyfin/jellyfin/blob/master/Emby.Server.Implementations/Session/SessionManager.cs#L1176-L1198).
- `UserItemDataDto` exposes `PlaybackPositionTicks`, `PlayedPercentage`, `PlayCount`, `IsFavorite`, `Likes`, `LastPlayedDate`, `Played`, and `ItemId`; it does **not** expose a favorite timestamp — [UserItemDataDto.cs](https://github.com/jellyfin/jellyfin/blob/master/MediaBrowser.Model/Dto/UserItemDataDto.cs).

### Inferences

**Verified on 8 December 2026** against the official OpenAPI document and current `jellyfin/jellyfin` master source. The owner’s server version still needs a disposable-instance check.

**The projection builder is the only catalog path.**

| Projection source | Jellyfin call | Engine use |
| --- | --- | --- |
| Music library | `GET /UserViews?userId=…` | Select the music library; cache its source ID |
| Album and track pages | `GET /Items?userId=…&parentId=…&recursive=true&includeItemTypes=MusicAlbum,Audio&limit=…&fields=AlbumArtists,ArtistItems,Genres,ProductionYear,DateLastSaved,MediaSources&enableUserData=true` | Build app-owned `alb-*`, `trk-*`, `art-*`, `gen-*` rows; normalize names and user data |
| Favorite writes | `POST` or `DELETE /UserFavoriteItems/{itemId}?userId=…` | Write-through only; return the updated track/album to the app |
| Playback state | `POST /Sessions/Playing`, `/Progress`, `/Stopped` | Playback reporting; not a recommendation source |

**No Jellyfin calls on the recommendation hot path.** Home, similar, and next read the projection and history from local storage. If the projection is building, catalog routes return `503 projection_building`; if it is stale, serve stale with `projection.state:"stale"` and refresh in the background. Do not block a Home request on a Jellyfin scan.

**Do not use InstantMix.** The source code is unambiguous: it selects random audio from the seed’s genres, up to 200. It can look like a recommender in a demo but cannot support “Because you played this artist” or a stable ranking. It also returns the seed song first for song seeds. Phase 1 does not call it.

**Do not use Jellyfin Similar by default.** In 12.0 the similar-item source is administrator-configurable and may be ListenBrainz. Calling it can send the seed artist to a remote service and produce an explanation the app cannot substantiate locally. Phase 1 uses the app’s own local similarity. If the owner explicitly verifies a local source, Jellyfin Similar may be an optional expansion, still labelled “Similar in Jellyfin,” never “Because you played.”

**Liked Songs ordering.** Because `UserItemDataDto` has no favorite timestamp, “newest liked first” is not available from Jellyfin. `docs/API.md` correctly defaults `GET /tracks?favorite=true` to title A–Z and says not to label it “recently liked.” The existing `sort=played` or `sort=added` options are acceptable user-selected sorts; they are not favorite order. Do not build a local favorite index to fake one.

**Playback writes are not history events.** The app’s `POST /history/events` records `start|complete|skip` for ranking. Jellyfin `/Sessions/Playing*` remains the playback/resume channel. Do not send a stop with no position for a skipped or offline track; Jellyfin would treat it as played. Do not infer recommendation signals from Jellyfin `PlayCount` alone, because the app’s history is the authoritative local signal for ranking.

### Gaps

- The projection’s scan page size, refresh cadence, and stale threshold are architecture decisions outside this document; they must be fixed before performance numbers mean anything.
- Whether Jellyfin Similar uses the configured source in every 12.x build, and how it ranks results, is not documented in the public API; test on a disposable instance.
- `PlayedPercentage` semantics for music, especially partially played tracks, need a disposable test.
- The owner’s server version and recommendation-source configuration are unknown; record both during deployment verification.
- The app has no history-clear endpoint in Phase 1; privacy behavior depends on sign-out clearing the account-scoped history.

---

## Key Question 3: Which signals should be captured, and how should they be weighted?

### Takeaway

Phase 1 captures the minimal history contract — `start`, `complete`, `skip`, with `source`, `positionMs`, and `at` — plus Jellyfin favorites and local shelf feedback. It derives completion affinity, skip rate, recency, play count, and session context from those events. It does not store raw search queries, location, contacts, or device fingerprints, and it does not invent a second favorite list.

### Cited Findings

- Recent consumption and session-level context are predictive of the next tracks, more so than static average preferences — [CoSeRNN, RecSys 2020](https://dl.acm.org/doi/10.1145/3383313.3412248).
- Session-based IR and Markov methods can model the current listening sequence without a trained neural model; IR-MC outperformed competitors in several scenarios — [UMUAI 2022](https://link.springer.com/article/10.1007/s11257-022-09343-w).
- Modeling negative feedback such as skips improves sequential music recommendation; skips are informative, not noise — [RecSys 2024](https://dl.acm.org/doi/10.1145/3640457.3688188).
- Music is consumed in sessions and repeated often; repetition is a normal part of listening, and familiarity is a useful signal for discovery — [RecSys 2026: Music Discovery Quality and the Value of Familiarity](https://dl.acm.org/doi/10.1145/3773078.3841296); [ACT-R relistening, RecSys 2021](https://dl.acm.org/doi/10.1145/3460231.3478846).
- Users’ interest in a new item can rise with early repetitions and then decline, an inverted-U exposure effect; repetition should be modeled, not treated as a binary dislike — [Discovery Dynamics, RecSys 2022](https://dl.acm.org/doi/fullHtml/10.1145/3523227.3551474).
- Promoting less-popular items did not harm satisfaction in a 40-participant study and reduced familiarity, which participants associated with discovery; novelty needs a budget, not a blanket rule — [RecSys 2024 popularity-bias user study](https://dl.acm.org/doi/fullHtml/10.1145/3640457.3688102).
- Cold-start recommendation needs content/feature information because pure collaborative filtering has no preference basis — [Schein et al., 2002](https://dl.acm.org/doi/10.1145/564376.564421).

### Inferences

**Phase 1 signal table.** The event fields are the ones in `docs/API.md`; anything else is derived server-side.

| Signal | Capture | Use | Retention / privacy |
| --- | --- | --- | --- |
| Favorite set/unset | Jellyfin `IsFavorite` via projection; app write-through | Strong explicit preference; Liked Songs; Home `liked` shelf | Jellyfin state; no separate liked table |
| Play start | `trackId`, `albumId`, `artistId`, `event:"start"`, `source`, `at` | Exposure, session context, recency | Account lifetime; cleared on sign-out |
| Completion | `event:"complete"`, `positionMs` | Completion affinity; quality label | Account lifetime; cleared on sign-out |
| Skip | `event:"skip"`, `positionMs` | Weak negative; session-local until repeated | Account lifetime; cleared on sign-out |
| Source | `album`, `search`, `queue`, `shelf`, `download` | Intent context; **no search string** | Account lifetime |
| Shelf feedback | `feedbackId`, `shelfId`, `itemId`, action | `less_like_this` or `dismiss_shelf` for 30 days | 30-day local preference |
| Queue / current track | Client-supplied exclusions and seed | Immediate context; not stored as a separate event | Request-scoped |

**No separate “queue add” event in Phase 1.** A queue add is a client action, not a history event. If the product later wants to learn from manual queue adds, that requires an API change first; do not smuggle it into `source`.

**Completion affinity.** The documented Phase 1 signal is completed plays divided by starts, for the item or artist. Use a small prior only if the fixture shows one-play items dominating; if you add a prior, document it as an implementation detail and keep the documented weight at 0.05. Do not silently replace the metric with a different “propensity” model.

**Skip semantics.** A skip is evidence about the moment, not necessarily the track. Apply a session-scoped penalty immediately; only after repeated skips across sessions should long-term affinity be reduced. A completed play after a skip is a strong signal to forgive the earlier skip. This follows the negative-feedback evidence without turning one skip into a dislike.

**Repetition.** Do not ban repeats; music is repeat-heavy. Phase 1’s documented rule is “prefer unheard tracks over repeats.” For queue continuation, also avoid the same album within the last three positions and the same artist more than twice in the last five. Do not add a hard “no repeats for 30 days” rule without evidence; it would fight normal relistening.

**Context.** Phase 1 uses only the active queue, current track, last played tracks, and the seed, as documented. Time-of-day, device class, and location are not in the Phase 1 contract. If coarse context is added later, keep it optional and evaluate it; do not put it in explanations.

**Privacy.** Store history locally in the app database, scoped to the account, and clear it on sign-out. Do not log raw search queries, IP addresses, user-agent strings, precise location, contacts, or cross-site identifiers. The Phase 1 API has no history-clear endpoint; do not promise one. A future clear-history/export feature must update `docs/API.md` first.

### Gaps

- No labeled data exists for this listener’s skip semantics; “skip because wrong mood” and “skip because dislike” cannot be separated without feedback.
- The history contract records only start/complete/skip; it cannot distinguish a manual queue add from an automatic one, or a search-origin play from a shelf-origin play beyond the `source` value.
- Offline history is flushed on reconnect; if the flush is lost, the engine has no separate recovery path.
- The 30-day feedback duration and the “prefer unheard” rule are product choices, not research findings.
- Phase 1 has no history-clear UI; retention is tied to account lifetime and sign-out, which may not satisfy a future privacy requirement.

---

## Key Question 4: How should retrieval and reranking work for one listener?

### Takeaway

Select candidates from the local projection, score them with the **Phase 1 weights already documented in `docs/ARCHITECTURE.md`**, apply the shared exclusions and caps, and attach a reason. Reciprocal rank fusion and maximal marginal relevance are optional implementation techniques, not replacements for the documented score. The result must be deterministic for a given projection, history, and seed.

### Cited Findings

- Reciprocal rank fusion combines ranked lists using ranks rather than raw scores, so lists with incomparable scales can be merged; the original evaluation uses `k = 60` — [Cormack, Clarke, and Buettcher, SIGIR 2009](https://dl.acm.org/doi/10.1145/1571941.1572114).
- Maximal marginal relevance (MMR) greedily selects items that balance relevance with dissimilarity to already-selected items; the trade-off is controlled by lambda — [Carbonell and Goldstein, SIGIR 1998](https://dl.acm.org/doi/10.1145/290941.291025).
- Calibrated recommendation reranks a personalized list so its interest distribution reflects the user’s past distribution; accuracy-only optimization can crowd out lesser interests — [Steck, RecSys 2018](https://dl.acm.org/doi/10.1145/3240323.3240372).
- Novelty and diversity metrics should account for rank and relevance, not just the presence of novel items — [Vargas and Castells, RecSys 2011](https://castells.github.io/papers/recsys2011.pdf).
- Session-based IR/Markov methods provide a simple, strong baseline for next-track recommendation — [UMUAI 2022](https://link.springer.com/article/10.1007/s11257-022-09343-w).
- Content descriptors are a standard music-recommendation signal, and cold-start work relies on item features when interaction data is absent — [Schedl et al., 2018](https://link.springer.com/article/10.1007/s13735-018-0154-2); [Schein et al., 2002](https://dl.acm.org/doi/10.1145/564376.564421).
- Explanation research separates aims such as transparency, scrutability, trust, effectiveness, persuasiveness, efficiency, and satisfaction, so a reason must be evaluated for the aim it serves rather than assumed helpful — [Tintarev and Masthoff, 2007](https://dl.acm.org/doi/10.1109/ICDEW.2007.4401070).

### Inferences

#### 4.1 Candidate retrieval from the projection

Build a bounded candidate pool with projection indexes, not a full scan:

| Source | How | Purpose |
| --- | --- | --- |
| `same_genre` | Tracks sharing at least one `gen-*` with the seed | Strongest Phase 1 signal |
| `same_album_artist` | Tracks whose album artist is the seed’s album artist | Deep cuts and album continuity |
| `same_track_artist` | Tracks sharing a track artist, including features | Collaborations |
| `era` | Tracks within ±15 years, weighted by proximity | Style/era neighbours |
| `favorites` | Confirmed favorites by the same artist or genre | Familiarity, when eligible |

Target 200–300 unique tracks; cap each list at 50. If multiple lists are used, weighted reciprocal rank fusion is a reasonable way to merge them:

`rrf(i) = Σ w_list / (60 + rank_list(i))`

Normalize the fused rank to `[0,1]` only as a retrieval prior. **The final Phase 1 score is the documented weighted signal score, not the RRF value.** If the team wants the simplest correct implementation, skip RRF and score the union of the candidate lists directly; RRF is an optimization for candidate selection, not part of the API contract.

#### 4.2 Phase 1 score (matches `docs/ARCHITECTURE.md`)

For a seed track, score each candidate with normalized signals:

`score = 0.40·shared_genre + 0.20·era_proximity + 0.15·same_album_artist + 0.10·shared_track_artist + 0.10·favorite + 0.05·completion_affinity`

- `shared_genre` is the Jaccard overlap of the genre sets.
- `era_proximity` is 1.0 within 3 years and decays to 0 at 15 years; use a clamped linear decay such as `min(1, max(0, 1 − (|Δyear| − 3) / 12))`.
- `same_album_artist` is 1 when the candidate shares the seed’s album artist; the seed album itself is excluded before scoring.
- `shared_track_artist` covers collaborations and features.
- `favorite` is the Jellyfin favorite state from the projection.
- `completion_affinity` is completed plays divided by starts for the item or artist; use a neutral 0.5 when there are no starts.

Duration, album membership, and library-added date are listed as catalog signals in the architecture but are not weighted in the Phase 1 score table. Use them as candidate filters or tie-breakers; do not add weights without updating the documented table. Likewise, skip rate, recency, and raw play count are expressed through the exclusions and the “prefer unheard” rule in Phase 1, not as extra score terms.

Tie-break in this order: prefer unheard tracks, then the more recent completion, then a deterministic hash of `seed_id + candidate_id + day_seed`. The same inputs must produce the same order.

**Later expansion, not Phase 1.** A richer score with decayed affinity, propensity, discovery, novelty, and context (the formula below) is a candidate for Phase 1.1 only after fixture evaluation and an explicit architecture update. Do not merge it into Phase 1 silently.

`expanded = 0.35·sim + 0.25·affinity + 0.15·propensity + 0.10·discovery + 0.05·novelty + 0.05·context + 0.05·favorite − penalties`

Here `sim` is the combined similarity from 4.1. The expanded score is documented so the team can evaluate it later, not as the current contract.

#### 4.3 Shared exclusions and caps

`docs/ARCHITECTURE.md` fixes the Phase 1 exclusions for both similar and next:

- the seed track;
- the active queue;
- tracks played in the last 6 hours;
- the last 10 played tracks;
- the same album;
- artist-flood guards.

Caps: at most two tracks per artist per shelf and one album per artist; prefer unheard tracks over repeats. Queue continuation additionally avoids the same album within the last three positions and the same artist more than twice in the last five. Apply exclusions before ranking; apply caps during selection and backfill from lower-ranked eligible candidates so the shelf does not end short.

**Optional diversity layer, not Phase 1.** If the fixture shows artist/album repetition after the documented caps, add a 50% genre cap and MMR as a Phase 1.1 reranker:

`mmr = λ·score − (1−λ)·max_similarity_to_selected`

Use `λ = 0.80` for shelves and `λ = 0.65` for queue continuation. Similarity for MMR is same artist 0.8, same album 0.9, genre Jaccard × 0.5, year proximity × 0.2. Do not add MMR before measuring the documented baseline; it can make a small library feel thin.

**Calibration, not Phase 1.** Calibrated reranking (matching the recommendation genre distribution to the listener’s recent distribution) is a post-Phase-1 enhancement. It is especially useful if accuracy-only scoring over-recommends one genre. Do not apply it to state lists such as Liked Songs or Recently played.

**Diversity ladder.**

| Stage | Rule | Why |
| --- | --- | --- |
| Phase 1 | Two tracks per artist, one album per artist, prefer unheard, queue position guards | Already in the documented contract; prevents the most visible repetition |
| Phase 1.1 | 50% genre cap and MMR rerank, measured against the Phase 1 fixture | Adds stylistic breadth without changing the API |
| Later | Calibrated genre mix against the last-90-day profile | Corrects accuracy-only crowding-out when the history is rich enough |

Do not jump to calibration before the simpler caps are measured; a small personal library can become thin or predictable if diversity is over-applied.

#### 4.4 Shelf recipes

`GET /api/v1/home` returns `continue` separately and up to seven shelves; `continue` is never a shelf. Items are 4–10; if a shelf cannot reach four items, omit it rather than backfilling with duplicates from another shelf. The earlier shelf wins on duplicate items.

| Shelf | Seed / rule | Phase 1 notes |
| --- | --- | --- |
| Recently added | Projection `addedAt` descending, within 30 days | Non-personal; `reason:null` |
| Recently played | History starts, last 14 days, dedupe by album/artist | State-like; `reason:null` or a simple honest reason |
| Liked | Jellyfin favorites, eligible | Use the `liked` kind; no fabricated taste reason |
| Because you played | Top artist by 30-day starts/completions | Reason and signals required; omit below four items |
| More like | Seed album or track; local similarity | Use the app’s similar scorer; exclude the seed album |
| Genres | Top genres by recent starts; fallback all genres | Non-personal; `reason:null` |
| Rediscover | Last played >90 days, or added >90 days and never played | Optional seventh shelf; not with Top artists |
| Top artists | 30-day play count ≥5 | Optional seventh shelf; not with Rediscover |

**Similar and next.** `GET /api/v1/recommendations/similar` and `GET /api/v1/recommendations/next` share the same item shape, exclusions, caps, and scorer. Similar returns seed neighbours; next is queue continuation and is appended only when the queue is exhausted. `limit` is at most 10; request 8 by default. Empty `items` is valid.

**Reason gate.** A personalized shelf or queue item must include a `reason` and at least one human-readable signal. If the reason cannot be computed, omit the item/shelf. Non-personal shelves use `reason:null`; the UI must not invent one.

**Feedback.** `less_like_this` suppresses the item for 30 days; `dismiss_shelf` hides that shelf for 30 days. Suppressing an artist or genre needs a new feedback target and an API change. When the feedback expires, the shelf must still meet the four-item minimum to return. Feedback is local and never sent to Jellyfin or a third party.

Suggested reason thresholds:

| Surface | Minimum signal |
| --- | --- |
| Because you played | At least 2 completed plays of the artist in 30 days, or a clear completion affinity |
| More like | Shared genre, era proximity, or same album artist; no reason if only a random pick |
| Liked | Confirmed Jellyfin favorite |
| Recently added | `addedAt` within 30 days (non-personal) |
| Genres | Genre share above the cold-start floor |
| Queue continuation | Shared genre/era/artist signal above the score floor; never a random-only reason |

**Edge cases.**

- **Missing genre/year:** use neutral values and rely on artist/album similarity; do not exclude solely for missing metadata.
- **Compilations / “Various Artists”:** do not create artist affinity for the compilation artist; use the track artist or album artist only when it is a real identity.
- **Duplicate recordings:** dedupe by normalized title + primary artist + duration within 2 seconds for shelf display; keep the version with artwork and a playable source. Do not dedupe Liked Songs, which is server state.
- **Removed items:** the projection rebuild removes them; a cached shelf may reference a removed ID, so validate the final list against the projection and drop missing items.
- **Classical / non-ASCII:** test composer/performer ordering and Unicode normalization; do not assume Western pop metadata.
- **Projection truncated:** the projection caps at 50,000 tracks and sets `truncated:true`. Recommendations then cover only the indexed visible tracks; do not claim full-library coverage.

**Performance.** The hot path should be a projection query plus local scoring. Set a provisional target of p95 ≤100 ms for Home from a warm projection and ≤50 ms for similar/next, measured on the fixture and the Phase 3 host. Do not claim a latency number before it is measured. If the projection is stale, serve it with `projection.state:"stale"` and refresh in the background; do not block on Jellyfin.

### Gaps

- The documented Phase 1 weights are a starting hypothesis; no fixture or live data validates them.
- Projection metadata quality for classical, compilations, and non-Latin scripts is unknown.
- No public benchmark exists for a personal, single-user library; fixtures prove mechanics, not taste quality.
- The 50% genre cap, MMR, and calibration are unapproved expansions; adding them changes results and needs fixture evidence.
- If the library is very small, the caps and four-item minimum can produce an empty shelf; the fallback is the cold-start shelf set, not relaxed caps.

---

## Key Question 5: How should cold start and Autoplay behave?

### Takeaway

Cold start is exactly the documented progression: Recently added, Genres, and the All Albums fallback with no history; add Recently played at one to four plays; add Because you played, More like, and Liked when eligible at five or more. **Autoplay is not a separate server feature**: the client calls `GET /api/v1/recommendations/next` when the queue is exhausted, only after an explicit start or an enabled client preference. No autoplay on launch, no new endpoint.

### Cited Findings

- Pure collaborative filtering cannot help when no preference information exists; content and heuristic baselines are the defensible cold-start tools — [Schein et al., 2002](https://dl.acm.org/doi/10.1145/564376.564421).
- Cold start is a grand challenge in music recommendation, and listener needs depend on context beyond interaction data — [Schedl et al., 2018](https://link.springer.com/article/10.1007/s13735-018-0154-2).
- Recent and session-level context are predictive of the next tracks, which supports seeding queue continuation from the current session rather than only from long-term taste — [CoSeRNN, RecSys 2020](https://dl.acm.org/doi/10.1145/3383313.3412248).
- Repetition and familiarity are normal in music; a new-item discovery can become a repeat listen, so cold start and continuation should not treat every repeat as a failure — [RecSys 2026](https://dl.acm.org/doi/10.1145/3773078.3841296).
- A user study found that less-popular recommendations did not reduce satisfaction and reduced familiarity, which participants associated with discovery; novelty should be a controlled part of the mix — [RecSys 2024](https://dl.acm.org/doi/fullHtml/10.1145/3640457.3688102).

### Inferences

#### 5.1 Cold-start tiers

| History | Home shows | Personalized? | Notes |
| --- | --- | --- | --- |
| 0 plays, 0 favorites | Recently added, Genres, All Albums fallback | No | No “Because you played”; no fabricated reason; `fallback` always present |
| 1–4 plays | Add Recently played to the above | No | No affinity shelf yet; no “Because you played” |
| 5+ plays | Add Because you played, More like, and Liked when eligible | Yes | Omit any shelf below four items; max seven shelves |
| Favorites only, 0 plays | Liked when eligible, Recently added, Genres, All Albums fallback | Partial | Favorites are explicit; do not claim play history |
| New items in an established library | Recently added; “New in your library” | No | Item cold start is metadata-only; do not fake popularity |

**No history and no favorites.** Queue continuation is available only through an explicit seed (`next?seedTrackId=…`), labelled “Similar to <seed>.” Do not present it as personalization. If the projection is empty, show the fallback and an honest empty state.

**Favorites-only.** If favorites exist but no plays, use them as seeds for “More like” or “Because you liked,” but never say “Because you played.” Liked Songs is a destination, not proof of listening.

#### 5.2 Queue continuation and Autoplay

Phase 1 uses `GET /api/v1/recommendations/next?seedTrackId=…&exclude=…&limit=…`. The client appends the returned tracks only when the current queue is exhausted. This is the entire server contract; there is no `/autoplay` endpoint and no server-owned queue.

| State | Trigger | Behavior |
| --- | --- | --- |
| Off | Default; client preference not enabled | No automatic continuation; an explicit “Start radio” can still call `next` |
| Armed | User enables “Keep playing when the queue ends” or taps “Start radio” | Wait for the queue to be exhausted; do not start audio on launch |
| Requesting | Queue exhausted | Call `next` with the current seed, active queue, and recent history as exclusions; request 8 (max 10) |
| Playing | Appended tracks are queued | Report history events normally; observe skips |
| Paused | Three consecutive skips of generated tracks, queue cleared, or user pauses | Stop requesting; show a quiet “Autoplay paused” state; require explicit resume |
| Exhausted | No eligible candidates above the score floor, or 40 generated tracks in the session | Stop; do not fill with random tracks |
| Offline | Network unavailable | Do not generate; finish already downloaded/queued tracks; show “Connect to keep listening” |

**Defaults.** No autoplay on launch. The client preference is off by default. A user who explicitly plays an album is expressing album intent; do not append similar tracks after the album unless they enabled continuation or tapped “Start radio.” If the product later wants a server-owned radio session, that is a new API feature, not a hidden extension of `next`.

**Seed mix.** For queue continuation, the seed is the current track; exclusions carry the active queue and recent history. For “Start radio,” the chosen seed is fixed; do not let recent history override it. Exclude the seed album and seed track as the shared exclusions already require.

**Batch and buffer.** The API returns up to 10; request 8 by default. Append only when the queue is exhausted. Cap a continuation run at 40 generated tracks. This keeps the queue responsive and gives the listener a natural stopping point.

**Stop conditions.** Stop after three consecutive skips of generated tracks; stop when no candidate clears the score floor; stop when the projection is exhausted; stop at the 40-track cap. Do not silently substitute random tracks. “Start radio” can be restarted explicitly.

### Gaps

- The 8-track request, 40-track cap, and 3-skip pause are product choices without direct research; test them with the owner.
- The current contract appends only when the queue is exhausted; a pre-buffer would require an API/client change and is not assumed here.
- There is no dedicated radio/autoplay endpoint; “Start radio” is a client use of `next`. If the product wants a persistent radio session, update `docs/API.md` first.
- No UX research exists for the “Autoplay paused” state; the frontend owner must decide how quiet it should be.
- Offline continuation with downloaded audio depends on the Phase 2 downloads feature; the engine does not claim it now.

---

## Key Question 6: How should Liked Songs, offline mutations, and conflicts work?

### Takeaway

**Phase 1 Liked Songs is a permanent Library destination at `/library/liked` and a view of Jellyfin favorites, not a local list.** It is backed by `GET /api/v1/tracks?favorite=true`, defaults to title A–Z, writes through `PUT / DELETE /api/v1/tracks/{trackId}/favorite`, and is **read-only offline**: cached rows render, the heart is disabled with “Connect to change.” There is no offline mutation queue in Phase 1. If offline mutations are enabled later, they require an absolute desired-state outbox with base-revision conflict detection; that is a future design, not current behavior.

### Cited Findings

- `POST /UserFavoriteItems/{itemId}` sets favorite true; `DELETE` sets it false; both are absolute operations and return the updated `UserItemDataDto` — [UserLibraryController.cs, lines 220–290](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Controllers/UserLibraryController.cs#L220-L290).
- `UserItemDataDto` has `IsFavorite` but no favorite timestamp, so “recently liked” ordering is not derivable from Jellyfin — [UserItemDataDto.cs](https://github.com/jellyfin/jellyfin/blob/master/MediaBrowser.Model/Dto/UserItemDataDto.cs).
- `Sessions/Playing/Stopped` without `PositionTicks` makes Jellyfin assume the item was played, increment `PlayCount`, and clear the resume point — [SessionManager.cs, lines 1176–1198](https://github.com/jellyfin/jellyfin/blob/master/Emby.Server.Implementations/Session/SessionManager.cs#L1176-L1198).
- Centralized personalization creates privacy risk; a local history and local feedback reduce the need to send behavioral data anywhere except the owner’s Jellyfin — [Privacy and security in recommenders, 2025](https://link.springer.com/article/10.1007/s10462-025-11333-4).
- The project contract explicitly says there is no app-side likes table and offline Liked Songs is read-only in Phase 1 — [Architecture: favorites and Liked Songs](../../docs/ARCHITECTURE.md#favorites-and-liked-songs); [API: favorites and Liked Songs](../../docs/API.md#favorites-and-liked-songs).

### Inferences

#### 6.1 Phase 1 behavior

| Operation | Contract | Engine consequence |
| --- | --- | --- |
| Read Liked Songs | `GET /api/v1/tracks?favorite=true`; default sort title A–Z | Use Jellyfin favorite state from the projection; do not build a local likes index |
| Like/unlike a track | `PUT / DELETE /api/v1/tracks/{trackId}/favorite`; returns updated track | Write through to Jellyfin; on success reconcile track, album, Liked Songs, Home `liked`, and recommendation caches; on failure restore the previous heart |
| Like/unlike an album | `PUT / DELETE /api/v1/albums/{albumId}/favorite`; returns updated album | Same write-through and reconciliation; an album favorite may seed a “More like” shelf, but the per-track `favorite` weight applies only to track favorites; no separate likes list |
| Offline Liked Songs | Read-only; cached rows render; heart disabled with “Connect to change” | No local mutation, no conflict, no second authority |
| History events | `POST /api/v1/history/events`, max 50, idempotent by `eventId` | Local ranking input; not a Jellyfin play write |

**Ordering.** Title A–Z is the default because Jellyfin has no favorite timestamp. `sort=played` and `sort=added` are optional user-selected sorts; do not label any of them “recently liked.” The app must not build a local favorite timestamp index just to fake one.

**Offline plays.** The client queues `start|complete|skip` events and flushes them on reconnect. They remain local history; do not replay them as Jellyfin `Sessions/Playing/Stopped`. A stop with no position would mark the track played and set the wrong `LastPlayedDate`.

#### 6.2 If offline mutations are enabled later (future proposal, not Phase 1)

This is the explicit conflict policy the future feature would need. It is **not** current Phase 1 behavior and requires an API/architecture change.

- **Absolute desired state, never a toggle.** The client outbox stores `mutationId`, `itemId`, `itemType`, `desired: true|false`, `baseRevision`, and `clientHlc`. A retry sends the same PUT/DELETE, so it is idempotent. Collapse multiple offline toggles to the latest desired state; if the latest desired equals the last observed server state, drop the intent as a no-op.
- **Two buffers, one authority.** A truly offline toggle lives in the PWA’s IndexedDB outbox because the backend is unreachable. On reconnect it sends the intent to the app; the server creates a `rec_favorite_intent` row, owns retries, and returns the result. The client outbox is a transport buffer, not a liked list.
- **Base revision.** The server keeps a per-item `favorite_revision`, incremented when the app confirms a mutation or observes a different Jellyfin state. If the client’s `baseRevision` does not match, return `409 Conflict` with the current server state and revision. Do not write.
- **Revision check first, then the boolean merge.** If the revision matches and `server == desired`, confirm without a write. If it matches and `server == base`, send the absolute PUT/DELETE and confirm from the response. If it matches and `server != base` and `server != desired`, the local intent is a net no-op; discard it and keep server state. If `base` is unknown, fetch the current state first; if it already equals desired, confirm; otherwise conflict.
- **Conflict resolution.** Keep Jellyfin’s state visible, quarantine the local intent, and require an explicit “Keep Jellyfin’s state” or “Use my choice.” Do not auto-apply “latest wins”; Jellyfin has no timestamp for a change made in another client, and a change-away-and-back cannot be detected. If the other device’s change went through the app, the revision detects it; if it happened in Jellyfin Web, the next observation detects a state difference but not ordering. State this limitation.
- **Retries.** Exponential backoff with jitter, maximum five attempts, then `failed`. A failed intent does not block playback. A pending intent older than 7 days is surfaced as “needs attention,” not retried forever.
- **Sign-out and clear.** Sign-out purges the profile’s recommendation data, pending intents, the browser outbox, and cached Liked Songs; Jellyfin favorites remain untouched. A future clear-history action must update the API first.

**Why Phase 1 avoids this.** The documented read-only behavior is the only way to guarantee “no second authority” without a multi-device conflict protocol. It is also simpler and matches the current acceptance test: offline Liked Songs renders but the heart is disabled. Do not quietly enable local likes in Phase 1. If the owner insists on offline likes in Phase 1, adopt the base-revision protocol above and update `docs/API.md` first; a simple local queue with last-writer-wins would violate the no-second-authority rule.

### Gaps

- Phase 1 has no offline mutation, so there is no conflict to resolve today; the future policy needs an API contract, a server-side revision, and a two-client test.
- Jellyfin has no conditional favorite write, so a change made in Jellyfin Web between two app observations can be overwritten if it changes away and back without the app seeing it. The revision scheme reduces but cannot eliminate this.
- The conflict UI is a product decision; a blocking prompt would be hostile, but a silent quarantine can confuse. The frontend owner must design the state, not this document.
- The Liked Songs scope is tracks only in the current contract; album favorites reconcile Home/album surfaces, not a separate liked list. If the owner wants album favorites in Liked Songs, that is a contract change.
- No multi-device test exists; the future base-revision protocol needs an integration test with two clients and one Jellyfin account.

---

## Key Question 7: What schema and API contract make this implementation-ready?

### Takeaway

Keep the schema small and aligned with Phase 1: an immutable history event log, derived item/artist aggregates, local feedback, and an optional shelf snapshot. Use app-owned IDs. Do **not** add a profile table, a favorite cache, a local likes table, or an Autoplay session table in Phase 1; the existing account/session store, projection, client queue, and Jellyfin own those concerns. The API is exactly the paths in `docs/API.md`.

### Cited Findings

- The project uses app-owned opaque `art-*` and `gen-*` IDs from the bounded visible-library projection; Jellyfin source IDs stay server-side — [Architecture: library projection and visibility](../../docs/ARCHITECTURE.md#library-projection-and-visibility); [AGENTS.md](../../AGENTS.md).
- Liked Songs is backed by `GET /api/v1/tracks?favorite=true`; there is no separate likes table — [API: tracks](../../docs/API.md#get-tracks); [Architecture: favorites and Liked Songs](../../docs/ARCHITECTURE.md#favorites-and-liked-songs).
- History events are idempotent by `eventId`, accept at most 50 per request, and use `start|complete|skip` with `source` and optional `at` — [API: history events](../../docs/API.md#post-historyevents).
- Feedback is idempotent by `feedbackId`, lasts 30 days, and uses `less_like_this` or `dismiss_shelf` — [API: recommendations feedback](../../docs/API.md#post-recommendationsfeedback).
- SQLite’s WAL mode allows concurrent readers with a single writer, which matches the single-process service — [SQLite WAL](https://www.sqlite.org/wal.html).
- SQLite `STRICT` tables reject values of the wrong type, which is useful for an event log with nullable measurement columns — [SQLite STRICT tables](https://www.sqlite.org/stricttables.html).
- Jellyfin favorites are absolute set/unset operations, which makes write-through idempotent — [UserLibraryController.cs, lines 220–290](https://github.com/jellyfin/jellyfin/blob/master/Jellyfin.Api/Controllers/UserLibraryController.cs#L220-L290).

### Inferences

#### 7.1 Tables

All recommendation tables are keyed by the existing app account ID (the fixture uses `usr-a`/`usr-b`); do not add a second profile table. All IDs are app-owned (`trk-*`, `alb-*`, `art-*`, `gen-*`); raw Jellyfin source IDs stay in the projection.

| Table | Purpose | Key columns | Retention |
| --- | --- | --- | --- |
| `rec_event` | Immutable history log | `account_id`, `event_id`, `track_id`, `album_id`, `artist_id`, `kind` (`start`, `complete`, `skip`), `position_ms`, `source`, `client_at`, `received_at`, `session_id` | Account lifetime; cleared on sign-out |
| `rec_item_stat` | Derived track aggregates | `account_id`, `track_id`, `starts`, `completes`, `skips`, `last_started_at`, `last_completed_at`, `last_skipped_at`, `completion_affinity` | Derived; rebuildable |
| `rec_artist_stat` | Derived artist aggregates | `account_id`, `artist_id`, `starts`, `completes`, `skips`, `last_started_at`, `affinity` | Derived; rebuildable |
| `rec_genre_stat` | Derived genre aggregates | `account_id`, `genre_id`, `starts`, `completes`, `skips`, `share` | Derived; rebuildable; join to projection for names |
| `rec_cooccurrence` | Own-session adjacent track pairs | `account_id`, `track_a`, `track_b`, `count`, `last_seen_at`, `weight` | Optional Phase 1.1; account lifetime |
| `rec_feedback` | Shelf/item feedback | `account_id`, `feedback_id`, `shelf_id`, `item_id`, `action`, `created_at`, `expires_at` | 30 days |
| `rec_shelf_snapshot` | Optional rendered Home cache | `account_id`, `shelf_id`, `kind`, `title`, `reason`, `signals_json`, `items_json`, `dismissible`, `see_all`, `revision`, `generated_at` | Short-lived cache; safe to drop |

**Deliberately absent in Phase 1.** No `rec_profile` (use the existing account/session store), no `rec_favorite_sync`, no `rec_favorite_intent`, no `rec_autoplay_session`, no `rec_autoplay_item`, no `rec_setting`, and no local `liked` table. Offline mutation tables are future additions and must not appear before the API supports them.

**Future offline-mutation tables (not Phase 1).** If the conflict policy in Key Question 6 is approved, add `rec_favorite_sync` (server state, observed_at, favorite_revision, first_confirmed_at) and `rec_favorite_intent` (mutation_id, item_id, desired, base_state, base_revision, client_hlc, device_id, status, attempts, last_error, timestamps). These are coordination/cache records, never a likes list.

**Constraints and indexes.**

- `rec_event`: unique `(account_id, event_id)`; indexes on `(account_id, received_at)`, `(account_id, track_id, received_at)`, and `(account_id, session_id, received_at)`.
- `rec_item_stat`: primary key `(account_id, track_id)`; index on `(account_id, last_started_at)`.
- `rec_artist_stat`: primary key `(account_id, artist_id)`.
- `rec_genre_stat`: primary key `(account_id, genre_id)`.
- `rec_cooccurrence`: primary key `(account_id, track_a, track_b)` with `track_a < track_b`; indexes on both directions.
- `rec_feedback`: primary key `(account_id, feedback_id)`; index on `(account_id, expires_at)`.
- `rec_shelf_snapshot`: primary key `(account_id, shelf_id, revision)`; index on `(account_id, generated_at)`.

**Enumerations.** `rec_event.kind` is `start|complete|skip`; `source` is `album|search|queue|shelf|download`. Do not add event kinds or sources without updating `docs/API.md` first. `rec_feedback.action` is `less_like_this|dismiss_shelf`; `expires_at` is 30 days after creation.

**Session derivation.** `session_id` is derived server-side from event gaps (for example, a new session after 30 minutes of inactivity); it is not a client field. This keeps the API small and lets the engine group starts/completes/skips without a separate session contract.

**Storage estimate.** Ten thousand events per year at roughly 200–400 bytes each is about 2–4 MB; aggregates and feedback add little. The whole recommendation schema should stay well under 10 MB for a personal library. Measure before optimizing.

**Retention and clear.** Phase 1 history lives for the account lifetime and is cleared on sign-out; there is no history-clear endpoint. Derived aggregates and snapshots are cleared with it. A future retention/export/clear feature must update `docs/API.md` and the operations runbook first.

#### 7.2 API contract (existing, not proposed)

| Method and path | Purpose | Engine notes |
| --- | --- | --- |
| `GET /api/v1/home` | `generatedAt`, `revision`, nullable `continue`, up to 7 `shelves`, always-present `fallback` | `continue` is not a shelf; items 4–10; no duplicates; personalized shelves need `reason` + `signals`; non-personal `reason:null` |
| `GET /api/v1/recommendations/similar?trackId=…&exclude=…&limit=10` | Seed-based neighbours | Same exclusions/caps as next; exclude is up to 100 track IDs; empty items valid; returns `generatedAt`, per-item `reason`/`signals` |
| `GET /api/v1/recommendations/next?seedTrackId=…&exclude=…&limit=10` | Queue continuation | Append only when the queue is exhausted; same exclusions/caps; returns `generatedAt`, per-item `reason`/`signals` |
| `POST /api/v1/recommendations/feedback` | `feedbackId`, `shelfId`, `itemId`, `action` | Idempotent; 30 days; actions `less_like_this`/`dismiss_shelf`; returns 204 |
| `POST /api/v1/history/events` | `eventId`, `trackId`, `albumId`, `artistId`, `event`, `positionMs`, `source`, optional `at` | Max 50; idempotent; returns 204; local history only |
| `GET /api/v1/tracks?favorite=true` | Liked Songs | Default title A–Z; no “recently liked”; read-only offline |
| `PUT / DELETE /api/v1/tracks/{trackId}/favorite` | Track favorite write-through | Returns updated track; reconcile all dependent caches; rollback on failure |
| `PUT / DELETE /api/v1/albums/{albumId}/favorite` | Album favorite write-through | Returns updated album; same rule |

No new recommendation paths are needed for Phase 1. If a future feature needs one (for example, a server-owned radio session or a clear-history action), change `docs/API.md` first and then both sides.

**DTO alignment.** The Home `continue` object uses `type`, `id`, `title`, `subtitle`, `artUrl`, `positionMs`, and `durationMs`, and is null when nothing is in progress. The Home shelf uses `id`, `kind`, `title`, `reason` (string or null), `signals`, `dismissible`, `seeAll`, and `items` with `type`, `id`, `title`, `subtitle`, `artUrl`. The engine may keep an internal `personalized` flag for tests, but it must not add fields to the HTTP response without a contract change. `revision` is the catalog revision shown in `docs/API.md`; do not overload it with a recommendation-specific hash.

**Security.** Same-origin `__Host-music_session` cookie and `X-CSRF-Token`; validate every app ID against the projection and the current user’s visibility before any read, mutation, stream, filter, or seed; never expose a Jellyfin token, source ID, or `/Persons` ID; bound `exclude` at 100 and `limit` at 10; no Jellyfin calls on the hot path.

**Degraded modes.** Projection building: `503 projection_building` with `Retry-After` on catalog routes; Home may return the All Albums fallback with empty shelves while the projection builds, rather than fabricating a personalized shelf. Stale projection: serve stale with `projection.state:"stale"` and refresh in the background. Missing item: `404 not_found`; wrong type or invisible item: `404` (or explicit upstream denial `403 item_forbidden`); no history: cold-start shelves and `fallback`.

### Gaps

- The app’s existing SQLite migration/versioning process is not specified here; `rec_*` tables must join it rather than create a second database.
- The storage estimate is rough; measure with a year of events.
- Phase 1 has no history-clear/export endpoint; privacy depends on sign-out and account deletion.
- The optional `rec_shelf_snapshot` cache needs an invalidation rule tied to projection revision and feedback; if that is unclear, omit it and compute Home on request.
- The future offline-mutation tables require a revision protocol and a two-client test before they are added.

---

## Key Question 8: How should the engine be tested and evaluated, and what gates must it pass?

### Takeaway

Test the contract with the shared fixture (`6 artists, 6 albums, 24 tracks, 4 genres, 2 users, 2 favorites each, duplicate position, hidden item, missing art, long/non-Latin titles`) and test ranking behavior with a larger generated fixture that reuses the same app ID scheme. Evaluate with a temporal holdout, not a random split; compare against tuned heuristics; gate on contract shape, exclusions, cold start, idempotency, visibility, privacy, and latency. Fixtures prove mechanics, not commercial parity.

### Cited Findings

- Temporal data leakage — evaluating with a split that does not respect the global timeline — can inflate metrics and let models recommend future items; split-by-timepoint or strict temporal holdout avoids it — [Don’t Get Ahead of Yourself, RecSys 2025](https://dl.acm.org/doi/full/10.1145/3705328.3759329).
- Offline evaluation is the dominant method but is often under-rigorous; comparing a new model against untuned or poorly tuned baselines is a common and serious flaw — [Improving Methodological Standards in Recommender Systems Offline Evaluation, 2026](https://dl.acm.org/doi/full/10.1145/3800587).
- Offline experiments require explicit choices about filtering, splitting, condensed versus full lists, and statistical testing; these choices change conclusions — [Offline evaluation options for recommender systems, 2020](https://link.springer.com/article/10.1007/s10791-020-09371-3).
- Novelty and diversity metrics should account for rank and relevance, not just whether novel items appear — [Vargas and Castells, 2011](https://castells.github.io/papers/recsys2011.pdf).
- Cold-start evaluation needs heuristic baselines and metrics beyond accuracy; pure collaborative filtering has no basis when no preference data exists — [Schein et al., 2002](https://dl.acm.org/doi/10.1145/564376.564421).
- Calibration metrics compare the recommendation distribution to the user’s past interest distribution — [Steck, 2018](https://dl.acm.org/doi/10.1145/3240323.3240372).

### Inferences

#### 8.1 Fixtures

**Contract fixture.** Use the shared seed data unchanged: `lib-music`, `art-1`…`art-6`, `alb-1`…`alb-6`, `trk-101`…`trk-124`, `gen-1`…`gen-4`, `usr-a`, `usr-b`; two favorites per user; a duplicate position; a hidden item for user B; missing art; long and non-Latin titles. A fixture that disagrees with `docs/API.md` is a bug in the fixture, not in the document.

**Algorithm fixture.** Generate a larger metadata-only catalog using the same ID scheme (for example, 40 artists, 120 albums, 1,200 tracks, 8 genres, years 1960–2026), with 10% missing genre/year, 5% duplicate titles, 2% unavailable, 5 multi-disc albums, and 10 non-ASCII names. Do not ship it as product data. Do not use the household library.

**Histories.** Scripted event streams for six personas:

| Persona | History | Purpose |
| --- | --- | --- |
| Cold | 0 starts, 0 favorites | Exact fallback shelves; no personalized reason |
| Favorites-only | 20 favorites, 0 starts | Liked/seed behavior; no “Because you played” |
| Narrow | 400 events, 3 artists, 1 genre, 80% complete | Caps, unheard preference, repetition |
| Eclectic | 500 events, 25 artists, 8 genres, 30% skip | Diversity and calibration (if enabled) |
| Offline flush | 100 events with `at` before `received_at`, plus a reconnect | Idempotency and no Jellyfin backfill |
| Edge | Missing metadata, removed items, duplicate recordings | Degradation and dedupe |

**Baselines.** Random from eligible tracks; most recently added; most played; same-artist only; genre-only random (the Jellyfin InstantMix equivalent); and the previous scorer. Tune the simple baselines enough to be competent; an untuned baseline makes the comparison meaningless.

#### 8.2 Splits and metrics

Sort each persona’s events by `at` and hold out the last 20% of the global timeline, or use split-by-timepoint leave-one-out. At each test point, use only earlier events and the projection state available then. Never train on a later session just because it is a different session. Never shuffle events across time.

| Metric family | Metrics | Why |
| --- | --- | --- |
| Accuracy | Hit@1, Hit@5, Hit@10, MRR@10, NDCG@10, Recall@20 | Similar/next quality |
| Beyond accuracy | Catalog coverage, genre entropy, artist Gini, mean novelty, intra-list similarity, repetition | Diversity and long-tail behavior |
| Calibration | Genre-distribution divergence from the last-90-day profile, only if calibration is enabled | Does the mix reflect the listener? |
| Contract | Home shape, 7-shelf cap, 4–10 items, reasons/signals, no duplicates, fallback, cold start | The API promise |
| Operations | p50/p95 latency, projection age, error rate, no Jellyfin calls on the hot path | Reliability |

**Shelf evaluation.** For state shelves (Liked, Recently played, Recently added), assert composition and ordering, not ranking accuracy. For personalized shelves, evaluate the next positive track and the artist holdout; for Rediscover, evaluate constraints and human review, because there is no ground-truth “correct rediscovery.” For cold start, assert the exact tier behavior and the absence of fabricated reasons.

**No online A/B in Phase 1.** A single listener cannot support a statistically meaningful between-user experiment. Later, an opt-in N-of-1 alternating-week comparison can compare two shelf variants, but it is not a launch gate.

#### 8.3 Gates

These are initial, provisional gates. They test local correctness and non-regression; they are not evidence of parity with any commercial service.

| Gate | Pass condition | Test |
| --- | --- | --- |
| Home contract | `continue` nullable; shelves ≤7; items 4–10; no duplicates; `fallback` always; `reason:null` for non-personal | Contract fixture + schema check |
| Reason integrity | 100% of personalized items have at least one stored signal and a reason that matches it | Snapshot inspection; property test |
| Cold start | 0 plays/favorites → Recently added, Genres, fallback; 1–4 add Recently played; 5+ add Because/More/Liked when eligible | Persona tests |
| Shared exclusions | Similar and next both exclude seed, active queue, last 10, last 6 hours, same album; caps 2/artist and 1 album/artist | Adversarial fixture with one prolific artist |
| Queue continuation | Appends only when the queue is exhausted; avoids same album in last three positions and artist >2 in last five | Client simulation |
| Liked Songs | `GET /tracks?favorite=true` is title A–Z; no local likes table; offline read-only; write-through reconciles and rolls back | Integration test with stub Jellyfin |
| Future offline likes (not Phase 1) | Pending intent survives restart; duplicate `mutationId` is idempotent; stale `baseRevision` returns 409; server state is not overwritten; explicit resolve applies | Two-client simulation |
| Feedback | `feedbackId` idempotent; 30-day expiry; `less_like_this` hides the item; `dismiss_shelf` hides a shelf below four items | API + clock test |
| History | `eventId` idempotent; max 50; offline flush; no Jellyfin `Stopped` backfill | Network-stub test |
| Quality | NDCG@10 and Recall@20 beat random, recently added, and genre-only baselines on narrow/eclectic/offline personas; match or beat same-artist/most-played; no >2% regression vs previous scorer | Replay harness |
| Coverage/repetition | ≥35% catalog coverage over 30 simulated days; ≤20% repeated tracks across continuation sessions | Simulation |
| Visibility | Wrong type, hidden item, foreign user, invalid seed → 404/403 as documented; no source-ID leak | Two-user fixture |
| Privacy | No outbound request except Jellyfin; no raw search query, IP, location, or token in logs; sign-out clears account-scoped history | Network sandbox and log scan |
| Performance | Warm-projection Home p95 ≤100 ms; similar/next ≤50 ms; zero Jellyfin calls on the hot path | Load fixture; measure, do not assume |
| Projection | Catalog routes building → 503 with Retry-After; Home may return the All Albums fallback with empty shelves; stale → `projection.state:"stale"` and background refresh | Fake projection states |

The quality thresholds are deliberately relative and provisional. If the fixture is too easy, the engine can pass without being useful; say so rather than converting these gates into a product claim.

### Gaps

- No production dataset or live listener history was used; fixture quality is the main validity risk.
- A single-user evaluation cannot establish statistical significance across users; the gates are engineering checks, not scientific proof.
- The 100 ms/50 ms latency targets are proposals; the project has no agreed recommendation latency budget yet.
- The contract fixture has only 24 tracks; it proves shape and guards, not ranking quality. The larger algorithm fixture must be generated separately and kept out of the contract.
- There is no accepted definition of “good” Rediscover or “good” queue continuation for this listener; human review is required before claiming quality.

---

## Key Question 9: What belongs in the first implementation slice, and what is expansion?

### Takeaway

Within Phase 1, build the projection/history foundation first, then Liked Songs, then similar/next, then Home shelves and feedback. Liked Songs is a permanent destination in the same phase, not a later extra. Expansion adds MMR/calibration, a client Autoplay preference, offline mutation conflict handling, and optional context/audio features; it does not add collaborative filtering, cloud models, or LLM explanations.

### Cited Findings

- Content/feature fallbacks are the defensible cold-start path; pure collaborative filtering has no basis without preference data — [Schein et al., 2002](https://dl.acm.org/doi/10.1145/564376.564421).
- Music recommendation research identifies cold start, playlist continuation, diversity, and evaluation as the hard parts, not just accuracy — [Schedl et al., 2018](https://link.springer.com/article/10.1007/s13735-018-0154-2).
- Calibration is a post-processing step that can be added after a relevance ranker exists — [Steck, 2018](https://dl.acm.org/doi/10.1145/3240323.3240372).
- Negative feedback and session sequence signals improve sequential recommendation, but they can be layered onto a deterministic baseline — [RecSys 2024](https://dl.acm.org/doi/10.1145/3640457.3688188); [UMUAI 2022](https://link.springer.com/article/10.1007/s11257-022-09343-w).
- On-device/local personalization is a privacy-motivated architecture, not a claim that local models outperform centralized ones — [On-Device Recommender Systems survey, 2025](https://link.springer.com/article/10.1007/s41019-025-00308-8).

### Inferences

#### 9.1 Phase 1 slice

| Step | Capability | Why it belongs | Exit gate |
| --- | --- | --- | --- |
| **1. Projection + history foundation** | `POST /history/events`; session derivation; aggregates; projection IDs | Every ranking surface depends on trustworthy local signals and app IDs | Idempotent events; visibility guard; no Jellyfin hot path |
| **2. Liked Songs** | `GET /tracks?favorite=true`; write-through; cache reconciliation; offline read-only | Highest-priority personal surface; proves Jellyfin-only authority | No local likes table; rollback; offline heart disabled |
| **3. Similar + next** | `GET /recommendations/similar`, `GET /recommendations/next`; shared exclusions/caps; Phase 1 score | Smallest complete ranking surface; proves the scorer | Same exclusions; empty items valid; p95 target |
| **4. Home shelves** | `GET /home`; `continue`; ≤7 shelves; reasons/signals; fallback; cold start | Delivers the explainable Home promise | Contract gate; cold-start gate; no fabricated reason |
| **5. Feedback** | `POST /recommendations/feedback`; 30-day expiry; shelf hiding | Closes the loop without a model | Idempotent; expiry; below-four behavior |

**Why this order.** Liked Songs depends on the projection and favorites, not on the scorer, so it can start immediately after the foundation and delivers the highest-priority personal surface. Similar/next is the smallest end-to-end proof of the scorer and exclusions; Home reuses it. Feedback comes after the surfaces exist so the team can test the dismissal path.

#### 9.2 Expansion

- **Diversity:** 50% genre cap, MMR, calibrated genre mix. Add after the documented baseline is measured; update tests and, if the response changes, `docs/API.md`.
- **Autoplay preference:** a client-side “keep playing when the queue ends” toggle that calls `next`; no server endpoint. A server-owned radio session is a separate API decision.
- **Offline mutations (future):** the base-revision outbox protocol in Key Question 6. Requires a revision field, a server-side intent table, a two-client test, and an API change.
- **Context:** coarse time-of-day or device class only if the history is large enough and evaluation shows a gain; keep it out of explanations.
- **Local audio features:** only if metadata similarity is demonstrably insufficient; they add CPU/scan cost and a new failure mode.
- **Learned weights:** only with a temporal evaluation and a clear fallback; single-user data is sparse and easy to overfit.

**Never add** user–user collaborative filtering, cloud embeddings, LLM-generated reasons, social signals, cross-user popularity, or a second catalog. They contradict the single-user, local, explainable design and the project’s no-parity stance.

#### 9.3 Open decisions for the owner

| Decision | Recommended default | Why |
| --- | --- | --- |
| Phase 1 score | Keep the documented weights | One scorer across Home/similar/next; testable |
| Home shelf count | Up to 7, with one optional Rediscover or Top artists | Matches the API and avoids a crowded page |
| Autoplay | Client preference off; `next` only when queue exhausted | No launch autoplay; no new endpoint |
| Liked Songs scope | Tracks only; album favorites reconcile albums/Home | Matches `favorite=true` on tracks and the no-second-list rule |
| Offline likes | Read-only in Phase 1 | Avoids a conflict protocol before it is designed |
| History retention | Account lifetime; sign-out clears | Current contract; a retention feature is later |
| Diversity expansion | MMR/calibration only after fixture evidence | Avoids over-constraining a small library |

### Gaps

- The phase order is a recommendation; the project plan already includes Liked Songs and recommendations in Phase 1, so this is sequencing within that phase, not a new release.
- The 50% genre cap, MMR, calibration, and context are unapproved; they need fixture evidence and, if the response shape changes, an API update.
- No estimate exists for the engineering effort of the projection indexes or the fixture harness.
- There is no agreed recommendation latency budget; the 100 ms/50 ms targets are proposals.
- The offline-mutation conflict policy is designed but not approved; it must not leak into Phase 1 behavior.
- There is no plan yet for migrating or deleting recommendation data if the Jellyfin server or user changes; the existing account lifecycle is the starting point.
