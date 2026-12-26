// Abeam links one Android phone to this PC over the local network.
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fyne.io/systray"
)

func main() {
	if len(os.Args) == 4 && os.Args[1] == tunnelArg {
		tunnelChild(os.Args[2], os.Args[3])
		return
	}
	base, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	dir := filepath.Join(base, "abeam")
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		os.Rename(filepath.Join(base, "tether"), dir) // the old name; keeps the pairing
	}
	store, err := openStore(dir)
	if err != nil {
		log.Fatal(err)
	}
	urlFile := filepath.Join(dir, "ui.url")
	h := newHub(store, downloadsDir())
	l, err := h.listen()
	if err != nil {
		// Already running: bring up its window instead.
		if b, e := os.ReadFile(urlFile); e == nil {
			openWindow(string(b))
		}
		return
	}
	if f, err := os.OpenFile(filepath.Join(dir, "abeam.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
		log.SetOutput(f)
	}
	url, err := h.startUI()
	if err != nil {
		log.Fatal(err)
	}
	os.WriteFile(urlFile, []byte(url), 0o600)
	open := func() {
		if err := openWindow(url); err != nil {
			log.Print("window: ", err)
		}
	}
	initToasts(h, open)
	go h.serve(l)
	go h.discover()
	go h.syncClipboard()
	go h.runAway()

	started := strings.Contains(strings.Join(os.Args[1:], " "), "-Embedding") // Windows woke us for a toast
	systray.Run(func() { tray(h, open, store.phone() == nil && !started) }, func() { os.Remove(urlFile) })
}

func tray(h *Hub, open func(), first bool) {
	on, off := dotIcon(0x3d, 0xd6, 0x8c), dotIcon(0x8a, 0x8f, 0x98)
	systray.SetIcon(off)
	systray.SetTooltip("Abeam")
	systray.SetOnTapped(open)
	mOpen := systray.AddMenuItem("Open", "")
	mClip := systray.AddMenuItem("Get clipboard from phone", "")
	mRing := systray.AddMenuItem("Ring phone", "")
	systray.AddSeparator()
	mSync := systray.AddMenuItemCheckbox("Send what I copy to the phone", "", h.store.clipSync())
	mAuto := systray.AddMenuItemCheckbox("Start with Windows", "", autostartOn())
	mQuit := systray.AddMenuItem("Quit", "")

	c := make(chan struct{}, 1)
	h.change(func() { h.subs[c] = true })
	go func() {
		last := false
		for range c {
			if now := h.state().Connected; now != last {
				last = now
				if now {
					systray.SetIcon(on)
					systray.SetTooltip("Abeam: connected")
				} else {
					systray.SetIcon(off)
					systray.SetTooltip("Abeam: waiting for phone")
				}
			}
		}
	}()
	report := func(err error) {
		if err != nil {
			h.onInfo("Abeam", err.Error())
		}
	}
	go func() {
		for {
			select {
			case <-mOpen.ClickedCh:
				open()
			case <-mClip.ClickedCh:
				report(h.send(Msg{T: "getclip"}))
			case <-mRing.ClickedCh:
				report(h.send(Msg{T: "ring", On: true}))
			case <-mSync.ClickedCh:
				want := !mSync.Checked()
				if err := h.store.setClipSync(want); err != nil {
					report(err)
				} else if want {
					mSync.Check()
				} else {
					mSync.Uncheck()
				}
			case <-mAuto.ClickedCh:
				want := !mAuto.Checked()
				if err := setAutostart(want); err != nil {
					report(err)
				} else if want {
					mAuto.Check()
				} else {
					mAuto.Uncheck()
				}
			case <-mQuit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
	if first {
		h.startPairing()
		time.AfterFunc(300*time.Millisecond, open)
	}
}

// dotIcon draws a small phone in one colour as a 32-bit ICO.
func dotIcon(r, g, b byte) []byte {
	const n = 32
	var o bytes.Buffer
	w := func(v any) { binary.Write(&o, binary.LittleEndian, v) }
	size := uint32(40 + n*n*4 + n*4)
	w([]uint16{0, 1, 1})
	w([]byte{n, n, 0, 0})
	w([]uint16{1, 32})
	w([]uint32{size, 22})
	w([]uint32{40, n, n * 2})
	w([]uint16{1, 32})
	w([]uint32{0, 0, 0, 0, 0, 0})
	for y := n - 1; y >= 0; y-- {
		for x := 0; x < n; x++ {
			body := x >= 8 && x < 24 && y >= 2 && y < 30
			corner := (x == 8 || x == 23) && (y == 2 || y == 29)
			screen := x >= 11 && x < 21 && y >= 6 && y < 24
			if body && !corner && !screen {
				o.Write([]byte{b, g, r, 255})
			} else {
				o.Write([]byte{0, 0, 0, 0})
			}
		}
	}
	o.Write(make([]byte, n*4))
	return o.Bytes()
}

// appIcon draws the same logo as the phone app: a white phone on green.
func appIcon() []byte {
	const n, ss = 128, 4
	in := func(x, y, l, t, r, b, rad float64) bool {
		if x < l || x > r || y < t || y > b {
			return false
		}
		dx, dy := max(l+rad-x, x-(r-rad), 0), max(t+rad-y, y-(b-rad), 0)
		return dx*dx+dy*dy <= rad*rad
	}
	m := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			var bg, fg float64
			for i := 0; i < ss*ss; i++ {
				px, py := float64(x)+(float64(i%ss)+.5)/ss, float64(y)+(float64(i/ss)+.5)/ss
				if in(px, py, 2, 2, 126, 126, 28) {
					bg++
				}
				if in(px, py, 38, 20, 90, 108, 9) && !in(px, py, 46, 32, 82, 90, 1) {
					fg++
				}
			}
			mix := func(c float64) uint8 { return uint8(c + (255-c)*fg/(ss*ss)) }
			m.SetNRGBA(x, y, color.NRGBA{mix(0x0b), mix(0x7a), mix(0x4b), uint8(255 * bg / (ss * ss))})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, m)
	return b.Bytes()
}
