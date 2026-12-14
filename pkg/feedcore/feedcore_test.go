package feedcore

import (
	"errors"
	"testing"
	"time"
)

func mkItem(key string, ts int64) Item {
	return Item{Key: key, CreatedAt: time.Unix(ts, 0)}
}

func TestCollectStopsAtWatermark(t *testing.T) {
	pages := map[string]Page{
		"": {
			Items:     []Item{mkItem("c", 300), mkItem("b", 200), mkItem("a", 100)},
			EndCursor: "n1", HasNext: true,
		},
	}
	fetch := func(cursor string) (Page, error) { return pages[cursor], nil }
	res := Collect(fetch, "", "b", time.Unix(200, 0), 3)
	if res.Reason != StopCaughtUp {
		t.Fatalf("reason=%v want caught-up", res.Reason)
	}
	if len(res.Collected) != 1 || res.Collected[0].Key != "c" {
		t.Fatalf("collected=%+v want [c]", res.Collected)
	}
	if res.NewestKey != "c" {
		t.Errorf("newest=%q want c", res.NewestKey)
	}
}

func TestCollectCapMoreResumes(t *testing.T) {
	pages := map[string]Page{
		"":   {Items: []Item{mkItem("e", 500), mkItem("d", 400)}, EndCursor: "n1", HasNext: true},
		"n1": {Items: []Item{mkItem("c", 300), mkItem("b", 200)}, EndCursor: "n2", HasNext: true},
		"n2": {Items: []Item{mkItem("a", 100)}},
	}
	fetch := func(cursor string) (Page, error) { return pages[cursor], nil }
	res := Collect(fetch, "", "", time.Time{}, 2)
	if res.Reason != StopCapMore {
		t.Fatalf("reason=%v want cap-more", res.Reason)
	}
	if res.ResumeCursor != "n2" {
		t.Errorf("resume=%q want n2", res.ResumeCursor)
	}
	// Oldest-first delivery order.
	if len(res.Collected) != 4 || res.Collected[0].Key != "b" || res.Collected[3].Key != "e" {
		t.Errorf("collected=%+v", res.Collected)
	}
	res2 := Collect(fetch, res.ResumeCursor, "", time.Time{}, 3)
	if res2.Reason != StopExhausted || len(res2.Collected) != 1 {
		t.Errorf("resume scan: %+v", res2)
	}
}

func TestCollectErrorKeepsCollected(t *testing.T) {
	calls := 0
	fetch := func(cursor string) (Page, error) {
		calls++
		if calls == 1 {
			return Page{Items: []Item{mkItem("b", 200)}, EndCursor: "n1", HasNext: true}, nil
		}
		return Page{}, errors.New("boom")
	}
	res := Collect(fetch, "", "", time.Time{}, 3)
	if res.Reason != StopError || len(res.Collected) != 1 {
		t.Fatalf("res=%+v", res)
	}
}

func TestDeliverAllStopsOnError(t *testing.T) {
	items := []Item{mkItem("a", 100), mkItem("b", 200), mkItem("c", 300)}
	n, key, _, err := DeliverAll(items, func(it Item) error {
		if it.Key == "b" {
			return errors.New("fail")
		}
		return nil
	})
	if err == nil || n != 1 || key != "a" {
		t.Fatalf("n=%d key=%q err=%v", n, key, err)
	}
}

// TestCollectResumeNeedsTheFloorWatermark pins the invariant the pollers
// rely on for catch-up: resuming a capped scan works only while the
// filter watermark is still the value from before the scan, because the
// pages being resumed into are older than the watermark delivery advances.
func TestCollectResumeNeedsTheFloorWatermark(t *testing.T) {
	pages := map[string]Page{
		"":   {Items: []Item{mkItem("e", 500), mkItem("d", 400)}, EndCursor: "n1", HasNext: true},
		"n1": {Items: []Item{mkItem("c", 300), mkItem("b", 200)}, EndCursor: "n2", HasNext: true},
		"n2": {Items: []Item{mkItem("a", 100)}},
	}
	fetch := func(cursor string) (Page, error) { return pages[cursor], nil }

	res := Collect(fetch, "", "", time.Time{}, 2)
	if res.Reason != StopCapMore || res.ResumeCursor != "n2" {
		t.Fatalf("first scan: %+v", res)
	}

	// Against the watermark delivery reached (newest = e at 500), the
	// resumed pages look entirely seen: this is the bug the floor avoids.
	advanced := Collect(fetch, res.ResumeCursor, "e", time.Unix(500, 0), 3)
	if advanced.Reason != StopCaughtUp || len(advanced.Collected) != 0 {
		t.Fatalf("advanced watermark should collect nothing, got %+v", advanced)
	}

	// Against the floor (empty = nothing bridged yet), the resumed pages
	// are collected, which is what a catch-up poll must do.
	withFloor := Collect(fetch, res.ResumeCursor, "", time.Time{}, 3)
	if withFloor.Reason != StopExhausted {
		t.Fatalf("floor scan reason=%v want exhausted", withFloor.Reason)
	}
	if len(withFloor.Collected) != 1 || withFloor.Collected[0].Key != "a" {
		t.Fatalf("floor scan collected=%+v", withFloor.Collected)
	}
}

// Posts are timestamped in whole seconds, so two distinct posts can share
// the watermark's second. Treating "equal" as already-seen dropped the
// second one for ever.
func TestCollectKeepsSameSecondPosts(t *testing.T) {
	same := time.UnixMilli(1_797_000_000_000)
	pages := map[string]Page{
		"": {Items: []Item{
			{Key: "postB", CreatedAt: same},
			{Key: "postA", CreatedAt: same}, // the watermark itself
			{Key: "older", CreatedAt: same.Add(-time.Second)},
		}},
	}
	fetch := func(cursor string) (Page, error) { return pages[cursor], nil }
	res := Collect(fetch, "", "postA", same, 1)
	var keys []string
	for _, it := range res.Collected {
		keys = append(keys, it.Key)
	}
	if len(keys) != 1 || keys[0] != "postB" {
		t.Fatalf("collected %v, want [postB] (postA is the watermark, older is behind it)", keys)
	}
}

// A post whose timestamp is exactly the watermark's must not be dropped
// when it is older by id but newer in the feed order is impossible; the
// strictness that matters is that the watermark itself is the only skip.
func TestCollectSkipsWatermarkNotWholeSecond(t *testing.T) {
	ts := time.UnixMilli(1_797_000_100_000)
	pages := map[string]Page{
		"": {Items: []Item{{Key: "newer", CreatedAt: ts.Add(time.Second)}, {Key: "wm", CreatedAt: ts}}},
	}
	fetch := func(cursor string) (Page, error) { return pages[cursor], nil }
	res := Collect(fetch, "", "wm", ts, 1)
	if len(res.Collected) != 1 || res.Collected[0].Key != "newer" {
		t.Fatalf("collected %+v, want [newer]", res.Collected)
	}
}
