package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unsafe"
)

var hidden = &syscall.SysProcAttr{HideWindow: true}

func appHome() string {
	if d := os.Getenv("LOCALAPPDATA"); d != "" { // the plugin looks in the same place
		return filepath.Join(d, "Backseat")
	}
	return "Backseat"
}

// documentsFolder asks Windows, because OneDrive and Dropbox like to move it.
func documentsFolder() string {
	id := syscall.GUID{Data1: 0xFDD39AD0, Data2: 0x238F, Data3: 0x46AF, Data4: [8]byte{0xAD, 0xB4, 0x6C, 0x85, 0x48, 0x03, 0x69, 0xC7}}
	var p *uint16
	r, _, _ := syscall.NewLazyDLL("shell32.dll").NewProc("SHGetKnownFolderPath").Call(uintptr(unsafe.Pointer(&id)), 0, 0, uintptr(unsafe.Pointer(&p)))
	if r != 0 || p == nil {
		return filepath.Join(os.Getenv("USERPROFILE"), "Documents")
	}
	defer syscall.NewLazyDLL("ole32.dll").NewProc("CoTaskMemFree").Call(uintptr(unsafe.Pointer(p)))
	return syscall.UTF16ToString(unsafe.Slice(p, 1024)[:wideLen(p)])
}

func wideLen(p *uint16) int {
	n := 0
	for *(*uint16)(unsafe.Add(unsafe.Pointer(p), 2*n)) != 0 {
		n++
	}
	return n
}

var regValue = regexp.MustCompile(`REG_SZ\s+(.+)`)

func steamFolders() []string {
	var dirs []string
	for _, q := range [][2]string{{`HKCU\Software\Valve\Steam`, "SteamPath"}, {`HKLM\SOFTWARE\WOW6432Node\Valve\Steam`, "InstallPath"}} {
		c := exec.Command("reg", "query", q[0], "/v", q[1])
		c.SysProcAttr = hidden
		if out, err := c.Output(); err == nil {
			if g := regValue.FindSubmatch(out); g != nil {
				dirs = append(dirs, filepath.Clean(strings.TrimSpace(string(g[1]))))
			}
		}
	}
	return append(dirs, `C:\Program Files (x86)\Steam`)
}

// gameIsOpen: Windows won't let anyone open a running program for writing.
func gameIsOpen(game string) bool {
	f, err := os.OpenFile(filepath.Join(game, "bin", "win_x64", "eurotrucks2.exe"), os.O_RDWR, 0)
	if err == nil {
		f.Close()
		return false
	}
	e, ok := err.(*os.PathError)
	const sharingViolation = syscall.Errno(32)
	return ok && e.Err == sharingViolation
}

func openBrowser(url string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

func showFile(path string) {
	c := exec.Command("explorer")
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer /select,"` + path + `"`}
	_ = c.Start()
}

// complain is for problems before the panel is up. There is no console window.
func complain(text string) {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString("Backseat")
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), 0x30)
}
