package metaid

import "maunium.net/go/mautrix/bridgev2/networkid"

// Feed portal kinds. The portal ID is "feed/<kind>[/<sub>]" in the
// connector's feed namespace (Receivers isolate logins).
const (
	FeedKindHome  = "home"
	FeedKindGroup = "group"
)

// FeedPortalMetadata is stored on feed-mirror portals only.
// Poll state is kept here (not in the connector's custom DB tables) so
// bridgev2's portal metadata round-trip owns persistence; the poller
// saves after each successful cycle.
type FeedPortalMetadata struct {
	// Kind is "home" or "group".
	Kind string `json:"kind"`
	// GroupID is the FB group id for kind=group portals ("" for home).
	GroupID string `json:"group_id,omitempty"`
	// GroupName is the room display name suffix for group portals.
	GroupName string `json:"group_name,omitempty"`

	// LastPostID is the newest bridged post id (watermark): on the next
	// poll, delivery stops once a fetched page reaches a post older than
	// this. Empty means nothing has been bridged yet.
	LastPostID string `json:"last_post_id,omitempty"`
	// LastPostTimeMS mirrors LastPostID as a timestamp so ordering
	// comparisons survive id-format differences between platforms.
	LastPostTimeMS int64 `json:"last_post_time_ms,omitempty"`
	// NextCursor is the pagination cursor to continue a capped catch-up
	// scan from ("" when the last scan completed).
	NextCursor string `json:"next_cursor,omitempty"`
	// CatchingUp records that the last scan stopped at the page cap with
	// more available; the next poll resumes from NextCursor.
	CatchingUp bool `json:"catching_up,omitempty"`

	// LastError is the most recent poll failure (for the management room
	// notice), cleared on success.
	LastError string `json:"last_error,omitempty"`
	// Disabled stops polling this portal (management command).
	Disabled bool `json:"disabled,omitempty"`
	// CatchUpFloorID/MS hold the watermark as it was when catch-up
	// began. The pages still to walk are older than the watermark that
	// delivery advances, so filtering has to use the floor: against the
	// live watermark every one of them looks already seen.
	CatchUpFloorID string `json:"catchup_floor_id,omitempty"`
	CatchUpFloorMS int64  `json:"catchup_floor_ms,omitempty"`
	// CatchUpRounds counts consecutive catch-up polls, so a first-ever
	// scan cannot walk an entire wall while newer posts wait behind it.
	CatchUpRounds int `json:"catchup_rounds,omitempty"`
	// CatchUpFloorSet distinguishes a floor of "nothing bridged yet"
	// (empty id, zero time) from "no floor recorded".
	CatchUpFloorSet bool `json:"catchup_floor_set,omitempty"`
	// Archived records that this room has been moved out of the Beeper
	// inbox, so placement only un-archives on a real transition.
	Archived bool `json:"archived,omitempty"`

	// LastPolledMS is the last successful poll time (ms), used to
	// stagger portals across the poll cycle instead of bursting all
	// walls at once.
	LastPolledMS int64 `json:"last_polled_ms,omitempty"`

	// PlacementOverride is set by !fb feed inbox/space and wins over
	// feed.group_inbox_ids. "
	// inbox" = in the main inbox: space-child of the personal-filtering
	// space, unmuted, un-archived. "space" = in the FB space but out of
	// the inbox: archived and muted by default. Empty = follow config.
	PlacementOverride string `json:"placement_override,omitempty"`
	// PlacementInit records that the initial archive/un-archive has run,
	// so rooms archived by an earlier build are repaired exactly once.
	PlacementInit bool `json:"placement_init,omitempty"`
	// BridgeMuted records that the default mute was applied by this
	// bridge, so only that mute is ever cleared again.
	BridgeMuted bool `json:"bridge_muted,omitempty"`
}

// FeedPortalID builds the portal ID for a feed portal.
func FeedPortalID(kind, sub string) networkid.PortalID {
	if sub != "" {
		return networkid.PortalID("feed/" + kind + "/" + sub)
	}
	return networkid.PortalID("feed/" + kind)
}

// IsFeedPortalID reports whether a portal ID is in the feed namespace.
func IsFeedPortalID(id networkid.PortalID) bool {
	s := string(id)
	return s == "feed/home" || len(s) > len("feed/group/") && s[:len("feed/group/")] == "feed/group/"
}

// ParseFeedPortal extracts (kind, sub) from a feed portal ID.
func ParseFeedPortal(id networkid.PortalID) (kind, sub string, ok bool) {
	s := string(id)
	if s == "feed/home" {
		return FeedKindHome, "", true
	}
	const gp = "feed/group/"
	if len(s) > len(gp) && s[:len(gp)] == gp {
		return FeedKindGroup, s[len(gp):], true
	}
	return "", "", false
}

// MaxCatchUpRounds bounds how many poll cycles a catch-up may take.
// Each cycle delivers up to three pages, so this still reaches back a
// long way, but a mirror is a mirror of now: after the cap the scan
// restarts at the newest page instead of crawling the whole wall first.
const MaxCatchUpRounds = 5

// ScanStart picks the cursor to resume from and the watermark to filter
// against for one feed scan. While catching up, both come from the state
// recorded when catch-up began: the pages still to walk are older than the
// watermark that delivery advances, so filtering against the live value
// would treat every one of them as already delivered. A floor of "nothing
// bridged yet" is recorded explicitly (CatchUpFloorSet) so it is not
// mistaken for a missing floor.
func (m *FeedPortalMetadata) ScanStart() (cursor, floorKey string, floorMS int64) {
	if m == nil || !m.CatchingUp {
		if m == nil {
			return "", "", 0
		}
		return "", m.LastPostID, m.LastPostTimeMS
	}
	if m.CatchUpFloorSet {
		return m.NextCursor, m.CatchUpFloorID, m.CatchUpFloorMS
	}
	return m.NextCursor, m.LastPostID, m.LastPostTimeMS
}
