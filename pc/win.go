package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	pOpen    = user32.NewProc("OpenClipboard")
	pClose   = user32.NewProc("CloseClipboard")
	pEmpty   = user32.NewProc("EmptyClipboard")
	pGet     = user32.NewProc("GetClipboardData")
	pSet     = user32.NewProc("SetClipboardData")
	pAlloc   = kernel32.NewProc("GlobalAlloc")
	pFree    = kernel32.NewProc("GlobalFree")
	pLock    = kernel32.NewProc("GlobalLock")
	pUnlock  = kernel32.NewProc("GlobalUnlock")
	pSeq     = user32.NewProc("GetClipboardSequenceNumber")
	pReg     = user32.NewProc("RegisterClipboardFormatW")
	pHas     = user32.NewProc("IsClipboardFormatAvailable")
	pSize    = kernel32.NewProc("GlobalSize")
	pMove    = kernel32.NewProc("RtlMoveMemory")
)

const cfUnicode = 13

// withClipboard keeps one OS thread, because Windows ties the open clipboard to it.
func withClipboard(f func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for i := 0; i < 20; i++ {
		if r, _, _ := pOpen.Call(0); r != 0 {
			defer pClose.Call()
			return f()
		}
		time.Sleep(15 * time.Millisecond) // another program has it open
	}
	return errors.New("the clipboard is busy")
}

func setClipboard(s string) error {
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return err
	}
	return withClipboard(func() error {
		n := uintptr(len(u) * 2)
		h, _, e := pAlloc.Call(2, n)
		if h == 0 {
			return e
		}
		p, _, e := pLock.Call(h)
		if p == 0 {
			pFree.Call(h)
			return e
		}
		pMove.Call(p, uintptr(unsafe.Pointer(&u[0])), n)
		pUnlock.Call(h)
		pEmpty.Call()
		if r, _, e := pSet.Call(cfUnicode, h); r == 0 {
			pFree.Call(h)
			return e
		}
		return nil // Windows owns the memory now
	})
}

func clipFormat(name string) uintptr {
	p, _ := windows.UTF16PtrFromString(name)
	f, _, _ := pReg.Call(uintptr(unsafe.Pointer(p)))
	return f
}

// clipPrivate reports whether the program that copied asked for it not to be
// shared. Password managers do. The clipboard must be open.
func clipPrivate() bool {
	if r, _, _ := pHas.Call(clipFormat("ExcludeClipboardContentFromMonitorProcessing")); r != 0 {
		return true
	}
	for _, n := range []string{"CanIncludeInClipboardHistory", "CanUploadToCloudClipboard"} {
		h, _, _ := pGet.Call(clipFormat(n))
		if h == 0 {
			continue
		}
		if size, _, _ := pSize.Call(h); size < 4 {
			continue
		}
		if p, _, _ := pLock.Call(h); p != 0 {
			var v uint32
			pMove.Call(uintptr(unsafe.Pointer(&v)), p, 4)
			pUnlock.Call(h)
			if v == 0 {
				return true
			}
		}
	}
	return false
}

func clipSeq() uintptr {
	n, _, _ := pSeq.Call()
	return n
}

func getClipboard(respectPrivate bool) (s string, err error) {
	err = withClipboard(func() error {
		if respectPrivate && clipPrivate() {
			return errors.New("the copied text is marked private")
		}
		h, _, _ := pGet.Call(cfUnicode)
		if h == 0 {
			return errors.New("there is no text on the clipboard")
		}
		n, _, _ := pSize.Call(h)
		p, _, e := pLock.Call(h)
		if p == 0 || n < 2 {
			return e
		}
		defer pUnlock.Call(h)
		u := make([]uint16, n/2)
		pMove.Call(uintptr(unsafe.Pointer(&u[0])), p, uintptr(len(u)*2))
		s = windows.UTF16ToString(u)
		return nil
	})
	return
}

func downloadsDir() string {
	d, err := windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
	if err != nil {
		home, _ := os.UserHomeDir()
		d = filepath.Join(home, "Downloads")
	}
	return filepath.Join(d, "Abeam")
}

// focusWindow brings an open Abeam window forward instead of adding another.
func focusWindow() bool {
	class, _ := windows.UTF16PtrFromString("Chrome_WidgetWin_1")
	title, _ := windows.UTF16PtrFromString(appID)
	h, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)))
	if h == 0 {
		return false
	}
	if min, _, _ := user32.NewProc("IsIconic").Call(h); min != 0 {
		user32.NewProc("ShowWindow").Call(h, 9) // restore
	}
	user32.NewProc("SetForegroundWindow").Call(h)
	return true
}

// openWindow shows the UI as an Edge app window. When it is closed, nothing of
// it stays in memory on our side.
func openWindow(url string) error {
	if focusWindow() {
		return nil
	}
	for _, e := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
		p := filepath.Join(os.Getenv(e), `Microsoft\Edge\Application\msedge.exe`)
		if _, err := os.Stat(p); err == nil {
			return exec.Command(p, "--app="+url, "--window-size=440,720").Start()
		}
	}
	c := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return c.Start()
}

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func autostartOn() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(appID)
	return err == nil
}

func setAutostart(on bool) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		return k.DeleteValue(appID)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue(appID, `"`+exe+`"`)
}
