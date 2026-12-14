package igfeed

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mustTime(ts int64) time.Time { return time.Unix(ts, 0).UTC() }

// Synthetic fixtures shaped exactly like the documented /api/v1 responses
// (public-client lakes: dilame/instagram-private-api, instagrapi, gista).
// Live captures replace these once a local IG session exists — the field
// names here are the api/v1 contract, so shapes drop in unchanged.

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func TestParseTimelineDropsAdsAndSuggested(t *testing.T) {
	body := loadFixture(t, "timeline_page.json")
	posts, next, more, err := ParseTimeline(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(posts) != 3 {
		t.Fatalf("want 3 organic posts (ads/suggested dropped), got %d", len(posts))
	}
	if next != "CURSOR_NEXT" || !more {
		t.Errorf("pagination wrong: next=%q more=%v", next, more)
	}
	for _, p := range posts {
		if !p.Deliverable() {
			t.Errorf("parsed post not deliverable: %+v", p)
		}
		if p.AuthorName == "" || p.Permalink == "" {
			t.Errorf("post missing author/permalink: %+v", p)
		}
	}
	first := posts[0]
	if first.ID != "111" || first.AuthorName != "alice" || first.Caption != "hello world" {
		t.Errorf("first post wrong: %+v", first)
	}
	if len(first.MediaURLs) == 0 {
		t.Error("first post should carry image renditions")
	}
	// Carousel post surfaces child media.
	car := posts[2]
	if len(car.CarouselIDs) != 2 {
		t.Errorf("carousel children ids wrong: %+v", car)
	}
	if len(car.MediaURLs) == 0 {
		t.Error("carousel should surface child media")
	}
}

func TestTimelineMonotonicHelper(t *testing.T) {
	posts := []Post{
		{ID: "1", CreatedAt: mustTime(1700000300)},
		{ID: "2", CreatedAt: mustTime(1700000200)},
		{ID: "3", CreatedAt: mustTime(1700000100)},
	}
	if !IsMonotonicChronological(posts) {
		t.Error("strictly descending should be monotonic")
	}
	posts[1].CreatedAt = mustTime(1700000400)
	if IsMonotonicChronological(posts) {
		t.Error("out-of-order page must not be monotonic (ranked feed)")
	}
}

func TestParseCommentsPage(t *testing.T) {
	body := loadFixture(t, "comments_page.json")
	page, err := ParseComments(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(page.Comments) != 2 {
		t.Fatalf("want 2 comments, got %d", len(page.Comments))
	}
	if page.NextMaxID != "MAX1" || !page.HasMore || page.TotalCount != 42 {
		t.Errorf("pagination wrong: %+v", page)
	}
	c := page.Comments[0]
	if c.PK != "9001" || c.AuthorName != "bob" || c.Text != "nice shot" {
		t.Errorf("comment wrong: %+v", c)
	}
	if c.ChildCommentCount != 1 {
		t.Errorf("child count wrong: %+v", c)
	}
	if c.CreatedAt.Unix() != 1700000200 {
		t.Errorf("created_at (microseconds) not normalized: %v", c.CreatedAt)
	}
}

func TestParseChildCommentsStampsParent(t *testing.T) {
	body := loadFixture(t, "child_comments_page.json")
	replies, next, more, err := ParseChildComments(body, "9001")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(replies) != 1 || replies[0].ParentPK != "9001" {
		t.Fatalf("replies wrong: %+v", replies)
	}
	if next != "CHILD1" || !more {
		t.Errorf("child pagination wrong: next=%q more=%v", next, more)
	}
}

// Real capture 2026-12-13 (page 2, login 119808989405603): 1 organic post,
// 3 paid placements inside media_or_ad (product_type "ad" + ad_id), 2
// explore_story recommendations, plus threads/clips netego units. Only the
// organic post may survive ParseTimeline.
func TestRealTimelinePage2AdFilter(t *testing.T) {
	body := loadFixture(t, "timeline_live_page2.json")
	posts, _, _, err := ParseTimeline(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(posts) != 1 {
		t.Fatalf("want 1 organic post, got %d: %+v", len(posts), posts)
	}
	if posts[0].Sponsored {
		t.Errorf("ad leaked: %+v", posts[0])
	}
	all, _, _, err := ParseTimelineIncludingAds(body)
	if err != nil {
		t.Fatalf("parse all: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("want 4 media_or_ad units (1 organic + 3 ads), got %d", len(all))
	}
	ads := 0
	for _, p := range all {
		if p.Sponsored {
			ads++
		}
	}
	if ads != 3 {
		t.Errorf("want 3 sponsored units flagged, got %d", ads)
	}
}

// Real capture 2026-12-13 (DFT post, 38 comments): first page returns 15
// top-level comments with has_more_comments=false but
// has_more_headload_comments=true (older-newer paging via next_min_id).
func TestRealCommentsPage(t *testing.T) {
	body := loadFixture(t, "comments_live_page.json")
	page, err := ParseComments(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(page.Comments) != 15 {
		t.Fatalf("want 15 comments, got %d", len(page.Comments))
	}
	if page.TotalCount != 38 {
		t.Errorf("total count wrong: %d", page.TotalCount)
	}
	if page.HasMore {
		t.Error("first page should not report older-more via max_id")
	}
	if !page.HasMoreHead || page.NextMinID == "" {
		t.Errorf("expected headload paging via next_min_id: %+v", page)
	}
	for _, c := range page.Comments {
		if c.PK == "" || c.AuthorName == "" || c.CreatedAt.IsZero() {
			t.Errorf("comment missing core fields: %+v", c)
		}
	}
}

// Real capture 2026-12-13: pagination_source=following + variant=following.
// Five organic posts, strictly descending taken_at, no explore/suggested
// units. This is the chronological Following feed.
func TestRealTimelineFollowingChronological(t *testing.T) {
	body := loadFixture(t, "timeline_following_page1.json")
	posts, _, _, err := ParseTimeline(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(posts) != 5 {
		t.Fatalf("want 5 following posts, got %d", len(posts))
	}
	if !IsMonotonicChronological(posts) {
		t.Error("following feed must be reverse-chronological")
	}
	for _, p := range posts {
		if p.Sponsored || !p.Deliverable() {
			t.Errorf("bad post in following feed: %+v", p)
		}
	}
}

func TestVideoPostSingleRendition(t *testing.T) {
	// Live shape: image_versions2 candidates are the video poster,
	// video_versions lists the same file at several resolutions.
	// Parser must emit one image (best poster) + one video (best).
	body := []byte(`{"status":"ok","feed_items":[{"media_or_ad":{
		"pk": 999, "code": "abcDEF123", "media_type": 2, "product_type": "clips",
		"taken_at": 1797200000,
		"caption": {"text": "hello world"},
		"user": {"pk": 42, "username": "someone", "profile_pic_url": "https://cdn.example/a.jpg"},
		"image_versions2": {"candidates": [
			{"url": "https://cdn.example/poster-small.jpg", "width": 320, "height": 320},
			{"url": "https://cdn.example/poster.jpg", "width": 1080, "height": 1080}
		]},
		"video_duration": 12.5,
		"video_versions": [
			{"url": "https://cdn.example/v-low.mp4", "width": 480, "height": 854},
			{"url": "https://cdn.example/v-high.mp4", "width": 1080, "height": 1920},
			{"url": "https://cdn.example/v-mid.mp4", "width": 720, "height": 1280}
		]
	}}],"more_available":true}`)
	posts, _, _, err := ParseTimeline(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 {
		t.Fatalf("want 1 post, got %d", len(posts))
	}
	p := posts[0]
	if p.Caption != "hello world" || p.AuthorName != "someone" || p.AuthorID != "42" {
		t.Fatalf("post fields wrong: %+v", p)
	}
	if p.Permalink != "https://www.instagram.com/p/abcDEF123/" {
		t.Fatalf("permalink wrong: %q", p.Permalink)
	}
	var imgs, vids int
	for _, mu := range p.MediaURLs {
		switch mu.Kind {
		case "image":
			imgs++
			if mu.URL != "https://cdn.example/poster.jpg" {
				t.Errorf("image should be best poster, got %q", mu.URL)
			}
		case "video":
			vids++
			if mu.URL != "https://cdn.example/v-high.mp4" {
				t.Errorf("video should be best rendition, got %q", mu.URL)
			}
			if mu.DurationMS != 12500 {
				t.Errorf("duration wrong: %d", mu.DurationMS)
			}
		}
	}
	if imgs != 1 || vids != 1 {
		t.Fatalf("want 1 image + 1 video, got %d image(s), %d video(s): %+v", imgs, vids, p.MediaURLs)
	}
}

// TestCarouselKeepsEveryChildMedia: a carousel is a single post, so every
// child's media has to reach the mirror — not just the first.
func TestCarouselKeepsEveryChildMedia(t *testing.T) {
	body := []byte(`{"status":"ok","feed_items":[{"media_or_ad":{
		"pk": 4051999000000000001, "code": "CarouselAbc", "taken_at": 1797198760,
		"media_type": 8,
		"user": {"pk": 42, "username": "carouseluser", "full_name": "Carousel User"},
		"caption": {"text": "three of them"},
		"carousel_media": [
			{"pk": 11, "media_type": 1, "image_versions2": {"candidates": [
				{"url": "https://cdn.example/a1.jpg", "width": 1080, "height": 1350},
				{"url": "https://cdn.example/a2.jpg", "width": 640, "height": 800}]}},
			{"pk": 12, "media_type": 1, "image_versions2": {"candidates": [
				{"url": "https://cdn.example/b1.jpg", "width": 1080, "height": 1350}]}},
			{"pk": 13, "media_type": 2, "image_versions2": {"candidates": [
				{"url": "https://cdn.example/c-poster.jpg", "width": 720, "height": 1280}]},
			 "video_versions": [{"url": "https://cdn.example/c.mp4", "width": 720, "height": 1280}]}
		]
	}}],"next_max_id":"n1","more_available":true}`)

	posts, next, more, err := ParseTimeline(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 || next != "n1" || !more {
		t.Fatalf("posts=%d next=%q more=%v", len(posts), next, more)
	}
	got := posts[0].MediaURLs
	// One best rendition per image child, plus the video child's video.
	// The video child's poster is a rendition of the same video, not a
	// separate photo, so it is not sent twice.
	if len(got) != 3 {
		t.Fatalf("media urls = %d (%+v), want 3", len(got), got)
	}
	urls := map[string]bool{}
	for _, m := range got {
		urls[m.URL] = true
	}
	for _, want := range []string{"https://cdn.example/a1.jpg", "https://cdn.example/b1.jpg", "https://cdn.example/c.mp4"} {
		if !urls[want] {
			t.Errorf("missing media %s in %+v", want, got)
		}
	}
	if urls["https://cdn.example/c-poster.jpg"] {
		t.Error("video child's poster should not be delivered beside its video")
	}
	if len(posts[0].CarouselIDs) != 3 {
		t.Errorf("carousel ids = %v, want 3", posts[0].CarouselIDs)
	}
}

func TestParseTimelineForYouIncludesRecommendedButDropsAds(t *testing.T) {
	body := []byte(`{"status":"ok","feed_items":[
		{"media_or_ad":{"pk":1001,"code":"Followed1","media_type":1,"product_type":"feed","taken_at":1797200100,"caption":{"text":"followed"},"user":{"pk":42,"username":"followeduser"},"image_versions2":{"candidates":[{"url":"https://cdn.example/f.jpg","width":1080,"height":1080}]}}},
		{"explore_story":{"source":"rec","media_or_ad":{"pk":1002,"code":"Recommended1","media_type":2,"product_type":"clips","taken_at":1797200200,"caption":{"text":"recommended"},"user":{"pk":43,"username":"recommendeduser"},"image_versions2":{"candidates":[{"url":"https://cdn.example/r.jpg","width":1080,"height":1080}]}}}},
		{"explore_story":{"source":"adrec","media_or_ad":{"pk":1003,"code":"AdRec1","media_type":2,"product_type":"ad","ad_id":999,"taken_at":1797200300,"caption":{"text":"ad"},"user":{"pk":44,"username":"aduser"},"image_versions2":{"candidates":[{"url":"https://cdn.example/a.jpg","width":1080,"height":1080}]}}}},
		{"media_or_ad":{"pk":1004,"code":"Ad1","media_type":2,"product_type":"ad","ad_id":111,"taken_at":1797200400,"caption":{"text":"ad2"},"user":{"pk":45,"username":"aduser2"},"image_versions2":{"candidates":[{"url":"https://cdn.example/a2.jpg","width":1080,"height":1080}]}}}
	],"next_max_id":"n1","more_available":true}`)
	posts, next, more, err := ParseTimelineForYou(body)
	if err != nil {
		t.Fatal(err)
	}
	if next != "n1" || !more {
		t.Fatalf("pagination next=%q more=%v", next, more)
	}
	if len(posts) != 2 {
		t.Fatalf("want followed + recommended, no ads; got %d: %+v", len(posts), posts)
	}
	if posts[0].ID != "1001" || posts[1].ID != "1002" {
		t.Fatalf("wrong posts: %+v", posts)
	}
	for _, post := range posts {
		if post.Sponsored {
			t.Fatalf("ad leaked: %+v", post)
		}
	}
	// Followers parser must still drop the recommended unit.
	followers, _, _, err := ParseTimeline(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(followers) != 1 || followers[0].ID != "1001" {
		t.Fatalf("followers parse wrong: %+v", followers)
	}
}
