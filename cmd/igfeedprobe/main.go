package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"

	"go.mau.fi/mautrix-meta/pkg/igfeed"
	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/messagix/cookies"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

// Command igfeedprobe runs the Phase 0 Instagram probes (design spec §Phase 0.3/0.4):
//
//	PIG0  session sanity: native session present in the bridge DB.
//	PIG1  home timeline: feed/timeline/ replay; report ordering (ranked vs
//	      chronological), ad/suggested units dropped, cursor pagination.
//	PIG2  media comments: media/<id>/comments/ for a post with comments;
//	      child_comments for a comment with replies.
//
// Read-only: single requests, no retries on 429/checkpoint. Raw responses are
// saved redacted under -out for fixtures.
//
// Usage:
//
//	igfeedprobe -from-db /data/sh-instagram.db -timeline -pages 2 -out ./probe-out
//	igfeedprobe -from-db /data/sh-instagram.db -comments-for 12345_67890
func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "igfeedprobe: %v\n", err)
		os.Exit(1)
	}
}

// loginMetadata is the subset of user_login.metadata we need.
type loginMetadata struct {
	Platform string `json:"platform"`
	// Cookies are decoded with cookies.Cookies' own unmarshaller: the
	// stored shape wraps the value map (plus the login user agent), and
	// a plain map cannot read it.
	Cookies                cookies.Cookies               `json:"cookies"`
	InstagramNativeSession *types.InstagramNativeSession `json:"instagram_native_session"`
	MobileLoginDevice      *types.InstagramLoginDevice   `json:"mobile_login_device"`
}

// loadIGSessionFromDB reads the first Instagram login (native session +
// cookies) from a bridge SQLite DB (mautrix user_login table). Read-only.
func loadIGSessionFromDB(dbPath string, loginIDFilter string) (*types.InstagramNativeSession, *cookies.Cookies, string, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return nil, nil, "", fmt.Errorf("db not readable: %w", err)
	}
	db, err := sql.Open("sqlite3", "file:"+dbPath+"?mode=ro&_txlock=immediate")
	if err != nil {
		return nil, nil, "", err
	}
	defer db.Close()

	rows, err := db.Query(`SELECT id, metadata FROM user_login`)
	if err != nil {
		return nil, nil, "", fmt.Errorf("query user_login: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id, meta string
		if err := rows.Scan(&id, &meta); err != nil {
			return nil, nil, "", err
		}
		if loginIDFilter != "" && id != loginIDFilter {
			continue
		}
		var m loginMetadata
		if err := json.Unmarshal([]byte(meta), &m); err != nil {
			continue
		}
		if !strings.EqualFold(m.Platform, "instagram") {
			continue
		}
		if m.InstagramNativeSession == nil || m.InstagramNativeSession.Authorization == "" {
			continue
		}
		ck := &cookies.Cookies{Platform: types.Instagram}
		ck.UpdateValues(m.Cookies.GetAll())
		ck.SetUserAgent(m.Cookies.GetUserAgent())
		return m.InstagramNativeSession, ck, id, nil
	}
	if loginIDFilter != "" {
		return nil, nil, "", fmt.Errorf("no instagram login %s with a native session in %s", loginIDFilter, dbPath)
	}
	return nil, nil, "", fmt.Errorf("no instagram login with a native session found in %s (log in via sh-instagram first)", dbPath)
}

func run() error {
	var (
		fromDB        = flag.String("from-db", "", "bridge SQLite DB with an IG login (user_login)")
		loginID       = flag.String("login-id", "", "only consider this user_login id")
		doTimeline    = flag.Bool("timeline", false, "run PIG1 home timeline probe")
		doStories     = flag.Bool("stories", false, "run PIG3 stories tray + reels_media probe")
		pages         = flag.Int("pages", 1, "timeline/comment pages to fetch")
		commentsFor   = flag.String("comments-for", "", "PIG2: media id (pk_owner) to load comments for")
		repliesFor    = flag.String("replies-for-comment", "", "PIG2: top-level comment pk to load child comments for")
		reason        = flag.String("reason", "", "timeline reason override (cold_start_fetch|pull_to_refresh|pagination)")
		pullRefresh   = flag.Bool("pull-to-refresh", false, "send is_pull_to_refresh=1 on the first timeline page")
		paginationSrc = flag.String("pagination-source", "", "pagination_source header (e.g. following) for the timeline variant")
		variantFlag   = flag.String("variant", "", "variant form field (e.g. following) for the timeline probe")
		outDir        = flag.String("out", "", "directory for redacted raw payloads (default: ./igfeed-probe-out)")
		verbose       = flag.Bool("v", false, "verbose logging")
	)
	flag.Parse()

	if *fromDB == "" {
		return fmt.Errorf("need -from-db (path to the sh-instagram SQLite DB)")
	}
	session, ck, loginIDVal, err := loadIGSessionFromDB(*fromDB, *loginID)
	if err != nil {
		return err
	}
	fmt.Printf("using IG session from %s (login %s, user %s)\n", *fromDB, loginIDVal, session.Username)

	if *outDir == "" {
		*outDir = "./igfeed-probe-out"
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

	cli := instameow.NewClient(instameow.ClientParams{
		Cookies:       ck,
		Log:           log,
		NativeSession: session,
		OwnFBID:       parseInt64(session.UserID),
	})
	if !cli.HasNativeSession() {
		return fmt.Errorf("PIG0 FAILED: no native IG session after loading (HasNativeSession=false)")
	}
	fmt.Printf("PIG0: native session ok (user_id=%s, device=%s)\n", session.UserID, session.Device.DeviceID[:min(8, len(session.Device.DeviceID))])

	// ---- PIG1: home timeline ----
	if *doTimeline {
		fmt.Printf("PIG1: feed/timeline/ replay (reason=%q pull=%v) ...\n", *reason, *pullRefresh)
		if err := probeTimeline(ctx, cli, *pages, *reason, *pullRefresh, *paginationSrc, *variantFlag, *outDir); err != nil {
			fmt.Fprintf(os.Stderr, "PIG1: %v\n", err)
		} else {
			fmt.Println("PIG1: done")
		}
	} else {
		fmt.Println("PIG1: skipped (no -timeline flag)")
	}

	// ---- PIG2: media comments ----
	if *commentsFor != "" {
		fmt.Printf("PIG2: media/%s/comments/ ...\n", *commentsFor)
		if err := probeComments(ctx, cli, *commentsFor, *outDir, *pages); err != nil {
			fmt.Fprintf(os.Stderr, "PIG2: %v\n", err)
		} else {
			fmt.Println("PIG2: done")
		}
	} else {
		fmt.Println("PIG2: skipped (no -comments-for given)")
	}

	// ---- PIG2b: child comments ----
	if *repliesFor != "" {
		if *commentsFor == "" {
			return fmt.Errorf("PIG2b needs -comments-for to identify the media")
		}
		fmt.Printf("PIG2b: child comments of %s on media %s ...\n", *repliesFor, *commentsFor)
		if err := probeChildComments(ctx, cli, *commentsFor, *repliesFor, *outDir, *pages); err != nil {
			fmt.Fprintf(os.Stderr, "PIG2b: %v\n", err)
		} else {
			fmt.Println("PIG2b: done")
		}
	} else {
		fmt.Println("PIG2b: skipped (no -replies-for-comment given)")
	}

	if *doStories {
		fmt.Println("PIG3: stories tray + reels_media ...")
		if err := probeStories(ctx, cli, *outDir); err != nil {
			fmt.Fprintf(os.Stderr, "PIG3: %v\n", err)
		} else {
			fmt.Println("PIG3: done")
		}
	} else {
		fmt.Println("PIG3: skipped (no -stories flag)")
	}

	fmt.Printf("raw redacted payloads in %s\n", *outDir)
	return nil
}

func probeStories(ctx context.Context, cli *instameow.Client, outDir string) error {
	trayRaw, err := cli.FetchReelsTrayRaw(ctx)
	if err != nil {
		return fmt.Errorf("tray fetch: %w", err)
	}
	saveRedacted(outDir, "pig3-reels-tray-raw.json", trayRaw)
	reelIDs := instameow.ReelIDsFromTrayRaw(trayRaw)
	fmt.Printf("PIG3: tray reels=%d first=%v\n", len(reelIDs), firstN(reelIDs, 3))
	if len(reelIDs) == 0 {
		return nil
	}
	if len(reelIDs) > 6 {
		reelIDs = reelIDs[:6]
	}
	mediaRaw, err := cli.FetchReelsMediaRaw(ctx, reelIDs)
	if err != nil {
		return fmt.Errorf("reels media fetch: %w", err)
	}
	saveRedacted(outDir, "pig3-reels-media-raw.json", mediaRaw)
	posts, err := igfeed.ParseReelsMedia(mediaRaw, reelIDs)
	if err != nil {
		return fmt.Errorf("parse reels media: %w", err)
	}
	deliverable := 0
	for _, post := range posts {
		if post.Deliverable() {
			deliverable++
		}
	}
	fmt.Printf("PIG3: parsed=%d deliverable=%d raw_items=%d\n", len(posts), deliverable, instameow.ReelItemRawCount(mediaRaw))
	for _, post := range posts[:min(5, len(posts))] {
		fmt.Printf("  @%s media=%d type=%d urls=%d taken=%s code=%s\n", post.AuthorName, post.MediaType, len(post.MediaURLs), post.ID, post.CreatedAt.Format("15:04:05"), post.Code)
	}
	return nil
}

func probeTimeline(ctx context.Context, cli *instameow.Client, pages int, reason string, pull bool, paginationSource, variant, outDir string) error {
	var cursor string
	for page := 1; page <= pages; page++ {
		opts := instameow.TimelineOptions{MaxID: cursor, Reason: reason, PullToRefresh: pull && page == 1, PaginationSource: paginationSource, Variant: variant}
		raw, err := cli.FetchTimelineRaw(ctx, opts)
		if err != nil {
			return fmt.Errorf("request failed (checkpoint/429/stale session?): %w", err)
		}
		fmt.Printf("  page %d: %d bytes\n", page, len(raw))
		saveRedacted(outDir, fmt.Sprintf("pig1-timeline-%s%s-page%d-raw.json", variantTag(paginationSource), variantSuffix(variant), page), raw)
		all, next, more, err := igfeed.ParseTimelineIncludingAds(raw)
		if err != nil {
			fmt.Printf("  PARSE ERROR: %v\n", err)
			return nil
		}
		posts := make([]igfeed.Post, 0, len(all))
		ads := 0
		for _, p := range all {
			if p.Deliverable() {
				posts = append(posts, p)
			} else {
				ads++
			}
		}
		fmt.Printf("  page %d: posts=%d ads_filtered=%d (ad/suggested/explore dropped) more=%v next_set=%v monotonic=%v\n", page, len(posts), ads, more, next != "", igfeed.IsMonotonicChronological(posts))
		for _, p := range posts {
			fmt.Printf("  - %s %s by @%s comments=%d likes=%d media=%d\n", p.CreatedAt.Format(time.RFC3339), p.Permalink, p.AuthorName, p.CommentCount, p.LikeCount, len(p.MediaURLs))
			fmt.Printf("    caption: %s\n", truncate(p.Caption, 140))
		}
		if next == "" || !more {
			fmt.Println("  no next page")
			break
		}
		cursor = next
	}
	return nil
}

func probeComments(ctx context.Context, cli *instameow.Client, mediaID, outDir string, pages int) error {
	var maxID, minID string
	for page := 1; page <= pages; page++ {
		raw, err := cli.FetchMediaCommentsRaw(ctx, mediaID, maxID, minID)
		if err != nil {
			return fmt.Errorf("request failed (checkpoint/429/stale session?): %w", err)
		}
		fmt.Printf("  page %d: %d bytes\n", page, len(raw))
		saveRedacted(outDir, fmt.Sprintf("pig2-comments-page%d-raw.json", page), raw)
		cp, err := igfeed.ParseComments(raw)
		if err != nil {
			fmt.Printf("  PARSE ERROR: %v\n", err)
			return nil
		}
		fmt.Printf("  page %d: comments=%d total=%d has_more=%v has_more_head=%v\n", page, len(cp.Comments), cp.TotalCount, cp.HasMore, cp.HasMoreHead)
		for _, c := range cp.Comments {
			fmt.Printf("  - pk=%s %s by @%s children=%d\n", c.PK, c.CreatedAt.Format(time.RFC3339), c.AuthorName, c.ChildCommentCount)
			fmt.Printf("    text: %s\n", truncate(c.Text, 140))
		}
		if cp.HasMore && cp.NextMaxID != "" {
			maxID, minID = cp.NextMaxID, ""
		} else if cp.HasMoreHead && cp.NextMinID != "" {
			minID, maxID = cp.NextMinID, ""
		} else {
			fmt.Println("  no next page")
			break
		}
	}
	return nil
}

func probeChildComments(ctx context.Context, cli *instameow.Client, mediaID, parentPK, outDir string, pages int) error {
	var cursor string
	for page := 1; page <= pages; page++ {
		replies, next, more, err := cli.FetchChildCommentsPage(ctx, mediaID, parentPK, cursor)
		if err != nil {
			return fmt.Errorf("request failed (checkpoint/429/stale session?): %w", err)
		}
		fmt.Printf("  page %d: replies=%d more=%v next_set=%v\n", page, len(replies), more, next != "")
		for _, r := range replies {
			fmt.Printf("  - pk=%s %s by @%s parent=%s\n", r.PK, r.CreatedAt.Format(time.RFC3339), r.AuthorName, r.ParentPK)
			fmt.Printf("    text: %s\n", truncate(r.Text, 140))
		}
		if !more || next == "" {
			fmt.Println("  no next page")
			break
		}
		cursor = next
	}
	return nil
}

// saveRedacted writes a raw payload for fixtures, stripping nothing (responses
// carry no credentials) but refusing to write outside outDir.
func variantSuffix(v string) string {
	if v == "" {
		return ""
	}
	return "-" + v
}

func variantTag(src string) string {
	if src == "" {
		return "ranked"
	}
	return src
}

func saveRedacted(outDir, name string, body []byte) {
	if err := os.WriteFile(filepath.Join(outDir, name), body, 0o640); err != nil {
		fmt.Fprintf(os.Stderr, "warn: save %s: %v\n", name, err)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func parseInt64(s string) int64 {
	var n int64
	fmt.Sscanf(s, "%d", &n)
	return n
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func firstN(values []string, n int) []string {
	if len(values) > n {
		return values[:n]
	}
	return values
}
