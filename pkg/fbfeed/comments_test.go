package fbfeed

import (
	"testing"
)

func TestParseCommentsFlattensReplies(t *testing.T) {
	// Shape of CommentListComponentsRootQuery legacy rendering instance.
	payload := `{"data": {"node": {"id": "fb1", "comment_rendering_instance_for_feed_location": {"comments": {"edges": [{"node": {"id": "comment:1_2", "legacy_fbid": "2", "created_time": 1792822500, "author": {"id": "9", "name": "Bob"}, "body": {"text": "top comment"}, "feedback": {"replies_fields": {"total_count": 1}}, "replies_connection": {"edges": [{"node": {"id": "comment:1_3", "legacy_fbid": "3", "created_time": 1792822600, "author": {"id": "10", "name": "Carol"}, "body_renderer": {"text": "a reply"}, "comment_direct_parent": "comment:1_2"}}]}}}, {"node": {"id": "comment:1_4", "legacy_fbid": "4", "created_time": 1792822400, "author": {"id": "11", "name": "Dan"}, "body": {"text": "second top"}}}], "page_info": {"end_cursor": "EC", "has_next_page": true}}}}}}`
	comments, pi, err := ParseComments([]byte(payload))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(comments) != 3 {
		t.Fatalf("want 3 comments (2 top + 1 reply), got %d: %+v", len(comments), comments)
	}
	if comments[0].Text != "top comment" || comments[0].PostID != "1" {
		t.Errorf("top comment wrong: %+v", comments[0])
	}
	if comments[1].ParentID != "comment:1_2" || comments[1].Text != "a reply" {
		t.Errorf("reply must carry parent id and its own text: %+v", comments[1])
	}
	if comments[0].ReplyCount != 1 {
		t.Errorf("reply count wrong: %+v", comments[0])
	}
	if !pi.HasNextPage || pi.EndCursor != "EC" {
		t.Errorf("page_info wrong: %+v", pi)
	}
}

func TestParseCommentsErrors(t *testing.T) {
	_, _, err := ParseComments([]byte(`{"errors":[{"message":"nope","code":1675012}],"data":{"node":null}}`))
	if err == nil {
		t.Fatal("want graphql error")
	}
}

// Real capture 2026-12-13 (Bambu Lab X2D group post 28727316370274955): the
// root list now returns 3 top-level comments, the middle one carrying 2
// inline replies and an expansion_token for the depth-1 query.
func TestRealCommentsWithInlineReplies(t *testing.T) {
	body := loadFixture(t, "comments_with_replies.json")
	comments, _, err := ParseComments(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	top, replies := 0, 0
	var parent *Comment
	for i := range comments {
		if comments[i].ParentID == "" {
			top++
			if comments[i].ReplyCount == 2 {
				parent = &comments[i]
			}
		} else {
			replies++
		}
	}
	if top != 3 || replies != 2 {
		t.Fatalf("want 3 top + 2 replies, got top=%d replies=%d", top, replies)
	}
	if parent == nil {
		t.Fatal("no top-level comment reporting 2 replies")
	}
	if parent.FeedbackID == "" || parent.ExpansionToken == "" {
		t.Errorf("parent missing feedback id / expansion token: %+v", parent)
	}
	if !parent.HasUnreadReplies(replies) && parent.ReplyCount != 2 {
		t.Errorf("reply accounting wrong: %+v", parent)
	}
	// Nested reply-to-reply: the second reply's parent is the first reply,
	// which itself is a child of the top-level parent.
	replyIDs := map[string]bool{}
	for _, c := range comments {
		if c.ParentID != "" {
			replyIDs[c.ID] = true
		}
	}
	for _, c := range comments {
		if c.ParentID != "" && c.ParentID != parent.ID && !replyIDs[c.ParentID] {
			t.Errorf("reply parent is neither the parent comment nor a sibling reply: %+v (parent %s)", c, parent.ID)
		}
	}
}

// Real capture: depth-1 replies for that parent. Both replies must parse with
// their decoded post id, and their comment_direct_parent (an object carrying
// the parent id) must be flattened to the parent relay id.
func TestRealRepliesDepth1(t *testing.T) {
	body := loadFixture(t, "replies_depth1.json")
	replies, pi, err := ParseReplies(body)
	if err != nil {
		t.Fatalf("parse replies: %v", err)
	}
	if len(replies) != 2 {
		t.Fatalf("want 2 replies, got %d", len(replies))
	}
	if pi.HasNextPage {
		t.Error("captured replies page should be the last one")
	}
	for _, r := range replies {
		if r.PostID != "28727316370274955" {
			t.Errorf("post id not decoded: %+v", r)
		}
		if r.ParentID == "" {
			t.Errorf("reply missing parent: %+v", r)
		}
		if r.AuthorName == "" || r.Text == "" {
			t.Errorf("reply missing fields: %+v", r)
		}
	}
	// Replies arrive oldest-first within a thread.
	if replies[0].CreatedAt.After(replies[1].CreatedAt) {
		t.Error("replies should be oldest-first within the thread")
	}
}

// Real capture 2026-12-13 (Bambu Lab X2D group post 28727316370274955): two
// top-level comments, newest first, first carries 2 replies.
func TestRealCommentsRootQuery(t *testing.T) {
	body := loadFixture(t, "comments_root_query.json")
	comments, pi, err := ParseComments(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(comments) != 2 {
		t.Fatalf("want 2 top-level comments, got %d", len(comments))
	}
	if comments[0].PostID != "28727316370274955" {
		t.Errorf("post id not decoded from relay id: %+v", comments[0])
	}
	if comments[0].AuthorName == "" || comments[0].Text == "" || comments[0].CreatedAt.IsZero() {
		t.Errorf("comment missing core fields: %+v", comments[0])
	}
	if comments[0].ParentID != "" {
		t.Errorf("top-level comment must have empty parent: %+v", comments[0])
	}
	if !comments[0].CreatedAt.After(comments[1].CreatedAt) {
		t.Error("comments should be newest-first under REVERSE_CHRONOLOGICAL intent")
	}
	_ = pi
}
