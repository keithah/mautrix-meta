package feedmedia

import (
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
