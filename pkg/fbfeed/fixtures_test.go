package fbfeed

import (
	"os"
	"path/filepath"
	"testing"
)

// These fixtures are trimmed copies of real responses captured 2026-12-13 from
// the sh-meta deployment (login 614600130), with CDN URLs and prefetch blobs
// stripped. They keep the streamed chunk envelope so the merger is exercised.

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func TestRealGroupWallChronological(t *testing.T) {
	body := loadFixture(t, "groups_wall_chronological.jsonl")
	if len(SplitLines(body)) < 2 {
		t.Fatalf("fixture should be multi-chunk, got %d", len(SplitLines(body)))
	}
	merged, err := MergeStreamLines(body)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	posts, pi, err := ParseGroupFeed(merged)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(posts) != 2 {
		t.Fatalf("want 2 real posts, got %d", len(posts))
	}
	if !pi.HasNextPage || pi.EndCursor == "" {
		t.Errorf("expected a next page from a live wall, got %+v", pi)
	}
	if !IsMonotonicChronological(posts) {
		t.Error("CHRONOLOGICAL group wall should be newest-first")
	}
	for _, p := range posts {
		if p.PostID == "" || p.AuthorID == "" || p.FeedbackID == "" {
			t.Errorf("post missing core fields: %+v", p)
		}
		if p.CreationTime.Unix() <= 0 {
			t.Errorf("post missing creation_time: %+v", p)
		}
		if p.Text == "" {
			t.Errorf("post missing text: %+v", p)
		}
	}
	// Newest first: post 0 must be newer than post 1.
	if !posts[0].CreationTime.After(posts[1].CreationTime) {
		t.Errorf("posts not newest-first: %s then %s", posts[0].CreationTime, posts[1].CreationTime)
	}
}

func TestRealNewsFeedMostRecent(t *testing.T) {
	body := loadFixture(t, "newsfeed_most_recent.jsonl")
	merged, err := MergeStreamLines(body)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	posts, pi, err := ParseGroupFeed(merged)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(posts) == 0 {
		t.Fatal("want posts from news feed")
	}
	if !pi.HasNextPage {
		t.Error("live news feed should report another page")
	}
	if !IsMonotonicChronological(posts) {
		t.Error("MOST_RECENT news feed should be reverse-chronological")
	}
	for _, p := range posts {
		if p.Sponsored {
			t.Errorf("ad leaked into filtered output: %+v", p)
		}
	}
}
