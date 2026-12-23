package connector

import (
	"context"
	"fmt"
	"maunium.net/go/mautrix/event"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/networkid"

	"go.mau.fi/mautrix-meta/pkg/metaid"
)

// errFeedReadOnly is the sentinel wrapped by read-only guards.
var errFeedReadOnly = fmt.Errorf("feed rooms are read-only")

// cmdFeed is the `!fb feed ...` management handler. Registered in
// MetaConnector.Init alongside cmdToggleEncryption (single handler with
// manual subcommand dispatch — FullHandler has no subcommand tree).
var cmdFeed = &commands.FullHandler{
	Func:    fnFeed,
	Name:    "feed",
	Aliases: []string{"feeds"},
	Help: commands.HelpMeta{
		Section:     commands.HelpSectionChats,
		Description: "Manage the FB feed mirror rooms. Subcommands: `feed home` (followers recent), `feed foryou`, `feed stories`, `feed group <id>`, `feed groups`, `feed inbox <id|all>`, `feed space <id|all>`, `feed placement`, `feed status`, `feed toggle`.",
		Args:        "[home|foryou|stories|group|groups|inbox|space|placement|status|toggle] ...",
	},
	RequiresLogin: true,
}

func fnFeed(ce *commands.Event) {
	sub := ""
	if len(ce.Args) > 0 {
		sub = strings.ToLower(ce.Args[0])
	}
	var rest []string
	if len(ce.Args) > 1 {
		rest = ce.Args[1:]
	}
	switch sub {
	case "home":
		fnFeedHome(ce)
	case "foryou":
		fnFeedForYou(ce)
	case "stories":
		fnFeedStories(ce)
	case "group":
		fnFeedGroup(ce, rest)
	case "groups":
		fnFeedGroups(ce)
	case "status":
		fnFeedStatus(ce)
	case "toggle":
		fnFeedToggle(ce)
	case "inbox":
		fnFeedPlacement(ce, rest, true)
	case "space":
		fnFeedPlacement(ce, rest, false)
	case "placement":
		fnFeedPlacementList(ce)
	default:
		ce.Reply("Usage: `!fb feed home` (followers recent), `!fb feed foryou`, `!fb feed stories`, `!fb feed group <group_id>` (or a group URL), `!fb feed groups`, `!fb feed inbox <id|all>` (room in main inbox), `!fb feed space <id|all>` (room out of inbox, in FB space only), `!fb feed placement`, `!fb feed status`, `!fb feed toggle`")
	}
}

// feedClient resolves the logged-in MetaClient for a command event.
func feedClient(ce *commands.Event) *MetaClient {
	var login *bridgev2.UserLogin
	if ce.Portal != nil {
		var err error
		login, _, err = ce.Portal.FindPreferredLogin(ce.Ctx, ce.User, false)
		if err != nil {
			login = nil
		}
	}
	if login == nil && ce.User != nil {
		login = ce.User.GetDefaultLogin()
	}
	if login == nil {
		return nil
	}
	cli, _ := login.Client.(*MetaClient)
	return cli
}

func fnFeedHome(ce *commands.Event) { fnFeedHomeKind(ce, metaid.FeedKindHome) }

func fnFeedForYou(ce *commands.Event) { fnFeedHomeKind(ce, metaid.FeedKindForYou) }

func fnFeedStories(ce *commands.Event) { fnFeedHomeKind(ce, metaid.FeedKindStories) }

func fnFeedHomeKind(ce *commands.Event, kind string) {
	cli := feedClient(ce)
	if cli == nil {
		ce.Reply("Not logged in")
		return
	}
	if !cli.Main.Config.Feed.Enabled {
		ce.Reply("Feed mirroring is disabled (set `feed.enabled: true` in the config and restart)")
		return
	}
	portal, meta, err := cli.ensureFeedPortal(ce.Ctx, kind, "", "")
	label := "fb - followers recent"
	if kind == metaid.FeedKindForYou {
		label = "fb - for you"
	}
	if err != nil {
		ce.Log.Err(err).Msg("Failed to ensure home feed portal")
		ce.Reply(fmt.Sprintf("Failed to create %s feed room: %v", label, err))
		return
	}
	room := portal.MXID
	if room == "" {
		room = "(room pending)"
	}
	ce.Reply(fmt.Sprintf("%s feed room: %s (last post %s, errors: %s)", label, room, meta.LastPostID, meta.LastError))
	go cli.pollFBFeedPortalLogged(ce.Ctx, portal, meta)
}

func fnFeedGroup(ce *commands.Event, args []string) {
	if cli := feedClient(ce); cli != nil && !cli.Main.Config.Feed.Enabled {
		ce.Reply("Feed mirroring is disabled (set `feed.enabled: true` in the config and restart)")
		return
	}
	cli := feedClient(ce)
	if cli == nil {
		ce.Reply("Not logged in")
		return
	}
	if len(args) == 0 {
		ce.Reply("Usage: `!fb feed group <group_id|all>` — run `!fb feed groups` to list your groups")
		return
	}
	if args[0] == "all" {
		fnFeedGroupAll(ce, cli)
		return
	}
	gid := args[0]
	if i := strings.Index(gid, "groups/"); i >= 0 {
		rest := gid[i+len("groups/"):]
		if j := strings.IndexAny(rest, "/?#"); j >= 0 {
			gid = rest[:j]
		} else {
			gid = rest
		}
	}
	if _, err := strconv.ParseInt(gid, 10, 64); err != nil {
		ce.Reply(fmt.Sprintf("Invalid group id %q — expected a numeric FB group id", args[0]))
		return
	}
	name := ""
	if groups, err := cli.fbFeedFetcher().FetchJoinedGroups(ce.Ctx); err == nil {
		for _, g := range groups {
			if g.ID == gid {
				name = g.Name
				break
			}
		}
	} else {
		ce.Log.Warn().Err(err).Msg("Group name lookup failed; continuing with id")
	}
	portal, meta, err := cli.ensureFeedPortal(ce.Ctx, metaid.FeedKindGroup, gid, name)
	if err != nil {
		ce.Log.Err(err).Msg("Failed to ensure group feed portal")
		ce.Reply(fmt.Sprintf("Failed to create group feed room: %v", err))
		return
	}
	room := portal.MXID
	if room == "" {
		room = "(room pending)"
	}
	ce.Reply(fmt.Sprintf("FB group feed room %s: %s (last post %s, errors: %s)", gid, room, meta.LastPostID, meta.LastError))
	go cli.pollFBFeedPortalLogged(ce.Ctx, portal, meta)
}

// fnFeedGroupAll creates (or reuses) one feed room per joined group:
// every FB group gets its own room, group posts never land in FB Home.
func fnFeedGroupAll(ce *commands.Event, cli *MetaClient) {
	if !cli.Main.Config.Feed.Enabled {
		ce.Reply("Feed mirroring is disabled (set `feed.enabled: true` in the config and restart)")
		return
	}
	groups, err := cli.fbFeedFetcher().FetchJoinedGroups(ce.Ctx)
	if err != nil {
		ce.Log.Err(err).Msg("Failed to list joined groups for feed group all")
		ce.Reply(fmt.Sprintf("Failed to list groups: %v", err))
		return
	}
	if len(groups) == 0 {
		ce.Reply("No joined groups found.")
		return
	}
	var b strings.Builder
	type toPoll struct {
		portal *bridgev2.Portal
		meta   *metaid.FeedPortalMetadata
	}
	var pending []toPoll
	fmt.Fprintf(&b, "FB group rooms (%d groups):\n", len(groups))
	for _, g := range groups {
		portal, _, err := cli.ensureFeedPortal(ce.Ctx, metaid.FeedKindGroup, g.ID, g.Name)
		if err != nil {
			ce.Log.Warn().Err(err).Str("group_id", g.ID).Msg("Failed to ensure group feed portal")
			fmt.Fprintf(&b, "- %s (%s): FAILED (%v)\n", g.Name, g.ID, err)
			continue
		}
		room := portal.MXID
		if room == "" {
			room = "(room pending)"
		}
		fmt.Fprintf(&b, "- %s: %s\n", g.Name, room)
		pmeta := portal.Metadata.(*metaid.PortalMetadata)
		if pmeta.Feed != nil && !pmeta.Feed.Disabled {
			pending = append(pending, toPoll{portal: portal, meta: pmeta.Feed})
		}
	}
	ce.Reply(b.String())
	if len(pending) == 0 {
		return
	}
	// One goroutine walks the new rooms with the same gap the poll loop
	// uses: a room per group must not become one burst of GraphQL walls,
	// which is the pattern that looks least like a human session.
	go func() {
		// Bind to the poller run, not the command context: if the
		// login disconnects mid-batch (or reconnects, starting a new
		// run), this batch must stop instead of polling with the
		// replacement session. The command ctx only bounded the
		// synchronous replies above.
		ctx := cli.currentFeedPollerCtx()
		if ctx == nil {
			return
		}
		for i, item := range pending {
			if cli.Client == nil || !cli.feedPollerStarted.Load() {
				// The login disconnected (or the poller stopped): this
				// batch has no session to poll with.
				return
			}
			if i > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(20 * time.Second):
				}
			}
			if ctx.Err() != nil {
				return
			}
			cli.pollFBFeedPortalLogged(ctx, item.portal, item.meta)
		}
	}()
}

func fnFeedGroups(ce *commands.Event) {
	cli := feedClient(ce)
	if cli == nil {
		ce.Reply("Not logged in")
		return
	}
	groups, err := cli.fbFeedFetcher().FetchJoinedGroups(ce.Ctx)
	if err != nil {
		ce.Reply(fmt.Sprintf("Failed to list groups: %v", err))
		return
	}
	if len(groups) == 0 {
		ce.Reply("No joined groups found")
		return
	}
	var b strings.Builder
	b.WriteString("Your joined groups (use `!fb feed group <id>`):\n")
	for _, g := range groups {
		fmt.Fprintf(&b, "- %s  %s\n", g.ID, g.Name)
	}
	ce.Reply(strings.TrimRight(b.String(), "\n"))
}

func fnFeedStatus(ce *commands.Event) {
	if ce.Portal == nil {
		ce.Reply("Run this command inside a feed room")
		return
	}
	cli := feedClient(ce)
	meta, _ := ce.Portal.Metadata.(*metaid.PortalMetadata)
	if meta == nil || meta.Feed == nil {
		ce.Reply("This is not a feed room")
		return
	}
	// Snapshot under the poll lock: reading live metadata here races
	// a concurrent poll cycle's saves.
	var kind, groupID, override, lastPostID, lastError string
	var catchingUp, disabled bool
	if cli != nil {
		if unlock := cli.lockFeedPortalPoll(ce.Portal.ID); unlock != nil {
			fm := meta.Feed
			kind, groupID, override, lastPostID, lastError = fm.Kind, fm.GroupID, fm.PlacementOverride, fm.LastPostID, fm.LastError
			catchingUp, disabled = fm.CatchingUp, fm.Disabled
			unlock()
		} else {
			fm := meta.Feed
			kind, groupID, override, lastPostID, lastError = fm.Kind, fm.GroupID, fm.PlacementOverride, fm.LastPostID, fm.LastError
			catchingUp, disabled = fm.CatchingUp, fm.Disabled
		}
	} else {
		fm := meta.Feed
		kind, groupID, override, lastPostID, lastError = fm.Kind, fm.GroupID, fm.PlacementOverride, fm.LastPostID, fm.LastError
		catchingUp, disabled = fm.CatchingUp, fm.Disabled
	}
	where := "inbox"
	src := "config"
	if override != "" {
		src = "command (!fb feed inbox/space)"
		if override == "space" {
			where = "space-only (out of inbox)"
		}
	} else if kind == metaid.FeedKindGroup && cli != nil && !cli.feedGroupInInbox(meta.Feed) {
		where = "space-only (out of inbox)"
	}
	ce.Reply(fmt.Sprintf("Feed room (%s%s): placement=%s (%s) last_post=%s catching_up=%v disabled=%v last_error=%q",
		kind, groupSuffix(&metaid.FeedPortalMetadata{GroupID: groupID}), where, src, lastPostID, catchingUp, disabled, lastError))
}

func fnFeedToggle(ce *commands.Event) {
	if ce.Portal == nil {
		ce.Reply("Run this command inside a feed room")
		return
	}
	cli := feedClient(ce)
	if cli == nil {
		ce.Reply("Not logged in")
		return
	}
	unlock := cli.lockFeedPortalPoll(ce.Portal.ID)
	if unlock == nil {
		ce.Reply("Feed room is polling; try again in a moment")
		return
	}
	defer unlock()
	meta, _ := ce.Portal.Metadata.(*metaid.PortalMetadata)
	if meta == nil || meta.Feed == nil {
		ce.Reply("This is not a feed room")
		return
	}
	prev := meta.Feed.Disabled
	meta.Feed.Disabled = !prev
	if err := ce.Portal.Save(ce.Ctx); err != nil {
		meta.Feed.Disabled = prev
		ce.Reply(fmt.Sprintf("Failed to save state: %v", err))
		return
	}
	state := "enabled"
	if meta.Feed.Disabled {
		state = "disabled"
	}
	ce.Reply(fmt.Sprintf("Feed polling %s for this room", state))
}

func groupSuffix(fm *metaid.FeedPortalMetadata) string {
	if fm.GroupID != "" {
		return " " + fm.GroupID
	}
	return ""
}

// groupIDFromArg accepts a numeric id, a facebook.com/groups/<id|vanity>
// URL, or (for <id> resolution) falls through to numeric validation.
func groupIDFromArg(arg string) string {
	gid := arg
	if i := strings.Index(gid, "groups/"); i >= 0 {
		rest := gid[i+len("groups/"):]
		if j := strings.IndexAny(rest, "/?#"); j >= 0 {
			rest = rest[:j]
		}
		gid = rest
	}
	return gid
}

// resolveFeedGroupPortal finds an existing feed-group portal for an id
// arg. It never creates one: a typo would otherwise leave an empty room
// row behind (feed group <id> is what creates rooms).
func (m *MetaClient) resolveFeedGroupPortal(ctx context.Context, gid string) (*bridgev2.Portal, *metaid.FeedPortalMetadata, error) {
	key := networkid.PortalKey{ID: metaid.FeedPortalID(metaid.FeedKindGroup, gid), Receiver: m.UserLogin.ID}
	if existing, err := m.Main.Bridge.DB.Portal.GetByKey(ctx, key); err != nil || existing == nil || existing.MXID == "" {
		return nil, nil, fmt.Errorf("no feed room for group %s (create it with !fb feed group %s)", gid, gid)
	}
	portal, err := m.Main.Bridge.GetPortalByKey(ctx, key)
	if err != nil {
		return nil, nil, err
	}
	pmeta, _ := portal.Metadata.(*metaid.PortalMetadata)
	if pmeta == nil || pmeta.Feed == nil {
		return nil, nil, fmt.Errorf("no feed metadata on portal")
	}
	return portal, pmeta.Feed, nil
}

// setFeedGroupPlacement persists the override and applies it now
// (space-child state + in_space/mute DB flags).
func (m *MetaClient) setFeedGroupPlacement(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata, inInbox bool) error {
	// Placement writes mutate the same metadata a poll may be saving;
	// take the per-portal poll lock so the two cannot interleave.
	unlock := m.lockFeedPortalPoll(portal.ID)
	if unlock == nil {
		return fmt.Errorf("feed room %s is polling; try the placement command again in a moment", portal.ID)
	}
	defer unlock()
	override := "space"
	if inInbox {
		override = "inbox"
	}
	if meta.PlacementOverride != override {
		prev := meta.PlacementOverride
		meta.PlacementOverride = override
		if err := portal.Save(ctx); err != nil {
			// Restore so a retry re-attempts the write instead of
			// believing the (unsaved) override is already stored.
			meta.PlacementOverride = prev
			return fmt.Errorf("save placement override: %w", err)
		}
	}
	m.assertFeedGroupPlacementNow(ctx, portal, meta)
	if inInbox {
		// New posts un-archive over time, but moving a room into the
		// inbox should take effect immediately. An explicit request to
		// put the room in the inbox also lifts a mute, whatever set it:
		// a muted inbox room is not what was asked for.
		if up, err := m.Main.Bridge.DB.UserPortal.Get(ctx, m.UserLogin.UserLogin, portal.PortalKey); err == nil && up != nil {
			if up.MutedUntil.After(time.Now()) {
				up.MutedUntil = bridgev2.Unmuted
				if err := m.Main.Bridge.DB.UserPortal.Put(ctx, up); err != nil {
					m.UserLogin.Log.Warn().Err(err).Msg("fill: failed to unmute feed room")
				}
			}
		}
		if dp := m.UserLogin.User.DoublePuppet(ctx); dp != nil && portal.MXID != "" {
			_ = dp.MuteRoom(ctx, portal.MXID, bridgev2.Unmuted)
		}
		meta.BridgeMuted = false
		m.unarchiveFeedGroup(ctx, portal)
	}
	return nil
}

func fnFeedPlacement(ce *commands.Event, args []string, inInbox bool) {
	cli := feedClient(ce)
	if cli == nil {
		ce.Reply("Not logged in")
		return
	}
	verb := "space"
	if inInbox {
		verb = "inbox"
	}
	applyOne := func(gid string) error {
		portal, meta, err := cli.resolveFeedGroupPortal(ce.Ctx, gid)
		if err != nil {
			return err
		}
		return cli.setFeedGroupPlacement(ce.Ctx, portal, meta, inInbox)
	}
	if len(args) == 0 {
		// Inside a feed group room: move that room.
		if ce.Portal != nil {
			if ce.Portal.PortalKey.Receiver != cli.UserLogin.ID {
				ce.Reply("This room belongs to a different login — use the group id from the management room instead")
				return
			}
			if pm, _ := ce.Portal.Metadata.(*metaid.PortalMetadata); pm != nil && pm.Feed != nil && pm.Feed.Kind == metaid.FeedKindGroup {
				if err := cli.setFeedGroupPlacement(ce.Ctx, ce.Portal, pm.Feed, inInbox); err != nil {
					ce.Reply(fmt.Sprintf("Failed to move room to %s: %v", verb, err))
					return
				}
				ce.Reply(fmt.Sprintf("Moved this room to the %s.", verb))
				return
			}
		}
		ce.Reply(fmt.Sprintf("Usage: `!fb feed %s <group_id|all>` — or run it inside the group room", verb))
		return
	}
	if args[0] == "all" {
		portals, err := cli.Main.Bridge.DB.Portal.GetAll(ce.Ctx)
		if err != nil {
			ce.Reply(fmt.Sprintf("Failed to list feed rooms: %v", err))
			return
		}
		n, failed := 0, 0
		for _, p := range portals {
			if p.PortalKey.Receiver != cli.UserLogin.ID {
				continue
			}
			kind, sub, ok := metaid.ParseFeedPortal(p.PortalKey.ID)
			if !ok || kind != metaid.FeedKindGroup {
				continue
			}
			if err := applyOne(sub); err != nil {
				ce.Log.Warn().Err(err).Str("group_id", sub).Msg("Failed to set feed group placement (all)")
				failed++
				continue
			}
			n++
		}
		if failed == 0 {
			ce.Reply(fmt.Sprintf("Moved %d group room(s) to the %s.", n, verb))
		} else {
			ce.Reply(fmt.Sprintf("Moved %d group room(s) to the %s (%d failed, see bridge logs).", n, verb, failed))
		}
		return
	}
	gid := groupIDFromArg(args[0])
	if _, err := strconv.ParseInt(gid, 10, 64); err != nil {
		ce.Reply(fmt.Sprintf("Invalid group id %q — expected a numeric FB group id (or `all`)", args[0]))
		return
	}
	if err := applyOne(gid); err != nil {
		ce.Reply(fmt.Sprintf("Failed to move group %s to the %s: %v", gid, verb, err))
		return
	}
	ce.Reply(fmt.Sprintf("Moved group %s to the %s.", gid, verb))
}

func fnFeedPlacementList(ce *commands.Event) {
	cli := feedClient(ce)
	if cli == nil {
		ce.Reply("Not logged in")
		return
	}
	portals, err := cli.Main.Bridge.DB.Portal.GetAll(ce.Ctx)
	if err != nil {
		ce.Reply(fmt.Sprintf("Failed to list feed rooms: %v", err))
		return
	}
	type row struct {
		name, gid, where, src string
	}
	var rows []row
	for _, p := range portals {
		if p.PortalKey.Receiver != cli.UserLogin.ID {
			continue
		}
		_, sub, ok := metaid.ParseFeedPortal(p.PortalKey.ID)
		if !ok {
			continue
		}
		portal, err := cli.Main.Bridge.GetPortalByKey(ce.Ctx, p.PortalKey)
		if err != nil {
			continue
		}
		pm, _ := portal.Metadata.(*metaid.PortalMetadata)
		if pm == nil || pm.Feed == nil {
			continue
		}
		// Snapshot display fields under the poll lock where possible;
		// a listing must not race a poll cycle's metadata writes.
		var snapOverride string
		snapMeta := &metaid.FeedPortalMetadata{}
		if unlock := cli.lockFeedPortalPoll(portal.ID); unlock != nil {
			snapOverride = pm.Feed.PlacementOverride
			*snapMeta = *pm.Feed
			unlock()
		} else {
			snapOverride = pm.Feed.PlacementOverride
			*snapMeta = *pm.Feed
		}
		where, src := "inbox", "config"
		if snapOverride != "" {
			src = "command"
			if snapOverride == "space" {
				where = "space-only"
			}
		} else if snapMeta.Kind == metaid.FeedKindGroup && !cli.feedGroupInInbox(snapMeta) {
			where = "space-only"
		}
		rows = append(rows, row{name: feedName(snapMeta), gid: sub, where: where, src: src})
	}
	if len(rows) == 0 {
		ce.Reply("No feed rooms yet — try `!fb feed home`, `!fb feed foryou`, `!fb feed stories`, or `!fb feed group <id>`")
		return
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].name < rows[j].name })
	var b strings.Builder
	b.WriteString("Feed room placement (`!fb feed inbox|space <id|all>` to change):\n")
	for _, r := range rows {
		gid := r.gid
		if gid == "" {
			gid = "home"
		}
		fmt.Fprintf(&b, "- %s [%s]: %s (%s)\n", r.name, gid, r.where, r.src)
	}
	ce.Reply(strings.TrimRight(b.String(), "\n"))
}

// notifyFBFeedOutage posts one management-room notice when FB feed
// polling hits a persistent failure (logged-out session), and one
// recovery notice when it works again. Without this the failure was
// log-only and rooms silently froze.
func (m *MetaClient) notifyFBFeedOutage(ctx context.Context, down bool, reason string) {
	if down {
		if !m.feedOutageNotified.CompareAndSwap(false, true) {
			return
		}
		msg := "FB feed polling is paused: " + reason + ". The feed rooms will not update until this is fixed (`login` in the Facebook bridge bot chat), then polling resumes automatically."
		if room, err := m.UserLogin.User.GetManagementRoom(ctx); err == nil && room != "" {
			_, _ = m.Main.Bridge.Bot.SendMessage(ctx, room, event.EventMessage, &event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgNotice, Body: msg}}, nil)
		}
		return
	}
	if !m.feedOutageNotified.CompareAndSwap(true, false) {
		return
	}
	if room, err := m.UserLogin.User.GetManagementRoom(ctx); err == nil && room != "" {
		_, _ = m.Main.Bridge.Bot.SendMessage(ctx, room, event.EventMessage, &event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgNotice, Body: "FB feed polling is working again."}}, nil)
	}
}

// pollFBFeedPortalLogged polls once, logging failures (poll failures must
// never take down DM bridging).
func (m *MetaClient) pollFBFeedPortalLogged(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata) {
	// A command-triggered poll and the ticker can target the same room;
	// poll metadata is not concurrency-safe, so only one may run.
	unlock := m.lockFeedPortalPoll(portal.ID)
	if unlock == nil {
		return
	}
	defer unlock()
	if err := m.pollFBFeedPortal(ctx, portal, meta); err != nil {
		m.UserLogin.Log.Warn().Err(err).Str("portal", string(portal.ID)).Msg("Feed poll failed")
		// Only persistent auth failures warrant a user notice;
		// transient fetch errors retry next cycle on their own.
		es := err.Error()
		if strings.Contains(es, "logged out") || strings.Contains(es, "no session") || strings.Contains(es, "xs cookie") || strings.Contains(es, "credentials") {
			m.notifyFBFeedOutage(ctx, true, "Facebook session is not logged in")
		}
	} else {
		meta.LastPolledMS = time.Now().UnixMilli()
		if m.feedOutageNotified.Load() {
			m.notifyFBFeedOutage(ctx, false, "")
		}
	}
	if err := portal.Save(ctx); err != nil {
		m.UserLogin.Log.Warn().Err(err).Str("portal", string(portal.ID)).Msg("Failed to save feed poll time")
	}
}

// startFeedPoller runs the per-login ticker over all existing feed portals.
func (m *MetaClient) startFeedPoller(ctx context.Context, pollNow bool) {
	if !m.Main.Config.Feed.Enabled {
		return
	}
	// Connect created and stored this run's cancellable context
	// synchronously, and Disconnect (stopFeedPoller) cancels and waits
	// for it. Do NOT swap it out here: that would cancel the very
	// context this run is about to use, so the goroutine would exit
	// before its first poll and the feed would silently stop.
	runCtx := ctx
	donePtr := m.feedPollerDone.Load()
	go func() {
		defer func() {
			if donePtr != nil {
				close(*donePtr)
			}
		}()
		// Feed polling shares the HTTP client with the connect path's
		// initial inbox load; wait for that to finish rather than
		// calling LoadMessagesPage concurrently with it.
		for i := 0; i < 60 && !m.loadMessagesDone.Load(); i++ {
			select {
			case <-runCtx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
		m.ensureConfiguredFeedGroups(runCtx)
		// Auto-create the ranked/stories rooms so they exist without
		// a manual command (idempotent portal lookup/create).
		for _, kind := range []string{metaid.FeedKindForYou, metaid.FeedKindStories} {
			if _, _, err := m.ensureFeedPortal(runCtx, kind, "", ""); err != nil {
				m.UserLogin.Log.Warn().Err(err).Str("kind", kind).Msg("auto-create feed room failed (manual command still works)")
			}
		}
		if pollNow {
			m.pollAllFeedPortals(runCtx)
		}
		interval := m.Main.Config.Feed.Interval()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				// Retry room creation for configured groups whose
				// first attempt failed (transient Matrix errors).
				m.ensureConfiguredFeedGroups(runCtx)
				m.pollAllFeedPortals(runCtx)
			}
		}
	}()
}

// stopFeedPoller cancels the feed poller and waits (bounded) for its
// goroutine to exit, so client teardown cannot race an in-flight poll
// cycle. Safe to call when no poller is running.
func (m *MetaClient) stopFeedPoller() {
	cancel := m.feedPollerCancel.Swap(nil)
	done := m.feedPollerDone.Swap(nil)
	m.feedPollerCtx.Store(nil)
	if cancel != nil && *cancel != nil {
		(*cancel)()
	}
	if done != nil && *done != nil {
		select {
		case <-*done:
		case <-time.After(30 * time.Second):
			m.UserLogin.Log.Warn().Msg("feed poller did not exit within 30s of stop; continuing disconnect")
		}
	}
}

// currentFeedPollerCtx returns the live poller run context, or nil when
// no poller is running. Command-spawned batches bind to this so they
// die with the login run instead of outliving it.
func (m *MetaClient) currentFeedPollerCtx() context.Context {
	if ptr := m.feedPollerCtx.Load(); ptr != nil && *ptr != nil {
		return *ptr
	}
	return nil
}

// lockFeedPortalPoll returns an unlock func, or nil when another poll
// for this portal is already in flight.
func (m *MetaClient) lockFeedPortalPoll(id networkid.PortalID) func() {
	v, _ := m.feedPollLocks.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	if !mu.TryLock() {
		return nil
	}
	return mu.Unlock
}

// ensureConfiguredFeedGroups creates/ensures rooms for feed.group_ids
// ("id=name" pairs) so vanity groups beyond discovery pagination still
// get rooms without a management command. Rooms are muted by default
// and space-only (see feedChatInfo/ensureFeedPortal).
func (m *MetaClient) ensureConfiguredFeedGroups(ctx context.Context) {
	raw := strings.TrimSpace(m.Main.Config.Feed.GroupIDs)
	if raw == "" {
		return
	}
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, name, _ := strings.Cut(part, "=")
		id = strings.TrimSpace(id)
		name = strings.TrimSpace(name)
		if id == "" {
			continue
		}
		if _, _, err := m.ensureFeedPortal(ctx, metaid.FeedKindGroup, id, name); err != nil {
			m.UserLogin.Log.Warn().Err(err).Str("group_id", id).Msg("Failed to ensure configured feed group room")
		}
	}
}

func (m *MetaClient) pollAllFeedPortals(ctx context.Context) {
	portals, err := m.Main.Bridge.DB.Portal.GetAll(ctx)
	if err != nil {
		m.UserLogin.Log.Warn().Err(err).Msg("Failed to list portals for feed poll")
		return
	}
	// Stagger portals: poll at most one wall right after another with
	// a quiet gap, and always take the longest-idle rooms first. A
	// burst of 14 GraphQL walls every tick looks nothing like a human
	// session and is the likeliest trigger for Meta invalidating the
	// cookie session after a few hours.
	type feedPortal struct {
		portal       *bridgev2.Portal
		meta         *metaid.FeedPortalMetadata
		lastPolledMS int64
	}
	var due []feedPortal
	for _, p := range portals {
		if !metaid.IsFeedPortalID(p.PortalKey.ID) {
			continue
		}
		// Feed rooms belong to the login that created them: polling
		// another login's rooms with this session would copy one
		// account's feed (private groups included) into another's
		// rooms, and poll every room once per login.
		if p.PortalKey.Receiver != m.UserLogin.ID {
			continue
		}
		portal, err := m.Main.Bridge.GetPortalByKey(ctx, p.PortalKey)
		if err != nil {
			continue
		}
		pmeta, _ := portal.Metadata.(*metaid.PortalMetadata)
		if pmeta == nil || pmeta.Feed == nil || pmeta.Feed.Disabled || portal.MXID == "" {
			// No room yet (creation failed): polling would queue
			// into nothing. The next tick's ensure retries creation.
			continue
		}
		// Snapshot the poll time at collection: the comparator must
		// not re-read live metadata a concurrent poll is writing.
		due = append(due, feedPortal{portal: portal, meta: pmeta.Feed, lastPolledMS: pmeta.Feed.LastPolledMS})
	}
	sort.Slice(due, func(i, j int) bool { return due[i].lastPolledMS < due[j].lastPolledMS })
	for i, item := range due {
		// Placement is asserted after delivery (see deliverFBPost); an
		// assert here would archive a room before its posts land and
		// then leave it in the inbox until the next cycle.
		// LastPolledMS is written by the poll itself, under the portal
		// lock, so two poll paths cannot interleave on the metadata.
		m.pollFBFeedPortalLogged(ctx, item.portal, item.meta)
		if i < len(due)-1 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Second):
			}
		}
	}
}
