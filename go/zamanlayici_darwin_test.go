//go:build darwin

package main

import (
	"strings"
	"testing"
)

func TestDarwinPlistIcerik(t *testing.T) {
	p := plistIcerik("/Users/test/.token-panosu/token-panosu")
	for _, beklenen := range []string{
		"<string>/Users/test/.token-panosu/token-panosu</string>",
		"<string>gonder</string>",
		"<string>--sessiz</string>",
		"<key>StartInterval</key><integer>300</integer>",
		launchdEtiket,
	} {
		if !strings.Contains(p, beklenen) {
			t.Fatalf("plist beklenen parçayı içermiyor (%s):\n%s", beklenen, p)
		}
	}
}
