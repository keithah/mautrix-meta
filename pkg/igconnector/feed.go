package igconnector

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"go.mau.fi/util/ptr"

	"go.mau.fi/mautrix-meta/pkg/feedcore"
	"go.mau.fi/mautrix-meta/pkg/feedmedia"
	"go.mau.fi/mautrix-meta/pkg/igfeed"
	"go.mau.fi/mautrix-meta/pkg/instameow"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

// errFeedReadOnly is the sentinel wrapped by read-only guards.
var errFeedReadOnly = fmt.Errorf("feed rooms are read-only")

// cmdFeed is the `!ig feed ...` management handler.
var cmdFeed = &commands.FullHandler{
	Func:    fnFeed,
	Name:    "feed",
	Aliases: []string{"feeds"},
	Help: commands.HelpMeta{
		Section:     commands.HelpSectionChats,
		Description: "Manage the IG feed rooms: `feed home` (followers recent), `feed foryou`, `feed stories`, `feed status`, `feed toggle`, `feed reset` (delete and rebuild this room).",
		Args:        "[home|foryou|stories|status|toggle|reset] ...",
	},
	RequiresLogin: true,
}

// igFeedChatInfo builds static room info for an IG feed portal.
func (ic *IGClient) igFeedChatInfo(meta *metaid.FeedPortalMetadata) *bridgev2.ChatInfo {
	name := "ig - followers recent"
	topic := "Chronological Instagram followers recent feed (no ads). Read-only feed room."
	if meta != nil && meta.IsForYou() {
		name = "ig - for you"
		topic = "Ranked Instagram For You feed (no ads). Read-only feed room."
	}
	if meta != nil && meta.Kind == metaid.FeedKindStories {
		name = "ig - stories"
		topic = "Instagram stories from people you follow (ranked tray, no ads). Read-only feed room."
	}
	roomType := database.RoomTypeDefault
	icon := &bridgev2.Avatar{MXC: id.ContentURIString("mxc://maunium.net/JxjlbZUlCPULEeHZSwleUXQv")}
	members := bridgev2.ChatMemberMap{}
	if ic.UserLogin != nil {
		members.Set(bridgev2.ChatMember{
			EventSender: bridgev2.EventSender{IsFromMe: true},
			Membership:  event.MembershipJoin,
		})
	}
	return &bridgev2.ChatInfo{
		Name:   &name,
		Avatar: icon,
		Topic:  &topic,
		Type:   &roomType,
		// No history fetch exists behind an IG feed portal.
		CanBackfill:    false,
		MessageRequest: ptr.Ptr(false),
		Members: &bridgev2.ChatMemberList{
			IsFull:           false,
			TotalMemberCount: 1,
			MemberMap:        members,
		},
		UserLocal: &bridgev2.UserLocalPortalInfo{},
	}
}

// ensureIGFeedPortal gets/creates a feed portal row + room for kind
// (FeedKindHome = followers recent, FeedKindForYou = ranked For You).
func (ic *IGClient) ensureIGFeedPortal(ctx context.Context, kind string) (*bridgev2.Portal, *metaid.FeedPortalMetadata, error) {
	if kind == "" {
		kind = metaid.FeedKindHome
	}
	key := networkid.PortalKey{ID: metaid.FeedPortalID(kind, ""), Receiver: ic.UserLogin.ID}
	portal, err := ic.Main.Bridge.GetPortalByKey(ctx, key)
	if err != nil {
		return nil, nil, fmt.Errorf("get/create feed portal: %w", err)
	}
	pmeta, _ := portal.Metadata.(*metaid.PortalMetadata)
	if pmeta == nil {
		return nil, nil, fmt.Errorf("feed portal has no metadata")
	}
	if pmeta.Feed == nil {
		variant := metaid.FeedVariantRecent
		if kind == metaid.FeedKindForYou {
			variant = metaid.FeedVariantForYou
		}
		pmeta.Feed = &metaid.FeedPortalMetadata{Kind: kind, Variant: variant}
		if err := portal.Save(ctx); err != nil {
			return nil, nil, fmt.Errorf("save feed portal metadata: %w", err)
		}
	}
	info := ic.igFeedChatInfo(pmeta.Feed)
	if portal.MXID == "" {
		if err := portal.CreateMatrixRoom(ctx, ic.UserLogin, info); err != nil {
			return nil, nil, fmt.Errorf("create feed room: %w", err)
		}
	} else {
		portal.UpdateInfo(ctx, info, ic.UserLogin, nil, time.Time{})
	}
	if portal.MXID != "" {
		if dp := ic.UserLogin.User.DoublePuppet(ctx); dp != nil {
			_ = dp.EnsureJoined(ctx, portal.MXID)
		}
		if !portal.InSpace {
			_ = ic.UserLogin.AddPortalToSpace(ctx, portal, &database.UserPortal{
				UserMXID: ic.UserLogin.UserMXID,
				LoginID:  ic.UserLogin.ID,
				Portal:   portal.PortalKey,
			})
		}
	}
	return portal, pmeta.Feed, nil
}

// convertIGFeedPost builds the Matrix parts for one post: caption text
// merges onto the first media part (MergeCaption shape), extra media
// follow as their own parts, and (profile)/(link) lines close the
// caption. Failed downloads degrade to bare URL lines on a text part.
func (ic *IGClient) convertIGFeedPost(ctx context.Context, portal *bridgev2.Portal, intent bridgev2.MatrixAPI, post igfeed.Post) *bridgev2.ConvertedMessage {
	// A single-video post carries its poster as the best image
	// candidate: deliver the video once and drop that poster. A
	// carousel (media_type 8) legitimately holds videos *and* images,
	// so its images are kept.
	singleVideo := post.MediaType == 2
	var videoURL *igfeed.MediaURL
	if singleVideo {
		for i := range post.MediaURLs {
			if post.MediaURLs[i].Kind == "video" && post.MediaURLs[i].URL != "" {
				videoURL = &post.MediaURLs[i]
				break
			}
		}
	}
	media := make([]feedmedia.Media, 0, len(post.MediaURLs))
	for _, mu := range post.MediaURLs {
		kind := mu.Kind
		if kind == "" {
			kind = "image"
		}
		if videoURL != nil && kind == "image" {
			continue // poster of the video above; one part only
		}
		media = append(media, feedmedia.Media{
			URL: mu.URL, Kind: kind, Width: mu.Width, Height: mu.Height,
			DurationMS:   mu.DurationMS,
			FileNameHint: post.ID + extHint(kind),
		})
	}
	caption := strings.TrimSpace(post.Caption)
	profileURL := ""
	if post.AuthorName != "" {
		profileURL = "https://www.instagram.com/" + post.AuthorName + "/"
	}
	linkLine := profileLinkLine(post.Permalink, profileURL)
	parts := make([]*bridgev2.ConvertedMessagePart, len(media))
	var partsMu sync.Mutex
	var fallbackURLs []string
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i, m := range media {
		wg.Add(1)
		go func(slot int, m feedmedia.Media) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			part, err := feedmedia.Part(ctx, intent, m, feedmedia.Options{
				UserAgent: "Instagram 275.0.0.27.98 Android",
			})
			if err != nil {
				ic.UserLogin.Log.Debug().Err(err).Str("media_url", m.URL).Msg("Feed media re-host failed; linking instead")
				partsMu.Lock()
				fallbackURLs = append(fallbackURLs, m.URL)
				partsMu.Unlock()
				return
			}
			parts[slot] = part
		}(i, m)
	}
	wg.Wait()
	ordered := parts[:0]
	for _, part := range parts {
		if part != nil {
			ordered = append(ordered, part)
		}
	}
	parts = ordered
	if len(parts) == 0 {
		// Text-only (or all downloads failed): (profile) (link) line,
		// then the caption, then any failed-media URL lines.
		var lines []string
		if profileURL != "" && post.Permalink != "" {
			lines = append(lines, "(profile) "+profileURL+" (link) "+post.Permalink)
		} else if post.Permalink != "" {
			lines = append(lines, "(link) "+post.Permalink)
		}
		if caption != "" {
			lines = append(lines, caption)
		}
		lines = append(lines, fallbackURLs...)
		body := strings.Join(lines, "\n")
		if body == "" {
			body = "(no media)"
		}
		content := &event.MessageEventContent{MsgType: event.MsgText, Body: body}
		if linkLine != "" {
			content.Format = event.FormatHTML
			fb := linkLine
			if caption != "" {
				fb += "<br>" + event.TextToHTML(caption)
			}
			content.FormattedBody = fb
		}
		return &bridgev2.ConvertedMessage{
			Parts: []*bridgev2.ConvertedMessagePart{{
				ID:      networkid.PartID("text"),
				Type:    event.EventMessage,
				Content: content,
			}},
		}
	}
	// Stable part IDs (empty IDs collide in the message DB and drop
	// every part after the first on multi-photo posts).
	for i, part := range parts {
		if part.ID == "" {
			part.ID = networkid.PartID(fmt.Sprintf("media-%d", i))
		}
	}
	// Caption via MergeCaption (sh-twitter shape): media keeps
	// FileName=filename, Body=caption. Hand-setting Body with
	// FileName="" gets wiped by EnsureHasHTML downstream.
	var lines []string
	if profileURL != "" && post.Permalink != "" {
		lines = append(lines, "(profile) "+profileURL+" (link) "+post.Permalink)
	} else if post.Permalink != "" {
		lines = append(lines, "(link) "+post.Permalink)
	}
	if caption != "" {
		lines = append(lines, caption)
	}
	lines = append(lines, fallbackURLs...)
	textBody := strings.Join(lines, "\n")
	if textBody != "" {
		textContent := &event.MessageEventContent{MsgType: event.MsgText, Body: textBody}
		if linkLine != "" {
			textContent.Format = event.FormatHTML
			fb := linkLine
			if caption != "" {
				fb += "<br>" + event.TextToHTML(caption)
			}
			textContent.FormattedBody = fb
		}
		textPart := &bridgev2.ConvertedMessagePart{
			ID:      networkid.PartID("text"),
			Type:    event.EventMessage,
			Content: textContent,
		}
		parts[0] = bridgev2.MergeCaption(textPart, parts[0])
	}
	return &bridgev2.ConvertedMessage{Parts: parts}
}

func extHint(kind string) string {
	if kind == "video" {
		return ".mp4"
	}
	return ".jpg"
}

// profileLinkLine renders the "(profile) (link)" anchor line (HTML).
func profileLinkLine(permalink, profileURL string) string {
	var parts []string
	if profileURL != "" {
		parts = append(parts, `<a href="`+html.EscapeString(profileURL)+`">(profile)</a>`)
	}
	if permalink != "" {
		parts = append(parts, `<a href="`+html.EscapeString(permalink)+`">(link)</a>`)
	}
	return strings.Join(parts, " ")
}

// primeFeedGhost best-effort primes a feed author's ghost with the
// name/avatar from the feed payload, so messages show real sender icons
// instead of fallback initials.
func (ic *IGClient) primeFeedGhost(ctx context.Context, authorID int64, name, avatarURL string) {
	if authorID == 0 || (name == "" && avatarURL == "") {
		return
	}
	ghost, err := ic.Main.Bridge.GetGhostByID(ctx, metaid.MakeIGUserID(authorID))
	if err != nil || ghost == nil {
		return
	}
	if name != "" {
		wrapped := ic.Main.Config.FormatDisplayname(DisplaynameParams{DisplayName: name, ID: authorID})
		if wrapped == "" {
			wrapped = name
		}
		if ghost.Name != wrapped || !ghost.NameSet {
			ghost.UpdateName(ctx, wrapped)
		}
	}
	if avatarURL != "" && ghost.AvatarMXC == "" {
		ghost.UpdateAvatar(ctx, &bridgev2.Avatar{
			ID: networkid.AvatarID("feed:" + avatarURL),
			Get: func(ctx context.Context) ([]byte, error) {
				return mediadl.DownloadAvatar(ctx, avatarURL)
			},
		})
	}
}

func (ic *IGClient) convertIGFeedComment(c igfeed.Comment) *bridgev2.ConvertedMessage {
	text := c.Text
	if strings.TrimSpace(text) == "" {
		text = "(no text)"
	}
	content := &event.MessageEventContent{
		MsgType: event.MsgText,
		Body:    text,
	}
	return &bridgev2.ConvertedMessage{
		Parts: []*bridgev2.ConvertedMessagePart{{
			ID:      networkid.PartID("text"),
			Type:    event.EventMessage,
			Content: content,
		}},
	}
}

// igFeedMessageID scopes media ids per portal (home keeps the bare pk).
func igFeedMessageID(portalID networkid.PortalID, pk string) networkid.MessageID {
	if portalID == "feed/home" || portalID == "" {
		return networkid.MessageID(pk)
	}
	return networkid.MessageID(string(portalID) + "/" + pk)
}

func parseIGID(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

// waitForIGDelivery polls the message DB until the queued post's parts
// have Matrix event ids (or timeout). Callers checkpoint watermark /
// seen-window only on confirmation.
func (ic *IGClient) waitForIGDelivery(ctx context.Context, portal *bridgev2.Portal, msgID networkid.MessageID, wantParts int) bool {
	if wantParts <= 0 {
		wantParts = 1
	}
	deadline := time.Now().Add(12 * time.Second)
	for {
		parts, err := ic.Main.Bridge.DB.Message.GetAllPartsByID(ctx, portal.Receiver, msgID)
		if err == nil && len(parts) >= wantParts {
			allSent := true
			for _, part := range parts {
				if part.MXID == "" {
					allSent = false
					break
				}
			}
			if allSent {
				return true
			}
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// deliverIGPost queues one post (+ comments thread) into the portal
// and reports whether the post's own parts landed. Stories pass
// fetchComments=false (story items expose no comment surface here).
func (ic *IGClient) deliverIGPost(ctx context.Context, cli *instameow.Client, portal *bridgev2.Portal, post igfeed.Post, fetchComments bool) (bool, error) {
	ic.primeFeedGhost(ctx, parseIGID(post.AuthorID), post.AuthorName, post.AuthorAvatarURL)
	portalKey := portal.PortalKey
	msgID := igFeedMessageID(portal.ID, post.ID)
	sender := bridgev2.EventSender{Sender: metaid.MakeIGUserID(parseIGID(post.AuthorID))}
	converted := ic.convertIGFeedPost(ctx, portal, ic.Main.Bridge.Bot, post)
	evt := &simplevent.PreConvertedMessage{
		EventMeta: simplevent.EventMeta{
			Type:        bridgev2.RemoteEventMessage,
			PortalKey:   portalKey,
			Sender:      sender,
			Timestamp:   post.CreatedAt,
			StreamOrder: post.CreatedAt.UnixMilli(),
		},
		ID:   msgID,
		Data: converted,
	}
	res := ic.UserLogin.QueueRemoteEvent(evt)
	if !res.Success {
		return false, fmt.Errorf("queue post %s: %s", post.ID, res.Error)
	}
	confirmed := ic.waitForIGDelivery(ctx, portal, msgID, len(converted.Parts))
	if !fetchComments {
		return confirmed, nil
	}
	// Use the client captured at cycle start (pollIGFeedPortal owns
	// it): rereading ic.Client here races Disconnect's nil assignment.
	if cli == nil || !cli.HasNativeSession() {
		return confirmed, nil
	}
	commentsCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	page, err := cli.FetchMediaCommentsPage(commentsCtx, post.ID, "", "")
	cancel()
	if err != nil {
		ic.UserLogin.Log.Warn().Err(err).Str("media_id", post.ID).Msg("Failed to fetch IG comments for feed post")
		return confirmed, nil
	}
	// Cap the fan-out: one poll page must not flood the portal channel
	// (posts + comments + ghost creation per author). 15 top-level is the
	// API's first page; deliver at most that many, replies included.
	if len(page.Comments) > 15 {
		page.Comments = page.Comments[:15]
	}
	for _, c := range page.Comments {
		ic.primeFeedGhost(ctx, parseIGID(c.AuthorID), c.AuthorName, c.AuthorAvatarURL)
		cid := networkid.MessageID(string(msgID) + "#" + c.PK)
		conv := ic.convertIGFeedComment(c)
		root := msgID
		conv.ThreadRoot = &root
		cevt := &simplevent.PreConvertedMessage{
			EventMeta: simplevent.EventMeta{
				Type:        bridgev2.RemoteEventMessage,
				PortalKey:   portalKey,
				Sender:      bridgev2.EventSender{Sender: metaid.MakeIGUserID(parseIGID(c.AuthorID))},
				Timestamp:   c.CreatedAt,
				StreamOrder: c.CreatedAt.UnixMilli(),
			},
			ID:   cid,
			Data: conv,
		}
		if cres := ic.UserLogin.QueueRemoteEvent(cevt); !cres.Success {
			continue
		}
		if c.ChildCommentCount > 0 {
			rCtx, rCancel := context.WithTimeout(ctx, 30*time.Second)
			replies, _, _, rErr := cli.FetchChildCommentsPage(rCtx, post.ID, c.PK, "")
			rCancel()
			if rErr != nil {
				continue
			}
			for _, r := range replies {
				rid := networkid.MessageID(string(msgID) + "#" + r.PK)
				rconv := ic.convertIGFeedComment(r)
				parent := msgID
				rconv.ThreadRoot = &parent
				revt := &simplevent.PreConvertedMessage{
					EventMeta: simplevent.EventMeta{
						Type:        bridgev2.RemoteEventMessage,
						PortalKey:   portalKey,
						Sender:      bridgev2.EventSender{Sender: metaid.MakeIGUserID(parseIGID(r.AuthorID))},
						Timestamp:   r.CreatedAt,
						StreamOrder: r.CreatedAt.UnixMilli(),
					},
					ID:   rid,
					Data: rconv,
				}
				ic.UserLogin.QueueRemoteEvent(revt)
			}
		}
	}
	return confirmed, nil
}

// pollIGFeedPortal runs one poll cycle for the IG feed portal.
func (ic *IGClient) pollIGFeedPortal(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata) error {
	if meta.Disabled {
		return nil
	}
	ic.ensureIGClient()
	// Capture once per cycle: Disconnect nils ic.Client under us, and
	// in-flight fetches must keep using this cycle's client (the next
	// cycle re-reads and stops cleanly on nil).
	cli := ic.Client
	if cli == nil || !cli.HasNativeSession() {
		meta.LastError = "no native IG session (feed requires the native Android login)"
		_ = portal.Save(ctx)
		return fmt.Errorf("no native IG session (feed requires the native Android login)")
	}
	postsByKey := map[string]igfeed.Post{}
	fetch := func(cursor string) (feedcore.Page, error) {
		posts, next, more, err := cli.FetchTimelinePage(ctx, ic.timelineOptionsFor(meta, cursor))
		if err != nil {
			return feedcore.Page{}, err
		}
		items := make([]feedcore.Item, 0, len(posts))
		for _, p := range posts {
			items = append(items, feedcore.Item{Key: p.ID, CreatedAt: p.CreatedAt})
			postsByKey[p.ID] = p
		}
		return feedcore.Page{Items: items, EndCursor: next, HasNext: more}, nil
	}
	if meta.Kind == metaid.FeedKindStories {
		return ic.pollIGStoriesPortal(ctx, portal, meta)
	}
	if meta.IsForYou() {
		return ic.pollIGForYouPortal(ctx, portal, meta, fetch, postsByKey)
	}
	startCursor, floorKey, floorMS := meta.ScanStart()
	var wmTime time.Time
	if floorMS > 0 {
		wmTime = time.UnixMilli(floorMS)
	}
	res := feedcore.Collect(fetch, startCursor, floorKey, wmTime, 3)
	ic.UserLogin.Log.Debug().Str("portal", string(portal.ID)).Int("collected", len(res.Collected)).Str("reason", res.Reason.String()).Str("newest", res.NewestKey).Bool("has_native", cli.HasNativeSession()).Msg("IG feed poll collected")
	// Deliver one collected item, checkpointing only after the send
	// is confirmed in the DB.
	deliverOne := func(it feedcore.Item) error {
		post, ok := postsByKey[it.Key]
		if !ok {
			return fmt.Errorf("post %s missing from fetched pages", it.Key)
		}
		confirmed, err := ic.deliverIGPost(ctx, cli, portal, post, true)
		if err != nil {
			return err
		}
		if !confirmed {
			return fmt.Errorf("post %s queued but delivery unconfirmed", it.Key)
		}
		if ms := it.CreatedAt.UnixMilli(); ms > meta.LastPostTimeMS {
			meta.LastPostID = it.Key
			meta.LastPostTimeMS = ms
		}
		return portal.Save(ctx)
	}
	if res.Reason == feedcore.StopError {
		meta.LastError = fmt.Sprintf("feed fetch failed: %v", res.Err)
		// Deliver the partial page (checkpoints per confirmed post),
		// then keep catch-up state on transient errors; only a
		// rejected cursor is dropped (same rule as FB).
		if len(res.Collected) > 0 {
			if _, _, _, derr := feedcore.DeliverAll(res.Collected, deliverOne); derr != nil {
				ic.UserLogin.Log.Warn().Err(derr).Msg("IG feed partial-page delivery failed (watermark at last delivered item)")
			}
		}
		if strings.Contains(fmt.Sprintf("%v", res.Err), "invalid_cursor") {
			meta.CatchingUp = false
			meta.NextCursor = ""
			meta.CatchUpRounds = 0
			meta.CatchUpFloorID, meta.CatchUpFloorMS, meta.CatchUpFloorSet = "", 0, false
		}
		_ = portal.Save(ctx)
		return nil
	}
	meta.LastError = ""
	advanceCursor := !res.Reason.Completed()
	if err := portal.Save(ctx); err != nil {
		return fmt.Errorf("save feed state: %w", err)
	}
	_, _, _, derr := feedcore.DeliverAll(res.Collected, deliverOne)
	if derr != nil {
		ic.UserLogin.Log.Warn().Err(derr).Msg("IG feed delivery partially failed (watermark at last delivered item; next poll resumes)")
	}
	// Advance the resume cursor only now that the batch delivered: a
	// restart before this point resumes the same scan.
	if derr == nil {
		meta.LastPolledMS = time.Now().UnixMilli()
	}
	if derr == nil && advanceCursor {
		meta.CatchingUp = true
		meta.NextCursor = res.ResumeCursor
		meta.CatchUpFloorID, meta.CatchUpFloorMS, meta.CatchUpFloorSet = floorKey, floorMS, true
	}
	// Record catch-up state only after delivery, so a failed batch is
	// retried instead of being marked complete and skipped.
	catchUpRounds := meta.CatchUpRounds
	if derr == nil && !res.Reason.Completed() && res.Reason != feedcore.StopRepeatedCursor {
		catchUpRounds++
	}
	switch {
	case derr == nil && catchUpRounds > metaid.MaxCatchUpRounds:
		// Give up on the backlog: newer posts must not wait behind a
		// crawl of the whole wall.
		meta.CatchingUp = false
		meta.NextCursor = ""
		meta.CatchUpRounds = 0
		meta.CatchUpFloorID, meta.CatchUpFloorMS, meta.CatchUpFloorSet = "", 0, false
		meta.LastError = "older posts were not mirrored (catch-up limit reached)"
		ic.UserLogin.Log.Info().Str("portal", string(portal.ID)).Msg("Feed catch-up stopped at the round limit")
	case derr != nil:
		meta.CatchingUp = true
		meta.NextCursor = ""
		meta.CatchUpRounds = catchUpRounds
		meta.CatchUpFloorID, meta.CatchUpFloorMS, meta.CatchUpFloorSet = floorKey, floorMS, true
	case res.Reason.Completed() || res.Reason == feedcore.StopRepeatedCursor:
		// A cursor the server keeps returning cannot make progress;
		// leaving it set would pin this room in catch-up for ever.
		if res.Reason == feedcore.StopRepeatedCursor {
			meta.LastError = "pagination cursor repeated; restarted from the newest page"
			ic.UserLogin.Log.Warn().Str("portal", string(portal.ID)).Msg("Feed pagination cursor repeated; resetting catch-up")
		}
		meta.CatchingUp = false
		meta.NextCursor = ""
		meta.CatchUpRounds = 0
		meta.CatchUpFloorID, meta.CatchUpFloorMS, meta.CatchUpFloorSet = "", 0, false
	default:
		meta.CatchingUp = true
		meta.NextCursor = res.ResumeCursor
		meta.CatchUpRounds = catchUpRounds
		meta.CatchUpFloorID, meta.CatchUpFloorMS, meta.CatchUpFloorSet = floorKey, floorMS, true
	}
	if err := portal.Save(ctx); err != nil {
		return fmt.Errorf("save catch-up state: %w", err)
	}
	return nil
}

// igfeedFollowingOptions builds the chronological Following timeline options.
func igfeedFollowingOptions(cursor string) instameow.TimelineOptions {
	return instameow.TimelineOptions{
		MaxID:            cursor,
		PaginationSource: "following",
		Variant:          "following",
	}
}

// igfeedForYouOptions builds the ranked For You timeline options: the
// default cold-start ranked fetch, parsed with recommended units kept.
func igfeedForYouOptions(cursor string) instameow.TimelineOptions {
	return instameow.TimelineOptions{
		MaxID:  cursor,
		ForYou: true,
	}
}

func (ic *IGClient) timelineOptionsFor(meta *metaid.FeedPortalMetadata, cursor string) instameow.TimelineOptions {
	if meta != nil && meta.IsForYou() {
		return igfeedForYouOptions(cursor)
	}
	return igfeedFollowingOptions(cursor)
}

// pollIGForYouPortal polls the ranked IG For You portal. Ranked order is
// algorithmic, so delivery is deduped by the bounded SeenIDs window; each
// cycle fetches the head page once and delivers unseen posts in order.
func (ic *IGClient) pollIGForYouPortal(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata, fetch func(string) (feedcore.Page, error), postsByKey map[string]igfeed.Post) error {
	cli := ic.Client
	hasNative := cli != nil && cli.HasNativeSession()
	res := feedcore.CollectRanked(fetch, 1)
	ic.UserLogin.Log.Debug().Str("portal", string(portal.ID)).Int("collected", len(res.Collected)).Str("reason", res.Reason.String()).Str("newest", res.NewestKey).Bool("has_native", hasNative).Msg("IG For You feed poll collected")
	if res.Reason == feedcore.StopError {
		meta.LastError = fmt.Sprintf("feed fetch failed: %v", res.Err)
		_ = portal.Save(ctx)
		return nil
	}
	meta.LastError = ""
	_, _, _, derr := feedcore.DeliverAll(res.Collected, func(it feedcore.Item) error {
		if meta.HasSeenID(it.Key) {
			return nil
		}
		post, ok := postsByKey[it.Key]
		if !ok {
			return fmt.Errorf("post %s missing from ranked page", it.Key)
		}
		confirmed, err := ic.deliverIGPost(ctx, cli, portal, post, true)
		if err != nil {
			return err
		}
		if !confirmed {
			return fmt.Errorf("post %s queued but delivery unconfirmed", it.Key)
		}
		meta.RememberID(it.Key)
		if ms := it.CreatedAt.UnixMilli(); ms > meta.LastPostTimeMS {
			meta.LastPostID = it.Key
			meta.LastPostTimeMS = ms
		}
		if err := portal.Save(ctx); err != nil {
			return fmt.Errorf("save seen window after %s: %w", it.Key, err)
		}
		return nil
	})
	if derr != nil {
		ic.UserLogin.Log.Warn().Err(derr).Msg("IG For You feed delivery partially failed")
	} else {
		meta.LastPolledMS = time.Now().UnixMilli()
	}
	if err := portal.Save(ctx); err != nil {
		return fmt.Errorf("save For You feed state: %w", err)
	}
	return nil
}

// notifyIGFeedOutage posts one management-room notice when feed polling
// enters a persistent failure (e.g. missing native session), and one
// recovery notice when it works again. Without this the failure was
// log-only: rooms silently froze at their last message.
func (ic *IGClient) notifyIGFeedOutage(ctx context.Context, down bool, reason string) {
	if down {
		if !ic.feedOutageNotified.CompareAndSwap(false, true) {
			return
		}
		msg := "IG feed polling is paused: " + reason + ". The feed rooms will not update until this is fixed (in the Instagram bridge bot chat: `login` -> Native Android), then polling resumes automatically."
		if room, err := ic.UserLogin.User.GetManagementRoom(ctx); err == nil && room != "" {
			_, _ = ic.Main.Bridge.Bot.SendMessage(ctx, room, event.EventMessage, &event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgNotice, Body: msg}}, nil)
		}
		return
	}
	if !ic.feedOutageNotified.CompareAndSwap(true, false) {
		return
	}
	if room, err := ic.UserLogin.User.GetManagementRoom(ctx); err == nil && room != "" {
		_, _ = ic.Main.Bridge.Bot.SendMessage(ctx, room, event.EventMessage, &event.Content{Parsed: &event.MessageEventContent{MsgType: event.MsgNotice, Body: "IG feed polling is working again."}}, nil)
	}
}

func (ic *IGClient) pollIGFeedPortalLogged(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata) {
	// A command-triggered poll can overlap the ticker; feed metadata is
	// not concurrency-safe, so only one poll per room may run.
	unlock := ic.lockIGFeedPortalPoll(portal.ID)
	if unlock == nil {
		return
	}
	defer unlock()
	if err := ic.pollIGFeedPortal(ctx, portal, meta); err != nil {
		ic.UserLogin.Log.Warn().Err(err).Str("portal", string(portal.ID)).Msg("IG feed poll failed")
		if strings.Contains(err.Error(), "no native IG session") {
			ic.notifyIGFeedOutage(ctx, true, "no native IG session (feed requires the native Android login)")
		}
	} else if ic.feedOutageNotified.Load() {
		ic.notifyIGFeedOutage(ctx, false, "")
	}
}

// startIGFeedPoller runs the per-login ticker.
func (ic *IGClient) startIGFeedPoller(ctx context.Context, pollNow bool) {
	if !ic.Main.Config.Feed.Enabled {
		return
	}
	// Connect created this run's context synchronously and stored its
	// cancel/done channels. Use it directly: re-detaching with
	// WithoutCancel would sever Disconnect's cancellation.
	runCtx := ctx
	donePtr := ic.feedPollerDone.Load()
	go func() {
		defer func() {
			if donePtr != nil {
				close(*donePtr)
			}
		}()
		// Auto-create For You/Stories rooms (idempotent) so they
		// exist without a manual command.
		for _, kind := range []string{metaid.FeedKindForYou, metaid.FeedKindStories} {
			if _, _, err := ic.ensureIGFeedPortal(runCtx, kind); err != nil {
				ic.UserLogin.Log.Warn().Err(err).Str("kind", kind).Msg("auto-create IG feed room failed (manual command still works)")
			}
		}
		// First poll immediately so a fresh deploy/room shows content
		// without waiting a full interval (not after a relogin: let
		// the fresh session settle first).
		if pollNow {
			ic.pollAllIGFeedPortals(runCtx)
		}
		interval := ic.Main.Config.Feed.Interval()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				ic.pollAllIGFeedPortals(runCtx)
			}
		}
	}()
}

func (ic *IGClient) pollAllIGFeedPortals(ctx context.Context) {
	portals, err := ic.Main.Bridge.DB.Portal.GetAll(ctx)
	if err != nil {
		ic.UserLogin.Log.Warn().Err(err).Msg("Failed to list portals for IG feed poll")
		return
	}
	ic.UserLogin.Log.Debug().Int("portals", len(portals)).Msg("IG feed poll cycle start")
	for _, p := range portals {
		if !metaid.IsFeedPortalID(p.PortalKey.ID) {
			continue
		}
		// A feed room belongs to the login that created it: polling
		// another login's room would deliver this account's Following
		// timeline (private follows included) into their room.
		if p.PortalKey.Receiver != ic.UserLogin.ID {
			continue
		}
		portal, err := ic.Main.Bridge.GetPortalByKey(ctx, p.PortalKey)
		if err != nil {
			continue
		}
		pmeta, _ := portal.Metadata.(*metaid.PortalMetadata)
		if pmeta == nil || pmeta.Feed == nil || pmeta.Feed.Disabled {
			continue
		}
		ic.pollIGFeedPortalLogged(ctx, portal, pmeta.Feed)
	}
}

// stopIGFeedPoller cancels the feed poller and waits (bounded) for its
// goroutine to exit before Disconnect nils the client, so an in-flight
// cycle cannot observe a half-torn-down client.
func (ic *IGClient) stopIGFeedPoller() {
	cancel := ic.feedPollerCancel.Swap(nil)
	done := ic.feedPollerDone.Swap(nil)
	ic.feedPollerCtx.Store(nil)
	if cancel != nil && *cancel != nil {
		(*cancel)()
	}
	if done != nil && *done != nil {
		select {
		case <-*done:
		case <-time.After(30 * time.Second):
			ic.UserLogin.Log.Warn().Msg("IG feed poller did not exit within 30s of stop; continuing disconnect")
		}
	}
}

// lockIGFeedPortalPoll returns an unlock func, or nil when another poll
// for this portal is already running.
func (ic *IGClient) lockIGFeedPortalPoll(id networkid.PortalID) func() {
	v, _ := ic.feedPollLocks.LoadOrStore(id, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	if !mu.TryLock() {
		return nil
	}
	return mu.Unlock
}

// --- commands ---

func igFeedClient(ce *commands.Event) *IGClient {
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
	cli, _ := login.Client.(*IGClient)
	return cli
}

func fnFeed(ce *commands.Event) {
	sub := ""
	if len(ce.Args) > 0 {
		sub = strings.ToLower(ce.Args[0])
	}
	switch sub {
	case "home":
		fnIGFeedHome(ce)
	case "foryou":
		fnIGFeedForYou(ce)
	case "stories":
		fnIGFeedStories(ce)
	case "status":
		fnIGFeedStatus(ce)
	case "toggle":
		fnIGFeedToggle(ce)
	case "reset":
		fnIGFeedReset(ce)
	default:
		ce.Reply("Usage: `!ig feed home` (followers recent), `!ig feed foryou`, `!ig feed stories`, `!ig feed status`, `!ig feed toggle`, `!ig feed reset` (delete + rebuild this feed room)")
	}
}

func fnIGFeedHome(ce *commands.Event) { fnIGFeedKind(ce, metaid.FeedKindHome) }

func fnIGFeedForYou(ce *commands.Event) { fnIGFeedKind(ce, metaid.FeedKindForYou) }

func fnIGFeedStories(ce *commands.Event) { fnIGFeedKind(ce, metaid.FeedKindStories) }

func fnIGFeedKind(ce *commands.Event, kind string) {
	cli := igFeedClient(ce)
	if cli == nil {
		ce.Reply("Not logged in")
		return
	}
	if !cli.Main.Config.Feed.Enabled {
		ce.Reply("Feed mirroring is disabled (set `feed.enabled: true` in the config and restart)")
		return
	}
	portal, meta, err := cli.ensureIGFeedPortal(ce.Ctx, kind)
	label := "ig - followers recent"
	if kind == metaid.FeedKindForYou {
		label = "ig - for you"
	}
	if err != nil {
		ce.Log.Err(err).Msg("Failed to ensure IG feed portal")
		ce.Reply(fmt.Sprintf("Failed to create %s feed room: %v", label, err))
		return
	}
	room := portal.MXID
	if room == "" {
		room = "(room pending)"
	}
	ce.Reply(fmt.Sprintf("%s feed room: %s (last post %s, errors: %s)", label, room, meta.LastPostID, meta.LastError))
	go cli.pollIGFeedPortalLogged(ce.Ctx, portal, meta)
}

// fnIGFeedReset deletes the feed room and its portal row so the next
// poll recreates it from scratch. Used to clear a room that was
// populated by a broken build (duplicate or text-less messages).
func fnIGFeedReset(ce *commands.Event) {
	if ce.Portal == nil {
		ce.Reply("Run this command inside a feed room")
		return
	}
	if cli := igFeedClient(ce); cli != nil && ce.Portal.PortalKey.Receiver != cli.UserLogin.ID {
		ce.Reply("This room belongs to a different login")
		return
	}
	cli := igFeedClient(ce)
	if cli == nil {
		ce.Reply("Not logged in")
		return
	}
	if ce.Portal == nil {
		ce.Reply("Run this inside the feed room you want to rebuild")
		return
	}
	meta, _ := ce.Portal.Metadata.(*metaid.PortalMetadata)
	if meta == nil || meta.Feed == nil {
		ce.Reply("This is not a feed room — run this inside a feed room")
		return
	}
	mxid := ce.Portal.MXID
	ce.Reply("Deleting this room and rebuilding it from the feed. This takes a minute or two.")
	if mxid != "" {
		if dp := cli.UserLogin.User.DoublePuppet(ce.Ctx); dp != nil {
			if err := dp.DeleteRoom(ce.Ctx, mxid, false); err != nil {
				ce.Log.Warn().Err(err).Msg("Failed to delete feed room during reset")
			}
		}
	}
	if err := ce.Portal.Delete(ce.Ctx); err != nil {
		ce.Reply(fmt.Sprintf("Failed to delete the feed portal: %v", err))
		return
	}
	// Recreate immediately so the user does not have to wait for the tick.
	kind := meta.Feed.Kind
	if kind == "" {
		kind = metaid.FeedKindHome
	}
	if _, _, err := cli.ensureIGFeedPortal(ce.Ctx, kind); err != nil {
		ce.Log.Warn().Err(err).Msg("Failed to recreate feed portal after reset")
	}
}

func fnIGFeedStatus(ce *commands.Event) {
	if ce.Portal == nil {
		ce.Reply("Run this command inside a feed room")
		return
	}
	meta, _ := ce.Portal.Metadata.(*metaid.PortalMetadata)
	if meta == nil || meta.Feed == nil {
		ce.Reply("This is not a feed room — run this inside a feed room")
		return
	}
	var lastPostID, lastError string
	var catchingUp, disabled bool
	if cli := igFeedClient(ce); cli != nil {
		if unlock := cli.lockIGFeedPortalPoll(ce.Portal.ID); unlock != nil {
			fm := meta.Feed
			lastPostID, lastError, catchingUp, disabled = fm.LastPostID, fm.LastError, fm.CatchingUp, fm.Disabled
			unlock()
		} else {
			fm := meta.Feed
			lastPostID, lastError, catchingUp, disabled = fm.LastPostID, fm.LastError, fm.CatchingUp, fm.Disabled
		}
	} else {
		fm := meta.Feed
		lastPostID, lastError, catchingUp, disabled = fm.LastPostID, fm.LastError, fm.CatchingUp, fm.Disabled
	}
	ce.Reply(fmt.Sprintf("Feed room: last_post=%s catching_up=%v disabled=%v last_error=%q",
		lastPostID, catchingUp, disabled, lastError))
}

func fnIGFeedToggle(ce *commands.Event) {
	if ce.Portal == nil {
		ce.Reply("Run this command inside a feed room")
		return
	}
	cli := igFeedClient(ce)
	if cli != nil && ce.Portal.PortalKey.Receiver != cli.UserLogin.ID {
		ce.Reply("This room belongs to a different login")
		return
	}
	if cli == nil {
		ce.Reply("Not logged in")
		return
	}
	unlock := cli.lockIGFeedPortalPoll(ce.Portal.ID)
	if unlock == nil {
		ce.Reply("Feed room is polling; try again in a moment")
		return
	}
	defer unlock()
	meta, _ := ce.Portal.Metadata.(*metaid.PortalMetadata)
	if meta == nil || meta.Feed == nil {
		ce.Reply("This is not a feed room — run this inside a feed room")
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

// pollIGStoriesPortal polls the IG stories tray portal. Tray order is
// ranked and items expire, so delivery is deduped by the bounded
// SeenIDs window: each cycle reads the tray, fetches its reels, and
// delivers only unseen story items in tray order.
// groupIGStoryPosts stacks unseen story items by author, preserving
// first-appearance order, so each person's set becomes one message.
// Anonymous items (no author) stay one per message.
// igStoriesSettleDelay is how long a new story batch waits before
// delivery so frames posted moments apart by the same author land in
// one stacked message instead of separate messages.
const igStoriesSettleDelay = 2 * time.Minute

// mergeIGStoryPosts appends unseen-by-ID posts from later fetches to the
// original list, preserving first-fetch order so a stack's anchor id
// (its first post) stays stable across the settle window.
func mergeIGStoryPosts(first, later []igfeed.Post) []igfeed.Post {
	seen := make(map[string]bool, len(first))
	for _, p := range first {
		seen[p.ID] = true
	}
	out := append([]igfeed.Post(nil), first...)
	for _, p := range later {
		if seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		out = append(out, p)
	}
	return out
}

// waitIGStoriesSettle blocks for the settle window, returning false if
// the poll context is cancelled first (disconnect must not hang on it).
func waitIGStoriesSettle(ctx context.Context) bool {
	t := time.NewTimer(igStoriesSettleDelay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func groupIGStoryPosts(posts []igfeed.Post, seen func(string) bool) [][]igfeed.Post {
	var out [][]igfeed.Post
	idx := map[string]int{}
	for _, post := range posts {
		if seen != nil && seen(post.ID) || !post.Deliverable() {
			continue
		}
		key := post.AuthorID
		if key == "" {
			key = "post:" + post.ID
		}
		if i, ok := idx[key]; ok {
			out[i] = append(out[i], post)
			continue
		}
		idx[key] = len(out)
		out = append(out, []igfeed.Post{post})
	}
	return out
}

// deliverIGStoryGroup queues all of one author's unseen story items as
// ONE message with a part per photo/video (album-style stack), so a
// person's story set reads as one card instead of many messages.
// Message id anchors on the first post's id (stable: unseen-only).
func (ic *IGClient) deliverIGStoryGroup(ctx context.Context, portal *bridgev2.Portal, posts []igfeed.Post) (bool, error) {
	if len(posts) == 0 {
		return false, nil
	}
	first := posts[0]
	ic.primeFeedGhost(ctx, parseIGID(first.AuthorID), first.AuthorName, first.AuthorAvatarURL)
	portalKey := portal.PortalKey
	msgID := igFeedMessageID(portal.ID, first.ID)
	sender := bridgev2.EventSender{Sender: metaid.MakeIGUserID(parseIGID(first.AuthorID))}
	var parts []*bridgev2.ConvertedMessagePart
	for i, post := range posts {
		conv := ic.convertIGFeedPost(ctx, portal, ic.Main.Bridge.Bot, post)
		for _, part := range conv.Parts {
			// Prefix part ids per post: every converted post starts
			// at "text"/"media-0", which would collide inside one
			// message and drop parts under the DB UNIQUE constraint.
			part.ID = networkid.PartID(fmt.Sprintf("s%d-%s", i, part.ID))
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return false, nil
	}
	evt := &simplevent.PreConvertedMessage{
		EventMeta: simplevent.EventMeta{
			Type:        bridgev2.RemoteEventMessage,
			PortalKey:   portalKey,
			Sender:      sender,
			Timestamp:   first.CreatedAt,
			StreamOrder: first.CreatedAt.UnixMilli(),
		},
		ID:   msgID,
		Data: &bridgev2.ConvertedMessage{Parts: parts},
	}
	res := ic.UserLogin.QueueRemoteEvent(evt)
	if !res.Success {
		return false, fmt.Errorf("queue story group %s: %s", first.ID, res.Error)
	}
	return ic.waitForIGDelivery(ctx, portal, msgID, len(parts)), nil
}

func (ic *IGClient) pollIGStoriesPortal(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata) error {
	cli := ic.Client
	if cli == nil || !cli.HasNativeSession() {
		return nil
	}
	// reels_media rejects oversized batches (HTTP 400 with the full
	// ~120-id tray; the probe's 6-id request worked). Tray order is
	// ranked and stories expire in 24h, so fetch a bounded head
	// slice per cycle instead of the whole tray.
	const maxReelsPerPoll = 12
	fetchTray := func() ([]igfeed.Post, error) {
		reelIDs, err := cli.FetchReelsTrayReelIDs(ctx)
		if err != nil {
			return nil, fmt.Errorf("stories tray fetch failed: %w", err)
		}
		if len(reelIDs) > maxReelsPerPoll {
			reelIDs = reelIDs[:maxReelsPerPoll]
		}
		posts, err := cli.FetchReelMedia(ctx, reelIDs)
		if err != nil {
			return nil, fmt.Errorf("stories media fetch failed: %w", err)
		}
		return posts, nil
	}
	posts, err := fetchTray()
	if err != nil {
		meta.LastError = err.Error()
		_ = portal.Save(ctx)
		return nil
	}
	meta.LastError = ""
	// Stack each author's story items into ONE message (multi-part
	// album-style) rather than a stream of separate messages: a
	// person's story set is meant to be viewed together, and one by
	// one means endless scrolling. Group by author, keeping first
	// appearance (tray/ranked) order.
	groups := groupIGStoryPosts(posts, meta.HasSeenID)
	if len(groups) > 0 {
		// Give frames posted moments apart a chance to join the same
		// stack: hold delivery for the settle window, then re-read the
		// tray once and fold any new frames into the author's group.
		if !waitIGStoriesSettle(ctx) {
			return nil
		}
		if later, err := fetchTray(); err != nil {
			ic.UserLogin.Log.Warn().Err(err).Str("portal", string(portal.ID)).Msg("IG stories settle refetch failed; delivering first batch")
		} else {
			posts = mergeIGStoryPosts(posts, later)
			groups = groupIGStoryPosts(posts, meta.HasSeenID)
		}
	}
	delivered := 0
	for _, group := range groups {
		confirmed, err := ic.deliverIGStoryGroup(ctx, portal, group)
		if err != nil {
			meta.LastError = fmt.Sprintf("story delivery failed: %v", err)
			continue
		}
		if !confirmed {
			continue
		}
		for _, post := range group {
			meta.RememberID(post.ID)
			delivered++
		}
		if err := portal.Save(ctx); err != nil {
			return fmt.Errorf("save stories seen window after group: %w", err)
		}
	}
	meta.LastPolledMS = time.Now().UnixMilli()
	ic.UserLogin.Log.Debug().Str("portal", string(portal.ID)).Int("delivered", delivered).Int("tray_items", len(posts)).Msg("IG stories poll done")
	if err := portal.Save(ctx); err != nil {
		return fmt.Errorf("save stories feed state: %w", err)
	}
	return nil
}
