package useragent

import "testing"

func TestIdentityFromUserAgent(t *testing.T) {
	const (
		chromeMacOS   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36"
		chromeLinux   = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/157.0.8103.78 Safari/537.36"
		chromeAndroid = "Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Mobile Safari/537.36"
		firefoxMacOS  = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:130.0) Gecko/20100101 Firefox/130.0"
	)

	t.Run("empty falls back to default", func(t *testing.T) {
		id := IdentityFromUserAgent("")
		if id != DefaultIdentity() {
			t.Fatalf("empty identity = %+v, want default", id)
		}
		if !id.SendClientHints {
			t.Fatal("default must send client hints")
		}
	})

	t.Run("chromium derives consistent hints", func(t *testing.T) {
		cases := []struct {
			name         string
			ua           string
			wantPlatform string
			wantMobile   string
			wantUA       string
			wantFull     string
		}{
			{"macos", chromeMacOS, `"macOS"`, "?0", `"Not-A.Brand";v="99", "Google Chrome";v="151", "Chromium";v="151"`, `"Not-A.Brand";v="99.0.0.0", "Google Chrome";v="151.0.0.0", "Chromium";v="151.0.0.0"`},
			{"linux full version", chromeLinux, `"Linux"`, "?0", `"Not-A.Brand";v="99", "Google Chrome";v="157", "Chromium";v="157"`, `"Not-A.Brand";v="99.0.0.0", "Google Chrome";v="157.0.8103.78", "Chromium";v="157.0.8103.78"`},
			{"android mobile", chromeAndroid, `"Android"`, "?1", `"Not-A.Brand";v="99", "Google Chrome";v="150", "Chromium";v="150"`, `"Not-A.Brand";v="99.0.0.0", "Google Chrome";v="150.0.0.0", "Chromium";v="150.0.0.0"`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				id := IdentityFromUserAgent(tc.ua)
				if id.UserAgent != tc.ua {
					t.Fatalf("UserAgent = %q", id.UserAgent)
				}
				if !id.SendClientHints {
					t.Fatal("chromium must send client hints")
				}
				if id.SecCHUserAgent != tc.wantUA {
					t.Fatalf("SecCHUserAgent = %s, want %s", id.SecCHUserAgent, tc.wantUA)
				}
				if id.SecCHFullVersionList != tc.wantFull {
					t.Fatalf("SecCHFullVersionList = %s, want %s", id.SecCHFullVersionList, tc.wantFull)
				}
				if id.SecCHPlatform != tc.wantPlatform {
					t.Fatalf("SecCHPlatform = %s, want %s", id.SecCHPlatform, tc.wantPlatform)
				}
				if id.SecCHMobile != tc.wantMobile {
					t.Fatalf("SecCHMobile = %s, want %s", id.SecCHMobile, tc.wantMobile)
				}
			})
		}
	})

	t.Run("non-chromium keeps UA and suppresses hints", func(t *testing.T) {
		id := IdentityFromUserAgent(firefoxMacOS)
		if id.UserAgent != firefoxMacOS {
			t.Fatalf("UserAgent = %q", id.UserAgent)
		}
		if id.SendClientHints {
			t.Fatal("non-chromium must not send Chromium client hints")
		}
		if id.SecCHUserAgent != "" || id.SecCHPlatform != "" {
			t.Fatalf("hints must be empty, got ua=%q platform=%q", id.SecCHUserAgent, id.SecCHPlatform)
		}
		if id.OSName != "macOS" {
			t.Fatalf("OSName = %q, want macOS", id.OSName)
		}
	})
}

func TestIOSUserAgentIsNotMacOS(t *testing.T) {
	const iosSafari = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Mobile/15E148 Safari/604.1"
	id := IdentityFromUserAgent(iosSafari)
	if id.OSName != "iOS" {
		t.Fatalf("OSName = %q, want iOS", id.OSName)
	}
	if id.UserAgent != iosSafari {
		t.Fatalf("UserAgent = %q", id.UserAgent)
	}
	// Safari sends no Chromium client hints, so the identity must not
	// claim any even though the platform is iOS.
	if id.SendClientHints {
		t.Fatal("iOS Safari must not send Chromium client hints")
	}
	if id.SecCHMobile != "" || id.SecCHPlatform != "" {
		t.Fatalf("hints must be empty, got mobile=%q platform=%q", id.SecCHMobile, id.SecCHPlatform)
	}
}
