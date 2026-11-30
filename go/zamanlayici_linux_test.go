//go:build linux

package main

import (
	"strings"
	"testing"
)

func TestLinuxSystemdIcerik(t *testing.T) {
	z := linuxZamanIcerik()
	for _, beklenen := range []string{
		"OnBootSec=1min",
		"OnUnitActiveSec=5min",
		"OnCalendar=*:0/5",
		"Persistent=true",
	} {
		if !strings.Contains(z, beklenen) {
			t.Fatalf("timer beklenen parçayı içermiyor (%s):\n%s", beklenen, z)
		}
	}
	s := linuxServisIcerik("/home/ferit/.token-panosu/token-panosu")
	if !strings.Contains(s, `ExecStart="/home/ferit/.token-panosu/token-panosu" gonder --sessiz`) {
		t.Fatalf("service ExecStart beklenmeyen biçimde:\n%s", s)
	}
}
