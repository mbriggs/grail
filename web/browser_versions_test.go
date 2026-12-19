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
