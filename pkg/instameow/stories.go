package instameow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"go.mau.fi/mautrix-meta/pkg/igfeed"
	"go.mau.fi/mautrix-meta/pkg/messagix/responses"
)

// reelsTrayPayload is the signed form for POST /api/v1/feed/reels_tray/:
// the story rings row (own story first, then followed accounts with
// unseen/active stories).
type reelsTrayPayload struct {
	nativeUserIDs
	SupportedCapabilitiesNew string `json:"supported_capabilities_new"`
	Reason                   string `json:"reason"`
}

// FetchReelsTrayReelIDs returns the reel ids in the account's stories
// tray ("<user pk>_<reel ts>" form), own story first.
func (c *Client) FetchReelsTrayReelIDs(ctx context.Context) ([]string, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	session := c.GetInstagramNativeSession()
	if session == nil || session.Authorization == "" {
		return nil, ErrNativeSessionMissing
	}
	body, err := c.makeNativeSignedRequest(ctx, "feed/reels_tray/", &reelsTrayPayload{
		nativeUserIDs:            newNativeUserIDs(session),
		SupportedCapabilitiesNew: supportedCapabilitiesNew,
		Reason:                   "cold_start",
	})
	if err != nil {
		return nil, fmt.Errorf("fetch reels tray: %w", err)
	}
	// Tray ids arrive as numbers ("<user pk>_<reel ts>" is NOT the
	// shape here: each tray item's id is the user pk as a bare
	// number) or strings depending on client version. Accept both
	// via a raw-message flex parse; a strict string field failed
	// live with "cannot unmarshal number".
	var tray struct {
		Tray []struct {
			ID flexID `json:"id"`
		} `json:"tray"`
	}
	if err := json.Unmarshal(body, &tray); err != nil {
		return nil, fmt.Errorf("unmarshal reels tray: %w", err)
	}
	ids := make([]string, 0, len(tray.Tray))
	for _, item := range tray.Tray {
		if id := item.ID.String(); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// flexID accepts a JSON string or number id.
type flexID string

func (f *flexID) UnmarshalJSON(b []byte) error {
	b = []byte(strings.TrimSpace(string(b)))
	if len(b) > 0 && b[0] == '"' {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		*f = flexID(str)
		return nil
	}
	*f = flexID(string(b))
	return nil
}

func (f flexID) String() string { return string(f) }

// FetchReelsTrayRaw is FetchReelsTrayReelIDs without parsing, for probes.
func (c *Client) FetchReelsTrayRaw(ctx context.Context) ([]byte, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	session := c.GetInstagramNativeSession()
	if session == nil || session.Authorization == "" {
		return nil, ErrNativeSessionMissing
	}
	return c.makeNativeSignedRequest(ctx, "feed/reels_tray/", &reelsTrayPayload{
		nativeUserIDs:            newNativeUserIDs(session),
		SupportedCapabilitiesNew: supportedCapabilitiesNew,
		Reason:                   "cold_start",
	})
}

// FetchReelMedia fetches the story items for the given reel ids via the
// signed POST /api/v1/feed/reels_media/ and parses them into deliverable
// posts (paid placements filtered by the parser). Items are returned in
// reel order.
func (c *Client) FetchReelMedia(ctx context.Context, reelIDs []string) ([]igfeed.Post, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	session := c.GetInstagramNativeSession()
	if session == nil || session.Authorization == "" {
		return nil, ErrNativeSessionMissing
	}
	body, err := c.makeNativeSignedRequest(ctx, "feed/reels_media/", &reelsMediaPayload{
		nativeUserIDs: newNativeUserIDs(session),
		Reason:        "on_tap",
		ReelIDs:       reelIDs,
		Source:        "reel_direct",
	})
	if err != nil {
		return nil, fmt.Errorf("fetch reels media: %w", err)
	}
	return igfeed.ParseReelsMedia(body, reelIDs)
}

// FetchReelsMediaRaw is FetchReelMedia without parsing, for probes.
func (c *Client) FetchReelsMediaRaw(ctx context.Context, reelIDs []string) ([]byte, error) {
	if c == nil {
		return nil, ErrClientIsNil
	}
	session := c.GetInstagramNativeSession()
	if session == nil || session.Authorization == "" {
		return nil, ErrNativeSessionMissing
	}
	return c.makeNativeSignedRequest(ctx, "feed/reels_media/", &reelsMediaPayload{
		nativeUserIDs: newNativeUserIDs(session),
		Reason:        "on_tap",
		ReelIDs:       reelIDs,
		Source:        "reel_direct",
	})
}

// ReelItemRawCount is a probe helper: number of item objects in a raw
// reels_media body, without full parsing.
func ReelItemRawCount(body []byte) int {
	var raw struct {
		Reels map[string]*responses.ReelInfo `json:"reels"`
	}
	if json.Unmarshal(body, &raw) != nil {
		return 0
	}
	n := 0
	for _, reel := range raw.Reels {
		if reel != nil {
			n += len(reel.Items)
		}
	}
	return n
}

// ReelIDsFromTrayRaw extracts tray reel ids from a raw tray body (probes).
func ReelIDsFromTrayRaw(body []byte) []string {
	// Same flex parse as FetchReelsTrayReelIDs: tray ids may be
	// numbers, and a strict string field silently yields zero ids.
	var tray struct {
		Tray []struct {
			ID flexID `json:"id"`
		} `json:"tray"`
	}
	if json.Unmarshal(body, &tray) != nil {
		return nil
	}
	ids := make([]string, 0, len(tray.Tray))
	for _, item := range tray.Tray {
		if id := item.ID.String(); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

var _ = strings.TrimSpace

// supportedCapabilitiesNew mirrors the dilame client's constant; the
// tray endpoint accepts it as-is.
const supportedCapabilitiesNew = "76suchD:QzFp/py+__sDF5LDD5HoD1IdS1HcbH2_mH3xTxZ3eGEKBXc-ZvS2Fp8BoHPJJ6NGBzA=="
