package fbfeed

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Comment is one top-level FB comment on a post. Replies are flattened onto
// the parent with ParentID set (the mirror renders one level of threading).
type Comment struct {
	ID             string // relay id, e.g. base64 "comment:<postId>_<commentId>"
	LegacyFBID     string // numeric comment id
	PostID         string // numeric post id decoded from the relay id
	ParentID       string // relay id of the parent comment ("" = top-level)
	FeedbackID     string // per-comment feedback relay id (replies query input)
	ExpansionToken string // token to page this comment's replies
	AuthorID       string
	AuthorName     string
	AuthorURL      string
	Text           string
	CreatedAt      time.Time
	// ReplyCount is the raw replies total Facebook reports for this comment.
	ReplyCount int
}

// flexString accepts a JSON string or an object with an "id" field (FB sends
// comment_direct_parent both ways depending on depth).
type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		*f = flexString(s)
		return nil
	}
	var obj struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &obj); err == nil {
		*f = flexString(obj.ID)
		return nil
	}
	return fmt.Errorf("flexString: neither string nor {id}")
}

// commentNode mirrors the comment fields in CommentListComponents responses
// (and the legacy comment_rendering_instance shape).
type commentNode struct {
	LegacyFBID  string `json:"legacy_fbid"`
	ID          string `json:"id"`
	CreatedTime int64  `json:"created_time"`
	Author      struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"author"`
	CommentDirectParent flexString `json:"comment_direct_parent"`
	Body                struct {
		Text string `json:"text"`
	} `json:"body"`
	BodyRenderer struct {
		Text string `json:"text"`
	} `json:"body_renderer"`
	Feedback struct {
		ID            string `json:"id"`
		ExpansionInfo struct {
			ExpansionToken string `json:"expansion_token"`
		} `json:"expansion_info"`
		RepliesFields struct {
			TotalCount int `json:"total_count"`
			Count      int `json:"count"`
		} `json:"replies_fields"`
		RepliesConnections []struct {
			TotalCount int `json:"total_count"`
		} `json:"replies_connections"`
		RepliesConnection *commentConnection `json:"replies_connection"`
	} `json:"feedback"`
	RepliesConnection *commentConnection `json:"replies_connection"`
}

// commentConnection is an edge list of comments (top-level or replies).
type commentConnection struct {
	Edges []struct {
		Node commentNode `json:"node"`
	} `json:"edges"`
	PageInfo PageInfo `json:"page_info"`
}

// ParseComments parses a merged CommentListComponentsRootQuery /
// CommentsListComponentsPaginationQuery response. It flattens replies one level
// deep with ParentID pointing at the top-level comment.
func ParseComments(merged []byte) ([]Comment, PageInfo, error) {
	var root struct {
		Data struct {
			Node *commentListNode `json:"node"`
		} `json:"data"`
	}
	if err := json.Unmarshal(merged, &root); err != nil {
		return nil, PageInfo{}, fmt.Errorf("unmarshal comments payload: %w", err)
	}
	if root.Data.Node == nil {
		// Deferred fragments can report an error beside a usable list, so
		// the error only decides the outcome when there is no list at all.
		if err := checkGraphQLErrors(merged); err != nil {
			return nil, PageInfo{}, err
		}
		return nil, PageInfo{}, ErrNoCommentList
	}
	out, pi := flattenCommentList(root.Data.Node), root.Data.Node.pageInfo()
	return out, pi, nil
}

type commentListNode struct {
	ID string `json:"id"`
	// Modern: node.comment_rendering_instance_for_feed_location.comments,
	// fetched via useCometUFITopLevelCommentListComponents_feedback.
	CommentRenderingInstance struct {
		Comments commentConnection `json:"comments"`
	} `json:"comment_rendering_instance_for_feed_location"`
	// Legacy direct comments connection (some surfaces).
	Comments commentConnection `json:"comments"`
	// Modern top-level list fragment: node.useCometUFITopLevelCommentListComponents_feedback
	TopLevel struct {
		Comments commentConnection `json:"comments"`
	} `json:"useCometUFITopLevelCommentListComponents_feedback"`
}

func (n *commentListNode) pageInfo() PageInfo {
	if p := n.TopLevel.Comments.PageInfo; p.EndCursor != "" || p.HasNextPage {
		return p
	}
	if p := n.CommentRenderingInstance.Comments.PageInfo; p.EndCursor != "" || p.HasNextPage {
		return p
	}
	return n.Comments.PageInfo
}

func flattenCommentList(n *commentListNode) []Comment {
	var conns []*commentConnection
	if n.TopLevel.Comments.Edges != nil {
		c := n.TopLevel.Comments
		conns = append(conns, &c)
	}
	if n.CommentRenderingInstance.Comments.Edges != nil {
		c := n.CommentRenderingInstance.Comments
		conns = append(conns, &c)
	}
	if n.Comments.Edges != nil {
		c := n.Comments
		conns = append(conns, &c)
	}
	var out []Comment
	seen := map[string]bool{}
	for _, conn := range conns {
		for _, e := range conn.Edges {
			appendComment(&out, seen, e.Node, "")
		}
	}
	return out
}

func appendComment(out *[]Comment, seen map[string]bool, cn commentNode, parent string) {
	if cn.ID == "" || seen[cn.ID] {
		return
	}
	seen[cn.ID] = true
	c := Comment{
		ID:             cn.ID,
		LegacyFBID:     cn.LegacyFBID,
		ParentID:       string(cn.CommentDirectParent),
		FeedbackID:     cn.Feedback.ID,
		ExpansionToken: cn.Feedback.ExpansionInfo.ExpansionToken,
		AuthorID:       cn.Author.ID,
		AuthorName:     cn.Author.Name,
		AuthorURL:      cn.Author.URL,
		CreatedAt:      time.Unix(cn.CreatedTime, 0).UTC(),
	}
	if c.ParentID == "" {
		c.ParentID = parent
	}
	c.PostID = decodePostID(cn.ID)
	switch {
	case cn.Body.Text != "":
		c.Text = cn.Body.Text
	case cn.BodyRenderer.Text != "":
		c.Text = cn.BodyRenderer.Text
	}
	if cn.Feedback.RepliesFields.TotalCount > 0 {
		c.ReplyCount = cn.Feedback.RepliesFields.TotalCount
	} else if len(cn.Feedback.RepliesConnections) > 0 {
		c.ReplyCount = cn.Feedback.RepliesConnections[0].TotalCount
	}
	*out = append(*out, c)
	if cn.Feedback.RepliesConnection != nil {
		for _, e := range cn.Feedback.RepliesConnection.Edges {
			appendComment(out, seen, e.Node, cn.ID)
		}
	}
	if cn.RepliesConnection != nil {
		for _, e := range cn.RepliesConnection.Edges {
			appendComment(out, seen, e.Node, cn.ID)
		}
	}
}

// ParseReplies parses a merged Depth1CommentsListPaginationQuery response:
// data.node.replies_connection edges for one parent comment.
func ParseReplies(merged []byte) ([]Comment, PageInfo, error) {
	var root struct {
		Data struct {
			Node *struct {
				RepliesConnection commentConnection `json:"replies_connection"`
			} `json:"node"`
		} `json:"data"`
	}
	if err := json.Unmarshal(merged, &root); err != nil {
		return nil, PageInfo{}, fmt.Errorf("unmarshal replies payload: %w", err)
	}
	if root.Data.Node == nil {
		// A deferred fragment can report an error beside a usable list;
		// the error decides only when no list arrived at all.
		if err := checkGraphQLErrors(merged); err != nil {
			return nil, PageInfo{}, err
		}
		return nil, PageInfo{}, ErrNoCommentList
	}
	conn := root.Data.Node.RepliesConnection
	var out []Comment
	seen := map[string]bool{}
	for _, e := range conn.Edges {
		appendComment(&out, seen, e.Node, "")
	}
	return out, conn.PageInfo, nil
}

// HasUnreadReplies reports whether a comment's reported reply total exceeds
// the replies we already have inline (i.e. a fetch would add anything).
func (c Comment) HasUnreadReplies(have int) bool {
	return c.ReplyCount > have
}

// decodePostID extracts the post id from a comment relay id of the form
// "comment:<postId>_<commentId>" (possibly base64-encoded by Relay).
func decodePostID(relayID string) string {
	id := relayID
	// Relay global ids are often base64; decode when it looks encoded.
	if strings.Contains(id, "comment:") {
		// plain text
	} else if dec, err := b64Decode(id); err == nil && strings.Contains(dec, "comment:") {
		id = dec
	}
	rest := strings.TrimPrefix(id, "comment:")
	if rest == id {
		return ""
	}
	if i := strings.Index(rest, "_"); i > 0 {
		return rest[:i]
	}
	return rest
}
