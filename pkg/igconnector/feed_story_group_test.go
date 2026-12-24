package igconnector

import (
	"testing"
	"time"

	"go.mau.fi/mautrix-meta/pkg/igfeed"
)

func TestGroupIGStoryPosts(t *testing.T) {
	now := time.Now()
	post := func(id, author string, ts time.Time) igfeed.Post {
		return igfeed.Post{ID: id, AuthorID: author, CreatedAt: ts}
	}
	posts := []igfeed.Post{
		post("a1", "10", now.Add(-3*time.Hour)),
		post("b1", "20", now.Add(-2*time.Hour)),
		post("a2", "10", now.Add(-1*time.Hour)),
		post("c1", "", now.Add(-30*time.Minute)),   // anonymous: own group
		post("c2", "", now.Add(-20*time.Minute)),   // anonymous: own group
		post("x1", "30", now.Add(-10*time.Minute)), // seen below
	}
	seen := map[string]bool{"x1": true}
	groups := groupIGStoryPosts(posts, func(id string) bool { return seen[id] })
	if len(groups) != 4 {
		t.Fatalf("want 4 groups, got %d: %+v", len(groups), groups)
	}
	// Author 10's items stack together, in first-appearance order.
	if len(groups[0]) != 2 || groups[0][0].ID != "a1" || groups[0][1].ID != "a2" {
		t.Fatalf("author 10 stack wrong: %+v", groups[0])
	}
	if len(groups[1]) != 1 || groups[1][0].ID != "b1" {
		t.Fatalf("author 20 group wrong: %+v", groups[1])
	}
	if len(groups[2]) != 1 || len(groups[3]) != 1 {
		t.Fatalf("anonymous items must not stack with each other: %+v", groups[2:])
	}
}

func TestGroupIGStoryPostsSkipsUndeliverable(t *testing.T) {
	now := time.Now()
	posts := []igfeed.Post{
		{ID: "ad1", AuthorID: "10", Sponsored: true, CreatedAt: now},
		{ID: "zero", AuthorID: "10", CreatedAt: time.Time{}},
		{ID: "ok", AuthorID: "10", CreatedAt: now},
	}
	groups := groupIGStoryPosts(posts, nil)
	if len(groups) != 1 || len(groups[0]) != 1 || groups[0][0].ID != "ok" {
		t.Fatalf("want only deliverable post, got %+v", groups)
	}
}

func TestMergeIGStoryPosts(t *testing.T) {
	now := time.Now()
	post := func(id, author string, ts time.Time) igfeed.Post {
		return igfeed.Post{ID: id, AuthorID: author, CreatedAt: ts}
	}
	first := []igfeed.Post{post("a1", "10", now), post("b1", "20", now.Add(time.Second))}
	later := []igfeed.Post{post("a1", "10", now), post("a2", "10", now.Add(2*time.Second)), post("b2", "20", now.Add(3*time.Second))}
	merged := mergeIGStoryPosts(first, later)
	if len(merged) != 4 {
		t.Fatalf("merged len = %d, want 4", len(merged))
	}
	want := []string{"a1", "b1", "a2", "b2"}
	for i, id := range want {
		if merged[i].ID != id {
			t.Fatalf("merged[%d] = %s, want %s", i, merged[i].ID, id)
		}
	}
	groups := groupIGStoryPosts(merged, nil)
	if len(groups) != 2 || len(groups[0]) != 2 || groups[0][0].ID != "a1" || groups[1][0].ID != "b1" {
		t.Fatalf("unexpected groups after merge: %v", groups)
	}
}
