// Package feedmedia downloads remote feed media (signed CDN URLs that
// expire) and re-hosts it as Matrix media parts. Failures degrade to the
// bare URL in text — never blocks delivery.
package feedmedia

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"

	"go.mau.fi/mautrix-meta/pkg/msgconv/mediadl"

	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"
)

// Options bound a single download so a slow CDN cannot stall a poll.
type Options struct {
	// MaxBytes caps a single media download (0 = 100 MiB default).
	MaxBytes int64
	// Client overrides the HTTP client (tests).
	Client *http.Client
	// UserAgent overrides the download UA (IG CDN sometimes requires one).
	UserAgent string
}

func (o Options) maxBytes() int64 {
	if o.MaxBytes <= 0 {
		return 100 << 20
	}
	return o.MaxBytes
}

func (o Options) httpClient() *http.Client {
	if o.Client != nil {
		return o.Client
	}
	if c := mediadl.HTTPClient(); c != nil {
		// Clone so the per-download timeout does not mutate the
		// shared bridge client.
		clone := *c
		clone.Timeout = 60 * time.Second
		return &clone
	}
	return &http.Client{Timeout: 60 * time.Second}
}

// Media is one downloadable media item.
type Media struct {
	URL    string
	Kind   string // "image" | "video"
	Width  int
	Height int
	// DurationMS, when >0, is emitted as FileInfo.Duration (ms) so
	// clients show a proper video player scrubber.
	DurationMS int64
	// ThumbnailURL is a poster-frame image for videos (re-hosted and
	// attached as ThumbnailInfo so clients preview before playing).
	ThumbnailURL string
	// FileNameHint becomes the upload filename (extension guessed if empty).
	FileNameHint string
}

// Download fetches one media URL (bounded).
func Download(ctx context.Context, url string, opts Options) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	ua := opts.UserAgent
	if ua == "" {
		ua = "Mozilla/5.0 (compatible; feed-mirror)"
	}
	req.Header.Set("User-Agent", ua)
	resp, err := opts.httpClient().Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, opts.maxBytes()+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > opts.maxBytes() {
		return nil, "", fmt.Errorf("media too large")
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func extFor(mime string, hint string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	}
	// Fall back to a hint extension if it looks like one.
	for _, e := range []string{".jpg", ".png", ".webp", ".gif", ".mp4", ".webm"} {
		if len(hint) >= len(e) && hint[len(hint)-len(e):] == e {
			return e
		}
	}
	return ".bin"
}

// Part downloads and re-hosts one media item as a ConvertedMessagePart.
// intent is the sending user's MatrixAPI. The upload is deliberately
// roomless (empty room id): hungryserv rejects room-scoped presigned
// PUTs from the bot intent, and the returned MXC is room-agnostic, so
// room-scoped encryption settings do not apply. Callers must not read
// room context into this signature.
func Part(ctx context.Context, intent bridgev2.MatrixAPI, m Media, opts Options) (*bridgev2.ConvertedMessagePart, error) {
	// Bound the whole download+upload. Hungryserv PUTs from docker01
	// take 20-130s for multi-MB files, so the budget must exceed that
	// or everything degrades to links; parallel callers keep batches
	// moving while one upload crawls.
	ctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	data, mime, err := Download(ctx, m.URL, opts)
	if err != nil {
		return nil, err
	}
	if mime == "" {
		switch m.Kind {
		case "video":
			mime = "video/mp4"
		default:
			mime = "image/jpeg"
		}
	}
	name := m.FileNameHint
	if name == "" {
		name = "media" + extFor(mime, "")
	}
	// Roomless upload: hungryserv rejects room-scoped presigned PUTs from
	// the bot intent (HTTP 500 on the R2 PUT); the stickers path uploads
	// with an empty room ID successfully. The media MXC is room-agnostic.
	mxc, file, err := intent.UploadMedia(ctx, "", data, name, mime)
	if err != nil {
		return nil, fmt.Errorf("upload media: %w", err)
	}
	mt := event.MsgImage
	if m.Kind == "video" {
		mt = event.MsgVideo
	}
	info := &event.FileInfo{
		MimeType: mime,
		Size:     len(data),
	}
	if m.Width > 0 {
		info.Width = m.Width
	}
	if m.Height > 0 {
		info.Height = m.Height
	}
	if m.DurationMS > 0 {
		info.Duration = int(m.DurationMS)
	}
	// Poster thumbnail (best-effort): a failed thumb never blocks the video.
	if m.Kind == "video" && m.ThumbnailURL != "" {
		if tData, tMime, tErr := Download(ctx, m.ThumbnailURL, opts); tErr == nil {
			if tMime == "" {
				tMime = "image/jpeg"
			}
			if tMXC, tFile, tErr := intent.UploadMedia(ctx, "", tData, "thumb"+extFor(tMime, ""), tMime); tErr == nil {
				info.ThumbnailURL = tMXC
				info.ThumbnailFile = tFile
			}
		}
	}
	return &bridgev2.ConvertedMessagePart{
		Type: event.EventMessage,
		Content: &event.MessageEventContent{
			MsgType: mt,
			Body:    name,
			URL:     mxc,
			Info:    info,
			File:    file,
		},
		Extra: make(map[string]any),
	}, nil
}
