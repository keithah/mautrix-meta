package connector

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
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/simplevent"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-meta/pkg/fbfeed"
	"go.mau.fi/mautrix-meta/pkg/feedcore"
	"go.mau.fi/mautrix-meta/pkg/feedmedia"
	"go.mau.fi/mautrix-meta/pkg/messagix/socket"
	"go.mau.fi/mautrix-meta/pkg/metaid"
)

// fbPostMessageID is the bridgev2 message id for a post in a feed portal.
// feed/home keeps the bare post id; group portals are scoped so the same
// post mirrored in two rooms does not collide ((portal, message) dedupe).
func fbPostMessageID(portalID networkid.PortalID, postID string) networkid.MessageID {
	if portalID == "feed/home" || portalID == "" {
		return networkid.MessageID(postID)
	}
	return networkid.MessageID(string(portalID) + "/" + postID)
}

// fbCommentMessageID scopes comments under their post's message id
// (the post id is already portal-scoped where needed).
func fbCommentMessageID(postMsgID networkid.MessageID, commentID string) networkid.MessageID {
	return networkid.MessageID(string(postMsgID) + "#" + commentID)
}

// convertFBFeedPost builds the Matrix parts for one post: caption merges
// onto the first media part, extra media follow as their own parts, and a
// (profile) (link) line closes the caption (sh-twitter shape). Failed
// downloads degrade to bare URL lines.
func (m *MetaClient) convertFBFeedPost(ctx context.Context, portal *bridgev2.Portal, sender bridgev2.EventSender, post fbfeed.Post) *bridgev2.ConvertedMessage {
	media := make([]feedmedia.Media, 0, len(post.MediaItems))
	if len(post.MediaItems) > 0 {
		for i, it := range post.MediaItems {
			ext := ".jpg"
			if it.Kind == "video" {
				ext = ".mp4"
			}
			media = append(media, feedmedia.Media{
				URL: it.URL, Kind: it.Kind, Width: it.Width, Height: it.Height,
				DurationMS: it.DurationMS, ThumbnailURL: it.ThumbnailURL,
				FileNameHint: fmt.Sprintf("%s-%d%s", post.PostID, i, ext),
			})
		}
	} else {
		for i, u := range post.ImageURLs {
			media = append(media, feedmedia.Media{URL: u, Kind: "image", FileNameHint: fmt.Sprintf("%s-%d.jpg", post.PostID, i)})
		}
		for i, u := range post.VideoURLs {
			media = append(media, feedmedia.Media{URL: u, Kind: "video", FileNameHint: fmt.Sprintf("%s-%d.mp4", post.PostID, i)})
		}
	}
	caption := strings.TrimSpace(post.Text)
	linkLine := fbFeedLinkLine(post)
	plainLinkLine := ""
	if post.AuthorURL != "" && post.Permalink != "" {
		plainLinkLine = "(profile) " + post.AuthorURL + " (link) " + post.Permalink
	} else if post.Permalink != "" {
		plainLinkLine = "(link) " + post.Permalink
	}
	intent := m.Main.Bridge.Bot
	parts := make([]*bridgev2.ConvertedMessagePart, len(media))
	var fallbackURLs []string
	var partsMu sync.Mutex
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i, mm := range media {
		wg.Add(1)
		go func(slot int, mm feedmedia.Media) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			part, err := feedmedia.Part(ctx, intent, mm, feedmedia.Options{})
			if err != nil {
				m.UserLogin.Log.Debug().Err(err).Str("media_url", mm.URL).Msg("FB feed media re-host failed; linking instead")
				partsMu.Lock()
				fallbackURLs = append(fallbackURLs, mm.URL)
				partsMu.Unlock()
				return
			}
			parts[slot] = part
		}(i, mm)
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
		var lines []string
		if plainLinkLine != "" {
			lines = append(lines, plainLinkLine)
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
	// Stable part IDs: empty IDs collide in the message DB
	// (UNIQUE constraint) and drop every part after the first.
	for i, part := range parts {
		if part.ID == "" {
			part.ID = networkid.PartID(fmt.Sprintf("media-%d", i))
		}
	}
	// Caption via MergeCaption (sh-twitter shape): media keeps
	// FileName=filename, Body=caption text. Hand-setting Body with
	// FileName="" gets wiped by EnsureHasHTML downstream.
	var lines []string
	if plainLinkLine != "" {
		lines = append(lines, plainLinkLine)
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

// fbFeedLinkLine renders the "(profile) (link)" HTML line.
func fbFeedLinkLine(post fbfeed.Post) string {
	var parts []string
	if post.AuthorURL != "" {
		parts = append(parts, `<a href="`+html.EscapeString(post.AuthorURL)+`">(profile)</a>`)
	}
	if post.Permalink != "" {
		parts = append(parts, `<a href="`+html.EscapeString(post.Permalink)+`">(link)</a>`)
	}
	return strings.Join(parts, " ")
}

// refreshFBGhostAvatarFromContacts fills a ghost's avatar from the
// contact-info API. Group feed story actors have no profile_picture in
// the payload, so this is the only source for most group authors.
func (m *MetaClient) refreshFBGhostAvatarFromContacts(ctx context.Context, ghost *bridgev2.Ghost, authorID string) {
	if m.Client == nil || authorID == "" {
		return
	}
	// Throttle failed lookups: authors with no public picture would
	// otherwise cost a contact API call on every post they make.
	m.cookieSaveLock.Lock()
	if m.lastContactAvatarTry == nil {
		m.lastContactAvatarTry = make(map[string]time.Time)
	}
	if last, ok := m.lastContactAvatarTry[authorID]; ok && time.Since(last) < 24*time.Hour {
		m.cookieSaveLock.Unlock()
		return
	}
	m.lastContactAvatarTry[authorID] = time.Now()
	m.cookieSaveLock.Unlock()
	resp, err := m.Client.ExecuteTasks(ctx, &socket.GetContactsFullTask{
		ContactID: parseFBID(authorID),
	})
	if err != nil {
		m.UserLogin.Log.Debug().Err(err).Str("author_id", authorID).Msg("Contact avatar fetch failed")
		return
	}
	if len(resp.LSDeleteThenInsertContact) == 0 {
		return
	}
	info := m.wrapUserInfo(resp.LSDeleteThenInsertContact[0])
	if info == nil || info.Avatar == nil || info.Avatar.ID == "" {
		return
	}
	ghost.UpdateAvatar(ctx, info.Avatar)
	if ghost.AvatarMXC != "" {
		m.cookieSaveLock.Lock()
		delete(m.lastContactAvatarTry, authorID)
		m.cookieSaveLock.Unlock()
	}
}

// convertFBFeedComment converts one comment (body + profile link line).

// primeFBFeedGhost primes a feed author's ghost with the name/avatar
// from the feed payload so messages show the real sender icon. It sets
// them directly (UpdateName/UpdateAvatar) instead of UpdateInfo: an
// UpdateInfo with a nil avatar marks the ghost as "avatar set" with no
// avatar, after which bridgev2 never refetches and the author shows
// initials forever.
func (m *MetaClient) primeFBFeedGhost(ctx context.Context, authorID, name, avatarURL string) {
	if authorID == "" || (name == "" && avatarURL == "") {
		return
	}
	ghost, err := m.Main.Bridge.GetGhostByID(ctx, m.makeEventSender(parseFBID(authorID)).Sender)
	if err != nil || ghost == nil {
		return
	}
	if name != "" {
		// Same ghosts as the DM path: apply the configured
		// displayname template so feed priming does not fight it.
		parsedID, _ := strconv.ParseInt(authorID, 10, 64)
		wrapped := m.Main.Config.FormatDisplayname(DisplaynameParams{DisplayName: name, ID: parsedID})
		if wrapped == "" {
			wrapped = name
		}
		if ghost.Name != wrapped || !ghost.NameSet {
			ghost.UpdateName(ctx, wrapped)
		}
	}
	if avatarURL == "" && ghost.AvatarMXC == "" {
		// Group-feed actor nodes carry no profile_picture at all
		// (verified against a live capture), so fetch the profile
		// through the contact-info API the DM path already uses.
		m.refreshFBGhostAvatarFromContacts(ctx, ghost, authorID)
		if ghost.AvatarMXC != "" {
			return
		}
	}
	// UpdateAvatar re-downloads whenever the MXC is still empty, so a
	// transient failure here retries on the author's next post.
	if avatarURL != "" && ghost.AvatarMXC == "" {
		ghost.UpdateAvatar(ctx, &bridgev2.Avatar{
			ID: networkid.AvatarID("feed:" + avatarURL),
			Get: func(ctx context.Context) ([]byte, error) {
				return mediadl.DownloadAvatar(ctx, avatarURL)
			},
		})
	}
}

func (m *MetaClient) convertFBFeedComment(c fbfeed.Comment) *bridgev2.ConvertedMessage {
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

func parseFBID(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

// waitForFBDelivery polls the message DB until every expected part of
// msgID has a Matrix event id, or timeout elapses. QueueRemoteEvent only
// queues: the actual send happens later on the portal goroutine, and a
// send un-archives a space-only room — archiving before the send lands
// therefore loses to it. Returns true when all parts landed.
func (m *MetaClient) waitForFBDelivery(ctx context.Context, portal *bridgev2.Portal, msgID networkid.MessageID, wantParts int) bool {
	if wantParts <= 0 {
		wantParts = 1
	}
	deadline := time.Now().Add(12 * time.Second)
	for {
		parts, err := m.Main.Bridge.DB.Message.GetAllPartsByID(ctx, portal.Receiver, msgID)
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

// deliverFBPost queues one post (+ its comments thread) into the portal.
func (m *MetaClient) deliverFBPost(ctx context.Context, portal *bridgev2.Portal, fetcher *fbfeed.Fetcher, meta *metaid.FeedPortalMetadata, post fbfeed.Post) (confirmed bool, err error) {
	m.primeFBFeedGhost(ctx, post.AuthorID, post.AuthorName, post.AuthorAvatarURL)
	portalKey := portal.PortalKey
	msgID := fbPostMessageID(portal.ID, post.PostID)
	sender := m.makeEventSender(parseFBID(post.AuthorID))
	converted := m.convertFBFeedPost(ctx, portal, sender, post)
	evt := &simplevent.PreConvertedMessage{
		EventMeta: simplevent.EventMeta{
			Type:        bridgev2.RemoteEventMessage,
			PortalKey:   portalKey,
			Sender:      sender,
			Timestamp:   post.CreationTime,
			StreamOrder: post.CreationTime.UnixMilli(),
		},
		ID:   msgID,
		Data: converted,
	}
	res := m.UserLogin.QueueRemoteEvent(evt)
	if !res.Success {
		return false, fmt.Errorf("queue post %s: %s", post.PostID, res.Error)
	}
	var commentMsgIDs []networkid.MessageID
	// Placement re-assert is registered before the comments fetch: that
	// fetch can fail and return early below, and an early return before
	// this defer was registered skipped the re-archive entirely,
	// leaving a space-only room in the inbox until the next poll.
	defer func() {
		// Confirm the post's own send landed before callers checkpoint
		// (watermark / seen window). Archiving earlier races the send
		// (which un-archives) and loses; comment parts queued below
		// must also land before a space-only room is re-archived.
		confirmed = m.waitForFBDelivery(context.WithoutCancel(ctx), portal, msgID, len(converted.Parts))
		if meta.Kind == metaid.FeedKindGroup {
			// One shared deadline for all comment parts: waiting per
			// part could block the poll for minutes on a dead send.
			waitCtx, waitCancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			for _, cid := range commentMsgIDs {
				if !m.waitForFBDelivery(waitCtx, portal, cid, 1) {
					break
				}
			}
			waitCancel()
			m.assertFeedGroupPlacementNow(context.WithoutCancel(ctx), portal, meta)
		}
	}()
	// Comments (best-effort at poll time; failures degrade to a later
	// backfill rather than failing the post).
	loc := "GROUP_PERMALINK"
	if meta.Kind == metaid.FeedKindHome || meta.Kind == metaid.FeedKindForYou {
		loc = "NEWSFEED_PERMALINK"
	}
	comments, _, err := func() ([]fbfeed.Comment, fbfeed.PageInfo, error) {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cs, pi, e := fetcher.FetchComments(cctx, post.FeedbackID, loc, "")
		if e == nil {
			return cs, pi, nil
		}
		// One retry with a FRESH timeout (the first attempt may have
		// burned the full budget): a transient failure must not cost
		// the post its thread for ever, since the watermark moves
		// past it after this delivery.
		select {
		case <-ctx.Done():
			return cs, pi, e
		case <-time.After(2 * time.Second):
		}
		cctx2, cancel2 := context.WithTimeout(ctx, 30*time.Second)
		defer cancel2()
		return fetcher.FetchComments(cctx2, post.FeedbackID, loc, "")
	}()
	if err != nil {
		m.UserLogin.Log.Warn().Err(err).Str("post_id", post.PostID).Msg("Failed to fetch comments for feed post")
		return confirmed, nil
	}
	if len(comments) > 30 {
		comments = comments[:30]
	}
	byParent := map[string][]fbfeed.Comment{}
	var tops []fbfeed.Comment
	for _, c := range comments {
		if c.ParentID == "" {
			tops = append(tops, c)
		} else {
			byParent[c.ParentID] = append(byParent[c.ParentID], c)
		}
	}
	// Inline replies arrive in the same page as their parent; they are
	// flattened under the post root like the fetched depth-1 ones so a
	// reply preview is never silently dropped.
	deliverReply := func(r fbfeed.Comment) {
		rid := fbCommentMessageID(msgID, r.ID)
		replyConverted := m.convertFBFeedComment(r)
		root := msgID
		replyConverted.ThreadRoot = &root
		commentMsgIDs = append(commentMsgIDs, rid)
		m.UserLogin.QueueRemoteEvent(&simplevent.PreConvertedMessage{
			EventMeta: simplevent.EventMeta{
				Type:        bridgev2.RemoteEventMessage,
				PortalKey:   portalKey,
				Sender:      m.makeEventSender(parseFBID(r.AuthorID)),
				Timestamp:   r.CreatedAt,
				StreamOrder: r.CreatedAt.UnixMilli(),
			},
			ID:   rid,
			Data: replyConverted,
		})
	}
	for _, c := range tops {
		cid := fbCommentMessageID(msgID, c.ID)
		converted := m.convertFBFeedComment(c)
		root := msgID
		converted.ThreadRoot = &root
		commentMsgIDs = append(commentMsgIDs, cid)
		cevt := &simplevent.PreConvertedMessage{
			EventMeta: simplevent.EventMeta{
				Type:        bridgev2.RemoteEventMessage,
				PortalKey:   portalKey,
				Sender:      m.makeEventSender(parseFBID(c.AuthorID)),
				Timestamp:   c.CreatedAt,
				StreamOrder: c.CreatedAt.UnixMilli(),
			},
			ID:   cid,
			Data: converted,
		}
		res := m.UserLogin.QueueRemoteEvent(cevt)
		if !res.Success {
			continue
		}
		for _, inline := range byParent[c.ID] {
			deliverReply(inline)
		}
		// Depth-1 replies when the inline preview is incomplete.
		if c.HasUnreadReplies(countReplies(comments, c.ID)) {
			repliesCtx, repliesCancel := context.WithTimeout(ctx, 30*time.Second)
			replies, _, rErr := fetcher.FetchReplies(repliesCtx, c.FeedbackID, c.ExpansionToken, loc, "")
			repliesCancel()
			if rErr != nil {
				continue
			}
			// Flatten: depth-1 replies thread under the post in this room.
			for _, r := range replies {
				deliverReply(r)
			}
		}
	}
	return confirmed, nil
}

func countReplies(comments []fbfeed.Comment, parentID string) int {
	n := 0
	for _, c := range comments {
		if c.ParentID == parentID {
			n++
		}
	}
	return n
}

// pollFBFeedPortal runs one poll cycle for one feed portal.
func (m *MetaClient) pollFBFeedPortal(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata) error {
	if meta.Disabled {
		return nil
	}
	// Placement is asserted after delivery (below) and once more at
	// poll end; asserting it here as well doubled the DB reads, the
	// MuteRoom calls and the space-child checks for every group on
	// every tick.
	m.ensureMessagixClient()
	if m.Client == nil || m.LoginMeta == nil || m.LoginMeta.Cookies == nil {
		// Logged out (cookies cleared): skip quietly instead of
		// dereferencing a nil client (panic crash-looped the bridge).
		return nil
	}
	fetcher := m.fbFeedFetcher()
	postsByKey := map[string]fbfeed.Post{}
	fetch := func(cursor string) (feedcore.Page, error) {
		var posts []fbfeed.Post
		var pi fbfeed.PageInfo
		var err error
		if meta.Kind == metaid.FeedKindGroup {
			posts, pi, err = fetcher.FetchGroupPage(ctx, meta.GroupID, cursor, 3)
		} else if meta.IsForYou() {
			posts, pi, err = fetcher.FetchForYouPage(ctx, cursor, 5)
		} else {
			posts, pi, err = fetcher.FetchHomePage(ctx, cursor, 5)
		}
		items := make([]feedcore.Item, 0, len(posts))
		for _, post := range posts {
			if meta.Kind == metaid.FeedKindHome && post.GroupID != "" {
				// Group posts live in their own group rooms, never the
				// followers-recent home room. For You may surface a
				// group post as a recommendation, so it is kept there.
				continue
			}
			items = append(items, feedcore.Item{Key: post.PostID, CreatedAt: post.CreationTime})
			postsByKey[post.PostID] = post
		}
		return feedcore.Page{Items: items, EndCursor: pi.EndCursor, HasNext: pi.HasNextPage}, err
	}
	if meta.Kind == metaid.FeedKindStories {
		return m.pollFBStoriesPortal(ctx, portal, meta, fetcher)
	}
	if meta.IsForYou() {
		return m.pollFBForYouPortal(ctx, portal, meta, fetcher, fetch, postsByKey)
	}
	// Freshness first: while a backlog scan is in progress, newer posts
	// keep arriving at the head. Walking only the saved cursor left the
	// room hours stale (the scan drains oldest-first). Fetch the head
	// page against the real watermark and deliver anything new before
	// resuming the backlog scan below.
	if meta.CatchingUp && meta.LastPostTimeMS > 0 {
		var wmTime time.Time
		wmTime = time.UnixMilli(meta.LastPostTimeMS)
		head := feedcore.Collect(fetch, "", meta.LastPostID, wmTime, 2)
		if head.Reason != feedcore.StopError && len(head.Collected) > 0 {
			_, _, _, derr := feedcore.DeliverAll(head.Collected, func(it feedcore.Item) error {
				post, ok := postsByKey[it.Key]
				if !ok {
					return fmt.Errorf("post %s missing from fetched pages", it.Key)
				}
				confirmed, err := m.deliverFBPost(ctx, portal, fetcher, meta, post)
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
			})
			if derr != nil {
				m.UserLogin.Log.Warn().Err(derr).Msg("FB feed head-pass delivery partially failed")
			}
		}
	}
	startCursor, floorKey, floorMS := meta.ScanStart()
	var wmTime time.Time
	if floorMS > 0 {
		wmTime = time.UnixMilli(floorMS)
	}
	res := feedcore.Collect(fetch, startCursor, floorKey, wmTime, 3)
	m.UserLogin.Log.Debug().Str("portal", string(portal.ID)).Int("collected", len(res.Collected)).Str("reason", res.Reason.String()).Str("newest", res.NewestKey).Msg("FB feed poll collected")
	if res.Reason == feedcore.StopError {
		meta.LastError = fmt.Sprintf("feed fetch failed: %v", res.Err)
		// Deliver whatever the partial page collected (watermark
		// advances per confirmed post), then keep catch-up state on
		// transient errors so the scan resumes; only a cursor the
		// server rejects is dropped, or the poll never sees the head.
		if len(res.Collected) > 0 {
			_, _, _, derr := feedcore.DeliverAll(res.Collected, func(it feedcore.Item) error {
				post, ok := postsByKey[it.Key]
				if !ok {
					return fmt.Errorf("post %s missing from fetched pages", it.Key)
				}
				confirmed, err := m.deliverFBPost(ctx, portal, fetcher, meta, post)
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
			})
			if derr != nil {
				m.UserLogin.Log.Warn().Err(derr).Msg("FB feed partial-page delivery failed (watermark at last delivered item)")
			}
		}
		errText := fmt.Sprintf("%v", res.Err)
		if strings.Contains(errText, "invalid_cursor") || strings.Contains(errText, "noncoercible") ||
			strings.Contains(errText, "missing_required_variable") {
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
	delivered := 0
	_, _, _, derr := feedcore.DeliverAll(res.Collected, func(it feedcore.Item) error {
		post, ok := postsByKey[it.Key]
		if !ok {
			return fmt.Errorf("post %s missing from fetched pages", it.Key)
		}
		confirmed, err := m.deliverFBPost(ctx, portal, fetcher, meta, post)
		if err != nil {
			return err
		}
		if !confirmed {
			// Queued but unconfirmed: do not advance the watermark
			// past it, so the next poll retries delivery.
			return fmt.Errorf("post %s queued but delivery unconfirmed", it.Key)
		}
		delivered++
		// The watermark only ever moves forward: during catch-up the
		// delivered items are older than posts already bridged, so a
		// blind assignment would walk it backwards.
		if ms := it.CreatedAt.UnixMilli(); ms > meta.LastPostTimeMS {
			meta.LastPostID = it.Key
			meta.LastPostTimeMS = ms
		}
		if err := portal.Save(ctx); err != nil {
			return fmt.Errorf("save watermark after %s: %w", it.Key, err)
		}
		return nil
	})
	if derr != nil {
		m.UserLogin.Log.Warn().Err(derr).Msg("FB feed delivery partially failed (watermark at last delivered item; next poll resumes)")
	}
	// Advance the resume cursor only now that the batch delivered: a
	// restart (or crash) before this point must resume the same scan
	// from the previous cursor/floor, not skip the undelivered pages.
	if derr == nil {
		meta.LastPolledMS = time.Now().UnixMilli()
	}
	if derr == nil && advanceCursor {
		meta.CatchingUp = true
		meta.NextCursor = res.ResumeCursor
		meta.CatchUpFloorID, meta.CatchUpFloorMS, meta.CatchUpFloorSet = floorKey, floorMS, true
	}
	// Catch-up state is recorded only after delivery: a failed batch
	// must not be marked complete, or the posts it never reached are
	// skipped for good.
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
		m.UserLogin.Log.Info().Str("portal", string(portal.ID)).Msg("Feed catch-up stopped at the round limit")
	case derr != nil:
		meta.CatchingUp = true
		// Re-walk from the top; the floor keeps older pages in scope
		// and bridgev2 dedupes anything already delivered.
		meta.NextCursor = ""
		meta.CatchUpRounds = catchUpRounds
		meta.CatchUpFloorID, meta.CatchUpFloorMS, meta.CatchUpFloorSet = floorKey, floorMS, true
	case res.Reason.Completed() || res.Reason == feedcore.StopRepeatedCursor:
		// A cursor the server keeps returning cannot make progress;
		// leaving it set would pin this room in catch-up for ever.
		if res.Reason == feedcore.StopRepeatedCursor {
			meta.LastError = "pagination cursor repeated; restarted from the newest page"
			m.UserLogin.Log.Warn().Str("portal", string(portal.ID)).Msg("Feed pagination cursor repeated; resetting catch-up")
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
	m.assertFeedGroupPlacementAfterPoll(ctx, portal, meta)
	if err := portal.Save(ctx); err != nil {
		return fmt.Errorf("save catch-up state: %w", err)
	}
	return nil
}

// pollFBForYouPortal polls the ranked FB For You portal. Ranked pages are
// not chronological, so delivery is deduped by the bounded SeenIDs window
// rather than the timestamp watermark; each cycle fetches the head page
// once and delivers only posts not seen before, in ranked order.
func (m *MetaClient) pollFBForYouPortal(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata, fetcher *fbfeed.Fetcher, fetch func(string) (feedcore.Page, error), postsByKey map[string]fbfeed.Post) error {
	// Ranked pages repeat heavily between polls and page 1 alone often
	// carries nothing new; walk a few pages per cycle so the room
	// actually fills. SeenIDs dedupe keeps this cheap on repeats.
	res := feedcore.CollectRanked(fetch, 5)
	m.UserLogin.Log.Debug().Str("portal", string(portal.ID)).Int("collected", len(res.Collected)).Str("reason", res.Reason.String()).Str("newest", res.NewestKey).Msg("FB For You feed poll collected")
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
		confirmed, err := m.deliverFBPost(ctx, portal, fetcher, meta, post)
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
		m.UserLogin.Log.Warn().Err(derr).Msg("FB For You feed delivery partially failed")
	} else {
		meta.LastPolledMS = time.Now().UnixMilli()
	}
	m.assertFeedGroupPlacementAfterPoll(ctx, portal, meta)
	if err := portal.Save(ctx); err != nil {
		return fmt.Errorf("save For You feed state: %w", err)
	}
	return nil
}

// pollFBStoriesPortal polls the FB stories tray portal. Tray order is
// ranked and items expire, so like For You this dedupes by the bounded
// SeenIDs window rather than a timestamp watermark. Stories are
// delivered as-is (no comment threads: tray stories do not expose the
// post comment surface this bridge mirrors).
// groupFBStoryPosts stacks unseen story items by author, preserving
// first-appearance (tray) order, so each person's set becomes one
// message. Anonymous items (no author) stay one per message.
func groupFBStoryPosts(posts []fbfeed.Post, seen func(string) bool) [][]fbfeed.Post {
	var out [][]fbfeed.Post
	idx := map[string]int{}
	for _, post := range posts {
		if seen != nil && seen(post.PostID) || !post.Deliverable() {
			continue
		}
		key := post.AuthorID
		if key == "" {
			key = "post:" + post.PostID
		}
		if i, ok := idx[key]; ok {
			out[i] = append(out[i], post)
			continue
		}
		idx[key] = len(out)
		out = append(out, []fbfeed.Post{post})
	}
	return out
}

// deliverFBStoryGroup queues all of one author's unseen story items as
// ONE message with a part per photo/video (album-style stack), so a
// person's story set reads as one card instead of many messages.
// Message id anchors on the first post's id (stable: unseen-only).
func (m *MetaClient) deliverFBStoryGroup(ctx context.Context, portal *bridgev2.Portal, posts []fbfeed.Post) (confirmed bool, msgID networkid.MessageID, err error) {
	if len(posts) == 0 {
		return false, "", nil
	}
	first := posts[0]
	m.primeFBFeedGhost(ctx, first.AuthorID, first.AuthorName, first.AuthorAvatarURL)
	msgID = fbPostMessageID(portal.ID, first.PostID)
	sender := m.makeEventSender(parseFBID(first.AuthorID))
	var parts []*bridgev2.ConvertedMessagePart
	for i, post := range posts {
		conv := m.convertFBFeedPost(ctx, portal, sender, post)
		for _, part := range conv.Parts {
			// Prefix part ids per post: every converted post starts
			// at "text"/"media-0", which would collide inside one
			// message and drop parts under the DB UNIQUE constraint.
			part.ID = networkid.PartID(fmt.Sprintf("s%d-%s", i, part.ID))
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return false, msgID, nil
	}
	converted := &bridgev2.ConvertedMessage{Parts: parts}
	res := m.UserLogin.QueueRemoteEvent(&simplevent.PreConvertedMessage{
		EventMeta: simplevent.EventMeta{
			Type:        bridgev2.RemoteEventMessage,
			PortalKey:   portal.PortalKey,
			Sender:      sender,
			Timestamp:   first.CreationTime,
			StreamOrder: first.CreationTime.UnixMilli(),
		},
		ID:   msgID,
		Data: converted,
	})
	if !res.Success {
		return false, msgID, fmt.Errorf("queue story group %s: %s", first.PostID, res.Error)
	}
	return m.waitForFBDelivery(ctx, portal, msgID, len(converted.Parts)), msgID, nil
}

func (m *MetaClient) pollFBStoriesPortal(ctx context.Context, portal *bridgev2.Portal, meta *metaid.FeedPortalMetadata, fetcher *fbfeed.Fetcher) error {
	posts, failedBuckets, err := fetcher.FetchStories(ctx, 12, 12)
	if err == nil && failedBuckets > 0 {
		m.UserLogin.Log.Warn().Int("failed_buckets", failedBuckets).Msg("FB stories: some buckets failed to fetch")
	}
	if err != nil {
		meta.LastError = fmt.Sprintf("stories tray fetch failed: %v", err)
		_ = portal.Save(ctx)
		return nil
	}
	meta.LastError = ""
	meta.LastPolledMS = time.Now().UnixMilli()
	// Stack each author's story items into ONE message (multi-part
	// album-style) instead of one message per photo/video: a story
	// bucket is meant to be viewed as a set, and separate messages
	// mean endless scrolling. Group by author in first-appearance
	// (tray) order.
	groups := groupFBStoryPosts(posts, meta.HasSeenID)
	delivered := 0
	for _, group := range groups {
		confirmed, msgID, err := m.deliverFBStoryGroup(ctx, portal, group)
		if err != nil {
			meta.LastError = fmt.Sprintf("story delivery failed: %v", err)
			continue
		}
		if !confirmed {
			// Unconfirmed: leave eligible for the next poll instead
			// of recording it seen and dropping it for good.
			continue
		}
		for _, post := range group {
			meta.RememberID(post.PostID)
			delivered++
		}
		if err := portal.Save(ctx); err != nil {
			return fmt.Errorf("save stories seen window after %s: %w", msgID, err)
		}
	}
	m.UserLogin.Log.Debug().Str("portal", string(portal.ID)).Int("delivered", delivered).Int("tray", len(posts)).Msg("FB stories poll done")
	m.assertFeedGroupPlacementAfterPoll(ctx, portal, meta)
	if err := portal.Save(ctx); err != nil {
		return fmt.Errorf("save stories feed state: %w", err)
	}
	return nil
}
