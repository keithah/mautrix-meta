package fbfeed

import (
	"os"
	"strings"
	"testing"
)

// TestParseAlbumSubattachments pins the live multi-photo shape
// (Keith: "pics arent coming up in FB groups"): album posts carry
// a bare {__typename,id} media stub at the top level and every
// photo under styles.attachment.all_subattachments.nodes[].media
// with image + viewer_image renditions. Before this fix those
// posts delivered text-only.
func TestParseAlbumSubattachments(t *testing.T) {
	body, err := os.ReadFile("testdata/album_redacted.json")
	if err != nil {
		t.Fatal(err)
	}
	posts, _, err := ParseGroupFeed(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(posts))
	}
	p := posts[0]
	if len(p.MediaItems) != 2 {
		t.Fatalf("MediaItems = %d, want 2 (album nodes): %+v", len(p.MediaItems), p.MediaItems)
	}
	seen := map[string]bool{}
	for i, mi := range p.MediaItems {
		if mi.Kind != "image" || mi.URL == "" {
			t.Fatalf("MediaItems[%d] = %+v, want image with URL", i, mi)
		}
		// The fixture's URLs are redacted placeholders; what matters is
		// that each album node contributed its own rendition rather than
		// the bare top-level media stub.
		if !strings.HasPrefix(mi.URL, "https://scontent.example/") {
			t.Fatalf("MediaItems[%d].URL = %q, want a redacted fixture rendition", i, mi.URL)
		}
		if seen[mi.URL] {
			t.Fatalf("MediaItems[%d] repeats %q: album nodes collapsed", i, mi.URL)
		}
		seen[mi.URL] = true
		if mi.Width == 0 || mi.Height == 0 {
			t.Fatalf("MediaItems[%d] missing dimensions: %+v", i, mi)
		}
	}
	if len(p.ImageURLs) != 2 {
		t.Fatalf("ImageURLs = %d, want 2", len(p.ImageURLs))
	}
}
