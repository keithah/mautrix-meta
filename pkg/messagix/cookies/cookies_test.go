package cookies

import (
	"encoding/json"
	"strconv"
	"sync"
	"testing"
)

const concurrencyIterations = 500

// Cookies is stored in the user login metadata, so it gets marshaled from
// whichever goroutine calls UserLogin.Save while HTTP responses keep updating
// it. Run both at once to make sure the map is never touched without the lock.
func TestCookiesConcurrentMarshalAndUpdate(t *testing.T) {
	c := &Cookies{}
	c.UpdateValues(map[MetaCookieName]string{IGCookieSessionID: "session"})

	errs := make(chan error, concurrencyIterations)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := range concurrencyIterations {
			c.Set(IGCookieRUR, strconv.Itoa(i))
		}
	}()
	go func() {
		defer wg.Done()
		for range concurrencyIterations {
			if _, err := json.Marshal(c); err != nil {
				errs <- err
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range concurrencyIterations {
			if err := json.Unmarshal([]byte(`{"sessionid":"other"}`), c); err != nil {
				errs <- err
			}
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("Unexpected error: %v", err)
	}
}

func TestCookiesConcurrentWWWClaim(t *testing.T) {
	c := &Cookies{}
	c.UpdateValues(nil)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range concurrencyIterations {
			c.SetWWWClaim(strconv.Itoa(i))
		}
	}()
	go func() {
		defer wg.Done()
		for range concurrencyIterations {
			c.GetWWWClaim()
		}
	}()
	wg.Wait()
}

func TestCookiesUserAgentRoundTrip(t *testing.T) {
	c := &Cookies{}
	c.UpdateValues(map[MetaCookieName]string{FBCookieXS: "xsval", FBCookieCUser: "42", MetaCookieDatr: "datrval"})
	c.SetUserAgent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36")
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	c2 := &Cookies{}
	if err := json.Unmarshal(data, c2); err != nil {
		t.Fatal(err)
	}
	if got := c2.GetUserAgent(); got != c.GetUserAgent() {
		t.Fatalf("user agent lost in round-trip: %q", got)
	}
	if got := c2.Get(FBCookieXS); got != "xsval" {
		t.Fatalf("cookie value lost: %q", got)
	}
	// Legacy bare-map shape still loads.
	c3 := &Cookies{}
	if err := json.Unmarshal([]byte(`{"xs":"legacy"}`), c3); err != nil {
		t.Fatal(err)
	}
	if got := c3.Get(FBCookieXS); got != "legacy" {
		t.Fatalf("legacy cookie load: %q", got)
	}
	if got := c3.GetUserAgent(); got != "" {
		t.Fatalf("legacy jar must have empty UA, got %q", got)
	}
	// Identity derives from the stored UA.
	id := c2.Identity()
	if id.SecCHPlatform != `"macOS"` {
		t.Fatalf("identity platform = %s, want macOS", id.SecCHPlatform)
	}
}

// TestCookiesUserAgentOnlyJar: a jar that recorded an identity but no
// cookies must decode to an empty (non-nil) set — Set used to panic on a
// nil map — and must never invent a cookie named "user_agent".
func TestCookiesUserAgentOnlyJar(t *testing.T) {
	c := &Cookies{}
	if err := json.Unmarshal([]byte(`{"user_agent":"Mozilla/5.0 (Macintosh) Chrome/151.0.0.0"}`), c); err != nil {
		t.Fatal(err)
	}
	if got := c.GetUserAgent(); got == "" {
		t.Fatal("user agent lost")
	}
	if names := c.GetNames(); len(names) != 0 {
		t.Fatalf("expected no cookies, got %v", names)
	}
	c.Set(MetaCookieDatr, "later") // must not panic on a nil map
	if got := c.Get(MetaCookieDatr); got != "later" {
		t.Fatalf("Set after identity-only load: %q", got)
	}
	// And an empty object stays an empty set.
	empty := &Cookies{}
	if err := json.Unmarshal([]byte(`{}`), empty); err != nil {
		t.Fatal(err)
	}
	if names := empty.GetNames(); len(names) != 0 {
		t.Fatalf("empty jar got %v", names)
	}
}
