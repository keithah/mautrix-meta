// Command fbfeedprobe runs the Phase 0 live probes for Facebook feeds
// (design spec: docs/superpowers/specs/2026-12-12-meta-feeds-design.md).
//
//	P0  session sanity: cookies present, LoadMessagesPage populates configs,
//	    benign MAWCatQuery returns data (not checkpointed).
//	P1  FB group wall: GroupsCometFeedRegularStoriesPaginationQuery replay
//	    (CHRONOLOGICAL, DISCUSSION), chunk-shape + ordering + feedback ids.
//	P5  FB home: CometNewsFeedPaginationQuery replay; orderby candidates
//	    TOP_STORIES (algorithmic baseline) vs CHRONOLOGICAL/FEEDS — capture
//	    what variables the Feeds/Friends tabs send by comparing creation_time
//	    monotonicity across two pages.
//
// Read-only: single requests, stops on checkpoint/429. Raw responses are
// saved redacted (cookies/authorization stripped) under -out for fixtures.
//
// Usage:
//
//	fbfeedprobe -cookie-file /path/cookies.txt -group-id 123456789 -out ./probe-out
//	fbfeedprobe -cookie-file cookies.txt -home -home-orderby CHRONOLOGICAL
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exhttp"

	"go.mau.fi/mautrix-meta/pkg/fbfeed"
	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/messagix/httpclient"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "fbfeedprobe: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		cookieFile  = flag.String("cookie-file", "", "file with FB cookies (name=value per line, or a Cookie header)")
		fromDB      = flag.String("from-db", "", "read cookies from a bridge SQLite DB (user_login) instead of -cookie-file")
		listGroups  = flag.Bool("list-groups", false, "list joined groups and exit (resolves ids for -group-id)")
		groupID     = flag.String("group-id", "", "numeric FB group id for P1 (skip P1 if empty)")
		home        = flag.Bool("home", false, "run P5 FB home probe")
		homeOrderby = flag.String("home-orderby", "TOP_STORIES", "orderby value for P5 (TOP_STORIES|CHRONOLOGICAL|FEEDS)")
		homeLoc     = flag.String("home-location", "NEWSFEED", "feedLocation for P5 (NEWSFEED|FEEDS|FRIENDS)")
		homeStyle   = flag.String("home-style", "DEFAULT", "feedStyle for P5")
		outDir      = flag.String("out", "", "directory for redacted raw payloads (default: ./fbfeed-probe-out)")
		groupDocID  = flag.String("group-doc-id", "", "override GroupsComet doc_id (default: docs.go value)")
		homeDocID   = flag.String("home-doc-id", "", "override CometNewsFeed doc_id (default: docs.go value)")
		commentsFor = flag.String("comments-for-feedback", "", "P2: feedback relay id to load comments for (implies group discovery)")
		commentsFB  = flag.String("comments-doc-id", "", "override CommentListComponentsRootQuery doc_id")
		commentsLoc = flag.String("comments-location", "GROUP_PERMALINK", "feedLocation for comments probe")
		repliesFor  = flag.String("replies-for-comment", "", "P2b: parent comment relay id to load replies for")
		repliesFB   = flag.String("replies-doc-id", "", "override Depth1CommentsListPaginationQuery doc_id")
		variants    = flag.Bool("variants", false, "try several group variable shapes until one is accepted")
		pages       = flag.Int("pages", 1, "how many pages to fetch when following end_cursor")
		doStories   = flag.Bool("stories", false, "run P6 stories tray probe")
		verbose     = flag.Bool("v", false, "verbose logging")
	)
	flag.Parse()

	var ck *cookies.Cookies
	if *fromDB != "" {
		var loginID string
		var err error
		ck, loginID, err = loadCookiesFromDB(*fromDB)
		if err != nil {
			return err
		}
		fmt.Printf("using session from %s (login %s)\n", *fromDB, loginID)
	} else if *cookieFile != "" {
		cookieValues, err := parseCookieFile(*cookieFile)
		if err != nil {
			return err
		}
		ck = &cookies.Cookies{Platform: types.Facebook}
		ck.UpdateValues(cookieValues)
	} else {
		return fmt.Errorf("need -from-db or -cookie-file (recon §4: no local session in this checkout)")
	}
	if missing := ck.GetMissingCookieNames(); len(missing) > 0 {
		return fmt.Errorf("missing required FB cookies: %v (need xs, c_user, datr)", missing)
	}
	if *outDir == "" {
		*outDir = "./fbfeed-probe-out"
	}
	if err := os.MkdirAll(*outDir, 0o750); err != nil {
		return err
	}

	logLevel := zerolog.WarnLevel
	if *verbose {
		logLevel = zerolog.DebugLevel
	}
	log := zerolog.New(zerolog.NewConsoleWriter()).Level(logLevel)
	ctx := log.WithContext(context.Background())

	cli := messagix.NewClient(ck, log, &messagix.Config{ClientSettings: exhttp.SensibleClientSettings})

	// ---- P0: session sanity ----
	fmt.Println("P0: LoadMessagesPage (populates fb_dtsg/lsd/__user configs) ...")
	if _, _, err := cli.LoadMessagesPage(ctx); err != nil {
		return fmt.Errorf("P0 FAILED (likely checkpointed/invalid session): %w", err)
	}
	if !cli.IsAuthenticated() {
		return fmt.Errorf("P0 FAILED: not authenticated after LoadMessagesPage")
	}
	fmt.Println("P0: session authenticated, configs populated")

	resp, body, err := cli.GetHTTP().MakeGraphQLRequest(ctx, "MAWCatQuery", map[string]any{})
	if err != nil {
		return fmt.Errorf("P0 FAILED benign query: %w", err)
	}
	fmt.Printf("P0: MAWCatQuery benign call ok (HTTP %d, %d bytes)\n", resp.StatusCode, len(body))
	saveRedacted(*outDir, "p0-mawcat.json", body)

	// ---- group discovery ----
	if *listGroups {
		fmt.Println("listing joined groups ...")
		if err := listJoinedGroups(ctx, cli, *outDir); err != nil {
			fmt.Fprintf(os.Stderr, "list-groups: %v\n", err)
		}
		return nil
	}

	// ---- P2 payload to resolve replies inline ----
	// Kept so the replies probe can reuse parent comment ids/tokens without a
	// second comments fetch.
	var lastComments []fbfeed.Comment
	if *groupID != "" {
		if *variants {
			for i := 0; i < 4; i++ {
				ov, drop := groupVariant(i)
				fmt.Printf("P1 variant %d: group=%s overrides=%v drop=%v\n", i, *groupID, ov, drop)
				_, err := probeGroupDrop(ctx, cli, *groupID, *groupDocID, *outDir, ov, drop)
				if err == nil && lastProbeOK {
					fmt.Printf("P1 variant %d ACCEPTED\n", i)
					break
				}
			}
		} else {
			fmt.Printf("P1: GroupsComet replay group=%s (CHRONOLOGICAL/DISCUSSION) ...\n", *groupID)
			var cursor any
			for page := 1; page <= *pages; page++ {
				if page > 1 {
					fmt.Printf("  -- page %d (cursor follow)\n", page)
				}
				ov := map[string]any{"cursor": cursor}
				pi, err := probeGroupWith(ctx, cli, *groupID, *groupDocID, *outDir, ov)
				if err != nil {
					fmt.Fprintf(os.Stderr, "P1: %v\n", err)
					break
				}
				if !pi.HasNextPage || pi.EndCursor == "" {
					fmt.Println("  no next page")
					break
				}
				cursor = pi.EndCursor
			}
			fmt.Println("P1: done")
		}
	} else {
		fmt.Println("P1: skipped (no -group-id given)")
	}

	// ---- P2: FB comments ----
	var commentsPayload []fbfeed.Comment
	if *commentsFor != "" {
		fmt.Printf("P2: CommentListComponentsRootQuery feedback=...%s ...\n", tail(*commentsFor, 24))
		cs, err := probeComments(ctx, cli, *commentsFor, *commentsLoc, *commentsFB, *outDir, *pages)
		commentsPayload = cs
		lastComments = cs
		if err != nil {
			fmt.Fprintf(os.Stderr, "P2: %v\n", err)
		} else {
			fmt.Println("P2: done")
		}
	} else {
		fmt.Println("P2: skipped (no -comments-for-feedback given)")
	}
	_ = commentsPayload

	// ---- P2b: FB replies ----
	if *repliesFor != "" {
		fmt.Printf("P2b: Depth1CommentsListPaginationQuery comment=...%s ...\n", tail(*repliesFor, 24))
		if err := probeReplies(ctx, cli, *repliesFor, *commentsLoc, *repliesFB, *outDir, *pages, lastComments); err != nil {
			fmt.Fprintf(os.Stderr, "P2b: %v\n", err)
		} else {
			fmt.Println("P2b: done")
		}
	} else {
		fmt.Println("P2b: skipped (no -replies-for-comment given)")
	}

	// ---- P5: FB home ----
	if *home {
		fmt.Printf("P5: CometNewsFeedPaginationQuery replay orderby=%s ...\n", *homeOrderby)
		if err := probeHomeWith(ctx, cli, *homeOrderby, *homeLoc, *homeStyle, *homeDocID, *outDir); err == nil {
			fmt.Println("P5: done")
		} else {
			fmt.Fprintf(os.Stderr, "P5: %v\n", err)
		}
	} else {
		fmt.Println("P5: skipped (no -home flag)")
	}
	// ---- P6: FB stories tray ----
	if *doStories {
		fmt.Println("P6: StoriesTrayRectangularRootQuery replay ...")
		if err := probeStoriesTray(ctx, cli, *outDir); err != nil {
			fmt.Fprintf(os.Stderr, "P6: %v\n", err)
		} else {
			fmt.Println("P6: done")
		}
	} else {
		fmt.Println("P6: skipped (no -stories flag)")
	}

	fmt.Printf("raw redacted payloads in %s\n", *outDir)
	return nil
}

func probeGroup(ctx context.Context, cli *messagix.Client, groupID, docIDOverride, outDir string) (fbfeed.PageInfo, error) {
	return probeGroupWith(ctx, cli, groupID, docIDOverride, outDir, nil)
}

// lastProbeOK records whether the most recent group probe returned a feed.
var lastProbeOK bool

// groupVariant returns variable overrides (and keys to drop) to find the
// shape Facebook accepts for a given group. Index 0 = the documented shape.
func groupVariant(n int) (map[string]any, []string) {
	ov := map[string]any{}
	var drop []string
	switch n {
	case 0:
		ov["youthIntegrityHostID"] = nil
	case 1:
		ov["youthIntegrityHostID"] = nil
		drop = []string{"stream_initial_count"}
	case 2:
		ov["youthIntegrityHostID"] = nil
		ov["sortingSetting"] = "TOP_POSTS"
	case 3:
		ov["youthIntegrityHostID"] = nil
		ov["count"] = 1
		drop = []string{"scale"}
	}
	return ov, drop
}

func probeGroupWith(ctx context.Context, cli *messagix.Client, groupID, docIDOverride, outDir string, variant map[string]any) (fbfeed.PageInfo, error) {
	return probeGroupDrop(ctx, cli, groupID, docIDOverride, outDir, variant, nil)
}

func probeGroupDrop(ctx context.Context, cli *messagix.Client, groupID, docIDOverride, outDir string, variant map[string]any, variantDrop []string) (fbfeed.PageInfo, error) {
	docName := "GroupsCometFeedRegularStoriesPaginationQuery"
	doc, ok := graphql.GraphQLDocs[docName]
	if !ok {
		return fbfeed.PageInfo{}, fmt.Errorf("doc %s not registered", docName)
	}
	if docIDOverride != "" {
		doc.DocID = docIDOverride
	}
	vars := map[string]any{
		"id": groupID, "count": 3, "cursor": nil,
		"feedLocation": "GROUP", "feedType": "DISCUSSION",
		"feedbackSource": 0, "sortingSetting": "CHRONOLOGICAL",
		"scale": 1, "stream_initial_count": 1, "useDefaultActor": false,
		"privacySelectorRenderLocation": "COMET_STREAM",
		"referringStoryRenderLocation":  nil,
		"filterTopicId":                 nil,
		"focusCommentID":                nil,
		"renderLocation":                "group",
		"youthIntegrityHostID":          nil,
		"__relay_internal__pv__GHLShouldChangeAdIdFieldNamerelayprovider":                           true,
		"__relay_internal__pv__GHLShouldChangeSponsoredDataFieldNamerelayprovider":                  true,
		"__relay_internal__pv__CometFeedStory_enable_reactor_facepilerelayprovider":                 false,
		"__relay_internal__pv__CometFeedStory_enable_social_bubblesrelayprovider":                   false,
		"__relay_internal__pv__CometFeedStory_enable_post_permalink_white_space_clickrelayprovider": false,
		"__relay_internal__pv__CometUFICommentActionLinksRewriteEnabledrelayprovider":               true,
		"__relay_internal__pv__CometUFICommentAvatarStickerAnimatedImagerelayprovider":              false,
		"__relay_internal__pv__IsWorkUserrelayprovider":                                             false,
		"__relay_internal__pv__TestPilotShouldIncludeDemoAdUseCaserelayprovider":                    false,
		"__relay_internal__pv__FBReels_deprecate_short_form_video_context_gkrelayprovider":          true,
		"__relay_internal__pv__CometUFI_dedicated_comment_routable_dialog_gkrelayprovider":          true,
		"__relay_internal__pv__FBReels_enable_view_dubbed_audio_type_gkrelayprovider":               true,
		"__relay_internal__pv__CometFeedShareMedia_shouldPrefetchShareImagerelayprovider":           true,
		"__relay_internal__pv__CometImmersivePhotoCanUserDisable3DMotionrelayprovider":              false,
		"__relay_internal__pv__WorkCometIsEmployeeGKProviderrelayprovider":                          false,
		"__relay_internal__pv__IsMergQAPollsrelayprovider":                                          false,
		"__relay_internal__pv__FBReelsMediaFooter_comet_enable_reels_ads_gkrelayprovider":           true,
		"__relay_internal__pv__CometUFIReactionsEnableShortNamerelayprovider":                       false,
		"__relay_internal__pv__CometUFICommentAutoTranslationTyperelayprovider":                     "AUTO_TRANSLATE",
		"__relay_internal__pv__CometUFIShareActionMigrationrelayprovider":                           true,
		"__relay_internal__pv__CometUFISingleLineUFIrelayprovider":                                  true,
		"__relay_internal__pv__relay_provider_comet_ufi_ssr_seo_deferrelayprovider":                 true,
		"__relay_internal__pv__FBReelsIFUTileContent_reelsIFUPlayOnHoverrelayprovider":              true,
		"__relay_internal__pv__GroupsCometGYSJFeedItemHeightrelayprovider":                          206,
		"__relay_internal__pv__StoriesShouldEnablePhotosensitiveContentWarningrelayprovider":        false,
		"__relay_internal__pv__ShouldEnableBakedInTextStoriesrelayprovider":                         false,
		"__relay_internal__pv__StoriesShouldIncludeFbNotesrelayprovider":                            false,
	}
	for k, v := range variant {
		vars[k] = v
	}
	// Rebuild without keys the caller wants dropped.
	for _, k := range variantDrop {
		delete(vars, k)
	}
	resp, body, err := cli.GetHTTP().MakeGraphQLRequestWithDoc(ctx, docName, doc, vars)
	if err != nil {
		return fbfeed.PageInfo{}, fmt.Errorf("request failed (checkpoint/429/stale doc_id?): %w", err)
	}
	fmt.Printf("  HTTP %d, %d bytes, %d chunks\n", resp.StatusCode, len(body), len(fbfeed.SplitLines(body)))
	saveRedacted(outDir, "p1-group-raw.json", body)
	merged, err := fbfeed.MergeStreamLines(body)
	if err != nil {
		return fbfeed.PageInfo{}, fmt.Errorf("merge: %w", err)
	}
	all, pi, err := fbfeed.ParseGroupFeedIncludingAds(merged)
	if err != nil {
		fmt.Printf("  PARSE ERROR: %v\n", err)
		lastProbeOK = false
		return fbfeed.PageInfo{}, nil
	}
	posts := make([]fbfeed.Post, 0, len(all))
	ads := 0
	for _, p := range all {
		if p.Deliverable() {
			posts = append(posts, p)
		} else {
			ads++
		}
	}
	fmt.Printf("  ads filtered: %d\n", ads)
	lastProbeOK = true
	fmt.Printf("  posts=%d end_cursor=%q has_next=%v monotonic=%v\n", len(posts), pi.EndCursor, pi.HasNextPage, fbfeed.IsMonotonicChronological(posts))
	for _, p := range posts {
		fmt.Printf("  - post %s %s by %s (%s) feedback=%s comments=%d sponsored=%v\n",
			p.PostID, p.CreationTime.Format(time.RFC3339), p.AuthorID, p.AuthorName, p.FeedbackID, p.CommentCount, p.Sponsored)
		fmt.Printf("    text: %s\n", truncate(p.Text, 160))
	}
	return pi, nil
}

func probeHome(ctx context.Context, cli *messagix.Client, orderby, docIDOverride, outDir string) error {
	return probeHomeWith(ctx, cli, orderby, "NEWSFEED", "DEFAULT", docIDOverride, outDir)
}

func probeHomeWith(ctx context.Context, cli *messagix.Client, orderby, loc, style, docIDOverride, outDir string) error {
	docName := "CometNewsFeedPaginationQuery"
	doc, ok := graphql.GraphQLDocs[docName]
	if !ok {
		return fmt.Errorf("doc %s not registered", docName)
	}
	if docIDOverride != "" {
		doc.DocID = docIDOverride
	}
	vars := map[string]any{
		"count": 5, "cursor": nil, "feedLocation": loc,
		"feedStyle": style, "feedbackSource": 1,
		"orderby": []string{orderby}, "scale": 1,
		"privacySelectorRenderLocation": "COMET_STREAM",
		"renderLocation":                "homepage_stream", "refreshMode": "AUTO",
		"useDefaultActor": false, "connectionClass": "EXCELLENT",
		"RELAY_INCREMENTAL_DELIVERY":    true,
		"clientSession":                 nil,
		"experimentalValues":            nil,
		"focusCommentID":                nil,
		"referringStoryRenderLocation":  nil,
		"recentVPVs":                    []any{},
		"shouldChangeBRSLabelFieldName": false,
		"shouldObfuscateCategoryField":  true,
		"shouldUseBRSLabelFieldNameV1":  false,
		"shouldUseBRSLabelFieldNameV2":  false,
		"__relay_internal__pv__GHLShouldChangeSponsoredAuctionDistanceFieldNamerelayprovider":       true,
		"__relay_internal__pv__GHLShouldUseSponsoredAuctionLabelFieldNameV1relayprovider":           true,
		"__relay_internal__pv__GHLShouldUseSponsoredAuctionLabelFieldNameV2relayprovider":           false,
		"__relay_internal__pv__GHLShouldChangeSponsoredDataFieldNamerelayprovider":                  true,
		"__relay_internal__pv__GHLShouldChangeAdIdFieldNamerelayprovider":                           true,
		"__relay_internal__pv__CometAdsSlotFillLoggingEnabledrelayprovider":                         true,
		"__relay_internal__pv__CometFeedStory_enable_reactor_facepilerelayprovider":                 false,
		"__relay_internal__pv__CometFeedStory_enable_social_bubblesrelayprovider":                   false,
		"__relay_internal__pv__CometFeedStory_enable_post_permalink_white_space_clickrelayprovider": false,
		"__relay_internal__pv__CometUFICommentActionLinksRewriteEnabledrelayprovider":               true,
		"__relay_internal__pv__CometUFICommentAvatarStickerAnimatedImagerelayprovider":              false,
		"__relay_internal__pv__IsWorkUserrelayprovider":                                             false,
		"__relay_internal__pv__TestPilotShouldIncludeDemoAdUseCaserelayprovider":                    false,
		"__relay_internal__pv__FBReels_deprecate_short_form_video_context_gkrelayprovider":          true,
		"__relay_internal__pv__CometUFI_dedicated_comment_routable_dialog_gkrelayprovider":          true,
		"__relay_internal__pv__FBReels_enable_view_dubbed_audio_type_gkrelayprovider":               true,
		"__relay_internal__pv__CometFeedShareMedia_shouldPrefetchShareImagerelayprovider":           true,
		"__relay_internal__pv__CometImmersivePhotoCanUserDisable3DMotionrelayprovider":              false,
		"__relay_internal__pv__WorkCometIsEmployeeGKProviderrelayprovider":                          false,
		"__relay_internal__pv__IsMergQAPollsrelayprovider":                                          false,
		"__relay_internal__pv__FBReelsMediaFooter_comet_enable_reels_ads_gkrelayprovider":           true,
		"__relay_internal__pv__CometUFIReactionsEnableShortNamerelayprovider":                       false,
		"__relay_internal__pv__CometUFICommentAutoTranslationTyperelayprovider":                     "AUTO_TRANSLATE",
		"__relay_internal__pv__CometUFIShareActionMigrationrelayprovider":                           true,
		"__relay_internal__pv__CometUFISingleLineUFIrelayprovider":                                  true,
		"__relay_internal__pv__relay_provider_comet_ufi_ssr_seo_deferrelayprovider":                 true,
		"__relay_internal__pv__FBReelsIFUTileContent_reelsIFUPlayOnHoverrelayprovider":              true,
		"__relay_internal__pv__GroupsCometGYSJFeedItemHeightrelayprovider":                          206,
		"__relay_internal__pv__StoriesShouldEnablePhotosensitiveContentWarningrelayprovider":        false,
		"__relay_internal__pv__ShouldEnableBakedInTextStoriesrelayprovider":                         false,
		"__relay_internal__pv__StoriesShouldIncludeFbNotesrelayprovider":                            true,
	}
	resp, body, err := cli.GetHTTP().MakeGraphQLRequestWithDoc(ctx, docName, doc, vars)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	fmt.Printf("  HTTP %d, %d bytes, %d chunks\n", resp.StatusCode, len(body), len(fbfeed.SplitLines(body)))
	saveRedacted(outDir, "p5-home-raw.json", body)
	merged, err := fbfeed.MergeStreamLines(body)
	if err != nil {
		return fmt.Errorf("merge: %w", err)
	}
	allH, pi, err := fbfeed.ParseGroupFeedIncludingAds(merged)
	if err != nil {
		return fmt.Errorf("parse: %w", err)
	}
	posts := make([]fbfeed.Post, 0, len(allH))
	adsH := 0
	for _, p := range allH {
		if p.Deliverable() {
			posts = append(posts, p)
		} else {
			adsH++
		}
	}
	fmt.Printf("  ads filtered: %d\n", adsH)
	mono := fbfeed.IsMonotonicChronological(posts)
	fmt.Printf("  posts=%d end_cursor=%q has_next=%v monotonic=%v (orderby=%s)\n", len(posts), pi.EndCursor, pi.HasNextPage, mono, orderby)
	for _, p := range posts {
		fmt.Printf("  - post %s %s by %s sponsored=%v\n", p.PostID, p.CreationTime.Format(time.RFC3339), p.AuthorName, p.Sponsored)
	}
	if orderby == "TOP_STORIES" && mono {
		fmt.Println("  NOTE: TOP_STORIES returned monotonic timestamps on page 1 — not proof of chronological (ranking can still order within window). Try -home-orderby CHRONOLOGICAL / FEEDS and -home with ?sk=h_chr capture.")
	}
	return nil
}

func parseCookieFile(path string) (map[cookies.MetaCookieName]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[cookies.MetaCookieName]string{}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Accept "name=value" lines and a single Cookie header.
		for _, part := range strings.Split(line, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			name, val, ok := strings.Cut(part, "=")
			if !ok {
				continue
			}
			out[cookies.MetaCookieName(strings.TrimSpace(name))] = strings.TrimSpace(val)
		}
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// probeComments runs P2: load top-level comments for one post feedback id with
// CommentListComponentsRootQuery, following -pages if the list has more.
func probeComments(ctx context.Context, cli *messagix.Client, feedbackID, loc, docIDOverride, outDir string, pages int) ([]fbfeed.Comment, error) {
	docName := "CommentListComponentsRootQuery"
	doc, ok := graphql.GraphQLDocs[docName]
	if !ok {
		return nil, fmt.Errorf("doc %s not registered", docName)
	}
	if docIDOverride != "" {
		doc.DocID = docIDOverride
	}
	var cursor any
	var all []fbfeed.Comment
	for page := 1; page <= pages; page++ {
		vars := map[string]any{
			"id":                   feedbackID,
			"commentsAfterCount":   -1,
			"commentsAfterCursor":  cursor,
			"commentsBeforeCount":  nil,
			"commentsBeforeCursor": nil,
			"commentsIntentToken":  "REVERSE_CHRONOLOGICAL_UNFILTERED_INTENT_V1",
			"feedLocation":         loc,
			"feedbackSource":       2,
			"focusCommentID":       nil,
			"scale":                1,
			"targetDialect":        "comments",
			"useDefaultActor":      false,
			"__relay_internal__pv__CometUFICommentAutoTranslationTyperelayprovider":        "AUTO_TRANSLATE",
			"__relay_internal__pv__CometUFICommentAvatarStickerAnimatedImagerelayprovider": false,
			"__relay_internal__pv__CometUFICommentActionLinksRewriteEnabledrelayprovider":  true,
			"__relay_internal__pv__IsWorkUserrelayprovider":                                false,
		}
		resp, body, err := cli.GetHTTP().MakeGraphQLRequestWithDoc(ctx, docName, doc, vars)
		if err != nil {
			return all, fmt.Errorf("request failed (checkpoint/429/stale doc_id?): %w", err)
		}
		fmt.Printf("  HTTP %d, %d bytes, %d chunks\n", resp.StatusCode, len(body), len(fbfeed.SplitLines(body)))
		saveRedacted(outDir, fmt.Sprintf("p2-comments-page%d-raw.json", page), body)
		merged, err := mergeIfStreamed(body)
		if err != nil {
			return all, fmt.Errorf("merge: %w", err)
		}
		comments, pi, err := fbfeed.ParseComments(merged)
		if err != nil {
			fmt.Printf("  PARSE ERROR: %v\n", err)
			return all, nil
		}
		all = append(all, comments...)
		top, replies := 0, 0
		for _, c := range comments {
			if c.ParentID == "" {
				top++
			} else {
				replies++
			}
		}
		fmt.Printf("  page %d: comments=%d top=%d replies=%d has_next=%v end_cursor_set=%v\n", page, len(comments), top, replies, pi.HasNextPage, pi.EndCursor != "")
		for _, c := range comments {
			fmt.Printf("  - [%s] %s by %s (%s) post=%s replies=%d\n", c.ParentID, c.CreatedAt.Format(time.RFC3339), c.AuthorID, c.AuthorName, c.PostID, c.ReplyCount)
			fmt.Printf("    text: %s\n", truncate(c.Text, 160))
		}
		if !pi.HasNextPage || pi.EndCursor == "" {
			fmt.Println("  no next page")
			break
		}
		cursor = pi.EndCursor
	}
	return all, nil
}

// probeReplies runs P2b: load replies for one parent comment with
// Depth1CommentsListPaginationQuery. The parent's feedback id and expansion
// token come from the comments payload (lastComments); pages follow the
// replies_connection end_cursor as the next expansionToken.
func probeReplies(ctx context.Context, cli *messagix.Client, commentID, loc, docIDOverride, outDir string, pages int, lastComments []fbfeed.Comment) error {
	docName := "Depth1CommentsListPaginationQuery"
	doc, ok := graphql.GraphQLDocs[docName]
	if !ok {
		return fmt.Errorf("doc %s not registered", docName)
	}
	if docIDOverride != "" {
		doc.DocID = docIDOverride
	}
	var parent *fbfeed.Comment
	for i := range lastComments {
		if lastComments[i].ID == commentID {
			parent = &lastComments[i]
			break
		}
	}
	if parent == nil {
		return fmt.Errorf("comment %s not found in comments payload (fetch comments for the same post first)", tail(commentID, 16))
	}
	feedbackID := parent.FeedbackID
	if feedbackID == "" {
		feedbackID = commentID
	}
	fmt.Printf("  parent: %s replies_fields=%d expansion_token_set=%v feedback_id_set=%v\n", parent.AuthorName, parent.ReplyCount, parent.ExpansionToken != "", parent.FeedbackID != "")
	var token any = parent.ExpansionToken
	for page := 1; page <= pages; page++ {
		vars := map[string]any{
			"clientKey":       nil,
			"expansionToken":  token,
			"feedLocation":    loc,
			"focusCommentID":  nil,
			"scale":           2,
			"useDefaultActor": false,
			"id":              feedbackID,
			"__relay_internal__pv__CometUFICommentAutoTranslationTyperelayprovider":        "AUTO_TRANSLATE",
			"__relay_internal__pv__CometUFICommentAvatarStickerAnimatedImagerelayprovider": false,
			"__relay_internal__pv__CometUFICommentActionLinksRewriteEnabledrelayprovider":  true,
			"__relay_internal__pv__IsWorkUserrelayprovider":                                false,
		}
		resp, body, err := cli.GetHTTP().MakeGraphQLRequestWithDoc(ctx, docName, doc, vars)
		if err != nil {
			return fmt.Errorf("request failed (checkpoint/429/stale doc_id?): %w", err)
		}
		fmt.Printf("  HTTP %d, %d bytes, %d chunks\n", resp.StatusCode, len(body), len(fbfeed.SplitLines(body)))
		saveRedacted(outDir, fmt.Sprintf("p2b-replies-page%d-raw.json", page), body)
		merged, err := mergeIfStreamed(body)
		if err != nil {
			return fmt.Errorf("merge: %w", err)
		}
		replies, pi, err := fbfeed.ParseReplies(merged)
		if err != nil {
			fmt.Printf("  PARSE ERROR: %v\n", err)
			return nil
		}
		fmt.Printf("  page %d: replies=%d has_next=%v end_cursor_set=%v\n", page, len(replies), pi.HasNextPage, pi.EndCursor != "")
		for _, r := range replies {
			fmt.Printf("  - %s by %s (%s) parent=%s\n", r.CreatedAt.Format(time.RFC3339), r.AuthorID, r.AuthorName, tail(r.ParentID, 16))
			fmt.Printf("    text: %s\n", truncate(r.Text, 160))
		}
		if !pi.HasNextPage || pi.EndCursor == "" {
			fmt.Println("  no next page")
			break
		}
		token = pi.EndCursor
	}
	return nil
}

// mergeIfStreamed merges a streamed Comet body; single-object bodies pass through.
func mergeIfStreamed(body []byte) ([]byte, error) {
	if len(fbfeed.SplitLines(body)) <= 1 {
		return body, nil
	}
	return fbfeed.MergeStreamLines(body)
}

// saveRedacted writes a raw payload with obvious secret fields stripped.
// Cookies/authorization never appear in GraphQL bodies, but be defensive.
func saveRedacted(dir, name string, body []byte) {
	var v any
	if err := json.Unmarshal(body, &v); err == nil {
		redact(v)
		if b, err := json.Marshal(v); err == nil {
			body = b
		}
	}
	path := filepath.Join(dir, name)
	_ = os.WriteFile(path, body, 0o640)
}

func redact(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			lk := strings.ToLower(k)
			if strings.Contains(lk, "cookie") || strings.Contains(lk, "authorization") || strings.Contains(lk, "dtsg") || strings.Contains(lk, "lsd") {
				t[k] = "(redacted)"
				continue
			}
			redact(val)
		}
	case []any:
		for _, e := range t {
			redact(e)
		}
	}
}

var _ = httpclient.ErrCheckpointRequired

func probeStoriesTray(ctx context.Context, cli *messagix.Client, outDir string) error {
	doc, ok := graphql.GraphQLDocs["StoriesTrayRectangularRootQuery"]
	if !ok {
		return fmt.Errorf("StoriesTrayRectangularRootQuery doc not registered")
	}
	vars := map[string]any{
		"blur":              10,
		"bucketsToFetch":    6,
		"isFbNotesIncluded": false,
		"scale":             1,
		"__relay_internal__pv__StoriesTrayTileCoverImageWidthrelayprovider":                  110,
		"__relay_internal__pv__StoriesTrayTileCoverImageHeightrelayprovider":                 160,
		"__relay_internal__pv__StoriesShouldIncludeFbNotesrelayprovider":                     false,
		"__relay_internal__pv__StoriesTrayTileShouldSkipPrefetchImageURIrelayprovider":       false,
		"__relay_internal__pv__StoriesTrayProfessionalInset3DEnabledrelayprovider":           true,
		"__relay_internal__pv__StoriesShouldEnableVideoAutoplayrelayprovider":                true,
		"__relay_internal__pv__StoriesShouldEnablePhotosensitiveContentWarningrelayprovider": false,
	}
	resp, body, err := cli.GetHTTP().MakeGraphQLRequestWithDoc(ctx, doc.FriendlyName, doc, vars)
	if err != nil {
		return fmt.Errorf("tray fetch: %w", err)
	}
	saveRedacted(outDir, "p6-stories-tray-raw.json", body)
	buckets, err := fbfeed.ParseStoriesTrayBuckets(body)
	if err != nil {
		return fmt.Errorf("parse tray buckets (HTTP %d, %d bytes): %w", resp.StatusCode, len(body), err)
	}
	fmt.Printf("P6: tray buckets=%d (HTTP %d, %d bytes)\n", len(buckets), resp.StatusCode, len(body))
	fetcher := &fbfeed.Fetcher{Transport: httpTransportAdapter{cli: cli}}
	posts := make([]fbfeed.Post, 0)
	seen := map[string]bool{}
	for i, bucket := range buckets {
		if i >= 3 {
			break
		}
		bucketPosts, err := fetcher.FetchStoryBucket(ctx, bucket)
		if lastRaw != nil {
			saveRedacted(outDir, fmt.Sprintf("p6-story-bucket-%s-raw.json", bucket.BucketID), lastRaw)
			lastRaw = nil
		}
		if err != nil {
			fmt.Printf("  bucket %s (%s): %v\n", bucket.BucketID, bucket.Name, err)
			continue
		}
		for _, post := range bucketPosts {
			if !seen[post.PostID] {
				seen[post.PostID] = true
				posts = append(posts, post)
			}
		}
		fmt.Printf("  bucket %s (%s): posts=%d\n", bucket.BucketID, bucket.Name, len(bucketPosts))
	}
	deliverable := 0
	for _, post := range posts {
		if post.Deliverable() {
			deliverable++
		}
	}
	fmt.Printf("P6: posts=%d deliverable=%d\n", len(posts), deliverable)
	for _, post := range posts[:min(5, len(posts))] {
		fmt.Printf("  %s media=%d text=%q link=%s\n", post.AuthorName, len(post.MediaItems), tail(post.Text, 60), post.Permalink)
	}
	return nil
}

type httpTransportAdapter struct{ cli *messagix.Client }

var lastRaw []byte

func (a httpTransportAdapter) FetchGraphQL(ctx context.Context, doc graphql.GraphQLDoc, name string, variables map[string]any) ([]byte, error) {
	_, body, err := a.cli.GetHTTP().MakeGraphQLRequestWithDoc(ctx, name, doc, variables)
	lastRaw = body
	return body, err
}
