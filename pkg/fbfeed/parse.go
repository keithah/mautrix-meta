package fbfeed

import (
	"encoding/json"
	"strings"
	"time"
)

// Post is a normalized Facebook story (group wall or news feed).
// Field paths follow the captured Comet shapes:
//   - GroupsComet: data.node.group_feed.edges[].node (streamed merge)
//   - NewsFeed:    data.viewer.news_feed.edges[].node
//
// Story nodes: post_id, creation_time, actors[{id,name,url}],
// comet_sections.content.story.message.text, wwwURL/url,
// sponsored_data (ad marker), feedback{id,comment_count{total_count}},
type Post struct {
	PostID          string
	CreationTime    time.Time
	AuthorID        string
	AuthorName      string
	AuthorURL       string
	AuthorAvatarURL string
	// GroupID/GroupName set when the story was posted to a group
	// (story.to is a Group). Home delivery excludes these; each group
	// has its own room.
	GroupID      string
	GroupName    string
	Text         string
	Permalink    string
	FeedbackID   string // needed for the comments probe (P2)
	CommentCount int
	Sponsored    bool // hard filter: never deliver
	ImageURLs    []string
	VideoURLs    []string
	MediaItems   []MediaItem
	RawNode      json.RawMessage // redacted fixture source
}

// MediaItem is one re-hostable attachment. VideoItems carry the
// progressive MP4 URL (Matrix clients stream m.video natively); the
// thumbnail is the poster frame uploaded as ThumbnailInfo.
type MediaItem struct {
	URL          string
	Kind         string // "image" | "video"
	Width        int
	Height       int
	DurationMS   int64
	ThumbnailURL string
}

type PageInfo struct {
	EndCursor   string `json:"end_cursor"`
	HasNextPage bool   `json:"has_next_page"`
}

// fbAttachment covers the live Comet attachment shapes (2026-12):
// stories carry attachments at the top level and/or nested under
// comet_sections.content.story; photos use media.photo_image{uri}
// (older fixtures: media.photo.image.uri); videos use
// media.videoDeliveryResponseFragment...progressive_urls[].progressive_url
// (older: media.video.playable_url) with preferred_thumbnail poster.
type fbAttachment struct {
	// Bare media (stories viewer shape): attachments are {media} with
	// no styles wrapper. collectAttachmentMedia falls back to Media.
	Media  fbMedia `json:"media"`
	Styles struct {
		Attachment struct {
			Media        fbMedia `json:"media"`
			AllSubAttach *struct {
				Count int `json:"count"`
				Nodes []struct {
					Media fbMedia `json:"media"`
				} `json:"nodes"`
			} `json:"all_subattachments"`
		} `json:"attachment"`
	} `json:"styles"`
}

type fbMedia struct {
	Typename  string `json:"__typename"`
	ID        string `json:"id"`
	URL       string `json:"url"`
	Permalink string `json:"permalink_url"`
	Message   struct {
		Text string `json:"text"`
	} `json:"message"`
	Title struct {
		Text string `json:"text"`
	} `json:"title"`
	PreviewImage struct {
		URI string `json:"uri"`
	} `json:"previewImage"`
	Width      int `json:"width"`
	Height     int `json:"height"`
	PhotoImage *struct {
		URI    string `json:"uri"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	} `json:"photo_image"`
	Photo struct {
		Image struct {
			URI    string `json:"uri"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"image"`
	} `json:"photo"`
	// Live album/single shapes (2026-12): media itself carries
	// image{uri,w,h} and viewer_image{uri,w,h} (full-size rendition).
	Image struct {
		URI    string `json:"uri"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	} `json:"image"`
	ViewerImage struct {
		URI    string `json:"uri"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	} `json:"viewer_image"`
	// Forwarded/shared posts: the attachment media is a
	// GenericAttachmentMedia stub whose only image is the share
	// preview in flexible_height_share_image.
	FlexibleHeightShareImage struct {
		URI    string `json:"uri"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	} `json:"flexible_height_share_image"`
	Video struct {
		PlayableURL string `json:"playable_url"`
	} `json:"video"`
	PreferredThumbnail struct {
		Image struct {
			URI string `json:"uri"`
		} `json:"image"`
	} `json:"preferred_thumbnail"`
	LengthInSecond                float64 `json:"length_in_second"`
	PlayableDurationInMS          int64   `json:"playable_duration_in_ms"`
	VideoDeliveryResponseFragment struct {
		Result struct {
			ProgressiveURLs []struct {
				ProgressiveURL string `json:"progressive_url"`
			} `json:"progressive_urls"`
		} `json:"videoDeliveryResponseResult"`
	} `json:"videoDeliveryResponseFragment"`
}

// StoryNode is the shared Comet story shape.
type storyNode struct {
	PostID       string `json:"post_id"`
	CreationTime int64  `json:"creation_time"`
	URL          string `json:"url"`
	WWWURL       string `json:"wwwURL"`
	PermalinkURL string `json:"permalink_url"`
	// Sponsored data markers. Live captures (2026-12) show ads as
	// `th_dat_spo` nodes with no creation_time; older payloads use
	// `sponsored_data`.
	SponsoredData json.RawMessage `json:"sponsored_data"`
	ThDatSpo      json.RawMessage `json:"th_dat_spo"`
	Actors        []struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		URL            string `json:"url"`
		ProfilePicture struct {
			URI string `json:"uri"`
		} `json:"profile_picture"`
	} `json:"actors"`
	Message struct {
		Text string `json:"text"`
	} `json:"message"`
	To *struct {
		Typename string `json:"__typename"`
		ID       string `json:"id"`
		Name     string `json:"name"`
	} `json:"to"`
	Feedback struct {
		ID           string `json:"id"`
		CommentCount struct {
			TotalCount int `json:"total_count"`
		} `json:"comment_count"`
	} `json:"feedback"`
	AttachedStory json.RawMessage `json:"attached_story"`
	Attachments   []fbAttachment  `json:"attachments"`
	CometSections struct {
		Content struct {
			Story struct {
				Message struct {
					Text string `json:"text"`
				} `json:"message"`
				Attachments []fbAttachment `json:"attachments"`
			} `json:"story"`
		} `json:"content"`
	} `json:"comet_sections"`
}

// feedEnvelope covers both payload roots after MergeStreamLines.
type feedEnvelope struct {
	Data struct {
		Node struct {
			GroupFeed *connection `json:"group_feed"`
		} `json:"node"`
		Viewer struct {
			NewsFeed *connection `json:"news_feed"`
		} `json:"viewer"`
	} `json:"data"`
	Errors []json.RawMessage `json:"errors"`
}

type connection struct {
	Edges []struct {
		Node   json.RawMessage `json:"node"`
		Cursor string          `json:"cursor"`
	} `json:"edges"`
	PageInfo *PageInfo `json:"page_info"`
}

// ParseGroupFeed parses a merged GroupsComet/news feed response and applies the
// hard ad filter: sponsored/promoted units never reach the caller.
func ParseGroupFeed(merged []byte) ([]Post, PageInfo, error) {
	posts, pi, err := ParseGroupFeedIncludingAds(merged)
	if err != nil {
		return nil, pi, err
	}
	kept := make([]Post, 0, len(posts))
	for _, p := range posts {
		if p.Deliverable() {
			kept = append(kept, p)
		}
	}
	return kept, pi, nil
}

// ParseGroupFeedIncludingAds keeps ad/promoted units so probes can report what
// was filtered. Delivery code must use ParseGroupFeed.
func ParseGroupFeedIncludingAds(merged []byte) ([]Post, PageInfo, error) {
	var env feedEnvelope
	if err := json.Unmarshal(merged, &env); err != nil {
		return nil, PageInfo{}, err
	}
	var conn *connection
	if env.Data.Node.GroupFeed != nil {
		conn = env.Data.Node.GroupFeed
	} else if env.Data.Viewer.NewsFeed != nil {
		conn = env.Data.Viewer.NewsFeed
	}
	if conn == nil {
		if len(env.Errors) > 0 {
			return nil, PageInfo{}, errGraphQLErrors(env.Errors)
		}
		return nil, PageInfo{}, errNoFeed
	}
	// Streamed responses can carry a fragment-level error (e.g. a
	// deferred page_info field) alongside perfectly good story edges.
	// Edges win; the error only matters when nothing was delivered.
	var pi PageInfo
	if conn.PageInfo != nil {
		pi = *conn.PageInfo
	}
	posts := make([]Post, 0, len(conn.Edges))
	for _, e := range conn.Edges {
		p, ok := parseStoryNode(e.Node)
		if ok {
			posts = append(posts, p)
		}
	}
	if len(posts) == 0 && len(env.Errors) > 0 {
		// Nothing survived the parse and the server did report errors:
		// returning an empty page would look like "caught up".
		return nil, PageInfo{}, errGraphQLErrors(env.Errors)
	}
	if conn.PageInfo == nil && len(env.Errors) > 0 {
		// Posts are usable, but pagination state is unknown: defaulting
		// HasNextPage=false would read as "exhausted" and the caller
		// would finalize the watermark past unseen pages. Surface the
		// error; the caller keeps its cursor state and retries.
		return posts, pi, errGraphQLErrors(env.Errors)
	}
	return posts, pi, nil
}

// groupIDFromPermalink extracts the group id from a
// facebook.com/groups/<id>/posts/<post> permalink.
func groupIDFromPermalink(plink string) string {
	i := strings.Index(plink, "/groups/")
	if i < 0 {
		return ""
	}
	rest := plink[i+len("/groups/"):]
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func parseStoryNode(raw json.RawMessage) (Post, bool) {
	var n storyNode
	if err := json.Unmarshal(raw, &n); err != nil {
		return Post{}, false
	}
	// Non-story units (e.g. GroupsSectionHeaderUnit) have no post_id.
	if n.PostID == "" {
		return Post{}, false
	}
	text := n.Message.Text
	if text == "" && n.CometSections.Content.Story.Message.Text != "" {
		text = n.CometSections.Content.Story.Message.Text
	}
	plink := n.PermalinkURL
	if plink == "" {
		plink = n.WWWURL
	}
	if plink == "" {
		plink = n.URL
	}
	p := Post{
		PostID:       n.PostID,
		CreationTime: time.Unix(n.CreationTime, 0).UTC(),
		Text:         text,
		Permalink:    plink,
		FeedbackID:   n.Feedback.ID,
		CommentCount: n.Feedback.CommentCount.TotalCount,
		Sponsored:    isSponsored(&n),
		RawNode:      raw,
	}
	if p.CreationTime.Unix() <= 0 {
		// Ad units arrive with no creation_time. Treat as undeliverable.
		p.Sponsored = true
	}
	if n.To != nil && n.To.Typename == "Group" {
		p.GroupID = n.To.ID
		p.GroupName = n.To.Name
	}
	if p.GroupID == "" && strings.Contains(plink, "/groups/") {
		// Group stories can arrive with the `to` node nested inside
		// comet_sections instead of at the top level; the permalink still
		// identifies them, and they must stay out of the Home room.
		p.GroupID = groupIDFromPermalink(plink)
		if p.GroupID == "" {
			p.GroupID = "unknown"
		}
	}
	if len(n.Actors) > 0 {
		p.AuthorID = n.Actors[0].ID
		p.AuthorName = n.Actors[0].Name
		p.AuthorURL = n.Actors[0].URL
		p.AuthorAvatarURL = n.Actors[0].ProfilePicture.URI
	}
	seenMedia := map[string]bool{}
	addAtt := func(att fbAttachment) { collectAttachmentMedia(att, &p, seenMedia) }
	for _, att := range n.Attachments {
		addAtt(att)
	}
	for _, att := range n.CometSections.Content.Story.Attachments {
		addAtt(att)
	}
	// Forwarded posts may nest the original story under
	// attached_story; collect its media too (seenMedia dedupes
	// overlap with the outer attachment).
	if len(n.AttachedStory) > 0 && string(n.AttachedStory) != "null" {
		if inner, ok := parseStoryNode(n.AttachedStory); ok {
			for _, mi := range inner.MediaItems {
				if !seenMedia[mi.URL] {
					seenMedia[mi.URL] = true
					p.MediaItems = append(p.MediaItems, mi)
					if mi.Kind == "video" {
						p.VideoURLs = append(p.VideoURLs, mi.URL)
					} else {
						p.ImageURLs = append(p.ImageURLs, mi.URL)
					}
				}
			}
		}
	}
	// Album posts (2+ photos): the top-level attachment's media is a
	// bare {__typename,id} stub; every photo lives under
	// styles.attachment.all_subattachments.nodes[].media. Walk those
	// too (the seenMedia dedupe makes overlap with the stub harmless).
	addSubs := func(atts []fbAttachment) {
		for _, att := range atts {
			subs := att.Styles.Attachment.AllSubAttach
			if subs == nil {
				continue
			}
			for _, nd := range subs.Nodes {
				addAtt(fbAttachment{Styles: struct {
					Attachment struct {
						Media        fbMedia `json:"media"`
						AllSubAttach *struct {
							Count int `json:"count"`
							Nodes []struct {
								Media fbMedia `json:"media"`
							} `json:"nodes"`
						} `json:"all_subattachments"`
					} `json:"attachment"`
				}{Attachment: struct {
					Media        fbMedia `json:"media"`
					AllSubAttach *struct {
						Count int `json:"count"`
						Nodes []struct {
							Media fbMedia `json:"media"`
						} `json:"nodes"`
					} `json:"all_subattachments"`
				}{Media: nd.Media}}})
			}
		}
	}
	addSubs(n.Attachments)
	addSubs(n.CometSections.Content.Story.Attachments)
	return p, true
}

// isSponsored reports whether a story node is an ad/promoted unit.
// Live captures mark ads with `th_dat_spo` (advertiser identity + labels);
// some surfaces use `sponsored_data`. Either present and non-null = ad.
func isSponsored(n *storyNode) bool {
	return nonNullJSON(n.ThDatSpo) || nonNullJSON(n.SponsoredData)
}

func nonNullJSON(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return false
	}
	return v != nil
}

// Deliverable reports whether a post should be mirrored: real story, not an
// ad, and with a usable timestamp.
func (p Post) Deliverable() bool {
	return !p.Sponsored && p.PostID != "" && p.CreationTime.Unix() > 0
}

// IsMonotonicChronological reports whether timestamps strictly decrease
// (newest first) — the P1/P5 probe ordering check. Ads are ignored.
func IsMonotonicChronological(posts []Post) bool {
	prev := time.Time{}
	for i, p := range posts {
		if !p.Deliverable() {
			continue
		}
		if i > 0 && !prev.IsZero() && !prev.After(p.CreationTime) {
			return false
		}
		prev = p.CreationTime
	}
	return true
}

// mediaDedupeKey normalizes a video URL for dedupe: strip query and
// fragment so signed/rendition variants of the same file collapse.
// IDs (when present) are stronger: id:<mediaID>.
func mediaDedupeKey(item MediaItem, mediaID string) string {
	if item.Kind != "video" {
		return ""
	}
	if mediaID != "" {
		return "id:" + mediaID
	}
	u := item.URL
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	return "url:" + u
}

func collectAttachmentMedia(att fbAttachment, p *Post, seenMedia map[string]bool) {
	md := att.Styles.Attachment.Media
	if md.Typename == "" && md.URL == "" && len(md.VideoDeliveryResponseFragment.Result.ProgressiveURLs) == 0 && md.PhotoImage == nil && md.Image.URI == "" && md.ViewerImage.URI == "" && md.Photo.Image.URI == "" && md.Permalink == "" && md.FlexibleHeightShareImage.URI == "" {
		md = att.Media // bare-media story attachment shape
	}
	var item MediaItem
	switch {
	case md.Typename == "Video" || md.VideoDeliveryResponseFragment.Result.ProgressiveURLs != nil || md.Video.PlayableURL != "":
		item.Kind = "video"
		if len(md.VideoDeliveryResponseFragment.Result.ProgressiveURLs) > 0 {
			item.URL = md.VideoDeliveryResponseFragment.Result.ProgressiveURLs[0].ProgressiveURL
		}
		if item.URL == "" {
			item.URL = md.Video.PlayableURL
		}
		item.Width, item.Height = md.Width, md.Height
		item.ThumbnailURL = md.PreferredThumbnail.Image.URI
		if item.ThumbnailURL == "" {
			item.ThumbnailURL = md.PreviewImage.URI
		}
		if md.PlayableDurationInMS > 0 {
			item.DurationMS = md.PlayableDurationInMS
		} else if md.LengthInSecond > 0 {
			item.DurationMS = int64(md.LengthInSecond * 1000)
		}
	case md.PhotoImage != nil && md.PhotoImage.URI != "":
		item.Kind = "image"
		item.URL = md.PhotoImage.URI
		item.Width, item.Height = md.PhotoImage.Width, md.PhotoImage.Height
	case md.Photo.Image.URI != "":
		item.Kind = "image"
		item.URL = md.Photo.Image.URI
		item.Width, item.Height = md.Photo.Image.Width, md.Photo.Image.Height
	case md.FlexibleHeightShareImage.URI != "":
		// Shared/forwarded post preview image.
		item.Kind = "image"
		item.URL = md.FlexibleHeightShareImage.URI
		item.Width, item.Height = md.FlexibleHeightShareImage.Width, md.FlexibleHeightShareImage.Height
	case md.ViewerImage.URI != "" || md.Image.URI != "":
		// Live single-photo / album-node media: prefer the
		// full-size viewer_image rendition, fall back to image.
		item.Kind = "image"
		if md.ViewerImage.URI != "" {
			item.URL = md.ViewerImage.URI
			item.Width, item.Height = md.ViewerImage.Width, md.ViewerImage.Height
		} else {
			item.URL = md.Image.URI
			item.Width, item.Height = md.Image.Width, md.Image.Height
		}
	default:
		return
	}
	if item.URL == "" {
		return
	}
	// Dedupe by URL and by video identity: the same attachment is
	// walked twice (top-level + comet_sections) and reel renditions
	// differ between copies (different progressive URLs), so URL-only
	// dedupe delivered the same video twice.
	key := mediaDedupeKey(item, md.ID)
	if seenMedia[item.URL] || (key != "" && seenMedia[key]) {
		return
	}
	seenMedia[item.URL] = true
	if key != "" {
		seenMedia[key] = true
	}
	p.MediaItems = append(p.MediaItems, item)
	if item.Kind == "video" {
		p.VideoURLs = append(p.VideoURLs, item.URL)
	} else {
		p.ImageURLs = append(p.ImageURLs, item.URL)
	}
}
