package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func sistemAnahtarKaydet(_, gizli string) error { return dosyaAnahtarYaz(gizli) }
func sistemAnahtarOku(_ string) (string, error) { return dosyaAnahtarOku() }
func sistemAnahtarSil(_ string)                 {}

func yukOrani() (float64, bool) {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, false
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0, false
	}
	return v / float64(runtime.NumCPU()), true
}

func systemdDizini() string { return filepath.Join(evDizini(), ".config", "systemd", "user") }

func systemdVar() bool {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false
	}
	err := exec.Command("systemctl", "--user", "show-environment").Run()
	return err == nil
}

func systemdKacis(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(s) + `"`
}

func linuxServisIcerik(ikili string) string {
	return fmt.Sprintf("[Unit]\nDescription=Token Panosu gonderici\n\n[Service]\nType=oneshot\nNice=10\nIOSchedulingClass=idle\nExecStart=%s gonder --sessiz\nTimeoutStartSec=300\n", systemdKacis(ikili))
}

func linuxZamanIcerik() string {
	return "[Unit]\nDescription=Token Panosu 5 dakikada bir\n\n[Timer]\nOnBootSec=1min\nOnUnitActiveSec=5min\nOnCalendar=*:0/5\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n"
}

func linuxCronSatir(ikili string) string {
	q := strconv.Quote(ikili)
	return fmt.Sprintf("*/5 * * * * nice -n 10 %s gonder --sessiz # token-panosu\n@reboot sleep 60; nice -n 10 %s gonder --sessiz # token-panosu\n", q, q)
}

// systemd kullanıcı zamanlayıcısı (oturum açılınca başlar, 5 dakikada bir çalışır);
// systemd yoksa crontab (*/5 ve @reboot).
func zamanlayiciKur(ikili string) error {
	if systemdVar() {
		d := systemdDizini()
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(d, "token-panosu.service"), []byte(linuxServisIcerik(ikili)), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(d, "token-panosu.timer"), []byte(linuxZamanIcerik()), 0o644); err != nil {
			return err
		}
		if err := exec.Command("systemctl", "--user", "daemon-reload").Run(); err != nil {
			return err
		}
		if err := exec.Command("systemctl", "--user", "enable", "--now", "token-panosu.timer").Run(); err != nil {
			return err
		}
		_ = exec.Command("systemctl", "--user", "restart", "token-panosu.timer").Run()
		return nil
	}
	if _, err := exec.LookPath("crontab"); err != nil {
		return fmt.Errorf("ne systemd ne de crontab bulundu")
	}
	eski, _ := exec.Command("crontab", "-l").Output()
	var b strings.Builder
	for _, l := range strings.Split(string(eski), "\n") {
		if l != "" && !strings.Contains(l, "token-panosu") {
			b.WriteString(l + "\n")
		}
	}
	b.WriteString(linuxCronSatir(ikili))
	c := exec.Command("crontab", "-")
	c.Stdin = strings.NewReader(b.String())
	return c.Run()
}

func zamanlayiciYenile(ikili string) error {
	if systemdVar() {
		d := systemdDizini()
		s, errS := os.ReadFile(filepath.Join(d, "token-panosu.service"))
		z, errZ := os.ReadFile(filepath.Join(d, "token-panosu.timer"))
		if errS == nil && errZ == nil &&
			string(s) == linuxServisIcerik(ikili) &&
			string(z) == linuxZamanIcerik() &&
			exec.Command("systemctl", "--user", "is-active", "--quiet", "token-panosu.timer").Run() == nil {
			return nil
		}
		return zamanlayiciKur(ikili)
	}
	if _, err := exec.LookPath("crontab"); err == nil {
		eski, _ := exec.Command("crontab", "-l").Output()
		metin := string(eski)
		if strings.Contains(metin, strconv.Quote(ikili)) && strings.Contains(metin, "# token-panosu") {
			return nil
		}
	}
	return zamanlayiciKur(ikili)
}

func zamanlayiciKaldir() {
	if _, err := exec.LookPath("systemctl"); err == nil {
		_ = exec.Command("systemctl", "--user", "disable", "--now", "token-panosu.timer").Run()
		for _, ad := range []string{"token-panosu.service", "token-panosu.timer"} {
			_ = os.Remove(filepath.Join(systemdDizini(), ad))
		}
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	}
	if _, err := exec.LookPath("crontab"); err == nil {
		eski, _ := exec.Command("crontab", "-l").Output()
		if strings.Contains(string(eski), "token-panosu") {
			var b strings.Builder
			for _, l := range strings.Split(string(eski), "\n") {
				if l != "" && !strings.Contains(l, "token-panosu") {
					b.WriteString(l + "\n")
				}
			}
		c := exec.Command("crontab", "-")
		c.Stdin = strings.NewReader(b.String())
		_ = c.Run()
	}
	}
}

func yerelYolMu(yol string) bool {
	if yol == "" || strings.HasPrefix(yol, "//") || strings.HasPrefix(yol, `\\`) {
		return false
	}
	temiz := filepath.Clean(yol)
	if !filepath.IsAbs(temiz) {
		abs, err := filepath.Abs(temiz)
		if err != nil {
			return false
		}
		temiz = abs
	}
	k := strings.ToLower(temiz)
	if k == "/net" || strings.HasPrefix(k, "/net/") {
		return false
	}
	ata := temiz
	for adim := 0; adim < 16; adim++ {
		if _, err := os.Lstat(ata); err == nil {
			var st syscall.Statfs_t
			if syscall.Statfs(ata, &st) != nil {
				return false
			}
			switch uint32(st.Type) {
			case 0x6969, // NFS_SUPER_MAGIC
				0x517b,     // SMB_SUPER_MAGIC
				0xfe534d42, // SMB2_MAGIC_NUMBER
				0xff534d42, // CIFS_MAGIC_NUMBER
				0x0187,     // AUTOFS_SUPER_MAGIC
				0x5346414f, // AFS_SUPER_MAGIC
				0x00c36400, // CEPH_SUPER_MAGIC
				0x01021997: // V9FS_MAGIC
				return false
			}
			return true
		}
		ebeveyn := filepath.Dir(ata)
		if ebeveyn == ata {
			break
		}
		ata = ebeveyn
	}
	return false
}
