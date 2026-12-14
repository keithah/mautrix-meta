package useragent

import (
	"fmt"
	"regexp"
	"strings"
)

const DPR = "1"
const BrowserName = "Chrome"
const ChromeVersion = "157"
const ChromeVersionFull = ChromeVersion + ".0.8103.78"
const UserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + ChromeVersion + ".0.0.0 Safari/537.36"
const SecCHUserAgent = `"Not-A.Brand";v="99", "Google Chrome";v="` + ChromeVersion + `", "Chromium";v="` + ChromeVersion + `"`
const SecCHFullVersionList = `"Not-A.Brand";v="99.0.0.0", "Google Chrome";v="` + ChromeVersionFull + `", "Chromium";v="` + ChromeVersionFull + `"`
const OSName = "Linux"
const OSVersion = ""
const SecCHPlatform = `"` + OSName + `"`
const SecCHPlatformVersion = `"` + OSVersion + `"`
const SecCHMobile = "?0"
const SecCHModel = `""`
const SecCHPrefersColorScheme = "light"

const IGAndroidAppVersion = "454.0.0.54.77"
const IGAndroidBuildNumber = "1105698528"
const IGAndroidOSVersion = "14"
const IGAndroidSDKVersion = "34"
const IGAndroidManufacturer = "Google"
const IGAndroidModel = "Pixel 8 Pro"
const IGAndroidUserAgent = "Instagram " + IGAndroidAppVersion + " Android (" + IGAndroidSDKVersion + "/" + IGAndroidOSVersion + "; 480dpi; 1344x2992; " + IGAndroidManufacturer + "/google; " + IGAndroidModel + "; husky; husky; en_US; " + IGAndroidBuildNumber + ")"
const IGAndroidCapabilities = "3brTv10C"
const IGAndroidAppID = "567067343352427"

const MessengerLiteIOSAppID = "437626316973788"
const MessengerLiteIOSAccessToken = MessengerLiteIOSAppID + "|3e1a7033ae7883bfb31f35375bad9c7a"
const MessengerLiteIOSAppVersion = "586.0.0.32.108"
const MessengerLiteIOSUserAgent = "LightSpeed [FBAN/MessengerLiteForiOS;FBAV/" + MessengerLiteIOSAppVersion + ";FBBV/1105932679;FBDV/iPhone10,3;FBMD/iPhone;FBSN/iOS;FBSV/16.7.2;FBSS/3;FBCR/;FBID/phone;FBLC/en_US;FBOP/0]"

const MessengerLiteAndroidAppID = "256002347743983"
const MessengerLiteAndroidAccessToken = MessengerLiteAndroidAppID + "|374e60f8b9bb6b8cbb30f78030438895"
const MessengerLiteAndroidMajorVersion = "587"
const MessengerLiteAndroidOSVersion = "16"
const MessengerLiteAndroidDevice = "Pixel 7"
const MessengerLiteAndroidAppVersion = MessengerLiteAndroidMajorVersion + ".0.0.54.96"
const MessengerLiteAndroidUserAgent = "Dalvik/2.1.0 (Linux; U; Android " + MessengerLiteAndroidOSVersion + "; " + MessengerLiteAndroidDevice + " Build/BP2A.250805.005) [FBAN/Orca-Android;FBAV/" + MessengerLiteAndroidAppVersion + ";FBPN/com.facebook.orca;FBLC/en_US;FBBV/1111334203;FBCR/Tello;FBMF/Google;FBBD/google;FBDV/" + MessengerLiteAndroidDevice + ";FBSV/" + MessengerLiteAndroidOSVersion + ";FBCA/arm64-v8a:null;FBDM/{density=2.625,width=1080,height=2400};FB_FW/1;]"
const MessengerLiteAndroidBuild = 347415355
const MobileChromeUserAgent = "Mozilla/5.0 (Linux; Android " + MessengerLiteAndroidOSVersion + "; " + MessengerLiteAndroidDevice + ") AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + ChromeVersion + ".0.0.0 Mobile Safari/537.36"

const IGDUserAgent = "WMI Web"

const ASBDID = "359341"

// BrowserIdentity is one internally-consistent browser fingerprint:
// the User-Agent plus the Chromium client hints derived from it.
// Session cookies are bound to the browser that minted them, so
// requests must keep identifying as that browser instead of the
// compile-time default (see mautrix/meta#44 and the mautrix-linkedin
// fix this mirrors).
type BrowserIdentity struct {
	UserAgent            string
	DPR                  string
	SecCHUserAgent       string
	SecCHFullVersionList string
	SecCHPlatform        string
	SecCHPlatformVersion string
	SecCHMobile          string
	SecCHModel           string
	SendClientHints      bool
	BrowserName          string
	OSName               string
}

var chromeVersionRe = regexp.MustCompile(`Chrome/(\d+)`)
var chromeFullVersionRe = regexp.MustCompile(`Chrome/(\d+\.\d+\.\d+\.\d+)`)

// DefaultIdentity is the compile-time Linux Chrome identity used when
// no login-time user agent was captured.
func DefaultIdentity() BrowserIdentity {
	return BrowserIdentity{
		UserAgent:            UserAgent,
		DPR:                  DPR,
		SecCHUserAgent:       SecCHUserAgent,
		SecCHFullVersionList: SecCHFullVersionList,
		SecCHPlatform:        SecCHPlatform,
		SecCHPlatformVersion: SecCHPlatformVersion,
		SecCHMobile:          SecCHMobile,
		SecCHModel:           SecCHModel,
		SendClientHints:      true,
		BrowserName:          BrowserName,
		OSName:               OSName,
	}
}

// IdentityFromUserAgent derives a consistent identity from a stored
// user agent. Empty yields the default. Chromium agents derive
// matching hints (version, platform, mobile); non-Chromium agents are
// used as-is with client hints suppressed, because Chromium hints
// next to a Firefox/Safari UA would be a worse contradiction.
func IdentityFromUserAgent(ua string) BrowserIdentity {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return DefaultIdentity()
	}
	id := BrowserIdentity{UserAgent: ua, DPR: DPR, SecCHModel: SecCHModel}
	m := chromeVersionRe.FindStringSubmatch(ua)
	if m == nil {
		id.BrowserName = browserNameFromUserAgent(ua)
		id.OSName = platformFromUserAgent(ua)
		return id
	}
	version := m[1]
	full := version + ".0.0.0"
	if fm := chromeFullVersionRe.FindStringSubmatch(ua); fm != nil {
		full = fm[1]
	}
	// The brand in the hints has to match the UA: an Edge or Opera agent
	// advertising "Google Chrome" is the same kind of contradiction as a
	// wrong user agent.
	brand := "Google Chrome"
	switch {
	case strings.Contains(ua, "Edg/"):
		brand = "Microsoft Edge"
	case strings.Contains(ua, "OPR/") || strings.Contains(ua, "Opera"):
		brand = "Opera"
	}
	id.SendClientHints = true
	id.SecCHUserAgent = fmt.Sprintf(`"Not-A.Brand";v="99", "%s";v="%s", "Chromium";v="%s"`, brand, version, version)
	id.SecCHFullVersionList = fmt.Sprintf(`"Not-A.Brand";v="99.0.0.0", "%s";v="%s", "Chromium";v="%s"`, brand, full, full)
	id.SecCHPlatform = fmt.Sprintf("%q", platformFromUserAgent(ua))
	id.SecCHPlatformVersion = `""`
	id.SecCHMobile = "?0"
	if strings.Contains(ua, "Mobile") || strings.Contains(ua, "Android") {
		id.SecCHMobile = "?1"
	}
	if dpr := dprFromUserAgent(ua); dpr != "" {
		id.DPR = dpr
	}
	id.BrowserName = browserNameFromUserAgent(ua)
	id.OSName = platformFromUserAgent(ua)
	return id
}

func dprFromUserAgent(ua string) string {
	// Best-effort only: a Retina-class desktop UA has no DPR signal,
	// so keep the default "1" unless the UA plainly says otherwise.
	return ""
}

func browserNameFromUserAgent(ua string) string {
	switch {
	case strings.Contains(ua, "Edg/"):
		return "Microsoft Edge"
	case strings.Contains(ua, "OPR/") || strings.Contains(ua, "Opera"):
		return "Opera"
	case strings.Contains(ua, "Firefox/"):
		return "Firefox"
	case strings.Contains(ua, "Safari/") && !strings.Contains(ua, "Chrome/"):
		return "Safari"
	default:
		return BrowserName
	}
}

func platformFromUserAgent(ua string) string {
	switch {
	// iPhone/iPad user agents contain "like Mac OS X", so they have to
	// be matched before the desktop pattern.
	case strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPad"), strings.Contains(ua, "iPod"):
		return "iOS"
	case strings.Contains(ua, "Macintosh") || strings.Contains(ua, "Mac OS X"):
		return "macOS"
	case strings.Contains(ua, "Windows"):
		return "Windows"
	case strings.Contains(ua, "Android"):
		return "Android"
	case strings.Contains(ua, "CrOS"):
		return "Chrome OS"
	default:
		return OSName
	}
}
