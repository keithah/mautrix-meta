package metaid

import "testing"

// TestScanStart covers the catch-up floor, including the case that made a
// first-ever catch-up skip its older pages: a floor of "nothing bridged
// yet" is empty, and must not be mistaken for a missing floor and
// replaced by the watermark delivery has since advanced.
func TestScanStart(t *testing.T) {
	cases := []struct {
		name     string
		meta     FeedPortalMetadata
		cursor   string
		floorKey string
		floorMS  int64
	}{
		{
			name:     "not catching up uses the live watermark",
			meta:     FeedPortalMetadata{LastPostID: "p9", LastPostTimeMS: 900},
			cursor:   "",
			floorKey: "p9",
			floorMS:  900,
		},
		{
			name: "catching up with an empty floor keeps the empty floor",
			meta: FeedPortalMetadata{
				CatchingUp: true, NextCursor: "c3",
				LastPostID: "p9", LastPostTimeMS: 900,
				CatchUpFloorSet: true,
			},
			cursor:   "c3",
			floorKey: "",
			floorMS:  0,
		},
		{
			name: "catching up with a recorded floor uses it",
			meta: FeedPortalMetadata{
				CatchingUp: true, NextCursor: "c7",
				LastPostID: "p9", LastPostTimeMS: 900,
				CatchUpFloorID: "p4", CatchUpFloorMS: 400, CatchUpFloorSet: true,
			},
			cursor:   "c7",
			floorKey: "p4",
			floorMS:  400,
		},
		{
			name: "catching up without a recorded floor falls back to the watermark",
			meta: FeedPortalMetadata{
				CatchingUp: true, NextCursor: "c2",
				LastPostID: "p9", LastPostTimeMS: 900,
			},
			cursor:   "c2",
			floorKey: "p9",
			floorMS:  900,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.meta
			cursor, floorKey, floorMS := m.ScanStart()
			if cursor != tc.cursor || floorKey != tc.floorKey || floorMS != tc.floorMS {
				t.Fatalf("got (%q,%q,%d), want (%q,%q,%d)",
					cursor, floorKey, floorMS, tc.cursor, tc.floorKey, tc.floorMS)
			}
		})
	}

	var nilMeta *FeedPortalMetadata
	if cursor, key, ms := nilMeta.ScanStart(); cursor != "" || key != "" || ms != 0 {
		t.Fatalf("nil metadata: got (%q,%q,%d)", cursor, key, ms)
	}
}

func TestParseFeedPortalForYou(t *testing.T) {
	if !IsFeedPortalID("feed/foryou") {
		t.Fatal("feed/foryou must be a feed portal")
	}
	kind, sub, ok := ParseFeedPortal("feed/foryou")
	if !ok || kind != FeedKindForYou || sub != "" {
		t.Fatalf("ParseFeedPortal(feed/foryou) = (%q,%q,%v)", kind, sub, ok)
	}
	m := &FeedPortalMetadata{Kind: FeedKindForYou}
	if !m.IsForYou() {
		t.Fatal("foryou kind not recognised as For You")
	}
	m.RememberID("p1")
	m.RememberID("p2")
	m.RememberID("p1")
	if !m.HasSeenID("p1") || !m.HasSeenID("p2") || m.HasSeenID("p3") {
		t.Fatalf("seen window wrong: %v", m.SeenIDs)
	}
	if len(m.SeenIDs) != 2 || m.SeenIDs[0] != "p1" {
		t.Fatalf("remember/dedupe order wrong: %v", m.SeenIDs)
	}
}
