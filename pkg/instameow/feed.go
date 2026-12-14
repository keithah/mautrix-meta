package instameow

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/mautrix-meta/pkg/igfeed"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

// TimelineOptions controls one feed/timeline fetch. Keep the zero value
// valid: it performs a cold-start (ranked) fetch like the app does on open.
type TimelineOptions struct {
	// MaxID is the pagination cursor from a previous page's next_max_id.
	MaxID string
	// Reason overrides the fetch reason ("cold_start_fetch",
	// "pull_to_refresh", "pagination"). Pagination forces "pagination".
	Reason string
	// PullToRefresh sets is_pull_to_refresh=1 (with a pull_to_refresh reason
	// when Reason is empty).
	PullToRefresh bool
	// PaginationSource selects the feed variant sent as the
	// `pagination_source` header ("following" for the chronological
	// Following tab; "" = ranked home). The app defaults this header to the
	// recommended feed; patched clients rewrite it to get followed-only.
	PaginationSource string
	// Variant is sent as the `variant` form field (probe variant).
	Variant string
	// ForYou selects the ranked For You timeline parser (followed media
	// plus recommended explore_story media; ads still filtered).
	ForYou bool
	// SeenPosts marks media ids as seen (comma-joined media pk_owner form).
	SeenPosts string
	// LatestStoryPK is forwarded as latest_story_pk when set.
	LatestStoryPK string
	// IsPrefetch is sent as is_prefetch (default 0).
	IsPrefetch bool
}

type timelinePayload struct {
	nativeUserIDs
	IsPrefetch                  string `json:"is_prefetch"`
	FeedViewInfo                string `json:"feed_view_info"`
	SeenPosts                   string `json:"seen_posts"`
	PhoneID                     string `json:"phone_id"`
	IsPullToRefresh             string `json:"is_pull_to_refresh"`
	BatteryLevel                string `json:"battery_level"`
	TimezoneOffset              string `json:"timezone_offset"`
	CSRFTok                     string `json:"_csrftoken"`
	ClientSessionID             string `json:"client_session_id"`
	DeviceID                    string `json:"device_id"`
	UUID                        string `json:"_uuid"`
	IsCharging                  string `json:"is_charging"`
	IsAsyncAdsInHeadloadEnabled string `json:"is_async_ads_in_headload_enabled"`
	RTIDeliveryBackend          string `json:"rti_delivery_backend"`
	IsAsyncAdsDoubleRequest     string `json:"is_async_ads_double_request"`
	WillSoundOn                 string `json:"will_sound_on"`
	IsAsyncAdsRTI               string `json:"is_async_ads_rti"`
	RecoveredFromCrash          string `json:"recovered_from_crash"`
	PushDisabled                string `json:"push_disabled"`
	LatestStoryPK               string `json:"latest_story_pk,omitempty"`
	Reason                      string `json:"reason"`
	MaxID                       string `json:"max_id,omitempty"`
	// PaginationSource mirrors the header as a form field; some surfaces
	// read the variant from the body instead.
	PaginationSource string `json:"pagination_source,omitempty"`
	Variant          string `json:"variant,omitempty"`
}

// FetchTimelinePage fetches one home-timeline page via the signed native
// /api/v1/feed/timeline/ endpoint (POST form, signed_body). Requires a
// native session (HasNativeSession); web-cookie sessions are not supported
// here because the native signature is what the endpoint expects.
func (c *Client) FetchTimelinePage(ctx context.Context, opts TimelineOptions) ([]igfeed.Post, string, bool, error) {
	if c == nil {
		return nil, "", false, ErrClientIsNil
	}
	session := c.GetInstagramNativeSession()
	if session == nil || session.Authorization == "" {
		return nil, "", false, ErrNativeSessionMissing
	}
	device := session.Device
	_, tzOffset := time.Now().Zone()
	reason := opts.Reason
	if opts.MaxID != "" {
		if reason == "" {
			reason = "pagination"
		}
	} else if reason == "" {
		if opts.PullToRefresh {
			reason = "pull_to_refresh"
		} else {
			reason = "cold_start_fetch"
		}
	}
	pull := "0"
	if opts.PullToRefresh && opts.MaxID == "" {
		pull = "1"
	}
	prefetch := "0"
	if opts.IsPrefetch {
		prefetch = "1"
	}
	payload := timelinePayload{
		nativeUserIDs:               newNativeUserIDs(session),
		IsPrefetch:                  prefetch,
		FeedViewInfo:                "",
		SeenPosts:                   opts.SeenPosts,
		PhoneID:                     device.PhoneID,
		IsPullToRefresh:             pull,
		BatteryLevel:                "80",
		TimezoneOffset:              strconv.Itoa(tzOffset),
		ClientSessionID:             c.pigeonSessionID,
		DeviceID:                    device.DeviceID,
		UUID:                        device.DeviceID,
		IsCharging:                  "0",
		IsAsyncAdsInHeadloadEnabled: "0",
		RTIDeliveryBackend:          "0",
		IsAsyncAdsDoubleRequest:     "0",
		WillSoundOn:                 "1",
		IsAsyncAdsRTI:               "0",
		LatestStoryPK:               opts.LatestStoryPK,
		Reason:                      reason,
		MaxID:                       opts.MaxID,
		PaginationSource:            opts.PaginationSource,
		Variant:                     opts.Variant,
	}
	body, err := c.makeNativeTimelineRequest(ctx, &payload, opts.PaginationSource)
	if err != nil {
		return nil, "", false, fmt.Errorf("fetch timeline page: %w", err)
	}
	if opts.ForYou {
		return igfeed.ParseTimelineForYou(body)
	}
	return igfeed.ParseTimeline(body)
}

// FetchTimelineRaw fetches one timeline page and returns the raw body, for
// probes and fixtures. Same request as FetchTimelinePage.
func (c *Client) FetchTimelineRaw(ctx context.Context, opts TimelineOptions) ([]byte, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	session := c.GetInstagramNativeSession()
	if session == nil || session.Authorization == "" {
		return nil, ErrNativeSessionMissing
	}
	device := session.Device
	_, tzOffset := time.Now().Zone()
	reason := opts.Reason
	if opts.MaxID != "" {
		if reason == "" {
			reason = "pagination"
		}
	} else if reason == "" {
		if opts.PullToRefresh {
			reason = "pull_to_refresh"
		} else {
			reason = "cold_start_fetch"
		}
	}
	pull := "0"
	if opts.PullToRefresh && opts.MaxID == "" {
		pull = "1"
	}
	return c.makeNativeTimelineRequest(ctx, &timelinePayload{
		nativeUserIDs:               newNativeUserIDs(session),
		IsPrefetch:                  "0",
		PhoneID:                     device.PhoneID,
		IsPullToRefresh:             pull,
		BatteryLevel:                "80",
		TimezoneOffset:              strconv.Itoa(tzOffset),
		ClientSessionID:             c.pigeonSessionID,
		DeviceID:                    device.DeviceID,
		UUID:                        device.DeviceID,
		IsCharging:                  "0",
		IsAsyncAdsInHeadloadEnabled: "0",
		RTIDeliveryBackend:          "0",
		IsAsyncAdsDoubleRequest:     "0",
		WillSoundOn:                 "1",
		IsAsyncAdsRTI:               "0",
		LatestStoryPK:               opts.LatestStoryPK,
		Reason:                      reason,
		MaxID:                       opts.MaxID,
		PaginationSource:            opts.PaginationSource,
		Variant:                     opts.Variant,
	}, opts.PaginationSource)
}

// makeNativeTimelineRequest signs the timeline form and posts it, adding the
// pagination_source header when a feed variant is requested. The header is
// how the app distinguishes the ranked home feed from the chronological
// Following tab (patched clients rewrite the same header).
func (c *Client) makeNativeTimelineRequest(ctx context.Context, payload any, paginationSource string) ([]byte, error) {
	body, err := signedBody(payload)
	if err != nil {
		return nil, err
	}
	headers := c.nativeAPIHeaders("feed/timeline/")
	if paginationSource != "" {
		headers.Set("pagination_source", paginationSource)
	}
	resp, respBody, err := c.http.MakeRequest(ctx, instagramMobileAPIBase+"feed/timeline/", http.MethodPost, headers, body, types.FORM)
	if err != nil {
		c.checkResponseError(err)
		return nil, err
	}
	c.updateNativeSession(ctx, resp)
	var status struct {
		Status string `json:"status"`
	}
	if err = json.Unmarshal(respBody, &status); err != nil {
		return nil, fmt.Errorf("failed to parse response status: %w", err)
	} else if status.Status != "ok" {
		return nil, fmt.Errorf("unexpected response status %q", status.Status)
	}
	return respBody, nil
}

// FetchMediaCommentsPage fetches one page of top-level comments for a media
// id (pk_owner form, e.g. "12345_67890"). Pass nextMaxID to page older, or
// nextMinID to page newer (headload) — not both.
func (c *Client) FetchMediaCommentsPage(ctx context.Context, mediaID, nextMaxID, nextMinID string) (igfeed.CommentsPage, error) {
	if c == nil {
		return igfeed.CommentsPage{}, ErrClientIsNil
	}
	if !c.HasNativeSession() {
		return igfeed.CommentsPage{}, ErrNativeSessionMissing
	}
	if nextMaxID != "" && nextMinID != "" {
		return igfeed.CommentsPage{}, fmt.Errorf("pass at most one of max_id/min_id")
	}
	path := "media/" + url.PathEscape(mediaID) + "/comments/"
	query := orderedQuery("can_support_threading", "true")
	if nextMaxID != "" {
		query += "&" + orderedQuery("max_id", nextMaxID)
	} else if nextMinID != "" {
		query += "&" + orderedQuery("min_id", nextMinID)
	}
	_, body, err := c.makeNativeRequest(ctx, http.MethodGet, path, query, nil, types.NONE)
	if err != nil {
		return igfeed.CommentsPage{}, fmt.Errorf("fetch media comments: %w", err)
	}
	return igfeed.ParseComments(body)
}

// FetchMediaCommentsRaw fetches a comments page and returns the raw body.
func (c *Client) FetchMediaCommentsRaw(ctx context.Context, mediaID, nextMaxID, nextMinID string) ([]byte, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	if !c.HasNativeSession() {
		return nil, ErrNativeSessionMissing
	}
	path := "media/" + url.PathEscape(mediaID) + "/comments/"
	query := orderedQuery("can_support_threading", "true")
	if nextMaxID != "" {
		query += "&" + orderedQuery("max_id", nextMaxID)
	} else if nextMinID != "" {
		query += "&" + orderedQuery("min_id", nextMinID)
	}
	_, body, err := c.makeNativeRequest(ctx, http.MethodGet, path, query, nil, types.NONE)
	return body, err
}

// FetchChildCommentsPage fetches one page of replies to a top-level comment.
// maxID is the next_max_child_cursor from a previous page.
func (c *Client) FetchChildCommentsPage(ctx context.Context, mediaID, parentPK, maxID string) ([]igfeed.Comment, string, bool, error) {
	if c == nil {
		return nil, "", false, ErrClientIsNil
	}
	if !c.HasNativeSession() {
		return nil, "", false, ErrNativeSessionMissing
	}
	mediaID = strings.TrimSpace(mediaID)
	parentPK = strings.TrimSpace(parentPK)
	if mediaID == "" || parentPK == "" {
		return nil, "", false, fmt.Errorf("media id and parent comment pk are required")
	}
	path := "media/" + url.PathEscape(mediaID) + "/comments/" + url.PathEscape(parentPK) + "/child_comments/"
	query := ""
	if maxID != "" {
		query = orderedQuery("max_id", maxID)
	}
	_, body, err := c.makeNativeRequest(ctx, http.MethodGet, path, query, nil, types.NONE)
	if err != nil {
		return nil, "", false, fmt.Errorf("fetch child comments: %w", err)
	}
	return igfeed.ParseChildComments(body, parentPK)
}
