package igconnector

import (
	"testing"

	"maunium.net/go/mautrix/bridgev2/networkid"
)

// TestIGFeedMessageIDScoping pins per-portal scoping: bridgev2 dedups
// by (receiver, message ID), so the same IG post legitimately
// appearing in Home and For You (or Stories) must not collide — only
// feed/home keeps the bare pk (existing rooms' history).
func TestIGFeedMessageIDScoping(t *testing.T) {
	if got := igFeedMessageID("feed/home", "123"); got != networkid.MessageID("123") {
		t.Fatalf("home id = %q, want bare pk", got)
	}
	for _, portal := range []networkid.PortalID{"feed/foryou", "feed/stories"} {
		got := igFeedMessageID(portal, "123")
		want := networkid.MessageID(string(portal) + "/123")
		if got != want {
			t.Fatalf("%s id = %q, want %q", portal, got, want)
		}
	}
	// Distinct portals must not share an id for the same post.
	if igFeedMessageID("feed/home", "123") == igFeedMessageID("feed/foryou", "123") {
		t.Fatal("home and foryou collide on the same post")
	}
}
