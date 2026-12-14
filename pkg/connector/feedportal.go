package connector

import (
	"context"
	"fmt"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/util/ptr"

	"go.mau.fi/mautrix-meta/pkg/fbfeed"
	"go.mau.fi/mautrix-meta/pkg/messagix"
	"go.mau.fi/mautrix-meta/pkg/messagix/graphql"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

// fbFeedTransport adapts the messagix client to fbfeed.Transport.
type fbFeedTransport struct{ cli *messagix.Client }

func (t fbFeedTransport) FetchGraphQL(ctx context.Context, doc graphql.GraphQLDoc, name string, variables map[string]any) ([]byte, error) {
	if t.cli == nil {
		return nil, fmt.Errorf("messagix client not available (logged out?)")
	}
	_, body, err := t.cli.GetHTTP().MakeGraphQLRequestWithDoc(ctx, name, doc, variables)
	if err != nil {
		return nil, err
	}
	return body, nil
}

// fbFeedFetcher builds the fbfeed.Fetcher for this login. Feed GraphQL
// needs the HTTP configs (fb_dtsg/lsd) that LoadMessagesPage populates;
// the cached-reconnect path skips it, so warm up once here (best-effort:
// a warm-up failure surfaces as the fetch error, same as before).
func (m *MetaClient) fbFeedFetcher() *fbfeed.Fetcher {
	m.ensureMessagixClient()
	if m.Client != nil && m.feedWarmed.CompareAndSwap(false, true) {
		if _, _, err := m.Client.LoadMessagesPage(context.Background()); err != nil {
			m.UserLogin.Log.Debug().Err(err).Msg("FB feed warm-up (LoadMessagesPage) failed; continuing")
			m.feedWarmed.Store(false)
		}
	}
	return &fbfeed.Fetcher{
		Transport: fbFeedTransport{cli: m.Client},
		Docs:      fbfeed.ParseDocOverrides(m.Main.Config.Feed.DocIDs),
	}
}

// feedName returns the room name for a feed portal.
func feedName(meta *metaid.FeedPortalMetadata) string {
	switch meta.Kind {
	case metaid.FeedKindGroup:
		if meta.GroupName != "" {
			return "FB Group: " + meta.GroupName
		}
		return "FB Group " + meta.GroupID
	case metaid.FeedKindForYou:
		return "fb - for you"
	case metaid.FeedKindStories:
		return "fb - stories"
	default:
		return "fb - followers recent"
	}
}

func feedTopic(meta *metaid.FeedPortalMetadata) string {
	switch meta.Kind {
	case metaid.FeedKindGroup:
		return "Chronological Facebook group wall (no ads). Read-only feed room."
	case metaid.FeedKindForYou:
		return "Ranked Facebook For You feed (no ads). Read-only feed room."
	case metaid.FeedKindStories:
		return "Facebook stories from people you follow (ranked tray, no ads). Read-only feed room."
	default:
		return "Chronological Facebook followers recent feed (most recent, no ads). Read-only feed room."
	}
}

// feedGroupInInbox resolves effective placement: a per-room command
// override (PlacementOverride) wins over feed.group_inbox_ids.
func (m *MetaClient) feedGroupInInbox(meta *metaid.FeedPortalMetadata) bool {
	if meta == nil {
		return false
	}
	switch meta.PlacementOverride {
	case metaid.PlacementInbox:
		return true
	case metaid.PlacementSpace:
		return false
	}
	return m.Main.Config.Feed.GroupInInbox(meta.GroupID)
}

// feedChatInfo builds static room info for a feed portal.
func (m *MetaClient) feedChatInfo(meta *metaid.FeedPortalMetadata) *bridgev2.ChatInfo {
	name := feedName(meta)
	topic := feedTopic(meta)
	roomType := database.RoomTypeDefault
	icon := &bridgev2.Avatar{MXC: id.ContentURIString("mxc://maunium.net/ygtkteZsXnGJLJHRchUwYWak")}
	members := bridgev2.ChatMemberMap{}
	if m.UserLogin != nil {
		members.Set(bridgev2.ChatMember{
			EventSender: bridgev2.EventSender{IsFromMe: true},
			Membership:  event.MembershipJoin,
		})
	}
	userLocal := &bridgev2.UserLocalPortalInfo{}
	if meta.Kind == metaid.FeedKindGroup && !m.feedGroupInInbox(meta) {
		// Space-only group rooms are archived by the placement assert
		// in ensureFeedPortal right after creation (and after the
		// space link below it) — not via DoneOnCreate here, which
		// archived before the space link existed and could strand
		// the room outside both inbox and space.
		// Group rooms are muted by default (applied on create only;
		// later user unmutes are respected) — hundreds of groups must
		// not buzz the inbox. Inbox-listed groups stay unmuted.
		userLocal.MutedUntil = ptr.Ptr(event.MutedForever)
	}
	return &bridgev2.ChatInfo{
		Name:   &name,
		Avatar: icon,
		Topic:  &topic,
		Type:   &roomType,
		// Feed rooms are mirrors of posts that arrive from now on;
		// there is no history fetch behind this portal.
		CanBackfill:    false,
		MessageRequest: ptr.Ptr(false),
		Members: &bridgev2.ChatMemberList{
			IsFull:           false,
			TotalMemberCount: 1,
			MemberMap:        members,
		},
		UserLocal: userLocal,
	}
}

// ensureFeedGroupSpaceChild makes sure the room is a child of the
// personal-filtering (FB) space. Space membership is what keeps the
// room reachable in the space view; the inbox is controlled
// separately by archiving (see archiveFeedGroup), because
// InSpace=false alone does NOT hide a room from Beeper's inbox.
// ensureFeedGroupSpaceChild reports whether the room is (now) a child
// of the FB space. Placement must not archive a space-only room whose
// link failed: it would vanish from both inbox and space.
func (m *MetaClient) ensureFeedGroupSpaceChild(ctx context.Context, portal *bridgev2.Portal) bool {
	if portal.MXID == "" || m.UserLogin == nil {
		return false
	}
	spaceRoom, err := m.UserLogin.GetSpaceRoom(ctx)
	if err != nil || spaceRoom == "" {
		return false
	}
	ars, ok := m.Main.Bridge.Matrix.(bridgev2.MatrixConnectorWithArbitraryRoomState)
	if !ok {
		return false
	}
	evt, err := ars.GetStateEvent(ctx, spaceRoom, event.StateSpaceChild, portal.MXID.String())
	if err == nil && evt != nil {
		if sc, ok := evt.Content.Parsed.(*event.SpaceChildEventContent); ok && sc != nil && len(sc.Via) > 0 {
			return true // already a child
		}
	}
	content := &event.Content{Parsed: &event.SpaceChildEventContent{
		Via: []string{m.Main.Bridge.Matrix.ServerName()},
	}}
	if _, err := m.Main.Bridge.Bot.SendState(ctx, spaceRoom, event.StateSpaceChild, portal.MXID.String(), content, time.Now()); err != nil {
		m.UserLogin.Log.Warn().Err(err).Str("portal", string(portal.PortalKey.ID)).Msg("fill: failed to re-add feed group to space")
		return false
	}
	return true
}

// archiveFeedGroup hides a group room from Beeper's inbox while
// leaving it in the FB space. Beeper un-archives a chat when a new
// message arrives, so this is re-asserted after every delivery.
// archiveFeedGroup reports whether MarkAsDone succeeded; placement
// flags advance only on success so a failed archive retries next poll.
func (m *MetaClient) archiveFeedGroup(ctx context.Context, portal *bridgev2.Portal) bool {
	if portal.MXID == "" {
		return false
	}
	dp := m.UserLogin.User.DoublePuppet(ctx)
	if dp == nil {
		return false
	}
	md, ok := dp.(bridgev2.MarkAsDoneMatrixAPI)
	if !ok {
		return false
	}
	if err := md.MarkAsDone(ctx, portal.MXID); err != nil {
		m.UserLogin.Log.Warn().Err(err).Str("portal", string(portal.PortalKey.ID)).Msg("fill: failed to archive feed group room")
		return false
	}
	return true
}

// unarchiveFeedGroup pulls a group room back into the inbox.
// MarkUnread moves an archived chat into the inbox; it is only called
// on explicit placement changes, never every poll.
func (m *MetaClient) unarchiveFeedGroup(ctx context.Context, portal *bridgev2.Portal) bool {
	if portal.MXID == "" {
		return false
	}
	dp := m.UserLogin.User.DoublePuppet(ctx)
	if dp == nil {
		return false
	}
	if err := dp.MarkUnread(ctx, portal.MXID, true); err != nil {
		m.UserLogin.Log.Warn().Err(err).Str("portal", string(portal.PortalKey.ID)).Msg("fill: failed to unarchive feed group room")
		return false
	}
	return true
}

// assertFeedGroupPlacementAfterPoll re-archives a space-only group room
// once a poll cycle has finished delivering. The per-post assert in
// deliverFBPost fires when the post lands, but comment parts queued
// during the same delivery can land afterwards and un-archive the room
// again; this final assert closes that window.
func (m *MetaClient) assertFeedGroupPlacementAfterPoll(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata) {
	if meta == nil || meta.Kind != metaid.FeedKindGroup {
		return
	}
	m.assertFeedGroupPlacementNow(ctx, portal, meta)
}

// assertFeedGroupPlacement re-asserts per-group placement on every
// poll/ensure. Cheap: one row read, writes only when wrong.
func (m *MetaClient) assertFeedGroupPlacement(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata) {
	// Space membership is unconditional now and the inbox is controlled
	// by archiving, so a single assert per poll is enough: a delayed
	// duplicate only spawned a goroutine per room per cycle.
	m.assertFeedGroupPlacementNow(ctx, portal, meta)
}

func (m *MetaClient) assertFeedGroupPlacementNow(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata) {
	up, err := m.Main.Bridge.DB.UserPortal.Get(ctx, m.UserLogin.UserLogin, portal.PortalKey)
	if err != nil || up == nil {
		return
	}
	inInbox := m.feedGroupInInbox(meta)
	spaceLinked := m.ensureFeedGroupSpaceChild(ctx, portal)
	changed := false
	metaChanged := false
	// Every group room belongs to the FB space now: archive (below)
	// is what keeps a room out of the inbox, so space membership is
	// unconditional and bridgev2 won't fight this flag.
	if up.InSpace == nil || !*up.InSpace {
		inSpace := true
		up.InSpace = &inSpace
		changed = true
	}
	if inInbox {
		// Clear only the mute this bridge applied itself; a mute the
		// user set is theirs to keep (it carries no BridgeMuted flag).
		if meta.BridgeMuted {
			up.MutedUntil = bridgev2.Unmuted
			changed = true
			meta.BridgeMuted = false
			metaChanged = true
			if dp := m.UserLogin.User.DoublePuppet(ctx); dp != nil && portal.MXID != "" {
				_ = dp.MuteRoom(ctx, portal.MXID, bridgev2.Unmuted)
			}
		}
		// Un-archive on a real transition, and once for rooms archived by
		// an earlier build (which never recorded the flag). Repeating it
		// every poll would keep the room permanently unread.
		if meta.Archived || !meta.PlacementInit {
			// Only advance the flags once the unarchive landed;
			// otherwise the next poll must retry instead of
			// believing the room is already in the inbox.
			if m.unarchiveFeedGroup(ctx, portal) {
				meta.Archived = false
				meta.PlacementInit = true
				metaChanged = true
			}
		}
	} else {
		// Mute by default, but only when no mute state was ever
		// written: a room the user unmuted must not be re-muted on
		// every poll.
		if up.MutedUntil.IsZero() {
			up.MutedUntil = event.MutedForever
			meta.BridgeMuted = true
			metaChanged = true
			changed = true
			if dp := m.UserLogin.User.DoublePuppet(ctx); dp != nil && portal.MXID != "" {
				_ = dp.MuteRoom(ctx, portal.MXID, event.MutedForever)
			}
		}
		// Out of the inbox: archive (Beeper's own inbox control). A new
		// message un-archives a chat, so this repeats every poll. But
		// never archive a room whose space link just failed: it would
		// be reachable from neither surface until a later assert
		// repairs the link. Leave flags untouched so the next poll
		// retries both steps.
		if spaceLinked && m.archiveFeedGroup(ctx, portal) {
			if !meta.Archived || !meta.PlacementInit {
				meta.Archived = true
				meta.PlacementInit = true
				metaChanged = true
			}
		}
	}
	if changed {
		if err := m.Main.Bridge.DB.UserPortal.Put(ctx, up); err != nil {
			m.UserLogin.Log.Warn().Err(err).Str("portal", string(portal.PortalKey.ID)).Msg("fill: failed to save feed group placement")
		} else {
			m.UserLogin.Log.Debug().
				Str("portal", string(portal.PortalKey.ID)).
				Bool("in_inbox", inInbox).
				Bool("in_space", up.InSpace != nil && *up.InSpace).
				Time("muted_until", up.MutedUntil).
				Bool("archived", meta.Archived).
				Msg("fill: applied feed group placement")
		}
	}
	if metaChanged {
		if err := portal.Save(ctx); err != nil {
			m.UserLogin.Log.Warn().Err(err).Str("portal", string(portal.PortalKey.ID)).Msg("fill: failed to save feed portal placement flag")
		}
	}
}

// ensureFeedPortal gets/creates a feed portal row + room for this login.
func (m *MetaClient) ensureFeedPortal(ctx context.Context, kind, sub, groupName string) (*bridgev2.Portal, *metaid.FeedPortalMetadata, error) {
	key := networkid.PortalKey{ID: metaid.FeedPortalID(kind, sub), Receiver: m.UserLogin.ID}
	portal, err := m.Main.Bridge.GetPortalByKey(ctx, key)
	if err != nil {
		return nil, nil, fmt.Errorf("get/create feed portal: %w", err)
	}
	pmeta, _ := portal.Metadata.(*metaid.PortalMetadata)
	if pmeta == nil {
		return nil, nil, fmt.Errorf("feed portal has no metadata")
	}
	if pmeta.Feed == nil {
		pmeta.Feed = &metaid.FeedPortalMetadata{Kind: kind, GroupID: sub, GroupName: groupName}
		if err := portal.Save(ctx); err != nil {
			return nil, nil, fmt.Errorf("save feed portal metadata: %w", err)
		}
	}
	// A room this bridge creates is placed by creation itself (see
	// feedChatInfo), so record placement as done: the first assert would
	// otherwise un-archive it and mark it unread.
	newRoom := portal.MXID == ""
	info := m.feedChatInfo(pmeta.Feed)
	if portal.MXID == "" {
		if err := portal.CreateMatrixRoom(ctx, m.UserLogin, info); err != nil {
			return nil, nil, fmt.Errorf("create feed room: %w", err)
		}
	} else {
		portal.UpdateInfo(ctx, info, m.UserLogin, nil, time.Time{})
	}
	if portal.MXID != "" {
		if dp := m.UserLogin.User.DoublePuppet(ctx); dp != nil {
			_ = dp.EnsureJoined(ctx, portal.MXID)
		}
		if newRoom && !pmeta.Feed.PlacementInit {
			pmeta.Feed.PlacementInit = true
			if err := portal.Save(ctx); err != nil {
				m.UserLogin.Log.Warn().Err(err).Msg("fill: failed to record initial feed placement")
			}
		}
		if pmeta.Feed.Kind == metaid.FeedKindGroup {
			if !portal.InSpace {
				up := &database.UserPortal{
					UserMXID: m.UserLogin.UserMXID,
					LoginID:  m.UserLogin.ID,
					Portal:   portal.PortalKey,
				}
				_ = m.UserLogin.AddPortalToSpace(ctx, portal, up)
			}
			m.assertFeedGroupPlacement(ctx, portal, pmeta.Feed)
		} else if !portal.InSpace {
			// Home: linked into space and inbox (InSpace=true).
			up := &database.UserPortal{
				UserMXID: m.UserLogin.UserMXID,
				LoginID:  m.UserLogin.ID,
				Portal:   portal.PortalKey,
			}
			_ = m.UserLogin.AddPortalToSpace(ctx, portal, up)
		}
	}
	return portal, pmeta.Feed, nil
}
