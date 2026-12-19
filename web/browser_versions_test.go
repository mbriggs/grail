package web

import "testing"

func TestMinimumVersions(t *testing.T) {
	v := BrowserVersions{Chrome: "120", Firefox: "121", Opera: "106", Safari: "17.2", BlockIE: true}
	const chromium = "Mozilla/5.0 (X11) AppleWebKit/537.36 Chrome/119 Safari/537.36"
	const safari = "Mozilla/5.0 (Macintosh) AppleWebKit/605.1.15 Version/"
	const iphone = "Mozilla/5.0 (iPhone; CPU iPhone OS 16_0 like Mac OS X) AppleWebKit/605.1.15"
	for agent, want := range map[string]bool{
		iphone + " Mobile/15E148 Safari/604.1": false,
		iphone + " Version/17.2 Safari/604.1":  true,
		"":                                     true,
		"curl/7.1":                             true,
		"Firefox/":                             true,
		"Firefox/unknown":                      true,
		"Mozilla/5.0 (X11) Gecko/20100101 Firefox/114.0": false,
		"Firefox/121": true,
		"Mozilla/5.0 (Windows NT 10.0; WOW64; Trident/7.0; rv:11.0) like Gecko": false,
		"Mozilla/4.0 (compatible; MSIE 8.0; Windows NT 6.1)":                    false,
		chromium:                                               false,
		chromium + " OPR/106.0":                                true,
		chromium + " Edge/18":                                  true,
		chromium + " Vivaldi/6":                                true,
		chromium + " (compatible; Googlebot/2.1)":              true,
		chromium + " Twitterbot/1.0":                           false,
		chromium + " (compatible; Robot/1)":                    true,
		"Examplebot/1.0 " + chromium:                           true,
		chromium + " Chrome-LighthouseExtra":                   false,
		chromium + " Chrome-Lighthouse":                        true,
		"Chrome/120 Safari/537 OPR/105.9":                      false,
		"AppleWebKit/605.1.15 CriOS/119.0 Mobile Safari/604.1": false,
		"Opera/9.80 Version/12.18":                             false,
		safari + "17 Safari/605.1":                             false,
		safari + "17.1.99 Safari/605.1":                        false,
		safari + "17.2.0 Safari/605.1":                         true,
		safari + "17.10 Safari/605.1":                          true,
		"Mozilla/5.0 AppleWebKit/605.1.15":                     true,
	} {
		if v.Allows(agent) != want || !(BrowserVersions{}).Allows(agent) {
			t.Errorf("%q: expected allowed=%t and unrestricted by default", agent, want)
		}
	}
}

func TestUserAgentInfo(t *testing.T) {
	const chrome = "AppleWebKit/537.36 Chrome/137.0 Safari/537.36"
	const headless = "Macintosh AppleWebKit/537.36 HeadlessChrome/159.0.0.0 Safari/537.36"
	for agent, want := range map[string]BrowserInfo{
		"unknown": {},
		"Macintosh AppleWebKit/605 Version/18.1 Safari/605":    {"Safari", "18.1", "macOS"},
		"iPad AppleWebKit/605 FxiOS/135.0 Mobile Safari/605":   {"Firefox", "135.0", "iPad"},
		"iPhone AppleWebKit/605 CriOS/135.1 Mobile Safari/605": {"Chrome", "135.1", "iPhone"},
		"Linux Android 15 " + chrome:                           {"Chrome", "137.0", "Android"},
		headless:                                               {"Chrome", "159.0.0.0", "macOS"},
		"X11 Linux " + chrome + " OPR/117.0":                   {"Opera", "117.0", "Linux"},
		"X11 CrOS " + chrome:                                   {"Chrome", "137.0", "ChromeOS"},
		"Windows " + chrome + " Edg/136":                       {"Edge", "136", "Windows"},
		chrome + " Vivaldi/6":                                  {"Vivaldi", "6", ""},
		"Firefox/private":                                      {Browser: "Firefox"},
		"Firefox/1.2.":                                         {Browser: "Firefox"},
		"Firefox/123456789012345678901234567890123":            {Browser: "Firefox"},
	} {
		if got := ParseBrowser(agent); got != want {
			t.Errorf("%q: got %+v, want %+v", agent, got, want)
		}
	}
	// The label uses Edge's version. The gate checks Chromium support.
	if (BrowserVersions{Chrome: "138"}).Allows(chrome + " Edg/140") {
		t.Error("Edge version replaced the advertised Chrome version")
	}
	if !(BrowserVersions{Chrome: "160"}).Allows(headless) {
		t.Error("display alias changed the Rails compatibility check")
	}
}
