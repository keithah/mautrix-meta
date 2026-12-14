package cookies

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mau.fi/mautrix-meta/pkg/messagix/types"
	"go.mau.fi/mautrix-meta/pkg/messagix/useragent"
)

type MetaCookieName string

const (
	// MetaCookieDatr seems to be a session ID that's displayed in security settings
	MetaCookieDatr             MetaCookieName = "datr"
	MetaCookieDevicePixelRatio MetaCookieName = "dpr"

	// FBCookieXS is the main session cookie for Facebook
	FBCookieXS MetaCookieName = "xs"
	// FBCookieCUser contains the user ID for Facebook
	FBCookieCUser MetaCookieName = "c_user"

	FBCookieSB               MetaCookieName = "sb"
	FBCookieFR               MetaCookieName = "fr"
	FBCookieWindowDimensions MetaCookieName = "wd"
	FBCookiePresence         MetaCookieName = "presence"
	FBCookieOO               MetaCookieName = "oo"

	// IGCookieSessionID is the main session cookie for Instagram
	IGCookieSessionID MetaCookieName = "sessionid"
	// IGCookieCSRFToken is the CSRF token for Instagram which must match the one in request headers
	IGCookieCSRFToken MetaCookieName = "csrftoken"
	// IGCookieDSUserID contains the user ID for Instagram
	IGCookieDSUserID MetaCookieName = "ds_user_id"

	IGCookieMachineID MetaCookieName = "mid"
	IGCookieDeviceID  MetaCookieName = "ig_did"
	IGCookieRUR       MetaCookieName = "rur"
	IGCookieSHBID     MetaCookieName = "shbid"
	IGCookieSHBTS     MetaCookieName = "shbts"
)

var FBRequiredCookies = []MetaCookieName{FBCookieXS, FBCookieCUser, MetaCookieDatr}
var IGRequiredCookies = []MetaCookieName{IGCookieSessionID, IGCookieCSRFToken, IGCookieDSUserID}
var IGOptionalCookies = []MetaCookieName{IGCookieRUR, IGCookieSHBID, IGCookieSHBTS, IGCookieMachineID, IGCookieDeviceID}

type Cookies struct {
	Platform types.Platform
	values   map[MetaCookieName]string
	lock     sync.RWMutex

	igWWWClaim string

	// userAgent is the browser identity these cookies were issued to
	// (set at login). Requests must identify as this browser;
	// see useragent.BrowserIdentity.
	userAgent string
}

// SetUserAgent records the browser user agent the cookies were minted
// under. Called at login so every later request (HTTP, GraphQL, DGW,
// E2EE) presents one consistent fingerprint.
func (c *Cookies) SetUserAgent(ua string) {
	if c == nil {
		return
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	c.userAgent = strings.TrimSpace(ua)
}

// GetUserAgent returns the stored login user agent ("" if none).
func (c *Cookies) GetUserAgent() string {
	if c == nil {
		return ""
	}
	c.lock.RLock()
	defer c.lock.RUnlock()
	return c.userAgent
}

// Identity derives the full browser identity for this cookie jar.
func (c *Cookies) Identity() useragent.BrowserIdentity {
	return useragent.IdentityFromUserAgent(c.GetUserAgent())
}

// Snapshot returns a copy of the current cookie values for persistence.
func (c *Cookies) Snapshot() map[MetaCookieName]string {
	if c == nil {
		return nil
	}
	c.lock.RLock()
	defer c.lock.RUnlock()
	out := make(map[MetaCookieName]string, len(c.values))
	for k, v := range c.values {
		out[k] = v
	}
	return out
}

func (c *Cookies) UpdateValues(newValues map[MetaCookieName]string) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.values = make(map[MetaCookieName]string)
	for k, v := range newValues {
		c.values[MetaCookieName(k)] = v
	}
}

func (c *Cookies) MarshalJSON() ([]byte, error) {
	c.lock.RLock()
	defer c.lock.RUnlock()
	// Emit the legacy bare-map shape when no user agent is stored, so
	// an older build can still read the login (rollback safety); the
	// wrapper is only needed to carry the UA.
	if c.userAgent == "" {
		return json.Marshal(c.values)
	}
	return json.Marshal(struct {
		Values    map[MetaCookieName]string `json:"values,omitempty"`
		UserAgent string                    `json:"user_agent,omitempty"`
	}{Values: c.values, UserAgent: c.userAgent})
}

func (c *Cookies) UnmarshalJSON(data []byte) error {
	c.lock.Lock()
	defer c.lock.Unlock()
	// Current format wraps values + user agent; a bare map is the
	// legacy shape from before the identity was persisted. Detect the
	// wrapper by its keys: a jar holding only a user agent has no
	// "values" key, and unmarshalling that as a cookie map would invent
	// a cookie named "user_agent".
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	_, hasValues := probe["values"]
	_, hasUserAgent := probe["user_agent"]
	if hasValues || hasUserAgent {
		var wrapped struct {
			Values    map[MetaCookieName]string `json:"values,omitempty"`
			UserAgent string                    `json:"user_agent,omitempty"`
		}
		if err := json.Unmarshal(data, &wrapped); err != nil {
			return err
		}
		c.values = wrapped.Values
		if c.values == nil {
			// A jar that only recorded an identity still needs a map:
			// Set would panic on a nil map.
			c.values = map[MetaCookieName]string{}
		}
		c.userAgent = wrapped.UserAgent
		return nil
	}
	c.userAgent = ""
	return json.Unmarshal(data, &c.values)
}

func (c *Cookies) String() string {
	c.lock.RLock()
	defer c.lock.RUnlock()
	var out []string
	for k, v := range c.values {
		out = append(out, fmt.Sprintf("%s=%s", k, v))
	}
	return strings.Join(out, "; ")
}

func (c *Cookies) GetViewports() (width, height string) {
	c.lock.RLock()
	defer c.lock.RUnlock()
	pxs := strings.Split(c.values[FBCookieWindowDimensions], "x")
	if len(pxs) != 2 {
		return "1920", "1003"
	}
	return pxs[0], pxs[1]
}

func (c *Cookies) GetMissingCookieNames() []MetaCookieName {
	c.lock.RLock()
	defer c.lock.RUnlock()
	var missingCookies []MetaCookieName
	if c.Platform.IsMessenger() {
		missingCookies = slices.Clone(FBRequiredCookies)
	} else {
		missingCookies = slices.Clone(IGRequiredCookies)
	}
	return slices.DeleteFunc(missingCookies, func(name MetaCookieName) bool {
		return c.values[name] != ""
	})
}

func (c *Cookies) IsLoggedIn() bool {
	if c == nil {
		return false
	}
	c.lock.RLock()
	defer c.lock.RUnlock()
	var cookieKey MetaCookieName
	if c.Platform.IsMessenger() {
		cookieKey = FBCookieXS
	} else {
		cookieKey = IGCookieSessionID
	}
	return c.values[cookieKey] != ""
}

func (c *Cookies) GetUserID() int64 {
	c.lock.RLock()
	defer c.lock.RUnlock()
	var cookieKey MetaCookieName
	if c.Platform.IsMessenger() {
		cookieKey = FBCookieCUser
	} else {
		cookieKey = IGCookieDSUserID
	}
	userID, _ := strconv.ParseInt(c.values[cookieKey], 10, 64)
	return userID
}

func (c *Cookies) Get(key MetaCookieName) string {
	c.lock.RLock()
	defer c.lock.RUnlock()
	return c.values[key]
}

func (c *Cookies) GetAll() map[MetaCookieName]string {
	c.lock.RLock()
	defer c.lock.RUnlock()
	newMap := map[MetaCookieName]string{}
	for key, val := range c.values {
		newMap[key] = val
	}
	return newMap
}

func (c *Cookies) GetNames() []string {
	if c == nil {
		return nil
	}
	c.lock.RLock()
	defer c.lock.RUnlock()
	names := make([]string, 0, len(c.values))
	for key, val := range c.values {
		if val != "" {
			names = append(names, string(key))
		}
	}
	slices.Sort(names)
	return names
}

func (c *Cookies) Set(key MetaCookieName, value string) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.values[key] = value
}

func (c *Cookies) GetWWWClaim() string {
	if c == nil {
		return ""
	}
	c.lock.RLock()
	defer c.lock.RUnlock()
	return c.igWWWClaim
}

func (c *Cookies) SetWWWClaim(claim string) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.igWWWClaim = claim
}

func (c *Cookies) UpdateFromResponse(r *http.Response) {
	if c == nil || r == nil {
		return
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	if c.values == nil {
		c.values = make(map[MetaCookieName]string)
	}
	now := time.Now()
	for _, cookie := range r.Cookies() {
		if cookie.MaxAge < 0 || (cookie.MaxAge == 0 && !cookie.Expires.IsZero() && cookie.Expires.Before(now)) {
			delete(c.values, MetaCookieName(cookie.Name))
		} else {
			c.values[MetaCookieName(cookie.Name)] = cookie.Value
		}
	}
	if c.Platform == types.Instagram {
		for _, rawCookie := range r.Header.Values("Set-Cookie") {
			c.updateRawIGRoutingCookie(rawCookie, now)
		}
	}
	if wwwClaim := r.Header.Get("x-ig-set-www-claim"); wwwClaim != "" {
		c.igWWWClaim = wwwClaim
	}
}

func (c *Cookies) updateRawIGRoutingCookie(rawCookie string, now time.Time) {
	pair, attributes, _ := strings.Cut(rawCookie, ";")
	name, value, ok := strings.Cut(strings.TrimSpace(pair), "=")
	if !ok {
		return
	}
	cookieName := MetaCookieName(strings.TrimSpace(name))
	if !slices.Contains(IGOptionalCookies, cookieName) {
		return
	}

	var maxAge *int64
	expired := false
	for _, rawAttribute := range strings.Split(attributes, ";") {
		attribute, attributeValue, hasValue := strings.Cut(strings.TrimSpace(rawAttribute), "=")
		if !hasValue {
			continue
		}
		switch strings.ToLower(attribute) {
		case "max-age":
			parsedMaxAge, err := strconv.ParseInt(strings.TrimSpace(attributeValue), 10, 64)
			if err == nil {
				maxAge = &parsedMaxAge
			}
		case "expires":
			expires, err := http.ParseTime(strings.TrimSpace(attributeValue))
			expired = err == nil && expires.Before(now)
		}
	}
	remove := (maxAge != nil && *maxAge <= 0) || (maxAge == nil && expired)
	if remove {
		delete(c.values, cookieName)
	} else {
		c.values[cookieName] = strings.TrimSpace(value)
	}
}
