//go:build windows

package main

import (
	"strings"
	"testing"
	"time"
)

func TestWindowsGorevXML(t *testing.T) {
	xml := gorevXML(`C:\Users\hakan\.token-panosu\token-panosu.exe`, `PC\hakan`)
	for _, beklenen := range []string{
		"<CalendarTrigger>",
		"<Duration>P1D</Duration>",
		"<Interval>PT5M</Interval>",
		"<ScheduleByDay><DaysInterval>1</DaysInterval></ScheduleByDay>",
		"<Hidden>false</Hidden>",
		"<RestartOnFailure><Interval>PT1M</Interval><Count>3</Count></RestartOnFailure>",
		`C:\Users\hakan\.token-panosu\token-panosu.exe`,
	} {
		if !strings.Contains(xml, beklenen) {
			t.Fatalf("gorevXML beklenen parçayı içermiyor (%s):\n%s", beklenen, xml)
		}
	}
	const basEtiket = "<TimeTrigger>\n        <StartBoundary>"
	i := strings.Index(xml, basEtiket)
	if i < 0 {
		t.Fatalf("TimeTrigger StartBoundary bulunamadı:\n%s", xml)
	}
	kalan := xml[i+len(basEtiket):]
	j := strings.Index(kalan, "</StartBoundary>")
	if j < 0 {
		t.Fatalf("StartBoundary kapanışı bulunamadı")
	}
	ts, err := time.ParseInLocation("2006-01-02T15:04:05", kalan[:j], time.Local)
	if err != nil {
		t.Fatalf("StartBoundary ayrıştırılamadı (%s): %v", kalan[:j], err)
	}
	if !ts.After(time.Now().Add(20 * time.Second)) {
		t.Fatalf("TimeTrigger StartBoundary gelecekte olmalıydı, gelen: %v", ts)
	}
}
