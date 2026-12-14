package fbfeed

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
)

// Transport is the GraphQL call surface the feed fetcher needs. The real
// implementation is messagix's HTTP client (MakeGraphQLRequestWithDoc);
// tests substitute a fake.
type Transport interface {
	FetchGraphQL(ctx context.Context, doc graphql.GraphQLDoc, name string, variables map[string]any) ([]byte, error)
}

// DocOverrides maps GraphQL query names to replacement doc_ids (config
// feed.doc_ids, "Name=doc_id,..."). Empty means built-in defaults.
type DocOverrides map[string]string

// ParseDocOverrides parses "Name=doc_id,Name=doc_id" (whitespace tolerant).
func ParseDocOverrides(s string) DocOverrides {
	out := DocOverrides{}
	for _, part := range strings.Split(s, ",") {
		name, id, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.TrimSpace(id) != "" {
			out[strings.TrimSpace(name)] = strings.TrimSpace(id)
		}
	}
	return out
}

func (o DocOverrides) doc(name string) (graphql.GraphQLDoc, error) {
	d, ok := graphql.GraphQLDocs[name]
	if !ok {
		return d, fmt.Errorf("graphql doc %s not registered", name)
	}
	if o != nil {
		if id := o[name]; id != "" {
			d.DocID = id
		}
	}
	return d, nil
}

// Query names (keys into graphql.GraphQLDocs).
const (
	QueryGroupFeed    = "GroupsCometFeedRegularStoriesPaginationQuery"
	QueryHomeFeed     = "CometNewsFeedPaginationQuery"
	QueryComments     = "CommentListComponentsRootQuery"
	QueryCommentsPage = "CommentsListComponentsPaginationQuery"
	QueryReplies      = "Depth1CommentsListPaginationQuery"
	QueryJoinedGroups = "GroupsLeftRailYourGroupsPaginatedQuery"
	QueryStoriesTray  = "StoriesTrayRectangularRootQuery"
	QueryStoryViewer  = "StoriesViewerBucketPrefetcherMultiBucketsQuery"
)

// Fetcher performs feed GraphQL calls and parses the responses.
type Fetcher struct {
	Transport Transport
	Docs      DocOverrides
}

func (f *Fetcher) call(ctx context.Context, name string, vars map[string]any) ([]byte, error) {
	doc, err := f.Docs.doc(name)
	if err != nil {
		return nil, err
	}
	return f.Transport.FetchGraphQL(ctx, doc, name, vars)
}

// FetchGroupPage fetches one chronological group-wall page
// (ads hard-filtered).
func (f *Fetcher) FetchGroupPage(ctx context.Context, groupID, cursor string, count int) ([]Post, PageInfo, error) {
	if count <= 0 {
		count = 3
	}
	vars := groupFeedVars(groupID, cursor, count)
	body, err := f.call(ctx, QueryGroupFeed, vars)
	if err != nil {
		return nil, PageInfo{}, fmt.Errorf("group feed fetch: %w", err)
	}
	return parseFeedBody(body)
}

// FetchHomePage fetches one chronological followers-recent home page
// (NEWSFEED + MOST_RECENT).
func (f *Fetcher) FetchHomePage(ctx context.Context, cursor string, count int) ([]Post, PageInfo, error) {
	return f.FetchHomePageOrder(ctx, cursor, count, "MOST_RECENT")
}

// FetchForYouPage fetches one ranked For You home page
// (NEWSFEED + TOP_STORIES). Callers must not apply chronological
// watermark assumptions to the returned order.
func (f *Fetcher) FetchForYouPage(ctx context.Context, cursor string, count int) ([]Post, PageInfo, error) {
	return f.FetchHomePageOrder(ctx, cursor, count, "TOP_STORIES")
}

// FetchHomePageOrder fetches one NEWSFEED page with an explicit orderby.
func (f *Fetcher) FetchHomePageOrder(ctx context.Context, cursor string, count int, orderby string) ([]Post, PageInfo, error) {
	if count <= 0 {
		count = 5
	}
	if orderby == "" {
		orderby = "MOST_RECENT"
	}
	vars := homeFeedVarsOrder(cursor, count, orderby)
	body, err := f.call(ctx, QueryHomeFeed, vars)
	if err != nil {
		return nil, PageInfo{}, fmt.Errorf("home feed fetch: %w", err)
	}
	return parseFeedBody(body)
}

// FetchStoriesTrayBuckets fetches the home stories tray and returns
// its buckets (excluding the viewer's own ring). The tray carries
// only story ids; full story nodes come from the viewer prefetcher.
func (f *Fetcher) FetchStoriesTrayBuckets(ctx context.Context, buckets int) ([]StoryBucket, error) {
	if buckets <= 0 {
		buckets = 12
	}
	body, err := f.call(ctx, QueryStoriesTray, storiesTrayVars(buckets))
	if err != nil {
		return nil, fmt.Errorf("stories tray fetch: %w", err)
	}
	out, err := ParseStoriesTrayBuckets(body)
	if err != nil {
		return nil, fmt.Errorf("parse stories tray: %w", err)
	}
	return out, nil
}

// FetchStoryBucket fetches one bucket's full story nodes via the
// viewer prefetcher and parses them into deliverable posts.
func (f *Fetcher) FetchStoryBucket(ctx context.Context, bucket StoryBucket) ([]Post, error) {
	body, err := f.call(ctx, QueryStoryViewer, storyViewerVars(bucket.BucketID))
	if err != nil {
		return nil, fmt.Errorf("story bucket %s fetch: %w", bucket.BucketID, err)
	}
	posts, err := ParseStoryViewerBucket(body, bucket)
	if err != nil {
		return nil, fmt.Errorf("parse story bucket %s: %w", bucket.BucketID, err)
	}
	return posts, nil
}

// FetchStories fetches the tray and then each bucket's stories, in
// tray order, deduplicated by post id. Buckets are capped to keep one
// poll cycle bounded; a failed bucket is skipped (logged by caller
// via the returned partial results).
func (f *Fetcher) FetchStories(ctx context.Context, buckets, maxBuckets int) ([]Post, int, error) {
	tray, err := f.FetchStoriesTrayBuckets(ctx, buckets)
	if err != nil {
		return nil, 0, err
	}
	if maxBuckets > 0 && len(tray) > maxBuckets {
		tray = tray[:maxBuckets]
	}
	posts := make([]Post, 0)
	seen := map[string]bool{}
	failed := 0
	for _, bucket := range tray {
		bucketPosts, err := f.FetchStoryBucket(ctx, bucket)
		if err != nil {
			failed++
			continue
		}
		for _, post := range bucketPosts {
			if seen[post.PostID] {
				continue
			}
			seen[post.PostID] = true
			posts = append(posts, post)
		}
	}
	if len(tray) > 0 && failed >= len(tray) {
		// Every bucket failed (e.g. rotated viewer doc_id): surface
		// it instead of reading as an empty tray.
		return posts, failed, fmt.Errorf("stories: all %d buckets failed to fetch", len(tray))
	}
	return posts, failed, nil
}

func parseFeedBody(body []byte) ([]Post, PageInfo, error) {
	merged, err := MergeStreamLines(body)
	if err != nil {
		return nil, PageInfo{}, fmt.Errorf("merge feed stream: %w", err)
	}
	posts, pi, err := ParseGroupFeed(merged)
	if err != nil && len(posts) == 0 {
		// Keep raw + merged heads for diagnosis: envelope shape differs
		// between probe and production transports when this fires.
		rhead := body
		if len(rhead) > 500 {
			rhead = rhead[:500]
		}
		mhead := merged
		if len(mhead) > 300 {
			mhead = mhead[:300]
		}
		return nil, pi, fmt.Errorf("%w (raw: %s | merged: %s)", err, rhead, mhead)
	}
	return posts, pi, err
}

// FetchComments fetches one page of top-level comments for a post
// (replies flattened one level). loc is the feed location
// ("GROUP_PERMALINK" for group posts).
func (f *Fetcher) FetchComments(ctx context.Context, feedbackID, loc, cursor string) ([]Comment, PageInfo, error) {
	name := QueryComments
	if cursor != "" {
		name = QueryCommentsPage
	}
	vars := commentsVars(feedbackID, loc, cursor)
	body, err := f.call(ctx, name, vars)
	if err != nil {
		return nil, PageInfo{}, fmt.Errorf("comments fetch: %w", err)
	}
	merged, err := MergeStreamLines(body)
	if err != nil {
		return nil, PageInfo{}, fmt.Errorf("merge comments: %w", err)
	}
	return ParseComments(merged)
}

// FetchReplies fetches one page of depth-1 replies for a comment.
func (f *Fetcher) FetchReplies(ctx context.Context, feedbackID, expansionToken, loc, cursor string) ([]Comment, PageInfo, error) {
	vars := repliesVars(feedbackID, expansionToken, loc, cursor)
	body, err := f.call(ctx, QueryReplies, vars)
	if err != nil {
		return nil, PageInfo{}, fmt.Errorf("replies fetch: %w", err)
	}
	merged, err := MergeStreamLines(body)
	if err != nil {
		return nil, PageInfo{}, fmt.Errorf("merge replies: %w", err)
	}
	return ParseReplies(merged)
}

// JoinedGroup is one group the login belongs to.
type JoinedGroup struct {
	ID   string
	Name string
	URL  string
}

// FetchJoinedGroups enumerates the login's joined groups, following
// connection pagination (the first page alone can miss groups, e.g.
// "Media Streaming" beyond the left-rail first 20).
func (f *Fetcher) FetchJoinedGroups(ctx context.Context) ([]JoinedGroup, error) {
	byID := map[string]JoinedGroup{}
	cursor := ""
	for page := 0; page < 50; page++ {
		vars := joinedGroupsVars(cursor)
		body, err := f.call(ctx, QueryJoinedGroups, vars)
		if err != nil {
			return nil, fmt.Errorf("joined groups fetch: %w", err)
		}
		groups, pi, err := ParseJoinedGroupsPage(body)
		if err != nil {
			return nil, err
		}
		for _, g := range groups {
			if _, dup := byID[g.ID]; !dup {
				byID[g.ID] = g
			}
		}
		if !pi.HasNextPage || pi.EndCursor == "" || pi.EndCursor == cursor {
			break
		}
		cursor = pi.EndCursor
	}
	out := make([]JoinedGroup, 0, len(byID))
	for _, g := range byID {
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ParseJoinedGroups extracts {id,name} group nodes from a discovery
// response (tolerant walk, same heuristics as the probe).
func ParseJoinedGroups(body []byte) ([]JoinedGroup, error) {
	groups, _, err := ParseJoinedGroupsPage(body)
	return groups, err
}

// ParseJoinedGroupsPage additionally returns the connection page_info
// (end_cursor/has_next_page) found anywhere in the payload.
func ParseJoinedGroupsPage(body []byte) ([]JoinedGroup, PageInfo, error) {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		merged, mErr := MergeStreamLines(body)
		if mErr != nil {
			return nil, PageInfo{}, fmt.Errorf("unmarshal groups: %w", err)
		}
		if err := json.Unmarshal(merged, &root); err != nil {
			return nil, PageInfo{}, fmt.Errorf("unmarshal merged groups: %w", err)
		}
	}
	seen := map[string]JoinedGroup{}
	var walk func(v any, key string)
	walk = func(v any, key string) {
		switch t := v.(type) {
		case map[string]any:
			if name, _ := t["name"].(string); name != "" {
				id := firstStr(t, "id", "__id")
				if id != "" && looksLikeGroup(key, t) {
					if _, dup := seen[id]; !dup {
						seen[id] = JoinedGroup{ID: id, Name: name, URL: firstStr(t, "url", "wwwURL")}
					}
				}
			}
			for k, child := range t {
				walk(child, k)
			}
		case []any:
			for _, child := range t {
				walk(child, key)
			}
		}
	}
	walk(root, "")
	// Page info: first page_info object with end_cursor in the payload.
	var pi PageInfo
	var findPI func(v any)
	findPI = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if ec, ok := t["end_cursor"].(string); ok && ec != "" {
				if pi.EndCursor == "" {
					pi.EndCursor = ec
					pi.HasNextPage, _ = t["has_next_page"].(bool)
				}
				return
			}
			// Sorted so the cursor picked from a payload with several
			// page_info objects does not change between runs.
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				findPI(t[k])
			}
		case []any:
			for _, child := range t {
				findPI(child)
			}
		}
	}
	findPI(root)
	out := make([]JoinedGroup, 0, len(seen))
	for _, g := range seen {
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, pi, nil
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func looksLikeGroup(key string, node map[string]any) bool {
	lk := strings.ToLower(key)
	if strings.Contains(lk, "group") {
		return true
	}
	for _, fld := range []string{"group_member_count", "group_privacy", "member_count", "group_visibility"} {
		if _, ok := node[fld]; ok {
			return true
		}
	}
	if tn, _ := node["__typename"].(string); strings.Contains(tn, "Group") {
		return true
	}
	return false
}
