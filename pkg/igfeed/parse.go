// Package igfeed parses Instagram timeline and media-comment responses for
// the read-only feed mirror (see
// docs/superpowers/specs/2026-12-12-meta-feeds-design.md). Pure parsing —
// network calls live in pkg/instameow.
package igfeed

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/responses"
)

// Post is one organic timeline media item.
type Post struct {
	ID        string // media pk (string form)
	Code      string // shortcode
	Permalink string // https://www.instagram.com/p/<code>/
	// Sponsored is true for paid placements. Live captures put ads inside
	// media_or_ad with product_type "ad" and an ad_id; they must never be
	// delivered (hard filter, same rule as fbfeed).
	Sponsored       bool
	MediaType       int // 1=image, 2=video/reel, 8=carousel
	ProductType     string
	AuthorID        string
	AuthorName      string // username
	AuthorFullName  string
	AuthorAvatarURL string
	Caption         string
	CreatedAt       time.Time
	LikeCount       int
	CommentCount    int
	// MediaURLs are every rendition URL we found (image first candidate,
	// video versions, carousel children). Re-hosting picks from these.
	MediaURLs []MediaURL
	// Carousel children, ids only when nested media is trimmed by traversal.
	CarouselIDs []string
	Code2       string // reserved
	Raw         json.RawMessage
}

// MediaURL is one rendition.
type MediaURL struct {
	URL        string
	Width      int
	Height     int
	Kind       string // "image" | "video"
	DurationMS int64  // videos only, when known
}

// Deliverable reports whether a post should be mirrored: real media, not an
// ad, with a usable timestamp. Timeline ad/suggested units never parse into
// Post at all (they have no media_or_ad), so this is a belt-and-braces check
// mirroring fbfeed's hard filter.
func (p Post) Deliverable() bool {
	return p.ID != "" && !p.Sponsored && !p.CreatedAt.IsZero() && p.CreatedAt.Unix() > 0
}

// PermalinkFor builds the canonical post URL from a shortcode.
func PermalinkFor(code string) string {
	if code == "" {
		return ""
	}
	return "https://www.instagram.com/p/" + code + "/"
}

// mediaOrAd is the per-item wrapper in a timeline response. Ad/suggested
// units use different keys and are skipped by leaving MediaOrAd nil.
type timelineResponse struct {
	FeedItems []struct {
		MediaOrAd    *responses.Items `json:"media_or_ad"`
		ExploreStory *struct {
			MediaOrAd *responses.Items `json:"media_or_ad"`
		} `json:"explore_story"`
	} `json:"feed_items"`
	NextMaxID     string `json:"next_max_id"`
	MoreAvailable bool   `json:"more_available"`
	Status        string `json:"status"`
}

// ParseTimeline parses one /api/v1/feed/timeline/ page. It returns the
// organic posts (newest-first as sent), the next cursor, and whether more
// pages exist. Ad/suggested units are dropped here — never delivered.
func ParseTimeline(body []byte) ([]Post, string, bool, error) {
	return parseTimeline(body, false, false)
}

// ParseTimelineIncludingAds keeps ad units (flagged Sponsored) so probes can
// report what was filtered. Delivery code must use ParseTimeline. Note:
// recommended/explore units are still dropped here; For You uses
// ParseTimelineForYou instead.
func ParseTimelineIncludingAds(body []byte) ([]Post, string, bool, error) {
	return parseTimeline(body, true, false)
}

// ParseTimelineForYou parses one ranked For You page: followed media and
// recommended explore_story media are returned, while paid placements are
// still hard-filtered. Callers must treat the order as algorithmic.
func ParseTimelineForYou(body []byte) ([]Post, string, bool, error) {
	return parseTimeline(body, false, true)
}

func parseTimeline(body []byte, includeAds, includeRecommended bool) ([]Post, string, bool, error) {
	var resp timelineResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, "", false, fmt.Errorf("igfeed: unmarshal timeline: %w", err)
	}
	if resp.Status != "" && resp.Status != "ok" {
		return nil, "", false, fmt.Errorf("igfeed: timeline status %q", resp.Status)
	}
	posts := make([]Post, 0, len(resp.FeedItems))
	for _, fi := range resp.FeedItems {
		item := fi.MediaOrAd
		if item == nil && includeRecommended && fi.ExploreStory != nil {
			item = fi.ExploreStory.MediaOrAd
		}
		if item == nil {
			continue // ad / suggested / story unit — never mirrored
		}
		if isSponsoredItem(item) && !includeAds {
			continue // paid placement inside media_or_ad — hard filter
		}
		posts = append(posts, mapItem(item))
	}
	return posts, resp.NextMaxID, resp.MoreAvailable, nil
}

// isSponsoredItem reports whether a media object is a paid placement. Live
// captures (2026-12-13) mark ads with product_type "ad" and/or a numeric
// ad_id inside media_or_ad; explore_story units are recommended content and
// are excluded structurally, not here.
func isSponsoredItem(m *responses.Items) bool {
	if m.ProductType == "ad" {
		return true
	}
	s := string(m.AdID)
	return s != "" && s != "0"
}

func mapItem(m *responses.Items) Post {
	p := Post{
		ID:           m.Pk.String(),
		Code:         m.Code,
		Sponsored:    isSponsoredItem(m),
		MediaType:    m.MediaType,
		ProductType:  m.ProductType,
		LikeCount:    m.LikeCount,
		CommentCount: m.CommentCount,
	}
	p.Permalink = PermalinkFor(m.Code)
	p.AuthorID = m.User.Pk.String()
	p.AuthorName = m.User.Username
	p.AuthorFullName = m.User.FullName
	p.AuthorAvatarURL = m.User.ProfilePicURL
	if p.AuthorAvatarURL == "" && m.User.HdProfilePicURLInfo.URL != "" {
		p.AuthorAvatarURL = m.User.HdProfilePicURLInfo.URL
	}
	p.Caption = m.Caption.Text
	if m.TakenAt > 0 {
		p.CreatedAt = time.Unix(int64(m.TakenAt), 0).UTC()
	}
	// One best rendition per kind. Video posts also carry poster
	// candidates in image_versions2 (and every video_versions entry
	// is the same file at a different resolution) — emitting them all
	// triple-uploaded identical files and collided on part IDs.
	if len(m.ImageVersions2.Candidates) > 0 {
		best := bestImage(m.ImageVersions2.Candidates)
		if best != nil {
			p.MediaURLs = append(p.MediaURLs, MediaURL{URL: best.URL, Width: best.Width, Height: best.Height, Kind: "image"})
		}
	}
	if best := bestVideo(m.VideoVersions); best != nil {
		media := MediaURL{URL: best.URL, Width: best.Width, Height: best.Height, Kind: "video"}
		if m.VideoDuration > 0 {
			media.DurationMS = int64(m.VideoDuration * 1000)
		}
		p.MediaURLs = append(p.MediaURLs, media)
	}
	for _, child := range m.CarouselMedia {
		if child == nil {
			continue
		}
		p.CarouselIDs = append(p.CarouselIDs, child.Pk.String())
		// Surface every child's media: a carousel is one post, so
		// mirroring only the first item loses the rest of the album.
		cp := mapItem(child)
		for _, m := range cp.MediaURLs {
			if len(child.VideoVersions) > 0 && m.Kind == "image" {
				continue // poster of this child's video, not a separate photo
			}
			p.MediaURLs = appendUniqueMedia(p.MediaURLs, m)
		}
	}
	return p
}

// appendUniqueMedia appends m unless the same URL is already present.
func appendUniqueMedia(list []MediaURL, m MediaURL) []MediaURL {
	for _, existing := range list {
		if existing.URL == m.URL {
			return list
		}
	}
	return append(list, m)
}

func bestImage(cands []responses.Candidates) *responses.Candidates {
	var best *responses.Candidates
	for i := range cands {
		c := &cands[i]
		if c.URL == "" {
			continue
		}
		if best == nil || c.Width*c.Height > best.Width*best.Height || (c.Width*c.Height == best.Width*best.Height && c.Width > best.Width) {
			best = c
		}
	}
	return best
}

func bestVideo(versions []responses.VideoVersions) *responses.VideoVersions {
	var best *responses.VideoVersions
	for i := range versions {
		v := &versions[i]
		if v.URL == "" {
			continue
		}
		if best == nil || v.Width*v.Height > best.Width*best.Height {
			best = v
		}
	}
	return best
}

// IsMonotonicChronological reports whether timestamps strictly decrease
// (newest first) ignoring undeliverable items. IG's main timeline is ranked,
// so a non-monotonic page is expected there — this is the probe's ordering
// check, not an invariant the parser enforces.
func IsMonotonicChronological(posts []Post) bool {
	var prev time.Time
	for _, p := range posts {
		if !p.Deliverable() {
			continue
		}
		if !prev.IsZero() && !prev.After(p.CreatedAt) {
			return false
		}
		prev = p.CreatedAt
	}
	return true
}

// Comment is one media comment. Replies carry ParentPK.
type Comment struct {
	PK              string
	ParentPK        string // "" for top-level
	AuthorID        string
	AuthorName      string // username
	AuthorAvatarURL string
	Text            string
	CreatedAt       time.Time
	LikeCount       int
	// ChildCommentCount is the raw reply total for this comment.
	ChildCommentCount int
}

type commentsResponse struct {
	Comments     []commentNode `json:"comments"`
	NextMaxID    string        `json:"next_max_id"`
	NextMinID    string        `json:"next_min_id"`
	HasMore      bool          `json:"has_more_comments"`
	HasMoreHead  bool          `json:"has_more_headload_comments"`
	CommentCount int           `json:"comment_count"`
	Status       string        `json:"status"`
}

type childCommentsResponse struct {
	ChildComments            []commentNode `json:"child_comments"`
	NextMaxChildCursor       string        `json:"next_max_child_cursor"`
	HasMoreTailChildComments bool          `json:"has_more_tail_child_comments"`
	Status                   string        `json:"status"`
}

type commentNode struct {
	PK                json.RawMessage `json:"pk"`
	Text              string          `json:"text"`
	CreatedAt         int64           `json:"created_at"`
	CreatedAtUTC      int64           `json:"created_at_utc"`
	CommentLikeCount  int             `json:"comment_like_count"`
	ChildCommentCount int             `json:"child_comment_count"`
	User              struct {
		PK            json.RawMessage `json:"pk"`
		Username      string          `json:"username"`
		ProfilePicURL string          `json:"profile_pic_url"`
	} `json:"user"`
}

// CommentsPage is one page of top-level media comments.
type CommentsPage struct {
	Comments    []Comment
	NextMaxID   string
	NextMinID   string
	HasMore     bool // more older pages via NextMaxID
	HasMoreHead bool // more newer pages via NextMinID
	TotalCount  int
}

// ParseComments parses one /api/v1/media/<id>/comments/ page.
func ParseComments(body []byte) (CommentsPage, error) {
	var resp commentsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return CommentsPage{}, fmt.Errorf("igfeed: unmarshal comments: %w", err)
	}
	if resp.Status != "" && resp.Status != "ok" {
		return CommentsPage{}, fmt.Errorf("igfeed: comments status %q", resp.Status)
	}
	page := CommentsPage{
		NextMaxID:   resp.NextMaxID,
		NextMinID:   resp.NextMinID,
		HasMore:     resp.HasMore,
		HasMoreHead: resp.HasMoreHead,
		TotalCount:  resp.CommentCount,
	}
	for _, cn := range resp.Comments {
		page.Comments = append(page.Comments, mapComment(cn, ""))
	}
	return page, nil
}

// ParseChildComments parses one child_comments page (replies to one comment).
// parentPK is stamped onto every reply.
func ParseChildComments(body []byte, parentPK string) ([]Comment, string, bool, error) {
	var resp childCommentsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, "", false, fmt.Errorf("igfeed: unmarshal child comments: %w", err)
	}
	if resp.Status != "" && resp.Status != "ok" {
		return nil, "", false, fmt.Errorf("igfeed: child comments status %q", resp.Status)
	}
	out := make([]Comment, 0, len(resp.ChildComments))
	for _, cn := range resp.ChildComments {
		out = append(out, mapComment(cn, parentPK))
	}
	return out, resp.NextMaxChildCursor, resp.HasMoreTailChildComments, nil
}

func mapComment(cn commentNode, parentPK string) Comment {
	ts := cn.CreatedAtUTC
	if ts == 0 {
		ts = cn.CreatedAt
	}
	c := Comment{
		PK:                scalarString(cn.PK),
		ParentPK:          parentPK,
		AuthorID:          scalarString(cn.User.PK),
		AuthorName:        cn.User.Username,
		AuthorAvatarURL:   cn.User.ProfilePicURL,
		Text:              cn.Text,
		LikeCount:         cn.CommentLikeCount,
		ChildCommentCount: cn.ChildCommentCount,
	}
	if ts > 0 {
		// IG timestamps in comments are microseconds in some payloads and
		// seconds in others; normalize by magnitude.
		if ts > 1_000_000_000_000 {
			ts /= 1_000_000
		}
		c.CreatedAt = time.Unix(ts, 0).UTC()
	}
	return c
}

func scalarString(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	s = strings.Trim(s, `"`)
	return s
}

// ParseReelsMedia parses a POST /api/v1/feed/reels_media/ body (stories)
// into posts in reel order. Paid placements are hard-filtered; any
// non-story items inside a reel ride along as ordinary media.
func ParseReelsMedia(body []byte, reelOrder []string) ([]Post, error) {
	var resp struct {
		Reels  map[string]*responses.ReelInfo `json:"reels"`
		Status string                         `json:"status"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("igfeed: unmarshal reels media: %w", err)
	}
	if resp.Status != "" && resp.Status != "ok" {
		return nil, fmt.Errorf("igfeed: reels media status %q", resp.Status)
	}
	order := reelOrder
	if len(order) == 0 {
		for id := range resp.Reels {
			order = append(order, id)
		}
	}
	posts := make([]Post, 0)
	for _, reelID := range order {
		reel := resp.Reels[reelID]
		if reel == nil {
			continue
		}
		items := make([]*responses.Items, 0, len(reel.Items))
		for _, item := range reel.Items {
			if item != nil {
				items = append(items, &item.Items)
			}
		}
		sort.Slice(items, func(i, j int) bool {
			return itemTakenAt(items[i]) < itemTakenAt(items[j])
		})
		for _, item := range items {
			if isSponsoredItem(item) {
				continue // paid placement in a story — never mirrored
			}
			posts = append(posts, mapItem(item))
		}
	}
	return posts, nil
}

func itemTakenAt(m *responses.Items) int64 {
	if m.TakenAt > 0 {
		return int64(m.TakenAt)
	}
	return m.DeviceTimestamp
}
