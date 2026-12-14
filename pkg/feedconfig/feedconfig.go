// feedconfig holds the deployment-wide feed settings shared by the FB and
// IG connectors: whether feed rooms mirror at all, and the poll cadence.
// Per-room behaviour (enabled groups, authored target) lives in portal
// metadata instead (see metaid.FeedPortalMetadata).
package feedconfig

import (
	"strings"
	"time"
)

// FeedConfig configures the chronological feed mirror rooms. Disabled
// unless explicitly enabled.
type FeedConfig struct {
	// Enabled turns the feed mirror on for every login on this bridge.
	Enabled bool `yaml:"enabled"`
	// PollIntervalSecs is the poll cadence (0 = 900s default: 15 min.
	// A 2-minute burst cadence across every wall reads as automation
	// and correlates with Meta invalidating the FB cookie session.)
	PollIntervalSecs int `yaml:"poll_interval_secs"`

	// DocID overrides for the FB GraphQL queries. Meta rotates doc_ids;
	// left empty, the built-in defaults are used. Format is
	// "Name=doc_id,Name=doc_id" or a single "Name=doc_id". Kept as one
	// string so the upgrader can copy it without a nested section per
	// query; parsed by fbfeed.
	DocIDs string `yaml:"doc_ids"`

	// GroupIDs lists FB group ids to mirror from startup (FB only),
	// comma-separated "id=name" pairs, e.g.
	// "628613391012232=Concert Raptors Northwest!,1061868000518151=Bay Escape".
	// Rooms are ensured at poller start (muted + space-only). Empty =
	// only rooms created via !fb feed group commands poll.
	GroupIDs string `yaml:"group_ids"`

	// GroupInboxIDs lists FB group ids whose rooms live in the main
	// inbox (InSpace=true, unmuted) instead of space-only + muted.
	// Comma-separated bare ids. Every other group room stays muted
	// and out of the inbox (visible only inside the FB space).
	GroupInboxIDs string `yaml:"group_inbox_ids"`
}

// GroupInInbox reports whether a group feed room belongs in the main
// inbox (see GroupInboxIDs).
func (c *FeedConfig) GroupInInbox(groupID string) bool {
	if c == nil || strings.TrimSpace(c.GroupInboxIDs) == "" {
		return false
	}
	for _, part := range strings.Split(c.GroupInboxIDs, ",") {
		if strings.TrimSpace(part) == groupID {
			return true
		}
	}
	return false
}

// Interval returns the poll interval with the default applied.
func (c *FeedConfig) Interval() time.Duration {
	if c == nil || c.PollIntervalSecs <= 0 {
		return 900 * time.Second
	}
	return time.Duration(c.PollIntervalSecs) * time.Second
}
