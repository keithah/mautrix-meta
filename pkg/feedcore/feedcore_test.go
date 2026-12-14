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
