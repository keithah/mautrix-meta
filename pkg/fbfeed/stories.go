package fbfeed

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// StoryBucket is one tray entry: a numeric bucket id plus its owner.
type StoryBucket struct {
	BucketID  string
	OwnerID   string
	Name      string
	AvatarURL string
}

type trayBucket struct {
	ID       flexString `json:"id"`
	Typename string     `json:"__typename"`
	Stories  *struct {
		Nodes []json.RawMessage `json:"nodes"`
	} `json:"unified_stories"`
	FirstStory json.RawMessage `json:"first_story_to_show"`
	Owner      *struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		ProfilePicture *struct {
			URI string `json:"uri"`
		} `json:"profile_picture"`
		ProfilePic *struct {
			URI string `json:"uri"`
		} `json:"profilePic"`
	} `json:"story_bucket_owner"`
}

func (b trayBucket) avatar() string {
	if b.Owner == nil {
		return ""
	}
	if b.Owner.ProfilePicture != nil && b.Owner.ProfilePicture.URI != "" {
		return b.Owner.ProfilePicture.URI
	}
	if b.Owner.ProfilePic != nil {
		return b.Owner.ProfilePic.URI
	}
	return ""
}

// ParseStoriesTrayBuckets extracts tray buckets (excluding the viewer's
// own ring) from a StoriesTrayRectangularRootQuery response. The
// rectangular tray carries only story ids, so callers fetch full story
// nodes per bucket via the viewer prefetcher (FetchStories).
func ParseStoriesTrayBuckets(body []byte) ([]StoryBucket, error) {
	merged, err := MergeStreamLines(body)
	if err != nil {
		return nil, fmt.Errorf("merge stories tray stream: %w", err)
	}
	var root struct {
		Data struct {
			Me struct {
				ID                    string `json:"id"`
				UnifiedStoriesBuckets *struct {
					Edges []struct {
						Node trayBucket `json:"node"`
					} `json:"edges"`
				} `json:"unified_stories_buckets"`
			} `json:"me"`
		} `json:"data"`
	}
	if err := json.Unmarshal(merged, &root); err != nil {
		return nil, fmt.Errorf("fbfeed: unmarshal stories tray: %w", err)
	}
	if root.Data.Me.UnifiedStoriesBuckets == nil {
		return nil, fmt.Errorf("fbfeed: no unified_stories_buckets in tray payload")
	}
	buckets := make([]StoryBucket, 0, len(root.Data.Me.UnifiedStoriesBuckets.Edges))
	for _, edge := range root.Data.Me.UnifiedStoriesBuckets.Edges {
		node := edge.Node
		if string(node.ID) == "" || node.Owner == nil || node.Owner.ID == "" {
			continue
		}
		if root.Data.Me.ID != "" && node.Owner.ID == root.Data.Me.ID {
			continue // viewer's own ring
		}
		if node.Stories != nil && len(node.Stories.Nodes) == 0 && len(node.FirstStory) == 0 {
			continue // empty ring (no current story)
		}
		buckets = append(buckets, StoryBucket{
			BucketID:  string(node.ID),
			OwnerID:   node.Owner.ID,
			Name:      node.Owner.Name,
			AvatarURL: node.avatar(),
		})
	}
	return buckets, nil
}

// ParseStoriesTray flattens a StoriesTrayRectangularRootQuery response
// (data.me.unified_stories_buckets.edges[].node.unified_stories.nodes[])
// into Posts, one per fully-materialised story node, in tray order.
// The rectangular tray normally carries only story ids here, so this
// usually returns nothing; production fetching uses
// ParseStoriesTrayBuckets + ParseStoryViewerBucket. Retained for
// probes/fixtures whose payloads embed full nodes.
func ParseStoriesTray(body []byte) ([]Post, error) {
	merged, err := MergeStreamLines(body)
	if err != nil {
		return nil, fmt.Errorf("merge stories tray stream: %w", err)
	}
	var root struct {
		Data struct {
			Me struct {
				ID                    string `json:"id"`
				UnifiedStoriesBuckets *struct {
					Edges []struct {
						Node json.RawMessage `json:"node"`
					} `json:"edges"`
				} `json:"unified_stories_buckets"`
			} `json:"me"`
		} `json:"data"`
	}
	if err := json.Unmarshal(merged, &root); err != nil {
		return nil, fmt.Errorf("fbfeed: unmarshal stories tray: %w", err)
	}
	if root.Data.Me.UnifiedStoriesBuckets == nil {
		return nil, fmt.Errorf("fbfeed: no unified_stories_buckets in tray payload")
	}
	posts := make([]Post, 0)
	for _, edge := range root.Data.Me.UnifiedStoriesBuckets.Edges {
		posts = append(posts, parseStoryBucket(edge.Node, root.Data.Me.ID)...)
	}
	return posts, nil
}

func parseStoryBucket(raw json.RawMessage, viewerID string) []Post {
	var bucket trayBucket
	if json.Unmarshal(raw, &bucket) != nil || bucket.Stories == nil || bucket.Owner == nil {
		return nil
	}
	// Only real user story buckets, and never the viewer's own ring.
	if bucket.Typename != "" && bucket.Typename != "StoryBucket" && bucket.Typename != "DirectMessageThreadBucket" {
		return nil
	}
	if bucket.Owner.ID == "" || (viewerID != "" && bucket.Owner.ID == viewerID) {
		return nil
	}
	posts := make([]Post, 0, len(bucket.Stories.Nodes))
	for _, node := range bucket.Stories.Nodes {
		post, ok := parseTrayStory(node, bucket.Owner.ID, bucket.Owner.Name, bucket.avatar())
		if ok {
			posts = append(posts, post)
		}
	}
	sort.SliceStable(posts, func(i, j int) bool {
		return posts[i].CreationTime.Before(posts[j].CreationTime)
	})
	return posts
}

// ParseStoryViewerBucket parses one StoriesViewerBucketPrefetcher
// response (data.nodes[].unified_stories.edges[].node) into Posts for
// the bucket owner, oldest first.
func ParseStoryViewerBucket(body []byte, bucket StoryBucket) ([]Post, error) {
	merged, err := MergeStreamLines(body)
	if err != nil {
		return nil, fmt.Errorf("merge story viewer stream: %w", err)
	}
	var root struct {
		Data struct {
			Nodes []struct {
				UnifiedStories *struct {
					Edges []struct {
						Node json.RawMessage `json:"node"`
					} `json:"edges"`
					Nodes []json.RawMessage `json:"nodes"`
				} `json:"unified_stories"`
			} `json:"nodes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(merged, &root); err != nil {
		return nil, fmt.Errorf("fbfeed: unmarshal story viewer bucket: %w", err)
	}
	posts := make([]Post, 0)
	for _, node := range root.Data.Nodes {
		if node.UnifiedStories == nil {
			continue
		}
		raws := node.UnifiedStories.Nodes
		if len(raws) == 0 {
			for _, edge := range node.UnifiedStories.Edges {
				raws = append(raws, edge.Node)
			}
		}
		for _, raw := range raws {
			if post, ok := parseTrayStory(raw, bucket.OwnerID, bucket.Name, bucket.AvatarURL); ok {
				posts = append(posts, post)
			}
		}
	}
	sort.SliceStable(posts, func(i, j int) bool {
		return posts[i].CreationTime.Before(posts[j].CreationTime)
	})
	return posts, nil
}

func parseTrayStory(raw json.RawMessage, ownerID, ownerName, ownerAvatar string) (Post, bool) {
	var node struct {
		ID           flexString `json:"id"`
		CreationTime int64      `json:"creation_time"`
		PermalinkURL string     `json:"permalink_url"`
		URL          string     `json:"url"`
		WWWURL       string     `json:"wwwURL"`
		Message      *struct {
			Text string `json:"text"`
		} `json:"message"`
		Owner *struct {
			ID   flexString `json:"id"`
			Name string     `json:"name"`
			URL  string     `json:"url"`
		} `json:"story_actor"`
		Actor *struct {
			ID   flexString `json:"id"`
			Name string     `json:"name"`
			URL  string     `json:"url"`
		} `json:"actor"`
		Attachments json.RawMessage `json:"attachments"`
	}
	if json.Unmarshal(raw, &node) != nil {
		return Post{}, false
	}
	post := Post{
		PostID:          string(node.ID),
		CreationTime:    time.Unix(node.CreationTime, 0).UTC(),
		AuthorID:        ownerID,
		AuthorName:      ownerName,
		AuthorAvatarURL: ownerAvatar,
	}
	owner := node.Owner
	if owner == nil {
		owner = node.Actor
	}
	if owner != nil {
		if string(owner.ID) != "" {
			post.AuthorID = string(owner.ID)
		}
		if owner.Name != "" {
			post.AuthorName = owner.Name
		}
		post.AuthorURL = owner.URL
	}
	if node.Message != nil {
		post.Text = node.Message.Text
	}
	post.Permalink = firstNonEmpty(node.PermalinkURL, node.WWWURL, node.URL)
	seenMedia := map[string]bool{}
	for _, att := range decodeAttachments(node.Attachments) {
		// Story media carries its own permalink/title (video stories
		// have no story-level message); use them as fallbacks.
		md := att.Media
		if md.Typename == "" && md.Permalink == "" && md.Title.Text == "" && md.Message.Text == "" {
			md = att.Styles.Attachment.Media
		}
		if post.Permalink == "" && md.Permalink != "" {
			post.Permalink = md.Permalink
		}
		if post.Text == "" {
			post.Text = firstNonEmpty(md.Message.Text, md.Title.Text)
		}
		collectAttachmentMedia(att, &post, seenMedia)
	}
	if post.Permalink == "" && post.AuthorURL != "" && post.PostID != "" {
		post.Permalink = strings.TrimSuffix(post.AuthorURL, "/") + "/posts/" + post.PostID
	}
	if !post.Deliverable() {
		return Post{}, false
	}
	return post, true
}

// decodeAttachments accepts both attachment shapes seen in production:
// {"data":[...]} (feed stories) and a bare [...] list (tray previews).
func decodeAttachments(raw json.RawMessage) []fbAttachment {
	if len(raw) == 0 {
		return nil
	}
	var wrapped struct {
		Data []fbAttachment `json:"data"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Data != nil {
		return wrapped.Data
	}
	var bare []fbAttachment
	if json.Unmarshal(raw, &bare) == nil {
		return bare
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
