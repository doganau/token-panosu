package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

const (
	keychainServis = "token-panosu"
	launchdEtiket  = "com.tokenpanosu.gonderici"
)

func plistYolu() string {
	return filepath.Join(evDizini(), "Library", "LaunchAgents", launchdEtiket+".plist")
}

func sistemAnahtarKaydet(cihaz, gizli string) error {
	out, err := exec.Command("/usr/bin/security", "add-generic-password", "-U",
		"-s", keychainServis, "-a", cihaz, "-w", gizli).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func sistemAnahtarOku(cihaz string) (string, error) {
	out, err := exec.Command("/usr/bin/security", "find-generic-password",
		"-s", keychainServis, "-a", cihaz, "-w").Output()
	if err != nil {
		return "", errors.New("Anahtar Zinciri'nde anahtar bulunamadı")
	}
	return strings.TrimSpace(string(out)), nil
}

func sistemAnahtarSil(cihaz string) {
	_ = exec.Command("/usr/bin/security", "delete-generic-password", "-s", keychainServis, "-a", cihaz).Run()
}

// 1 dakikalık yük ortalaması / çekirdek sayısı
func yukOrani() (float64, bool) {
	s, err := syscall.Sysctl("vm.loadavg")
	if err != nil {
		return 0, false
	}
	b := []byte(s)
	for len(b) < 24 { // Sysctl sondaki sıfır baytı kırpar
		b = append(b, 0)
	}
	ld := float64(binary.LittleEndian.Uint32(b[0:4]))
	olcek := float64(binary.LittleEndian.Uint64(b[16:24]))
	if olcek <= 0 {
		return 0, false
	}
	return ld / olcek / float64(runtime.NumCPU()), true
}

func plistIcerik(ikili string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array><string>%s</string><string>gonder</string><string>--sessiz</string></array>
  <key>StartInterval</key><integer>300</integer>
  <key>RunAtLoad</key><true/>
  <key>ProcessType</key><string>Background</string>
  <key>LowPriorityIO</key><true/>
  <key>Nice</key><integer>10</integer>
  <key>StandardOutPath</key><string>/dev/null</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, launchdEtiket, xmlKacis(ikili), xmlKacis(logYolu()))
}

func launchdYukluMu(alan string) bool {
	return exec.Command("/bin/launchctl", "print", alan+"/"+launchdEtiket).Run() == nil
}

func launchdAyrikYenile(alan, yol string) error {
	c := exec.Command("/bin/sh", "-c", `sleep 1; /bin/launchctl bootout "$1" "$2" >/dev/null 2>&1 || true; /bin/launchctl bootstrap "$1" "$2" >/dev/null 2>&1`, "_", alan, yol)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return c.Start()
}

// LaunchAgent: oturum açılınca (yeniden başlatmadan sonra da) kendiliğinden yüklenir, 5 dakikada bir çalışır
func zamanlayiciKur(ikili string) error {
	yol := plistYolu()
	if err := os.MkdirAll(filepath.Dir(yol), 0o755); err != nil {
		return err
	}
	icerik := plistIcerik(ikili)
	alan := fmt.Sprintf("gui/%d", os.Getuid())
	if os.Getenv("XPC_SERVICE_NAME") == launchdEtiket {
		if err := os.WriteFile(yol, []byte(icerik), 0o644); err != nil {
			return err
		}
		return launchdAyrikYenile(alan, yol)
	}
	_ = exec.Command("/bin/launchctl", "bootout", alan, yol).Run()
	if err := os.WriteFile(yol, []byte(icerik), 0o644); err != nil {
		return err
	}
	if out, err := exec.Command("/bin/launchctl", "bootstrap", alan, yol).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl: %v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func zamanlayiciYenile(ikili string) error {
	yol := plistYolu()
	icerik := plistIcerik(ikili)
	alan := fmt.Sprintf("gui/%d", os.Getuid())
	yuklu := launchdYukluMu(alan)
	if mevcut, err := os.ReadFile(yol); err == nil && string(mevcut) == icerik && yuklu {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(yol), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(yol, []byte(icerik), 0o644); err != nil {
		return err
	}
	if !yuklu {
		if out, err := exec.Command("/bin/launchctl", "bootstrap", alan, yol).CombinedOutput(); err != nil {
			return fmt.Errorf("launchctl: %v %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	return launchdAyrikYenile(alan, yol)
}

func zamanlayiciKaldir() {
	yol := plistYolu()
	if _, err := os.Stat(yol); err == nil {
		_ = exec.Command("/bin/launchctl", "bootout", fmt.Sprintf("gui/%d", os.Getuid()), yol).Run()
		_ = os.Remove(yol)
	}
}

func darwinAgOnekEngelMi(temiz string) bool {
	if temiz == "" || temiz == "." {
		return true
	}
	k := strings.ToLower(temiz)
	for _, y := range []string{
		"/home",
		"/system/volumes/data/home",
		"/net",
		"/system/volumes/data/net",
		"/network",
		"/system/volumes/data/network",
		"/volumes",
		"/system/volumes/data/volumes",
	} {
		if k == y || strings.HasPrefix(k, y+"/") {
			return true
		}
	}
	return false
}

// yerelYolMu: macOS'ta ağ disklerine (/Volumes, /home autofs, /net, /Network, SMB/NFS/WebDAV)
// ve bunlara işaret eden sembolik bağlantılara dokunulmasını 3 katmanda engeller.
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
	// Katman 1: hiçbir sistem çağrısı yapmadan sözlüksel ağ/autofs önek denetimi
	if darwinAgOnekEngelMi(temiz) {
		return false
	}

	// Katman 2: os.Lstat + os.Readlink ile ara ve uç sembolik bağlantıları hedefe dokunmadan çöz
	bagSayisi := 0
	kontrolYol := temiz
yenidenTara:
	parcalar := strings.Split(strings.TrimPrefix(kontrolYol, "/"), "/")
	cur := "/"
	sonMevcut := "/"
	for idx, parca := range parcalar {
		if parca == "" {
			continue
		}
		if cur == "/" {
			cur = "/" + parca
		} else {
			cur = cur + "/" + parca
		}
		if darwinAgOnekEngelMi(cur) {
			return false
		}
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				break
			}
			// İzin hatası vb.: var olan ebeveyn veya bu düğüm üzerinden Statfs kontrolüne geç
			sonMevcut = cur
			break
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			bagSayisi++
			if bagSayisi > 8 {
				return false
			}
			hedef, errR := os.Readlink(cur)
			if errR != nil || hedef == "" || strings.HasPrefix(hedef, "//") {
				return false
			}
			if !filepath.IsAbs(hedef) {
				hedef = filepath.Join(filepath.Dir(cur), hedef)
			}
			hedef = filepath.Clean(hedef)
			if darwinAgOnekEngelMi(hedef) {
				return false
			}
			if idx+1 < len(parcalar) {
				kontrolYol = filepath.Join(hedef, strings.Join(parcalar[idx+1:], "/"))
			} else {
				kontrolYol = hedef
			}
			if darwinAgOnekEngelMi(kontrolYol) {
				return false
			}
			goto yenidenTara
		}
		sonMevcut = cur
	}

	// Katman 3: en yakın var olan ata dizinde Statfs bayrak ve dosya sistemi türü denetimi
	ata := sonMevcut
	for adim := 0; adim < 16; adim++ {
		if darwinAgOnekEngelMi(ata) {
			return false
		}
		if _, err := os.Lstat(ata); err == nil {
			var st syscall.Statfs_t
			if syscall.Statfs(ata, &st) != nil {
				return false
			}
			const (
				mntRemovable   = 0x00000200
				mntLocal       = 0x00001000
				mntAutomounted = 0x00400000
			)
			if (st.Flags&mntLocal) == 0 || (st.Flags&(mntAutomounted|mntRemovable)) != 0 {
				return false
			}
			var fsBuf [len(st.Fstypename)]byte
			n := 0
			for i := 0; i < len(st.Fstypename); i++ {
				c := byte(st.Fstypename[i])
				if c == 0 {
					break
				}
				fsBuf[n] = c
				n++
			}
			switch strings.ToLower(string(fsBuf[:n])) {
			case "autofs", "smbfs", "nfs", "afpfs", "webdav", "cifs", "ftp":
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
