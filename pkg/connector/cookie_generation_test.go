package connector

import (
	"testing"
	"time"
)

// TestBumpCookieGenerationResetsThrottleState pins the retired-jar
// guard's state reset: after a relogin/logout bump, the throttle
// snapshot must not compare a new jar's cookies against the retired
// jar's last-save markers (which would suppress the first save of the
// new session for a minute), and the generation must advance so any
// in-flight callback carrying the old generation drops its save.
func TestBumpCookieGenerationResetsThrottleState(t *testing.T) {
	m := &MetaClient{
		lastCookieSnapshot: "xs=old;",
		lastCookieSession:  "xs=old;",
		lastCookieSave:     time.Now(),
	}
	gen0 := m.cookieGeneration
	m.bumpCookieGeneration()
	if m.cookieGeneration != gen0+1 {
		t.Fatalf("generation = %d, want %d", m.cookieGeneration, gen0+1)
	}
	if m.lastCookieSnapshot != "" || m.lastCookieSession != "" || !m.lastCookieSave.IsZero() {
		t.Fatalf("throttle state not reset: snapshot=%q session=%q save=%v",
			m.lastCookieSnapshot, m.lastCookieSession, m.lastCookieSave)
	}
	// A second bump advances again (each replacement is a new epoch).
	m.bumpCookieGeneration()
	if m.cookieGeneration != gen0+2 {
		t.Fatalf("generation after second bump = %d, want %d", m.cookieGeneration, gen0+2)
	}
}
