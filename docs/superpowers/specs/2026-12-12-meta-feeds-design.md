# Meta feeds (Instagram home, Facebook home, Facebook groups) — design

Date: 2026-12-12
Status: implemented and deployed (2026-12-14) — FB/IG followers-recent, For You,
stories, and FB group walls. Branch `feat/meta-feeds-clean` (13 layered commits
over upstream `main`; see `scripts/rebase-onto-upstream.sh`).
Fork: `keithah/mautrix-meta` (public) of `mautrix/meta`
Reference implementation: X home feed in `keithah/mautrix-twitter` (`feat/x-home-feed`, `pkg/feed/`)

## Goal

Mirror Instagram and Facebook content into Beeper as read-only rooms, reusing the
existing mautrix/meta login sessions, ghost users, and management rooms — the same
shape as the X home-timeline mirror. Every top-level post becomes a root message;
its comments are delivered as threaded replies under it, so Beeper's thread view
shows post → comments. This applies to home feeds and to Facebook group walls.

## Packaging

- One repo (`mautrix/meta`), two binaries, two deployments on docker01
  (`beeper-bridges` compose project), following the established pattern:
  - `mautrix-meta` → service `sh-meta` (Messenger DMs + FB feeds/groups)
  - `mautrix-instagram` → service `sh-instagram` (IG DMs + IG feed)
- Each gets its own bbctl registration, SQLite DB under `data/<name>/`, and the
  `Dockerfile.fork` build (GOEXPERIMENT=jsonv2, calver `VERSION=0.YYMM.patch`).
- Beeper's hosted Meta/Instagram bridges must be disabled for the account once the
  self-hosted ones take over (one puppet session per network account).
- `main` on the fork stays a clean upstream mirror, fast-forwardable monthly;
  all feed work lives on feature branches and lands via PRs into the fork.

## Rooms

| Room | Portal key | Source | Status |
| --- | --- | --- | --- |
| fb - followers recent | `feed/home` | FB News Feed, `orderby: MOST_RECENT` on `CometNewsFeedPaginationQuery` | **Verified chronological** (P5, 2026-12-13) |
| fb - for you | `feed/foryou` | Same query, `orderby: TOP_STORIES` (ranked, never labelled chronological) | Implemented 2026-12-14 |
| fb - stories | `feed/stories` | `StoriesTrayRectangularRootQuery` (tray) → `StoriesViewerBucketPrefetcherMultiBucketsQuery` per bucket | **Verified live** 2026-12-14 (media + permalinks) |
| FB Group `<name>` | `feed/group/<id>` | `GroupsCometFeedRegularStoriesPaginationQuery` | **Verified** (P1, 2026-12-13) |
| ig - followers recent | `feed/home` | IG `feed/timeline/` with `pagination_source: following` + `variant=following` | **Verified chronological** (Following tab, 2026-12-13) |
| ig - for you | `feed/foryou` | Default ranked `feed/timeline/`; recommended `explore_story` units kept as organic media | Implemented 2026-12-14 |
| ig - stories | `feed/stories` | `feed/reels_tray/` → `feed/reels_media/` (signed native) | Implemented 2026-12-14; needs Native Android login session |

### Probe findings (2026-12-13, live)

- FB Home is a **go**: `feedLocation: NEWSFEED` + `orderby: ["MOST_RECENT"]`
  returns strictly reverse-chronological posts. `CHRONOLOGICAL`, `FEEDS` and
  `FRIENDS` are rejected (`noncoercible_variable_value`); `TOP_STORIES` is
  accepted but algorithmic, so it can never be labelled chronological.
- Both FB feeds are streamed: chunk 0 seed, then `$stream` edge chunks, then a
  `@defer` `page_info` chunk (5–14 chunks, 0.7–1.5 MB per page).
- Every `__relay_internal__pv__*` relay provider flag must be sent, or the
  server answers `missing_required_variable_value`.
- `youthIntegrityHostID` must be `null` (an empty string is rejected with
  `noncoercible_argument_value`).
- Ads are marked by `th_dat_spo` (advertiser identity) and carry no
  `creation_time`; they are hard-filtered in the parser.
- Post text is at `comet_sections.content.story.message.text`; the canonical
  link is `permalink_url`.
- Comments: `CommentListComponentsRootQuery` returns the top-level list
  (newest first) as a single JSON object. Reply lists need the separate
  depth-1 query.
- Replies have depth: the root list ships the first reply inline under
  `feedback.replies_connection` plus an `expansion_info.expansion_token`;
  `Depth1CommentsListPaginationQuery` returns the full set, paged by that
  token. `replies_fields.total_count` says whether a fetch would add
  anything. A reply's `comment_direct_parent` is an object (`{id, author}`),
  and a reply can itself be a parent (reply-to-reply), so flattening keeps
  the chain rather than collapsing onto the top-level comment.
- IG (live 2026-12-13): home is the signed native `POST /api/v1/feed/timeline/`
  (`feed_items[].media_or_ad`, `next_max_id`); comments are
  `GET media/<pk_owner>/comments/` and replies
  `GET .../comments/<pk>/child_comments/` — both verified, including
  headload paging (`next_min_id`) and inline `preview_child_comments`.
- IG ads hide inside `media_or_ad` (`product_type: "ad"` and/or numeric
  `ad_id`); `explore_story` units are recommended clips from unfollowed
  accounts. Both are hard-filtered.
- IG Home ordering: the main timeline is **ranked** — `taken_at` is not
  monotonic across pages, and `pull_to_refresh` does not change that. The
  chronological Following tab is the same endpoint with
  `pagination_source: following` **and** `variant=following` (both signals
  required; either alone stays ranked). Verified across 3 pages: strictly
  descending `taken_at`, followed accounts only, no explore/suggested units;
  ads still interleave and are hard-filtered.

If a home-feed probe finds only an algorithmic feed, that room does not ship
labelled as chronological; the finding is reported instead.

## Phase 0 probes (before room code)

Read-only probes against the live authenticated surfaces, using each bridge's
existing session plumbing:

1. **FB groups:** add `GroupsCometFeedRegularStoriesPaginationQuery` to
   `pkg/messagix/graphql/docs.go`; call via `HTTPClient.MakeGraphQLRequest` with
   `sortingSetting: CHRONOLOGICAL`, `feedType: DISCUSSION`, group `id`, cursor.
   Confirm: streamed-chunk parsing, `post_id`/`creation_time`/author/permalink,
   `end_cursor`/`has_next_page`, current `doc_id`. `doc_id` rotates → config
   override (`feed.group_doc_id`) with built-in fallback, same as X queryId.
2. **FB group comments:** per-post comments query keyed by the story's feedback
   id. Confirm comment bodies, authors, timestamps, media, and pagination.
3. **IG home:** probe the native timeline endpoint through
   `instameow.makeNativeSignedRequest` (signed client already exists for DMs).
   Confirm chronological following items, media payloads, cursors/max_id.
4. **IG comments:** media-comments endpoint for a media id; confirm shape.
5. **FB home (primary):** hunt for a Following-tab chronological query; record
   go/no-go. External evidence (2026-10 live captures via ListeningKit): the
   home feed is `CometNewsFeedPaginationQuery` (doc_id `28707202452242216` in
   one capture; initial load = `CometModernHomeFeedQuery`) with variables
   `feedLocation: NEWSFEED`, `feedStyle: DEFAULT`, `orderby: [TOP_STORIES]`,
   `count`/`cursor`, streamed (`extensions.is_final`). The `?sk=h_chr`
   (Feeds tab) and `?filter=friends&sk=h_chr` URLs are the chronological
   surfaces — the probe must capture what `orderby`/`feedLocation` those tabs
   send (candidates: `CHRONOLOGICAL`, `FEEDS`, `FRIENDS`) and prove
   `creation_time` monotonicity before any room ships labelled chronological.

A stale `doc_id`, checkpointed session, or rate limit at runtime degrades to
"feed paused" + management-room notice. It must never crash DM bridging.

## Feed behaviour (both platforms, groups included)

- **Chronological only.** Re-sort each batch by post timestamp before delivery.
- **No ads, ever.** Promoted/sponsored stories are a hard filter in the parser.
- **Top-level post = root message.** Comments fetched when the post is first
  delivered, delivered as threaded replies (`ThreadRoot` set, one level deep,
  flattened) so Beeper groups them under the post. Comment-less posts stay flat.
- **Cursor-based polling.** Watermark = newest delivered post id plus its
  timestamp; the watermark only ever moves forward and advances per delivered
  item, so a blocked or crashed batch resumes instead of being skipped.
- **Catch-up.** A scan capped at three pages records the resume cursor and the
  watermark as it was when catch-up began, and resumes against that floor.
- **No scroll backfill yet.** Rooms mirror posts from creation; `CanBackfill` is
  false because there is no `FetchMessages` routing behind a feed portal
  (planned, not implemented in this change).
- **Media re-hosted** to `mxc://` at conversion time (CDN URLs expire); upload
  failure falls back to thumbnail + permalink, never drops the post.
- **Post format:** first line `(profile) (link)` linked anchors in
  `FormattedBody`; plain `Body` keeps full URLs. Caption follows on the first
  media part (merged via `MergeCaption` — a hand-set `Body` is wiped by
  bridgev2's `EnsureHasHTML`). Reposts/shares point at the effective original
  author.
- **For You / Stories (ranked, expiring):** no timestamp watermark. Each cycle
  fetches the head page(s) once and delivers only ids not in the bounded
  `SeenIDs` window (newest 2000) on the portal metadata, in ranked/tray order.
  Ads are still hard-filtered everywhere, including recommended units.
- **Group placement:** every group room stays a child of the FB space; inbox
  visibility is Beeper's archive (`BeeperBatchArchive`), not the DB `InSpace`
  flag or the low-priority tag. Space-only groups get a bridge-owned mute
  (`BridgeMuted`; user-set mutes are never cleared) and are re-archived
  **after** each delivery lands, because a new message un-archives a chat —
  archiving before the send loses the race and leaves the room in the inbox
  until the next poll. Inbox groups: `feed.group_inbox_ids` or per-room
  `!fb feed inbox|space` overrides (`PlacementOverride`).
- **Session stability:** rotated cookies are persisted as they arrive (the
  session cookie immediately); every request sends the login browser's UA +
  client hints (stored with the cookies), not a hardcoded identity; a
  token-invalidated login redirect is rechecked up to 3x with backoff before
  cookies are cleared, and `cache_connection_state` defaults true so restarts
  resume the same session instead of cold re-registering.
- **Filters (not implemented yet).** Blocked authors, keywords and
  `only_followed` are planned as room variables in portal metadata; this change
  ships none of them. Already-delivered posts would not be retroactively
  removed.

## Room mechanics (carried over from the X feed fixes)

- Feed rooms are group rooms, never DM/message-request rooms: `ChatInfo` carries
  the owner as a joined member (`EventSender{IsFromMe: true}`), `MessageRequest:
  false`, network icon avatar.
- Dedicated read-only capabilities for feed portals (no message requests,
  edit/delete rejected, no member actions); Matrix sends into feed rooms are
  rejected with a "read-only" notice at the `HandleMatrixMessage` hook.
- Feed room created synchronously before first delivery; existing rooms get a
  `ChatInfo` repair sync on ensure (membership/caps/avatar fixes retrofit).
- Owner auto-join via double-puppeting (`beeper.com` enabled in live config,
  `EnsureJoined`); config-upgrader copies use split path segments, proven by a
  round-trip test.
- Ghost authors are the same ghosts the DM bridge creates — one identity per
  person across DMs, feeds, and groups.

## Management commands

FB (`@sh-metabot` DM): `!fb feed home` (followers recent), `!fb feed foryou`,
`!fb feed stories`, `!fb feed group <id|url>`, `!fb feed groups` (discover),
`!fb feed inbox|space <id|all>`, `!fb feed placement`, `!fb feed status`,
`!fb feed toggle`.

IG (`@sh-instagrambot` DM): `!ig feed home` (followers recent),
`!ig feed foryou`, `!ig feed stories`, `!ig feed status`, `!ig feed toggle`,
`!ig feed reset` (delete + rebuild this feed room; recreates the same kind).

`!fb feed group` resolves the URL to the numeric group id and creates the
room; configured `feed.group_ids` (`id=name` pairs) are bootstrapped at poller
start. Polling is serialized per portal with a minimum gap to avoid FB
throttling (default 900s).

## Code layout (isolation, per the X pattern)

- `pkg/fbfeed/` — FB group/home parsers, post+comment mapping, filters (pure,
  fixture-tested). FB GraphQL doc added to `pkg/messagix/graphql/docs.go`.
- `pkg/igfeed/` — IG timeline/comments parsers and mapping; timeline call added
  to `pkg/instameow` next to `FetchMedia`/`FetchReel`.
- Connector hooks only: portal keys/metadata, `GetChatInfo`/`FetchMessages`/
  read-only guards, poller lifecycle in `Connect`/`Disconnect`, management
  commands, config section + upgrade copies. Keep upstream diff minimal and
  rebase-friendly, mirroring `mautrix-twitter-feed`.

## Testing

- Captured-payload fixtures per parser (post, comment, promoted-drop, cursor),
  written RED-first where a guard is added.
- `go vet` + `go test` on touched packages; config round-trip test for new keys.
- Live read-only canary per source (Phase 0 probes) before enabling a room.

## Deployment

1. Build both images on docker01 from the fork (`Dockerfile.fork`).
2. `bbctl register` `sh-meta` and `sh-instagram`; patch live configs
   (hungryserv, websocket, double-puppeting, `feed.enabled`).
3. Log in via management DMs; disable hosted bridges for those networks.
4. Enable feeds/groups; verify rooms, threads, and scroll-back in Beeper.
5. Rebase onto new upstream with `scripts/rebase-onto-upstream.sh` (each layer
   builds standalone; the script verifies every layer in a scratch worktree
   and stops at the first conflict).

## Non-goals (v1)

- Posting, liking, or commenting back to FB/IG from Beeper.
- Comment bodies beyond the first fetch at delivery (no refresh loop; revisit
  if the thread view proves too stale).
- Algorithmic feeds presented as chronological (For You/Stories rooms are
  named and documented as ranked; only followers-recent rooms claim order).
- Replies-to-comments threading (comments flatten under the root post).
