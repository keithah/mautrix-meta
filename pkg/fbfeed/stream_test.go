package fbfeed

import (
	"testing"
)

// Synthetic streamed GroupsComet response (shape per ListeningKit capture
// 2026-10-24): chunk 0 seeds, $stream chunks carry edges, defer carries
// page_info. Second edge is a sponsored unit and must be hard-filtered.
const streamedGroupFeed = `{"data": {"node": {"__typename": "Group", "id": "111", "group_feed": {"edges": []}}}, "extensions": {"is_final": false}}
{"label": "GroupsCometFeedRegularStories_paginationGroup$stream$GroupsCometFeedRegularStories_group_group_feed", "path": ["node", "group_feed", "edges", 0], "data": {"cursor": "c0", "node": {"__typename": "Story", "post_id": "p1", "creation_time": 1792822300, "actors": [{"id": "42", "name": "Ada", "url": "https://www.facebook.com/ada"}], "message": {"text": "hello group"}, "wwwURL": "https://www.facebook.com/groups/111/posts/p1/", "feedback": {"id": "fb1", "comment_count": {"total_count": 3}}}}, "extensions": {"is_final": false}}
{"label": "GroupsCometFeedRegularStories_paginationGroup$stream$GroupsCometFeedRegularStories_group_group_feed", "path": ["node", "group_feed", "edges", 1], "data": {"cursor": "c1", "node": {"__typename": "Story", "post_id": "p2", "creation_time": 1792822200, "actors": [{"id": "43", "name": "Ad Bot"}], "message": {"text": "BUY NOW"}, "sponsored_data": {"cte_type": "SPONSORED"}}}, "extensions": {"is_final": false}}
{"label": "GroupsCometFeedRegularStories_paginationGroup$defer$GroupsCometFeedRegularStories_group_group_feed$page_info", "path": ["node", "group_feed"], "data": {"page_info": {"end_cursor": "END0", "has_next_page": true}}, "extensions": {"is_final": true}}`

const singleObjectNewsFeed = `{"data": {"viewer": {"news_feed": {"edges": [{"cursor": "n0", "node": {"__typename": "Story", "post_id": "n1", "creation_time": 1792822400, "actors": [{"id": "7", "name": "Nia"}], "message": {"text": "fresh post"}, "wwwURL": "https://www.facebook.com/n1", "feedback": {"id": "fbn1", "comment_count": {"total_count": 0}}}}], "page_info": {"end_cursor": "ENDN", "has_next_page": false}}}}}`

const nonStoryFeed = `{"data": {"node": {"group_feed": {"edges": [{"node": {"__typename": "GroupsSectionHeaderUnit"}}, {"node": {"post_id": "px", "creation_time": 1, "message": {"text": "x"}}}]}}}, "errors": null}`

func TestMergeAndParseStreamedGroupFeed(t *testing.T) {
	merged, err := MergeStreamLines([]byte(streamedGroupFeed))
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	// Hard ad filter: the sponsored unit must not survive ParseGroupFeed.
	posts, pi, err := ParseGroupFeed(merged)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(posts) != 1 {
		t.Fatalf("want 1 post after ad filter, got %d (%s)", len(posts), merged)
	}
	if posts[0].PostID != "p1" || posts[0].AuthorName != "Ada" || posts[0].Text != "hello group" {
		t.Errorf("post0 wrong: %+v", posts[0])
	}
	if posts[0].FeedbackID != "fb1" || posts[0].CommentCount != 3 {
		t.Errorf("feedback wrong: %+v", posts[0])
	}
	raw, _, err := ParseGroupFeedIncludingAds(merged)
	if err != nil {
		t.Fatalf("parse all: %v", err)
	}
	if len(raw) != 2 || !raw[1].Sponsored {
		t.Errorf("sponsored unit must be parsed and flagged before filtering: %+v", raw)
	}
	if pi.EndCursor != "END0" || !pi.HasNextPage {
		t.Errorf("page_info wrong: %+v", pi)
	}
	if !IsMonotonicChronological(posts) {
		t.Error("posts should be newest-first monotonic")
	}
}

func TestMergeSingleObjectPassthrough(t *testing.T) {
	merged, err := MergeStreamLines([]byte(singleObjectNewsFeed))
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	posts, pi, err := ParseGroupFeed(merged)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(posts) != 1 || posts[0].PostID != "n1" || posts[0].AuthorName != "Nia" {
		t.Fatalf("wrong posts: %+v", posts)
	}
	if pi.EndCursor != "ENDN" || pi.HasNextPage {
		t.Errorf("page_info wrong: %+v", pi)
	}
}

func TestNonStoryUnitSkipped(t *testing.T) {
	merged, err := MergeStreamLines([]byte(nonStoryFeed))
	if err != nil {
		t.Fatal(err)
	}
	posts, _, err := ParseGroupFeed(merged)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 || posts[0].PostID != "px" {
		t.Fatalf("want header skipped + 1 post, got %+v", posts)
	}
}

func TestAdUnitsHardFiltered(t *testing.T) {
	// Live-shaped home feed page: 2 real posts interleaved with th_dat_spo ads
	// that have no creation_time (captured 2026-12-13).
	body := `{"data":{"viewer":{"news_feed":{"edges":[]}}}}`
	_ = body
	feed := `{"data":{"viewer":{"news_feed":{"edges":[{"node":{"__typename":"Story","post_id":"ad1","th_dat_spo":{"lbl_adv_iden":"1"},"actors":[{"id":"1","name":"Genspark AI"}]}},{"node":{"__typename":"Story","post_id":"p1","creation_time":1797152891,"actors":[{"id":"2","name":"Tim"}]}},{"node":{"__typename":"Story","post_id":"ad2","th_dat_spo":{"lbl_adv_iden":"2"},"actors":[{"id":"3","name":"Navan"}]}},{"node":{"__typename":"Story","post_id":"p2","creation_time":1797152580,"actors":[{"id":"4","name":"Czine"}]}}],"page_info":{"end_cursor":"E","has_next_page":false}}}}}`
	all, _, err := ParseGroupFeedIncludingAds([]byte(feed))
	if err != nil {
		t.Fatalf("parse all: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("want 4 raw units, got %d", len(all))
	}
	kept, _, err := ParseGroupFeed([]byte(feed))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(kept) != 2 {
		t.Fatalf("want 2 posts after ad filter, got %d", len(kept))
	}
	for _, p := range kept {
		if p.Sponsored || p.PostID == "ad1" || p.PostID == "ad2" {
			t.Errorf("ad leaked through filter: %+v", p)
		}
		if p.CreationTime.Unix() <= 0 {
			t.Errorf("post without timestamp leaked: %+v", p)
		}
	}
	if !IsMonotonicChronological(all) {
		t.Error("real posts are reverse-chronological; ads should not break monotonicity")
	}
}

func TestLiveAttachmentShapes(t *testing.T) {
	// Live 2026-12-13 shapes: top-level attachments with
	// styles.attachment.media.photo_image, and videos via
	// videoDeliveryResponseFragment progressive_urls + preferred_thumbnail.
	feed := `{"data":{"node":{"group_feed":{"edges":[{"node":{"__typename":"Story","post_id":"ph1","creation_time":1797197000,"actors":[{"id":"1","name":"Ann"}],"message":{"text":"pic"},"wwwURL":"https://www.facebook.com/groups/111/posts/ph1/","feedback":{"id":"fb-ph1","comment_count":{"total_count":0}},"attachments":[{"styles":{"attachment":{"media":{"__typename":"Photo","photo_image":{"uri":"https://cdn.example/photo.jpg","width":526,"height":701}}}}}]}},{"node":{"__typename":"Story","post_id":"vi1","creation_time":1797196900,"actors":[{"id":"1","name":"Bob"}],"message":{"text":"vid"},"wwwURL":"https://www.facebook.com/groups/111/posts/vi1/","feedback":{"id":"fb-vi1","comment_count":{"total_count":0}},"attachments":[{"styles":{"attachment":{"media":{"__typename":"Video","width":1080,"height":1920,"length_in_second":40.7,"preferred_thumbnail":{"image":{"uri":"https://cdn.example/thumb.jpg"}},"videoDeliveryResponseFragment":{"videoDeliveryResponseResult":{"progressive_urls":[{"progressive_url":"https://cdn.example/video.mp4"}]}}}}}}]}}],"page_info":{"end_cursor":"E","has_next_page":false}}}}}`
	posts, _, err := ParseGroupFeed([]byte(feed))
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 2 {
		t.Fatalf("want 2 posts, got %d", len(posts))
	}
	ph := posts[0]
	if len(ph.MediaItems) != 1 || ph.MediaItems[0].Kind != "image" || ph.MediaItems[0].Width != 526 || ph.MediaItems[0].Height != 701 {
		t.Errorf("photo media wrong: %+v", ph.MediaItems)
	}
	if len(ph.ImageURLs) != 1 || ph.ImageURLs[0] != "https://cdn.example/photo.jpg" {
		t.Errorf("legacy ImageURLs wrong: %+v", ph.ImageURLs)
	}
	vi := posts[1]
	if len(vi.MediaItems) != 1 || vi.MediaItems[0].Kind != "video" {
		t.Fatalf("video media wrong: %+v", vi.MediaItems)
	}
	vm := vi.MediaItems[0]
	if vm.URL != "https://cdn.example/video.mp4" || vm.ThumbnailURL != "https://cdn.example/thumb.jpg" {
		t.Errorf("video urls wrong: %+v", vm)
	}
	if vm.DurationMS != 40700 || vm.Width != 1080 || vm.Height != 1920 {
		t.Errorf("video meta wrong: %+v", vm)
	}
	if len(vi.VideoURLs) != 1 {
		t.Errorf("legacy VideoURLs wrong: %+v", vi.VideoURLs)
	}
}

func TestLiveNestedAttachmentDeduped(t *testing.T) {
	// Same attachment at top level and under comet_sections must not
	// be delivered twice.
	feed := `{"data":{"node":{"group_feed":{"edges":[{"node":{"__typename":"Story","post_id":"d1","creation_time":1797197000,"actors":[{"id":"1","name":"Ann"}],"message":{"text":"x"},"wwwURL":"https://www.facebook.com/groups/111/posts/d1/","feedback":{"id":"fb-d1","comment_count":{"total_count":0}},"attachments":[{"styles":{"attachment":{"media":{"__typename":"Photo","photo_image":{"uri":"https://cdn.example/p.jpg","width":10,"height":20}}}}}],"comet_sections":{"content":{"story":{"attachments":[{"styles":{"attachment":{"media":{"__typename":"Photo","photo_image":{"uri":"https://cdn.example/p.jpg","width":10,"height":20}}}}}]}}}}}],"page_info":{"end_cursor":"E","has_next_page":false}}}}}`
	posts, _, err := ParseGroupFeed([]byte(feed))
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 || len(posts[0].MediaItems) != 1 {
		t.Fatalf("want 1 post with 1 deduped media item, got %+v", posts)
	}
}

// Reel media appears at top level and under comet_sections with
// different progressive rendition URLs; dedupe by media id so the
// same video is not delivered twice.
func TestReelMediaDedupedByID(t *testing.T) {
	// Reel media appears at top level and under comet_sections with
	// different progressive rendition URLs; dedupe by media id so the
	// same video is not delivered twice.
	feed := `{"data": {"viewer": {"news_feed": {"edges": [{"node": {"__typename": "Story", "post_id": "r1", "creation_time": 1797197000, "actors": [{"id": "1", "name": "Ann"}], "message": {"text": "x"}, "wwwURL": "https://www.facebook.com/reel/9/", "feedback": {"id": "fb-r1", "comment_count": {"total_count": 0}}, "attachments": [{"styles": {"attachment": {"media": {"__typename": "Video", "id": "42", "width": 720, "height": 1280, "videoDeliveryResponseFragment": {"videoDeliveryResponseResult": {"progressive_urls": [{"progressive_url": "https://cdn.example/v1.mp4?sig=a"}]}}}}}}], "comet_sections": {"content": {"story": {"attachments": [{"styles": {"attachment": {"media": {"__typename": "Video", "id": "42", "width": 720, "height": 1280, "videoDeliveryResponseFragment": {"videoDeliveryResponseResult": {"progressive_urls": [{"progressive_url": "https://cdn.example/v1.mp4?sig=b"}]}}}}}}]}}}}}], "page_info": {"end_cursor": "E", "has_next_page": false}}}}}`
	posts, _, err := ParseGroupFeed([]byte(feed))
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 || len(posts[0].MediaItems) != 1 {
		t.Fatalf("want 1 post with 1 deduped video, got %+v", posts)
	}
	if posts[0].MediaItems[0].Kind != "video" {
		t.Fatalf("want video, got %+v", posts[0].MediaItems[0])
	}
}

func TestSharedPostShareImage(t *testing.T) {
	// Forwarded/shared posts: attachment media is a
	// GenericAttachmentMedia stub; the image lives in
	// flexible_height_share_image (seen live 2026-12-14).
	feed := `{"data": {"viewer": {"news_feed": {"edges": [{"node": {"__typename": "Story", "post_id": "s1", "creation_time": 1797197000, "actors": [{"id": "1", "name": "Cloi Best"}], "message": {"text": ""}, "wwwURL": "https://www.facebook.com/cloi/posts/s1", "feedback": {"id": "fb-s1", "comment_count": {"total_count": 0}}, "attachments": [{"media": {"__typename": "GenericAttachmentMedia", "id": "abc"}, "styles": {"__typename": "StoryAttachmentShareAdStyleRender", "attachment": {"media": {"__typename": "GenericAttachmentMedia", "flexible_height_share_image": {"uri": "https://cdn.example/share.png", "width": 640, "height": 640}}}}}]}}], "page_info": {"end_cursor": "E", "has_next_page": false}}}}}`
	posts, _, err := ParseGroupFeed([]byte(feed))
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 || len(posts[0].MediaItems) != 1 || posts[0].MediaItems[0].URL != "https://cdn.example/share.png" {
		t.Fatalf("want 1 post with share image, got %+v", posts)
	}
}

// A group story whose destination is nested rather than top-level must still
// be recognised as a group post, so it never lands in the Home room.
func TestGroupStoryIdentifiedFromPermalink(t *testing.T) {
	body := []byte(`{"data":{"node":{"group_feed":{"edges":[{"node":{
		"post_id":"5550001","creation_time":1797198900,
		"permalink_url":"https://www.facebook.com/groups/123456789/posts/5550001/",
		"message":{"text":"group post with a nested destination"},
		"actors":[{"__typename":"User","id":"42","name":"Someone"}]
	}}]}}}}`)
	posts, _, err := ParseGroupFeed(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 {
		t.Fatalf("posts = %d", len(posts))
	}
	if posts[0].GroupID == "" {
		t.Fatal("group post has no GroupID: it would be delivered into the Home room")
	}
}
