// Package feedcore holds the connector-agnostic poll/journal logic for the
// chronological feed mirrors (FB home/groups, IG following). Connectors
// adapt their native fetch/convert/send surfaces to the small interfaces
// here; this package owns watermark/catch-up bookkeeping.
package feedcore

import (
	"fmt"
	"sort"
	"time"
)

// Item is one deliverable feed entry (post or comment), normalised by the
// connector adapters.
type Item struct {
	// Key is the platform id used for watermarking and dedupe
	// (FB post_id, IG media pk, comment relay/numeric id).
	Key string
	// CreatedAt is the platform timestamp.
	CreatedAt time.Time
	// ThreadKey, when set, means this item belongs under another item's
	// thread (comments under their post/parent). Empty = top-level.
	ThreadKey string
}

// Page is one fetched page (newest-first as the platforms return them).
type Page struct {
	Items     []Item
	EndCursor string
	// HasNext reports whether another page exists behind this one.
	HasNext bool
}

// Fetcher returns the page after cursor ("" = newest).
type Fetcher func(cursor string) (Page, error)

// DeliverFunc delivers one item. It must be idempotent for already-seen
// keys (bridgev2 dedupes by message id, but adapters may short-circuit).
type DeliverFunc func(it Item) error

// ScanResult summarises one collection pass.
type ScanResult struct {
	// Collected is everything newer than the watermark, oldest-first.
	Collected []Item
	// ResumeCursor/StopReason describe where the scan stopped.
	ResumeCursor string
	Reason       StopReason
	// NewestKey/NewestTime describe the newest collected item (for the
	// next watermark). Empty when nothing was collected.
	NewestKey  string
	NewestTime time.Time
	// Err is the fetch error when Reason == StopError (for diagnostics).
	Err error
}

// StopReason classifies why Collect stopped.
type StopReason int

const (
	// StopCaughtUp: reached the watermark (page passed it or ended at/before it).
	StopCaughtUp StopReason = iota
	// StopExhausted: no next page (timeline end).
	StopExhausted
	// StopCapMore: page cap hit with another page available.
	StopCapMore
	// StopError: a fetch failed; Collected holds what was gathered so far.
	StopError
	// StopRepeatedCursor: end cursor repeated without progress.
	StopRepeatedCursor
)

// Completed reports whether the scan fully caught up (safe to clear
// catch-up state).
func (r StopReason) Completed() bool {
	return r == StopCaughtUp || r == StopExhausted
}

func (r StopReason) String() string {
	switch r {
	case StopCaughtUp:
		return "caught-up"
	case StopExhausted:
		return "exhausted"
	case StopCapMore:
		return "cap-more"
	case StopError:
		return "error"
	case StopRepeatedCursor:
		return "repeated-cursor"
	}
	return "unknown"
}

// Collect fetches pages newest-first starting at cursor ("" = newest) and
// accumulates items strictly newer than the watermark (watermarkKey at
// watermarkTime; empty watermark = collect everything fetched).
// It stops when a page's oldest item is at/before the watermark, when
// pages exhaust, at maxPages, or on fetch error. Collected is returned
// oldest-first (delivery order). On StopCapMore/StopError/
// StopRepeatedCursor, ResumeCursor is the cursor to continue from.
func Collect(fetch Fetcher, startCursor, watermarkKey string, watermarkTime time.Time, maxPages int) ScanResult {
	if maxPages <= 0 {
		maxPages = 3
	}
	var collected []Item
	var newest Item
	cursor := startCursor
	seenCursors := map[string]bool{}
	if cursor != "" {
		seenCursors[cursor] = true
	}
	for page := 0; page < maxPages; page++ {
		pg, err := fetch(cursor)
		if err != nil && len(pg.Items) > 0 {
			// Partial page (usable posts, broken pagination): absorb
			// its items, then stop as errored with this cursor kept
			// for resume — never finalize past unseen pages.
			for _, it := range pg.Items {
				if newest.Key == "" {
					newest = it
				}
				if !isAtOrBeforeWatermark(it, watermarkKey, watermarkTime) {
					collected = append(collected, it)
				}
			}
			return ScanResult{
				Collected:    sortOldestFirst(collected),
				ResumeCursor: cursor,
				Reason:       StopError,
				Err:          err,
				NewestKey:    newest.Key,
				NewestTime:   newest.CreatedAt,
			}
		}
		if err != nil {
			return ScanResult{
				Collected:    sortOldestFirst(collected),
				ResumeCursor: cursor,
				Reason:       StopError,
				Err:          err,
				NewestKey:    newest.Key,
				NewestTime:   newest.CreatedAt,
			}
		}
		if len(pg.Items) == 0 {
			if !pg.HasNext || pg.EndCursor == "" {
				return ScanResult{
					Collected:    sortOldestFirst(collected),
					ResumeCursor: "",
					Reason:       StopExhausted,
					NewestKey:    newest.Key,
					NewestTime:   newest.CreatedAt,
				}
			}
			// Empty page with a live cursor: follow it (ads-only pages),
			// unless the cursor repeats.
			if seenCursors[pg.EndCursor] {
				return ScanResult{
					Collected:    sortOldestFirst(collected),
					ResumeCursor: pg.EndCursor,
					Reason:       StopRepeatedCursor,
					NewestKey:    newest.Key,
					NewestTime:   newest.CreatedAt,
				}
			}
			seenCursors[pg.EndCursor] = true
			cursor = pg.EndCursor
			continue
		}

		reachedWatermark := false
		for _, it := range pg.Items {
			if newest.Key == "" {
				newest = it
			}
			if isAtOrBeforeWatermark(it, watermarkKey, watermarkTime) {
				reachedWatermark = true
				continue
			}
			collected = append(collected, it)
		}

		if reachedWatermark {
			return ScanResult{
				Collected:    sortOldestFirst(collected),
				ResumeCursor: "",
				Reason:       StopCaughtUp,
				NewestKey:    newest.Key,
				NewestTime:   newest.CreatedAt,
			}
		}
		if !pg.HasNext || pg.EndCursor == "" {
			return ScanResult{
				Collected:    sortOldestFirst(collected),
				ResumeCursor: "",
				Reason:       StopExhausted,
				NewestKey:    newest.Key,
				NewestTime:   newest.CreatedAt,
			}
		}
		if seenCursors[pg.EndCursor] {
			return ScanResult{
				Collected:    sortOldestFirst(collected),
				ResumeCursor: pg.EndCursor,
				Reason:       StopRepeatedCursor,
				NewestKey:    newest.Key,
				NewestTime:   newest.CreatedAt,
			}
		}
		if page == maxPages-1 {
			return ScanResult{
				Collected:    sortOldestFirst(collected),
				ResumeCursor: pg.EndCursor,
				Reason:       StopCapMore,
				NewestKey:    newest.Key,
				NewestTime:   newest.CreatedAt,
			}
		}
		seenCursors[pg.EndCursor] = true
		cursor = pg.EndCursor
	}
	// Unreachable given the in-loop returns, but keep the compiler honest.
	return ScanResult{
		Collected:    sortOldestFirst(collected),
		ResumeCursor: cursor,
		Reason:       StopCapMore,
		NewestKey:    newest.Key,
		NewestTime:   newest.CreatedAt,
	}
}

func isAtOrBeforeWatermark(it Item, wmKey string, wmTime time.Time) bool {
	if wmKey == "" || wmTime.IsZero() {
		return false
	}
	if it.Key == wmKey {
		return true
	}
	// Strictly older only: post timestamps are whole seconds, so two
	// distinct posts can share the watermark's second. Treating "equal"
	// as at-or-before silently dropped every post that followed the
	// watermark within that second.
	return it.CreatedAt.Before(wmTime)
}

func sortOldestFirst(items []Item) []Item {
	sorted := append([]Item(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].CreatedAt.Before(sorted[j].CreatedAt)
	})
	return sorted
}

// DeliverAll delivers items in order, stopping at the first error and
// returning how many succeeded and the delivered-newest watermark.
func DeliverAll(items []Item, deliver DeliverFunc) (delivered int, newestKey string, newestTime time.Time, err error) {
	for _, it := range items {
		if err := deliver(it); err != nil {
			return delivered, newestKey, newestTime, fmt.Errorf("deliver %s: %w", it.Key, err)
		}
		delivered++
		newestKey = it.Key
		newestTime = it.CreatedAt
	}
	return delivered, newestKey, newestTime, nil
}

// CollectRanked fetches up to maxPages from the head (cursor ignored
// beyond following EndCursor within this pass) and returns deliverable
// items in fetched (ranked) order, de-duplicated within the pass.
// Unlike Collect it applies no watermark: ranked feeds are not
// chronological, so seen-ID state owned by the caller is the dedupe
// mechanism. ResumeCursor carries the last EndCursor for logging only.
func CollectRanked(fetch Fetcher, maxPages int) ScanResult {
	if maxPages <= 0 {
		maxPages = 1
	}
	var out []Item
	seen := map[string]bool{}
	cursor := ""
	reason := StopExhausted
	var newest Item
	for page := 0; page < maxPages; page++ {
		pg, err := fetch(cursor)
		if err != nil {
			return ScanResult{Collected: out, ResumeCursor: cursor, Reason: StopError, Err: err, NewestKey: newest.Key, NewestTime: newest.CreatedAt}
		}
		for _, it := range pg.Items {
			if it.Key == "" || seen[it.Key] {
				continue
			}
			seen[it.Key] = true
			out = append(out, it)
			if newest.Key == "" {
				newest = it
			}
		}
		cursor = pg.EndCursor
		if !pg.HasNext || pg.EndCursor == "" {
			reason = StopExhausted
			break
		}
		if page == maxPages-1 {
			reason = StopCapMore
		}
	}
	return ScanResult{Collected: out, ResumeCursor: cursor, Reason: reason, NewestKey: newest.Key, NewestTime: newest.CreatedAt}
}
