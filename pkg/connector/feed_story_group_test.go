package connector

import (
	"testing"
	"time"

	"go.mau.fi/mautrix-meta/pkg/fbfeed"
)

func TestGroupFBStoryPosts(t *testing.T) {
	now := time.Now()
	post := func(id, author string, ts time.Time) fbfeed.Post {
		return fbfeed.Post{PostID: id, AuthorID: author, CreationTime: ts}
	}
	posts := []fbfeed.Post{
		post("a1", "10", now.Add(-3*time.Hour)),
		post("b1", "20", now.Add(-2*time.Hour)),
		post("a2", "10", now.Add(-1*time.Hour)),
		post("c1", "", now.Add(-30*time.Minute)),
		post("c2", "", now.Add(-20*time.Minute)),
		post("x1", "30", now.Add(-10*time.Minute)),
	}
	seen := map[string]bool{"x1": true}
	groups := groupFBStoryPosts(posts, func(id string) bool { return seen[id] })
	if len(groups) != 4 {
		t.Fatalf("want 4 groups, got %d: %+v", len(groups), groups)
	}
	if len(groups[0]) != 2 || groups[0][0].PostID != "a1" || groups[0][1].PostID != "a2" {
		t.Fatalf("author 10 stack wrong: %+v", groups[0])
	}
	if len(groups[1]) != 1 || groups[1][0].PostID != "b1" {
		t.Fatalf("author 20 group wrong: %+v", groups[1])
	}
	if len(groups[2]) != 1 || len(groups[3]) != 1 {
		t.Fatalf("anonymous items must not stack with each other: %+v", groups[2:])
	}
}

func TestGroupFBStoryPostsSkipsUndeliverable(t *testing.T) {
	now := time.Now()
	posts := []fbfeed.Post{
		{PostID: "ad1", AuthorID: "10", Sponsored: true, CreationTime: now},
		{PostID: "zero", AuthorID: "10"},
		{PostID: "ok", AuthorID: "10", CreationTime: now},
	}
	groups := groupFBStoryPosts(posts, nil)
	if len(groups) != 1 || len(groups[0]) != 1 || groups[0][0].PostID != "ok" {
		t.Fatalf("want only deliverable post, got %+v", groups)
	}
}
