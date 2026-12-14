package feedmedia

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
)

// TestMergeCaptionShape pins the sh-twitter media-caption contract:
// after merging, the media part must keep FileName=<filename> and
// Body=<caption text>. The old hand-rolled shape (FileName="",
// Body=caption) is destroyed by EnsureHasHTML in bridgev2, which
// moves Body into FileName and blanks Body + FormattedBody — that's
// why feed posts showed media with no text/profile/link.
func TestMergeCaptionShape(t *testing.T) {
	mediaPart := &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType:  event.MsgImage,
			Body:     "4051568131261462497.jpg",
			FileName: "4051568131261462497.jpg",
		},
	}
	textPart := &bridgev2.ConvertedMessagePart{
		ID:   networkid.PartID("text"),
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType:       event.MsgText,
			Body:          "(profile) https://www.instagram.com/apollobrown/ (link) https://www.instagram.com/p/Dc6p5o0sK6Q/\nreal caption here",
			Format:        event.FormatHTML,
			FormattedBody: `<a href="https://www.instagram.com/apollobrown/">(profile)</a> <a href="https://www.instagram.com/p/Dc6p5o0sK6Q/">(link)</a><br>real caption here`,
		},
	}
	merged := bridgev2.MergeCaption(textPart, mediaPart)
	if merged.Content.FileName == "" {
		t.Fatal("FileName blanked — EnsureHasHTML would wipe the caption")
	}
	if merged.Content.Body != textPart.Content.Body {
		t.Fatalf("Body = %q, want caption text %q", merged.Content.Body, textPart.Content.Body)
	}
	if merged.Content.FormattedBody != textPart.Content.FormattedBody {
		t.Fatalf("FormattedBody = %q, want %q", merged.Content.FormattedBody, textPart.Content.FormattedBody)
	}
	if merged.Content.GetCaption() == "" {
		t.Fatal("GetCaption empty — clients would show no text under the media")
	}
	merged.Content.EnsureHasHTML()
	if merged.Content.Body == "" || merged.Content.FormattedBody == "" {
		t.Fatalf("EnsureHasHTML wiped caption: body=%q formatted=%q", merged.Content.Body, merged.Content.FormattedBody)
	}
}

func TestDownloadUserAgentOverride(t *testing.T) {
	var gotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.Write([]byte("x"))
	}))
	defer srv.Close()
	if _, _, err := Download(context.Background(), srv.URL, Options{UserAgent: "Instagram 275.0.0.27.98 Android"}); err != nil {
		t.Fatal(err)
	}
	if gotUA != "Instagram 275.0.0.27.98 Android" {
		t.Fatalf("UA = %q, want override", gotUA)
	}
	// Default UA when unset.
	if _, _, err := Download(context.Background(), srv.URL, Options{}); err != nil {
		t.Fatal(err)
	}
	if gotUA == "" || gotUA == "Instagram 275.0.0.27.98 Android" {
		t.Fatalf("default UA = %q, want feed-mirror default", gotUA)
	}
}

func TestExtForFallback(t *testing.T) {
	if got := extFor("image/jpeg", ""); got != ".jpg" {
		t.Fatalf("jpeg ext = %q", got)
	}
	if got := extFor("video/mp4", ""); got != ".mp4" {
		t.Fatalf("mp4 ext = %q", got)
	}
	if got := extFor("application/octet-stream", "photo.png"); got != ".png" {
		t.Fatalf("hint ext = %q, want .png", got)
	}
	if got := extFor("application/octet-stream", "noext"); got != ".bin" {
		t.Fatalf("unknown ext = %q, want .bin", got)
	}
	if got := extFor("", ""); got != ".bin" {
		t.Fatalf("empty ext = %q, want .bin", got)
	}
}

func TestDownloadSizeCapAndStatus(t *testing.T) {
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("0123456789"))
	}))
	defer big.Close()
	ctx := context.Background()
	if _, _, err := Download(ctx, big.URL, Options{MaxBytes: 4}); err == nil {
		t.Fatal("expected size-cap error")
	}
	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer notFound.Close()
	if _, _, err := Download(ctx, notFound.URL, Options{}); err == nil {
		t.Fatal("expected non-200 error")
	}
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte("jpegbytes"))
	}))
	defer okSrv.Close()
	data, mime, err := Download(ctx, okSrv.URL, Options{})
	if err != nil || string(data) != "jpegbytes" || mime != "image/jpeg" {
		t.Fatalf("data=%q mime=%q err=%v", data, mime, err)
	}
	if got := (Options{}).maxBytes(); got != 100<<20 {
		t.Fatalf("default cap = %d, want 100MiB", got)
	}
}
