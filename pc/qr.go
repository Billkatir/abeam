package main

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"rsc.io/qr"
)

// Pairing by QR code works on any network. The picture carries this PC's
// fingerprint and a key that works once and for a few minutes. Whoever can see
// this screen may pair; nobody else can, so it needs no 6-digit check.

const pairFor = 5 * time.Minute

// qrText needs the lock.
func (h *Hub) qrText() string {
	if h.qrKey == "" || !time.Now().Before(h.pairUntil) {
		return ""
	}
	host, _ := os.Hostname()
	v := url.Values{"f": {h.store.fingerprint()}, "k": {h.qrKey}, "n": {host}, "p": {strconv.Itoa(tcpPort)}}
	if a := lanAddrs(); len(a) > 0 {
		v.Set("h", strings.Join(a, ","))
	}
	if h.awayURL != "" {
		v.Set("u", h.awayURL)
	}
	return "abeam://pair?" + v.Encode()
}

func lanAddrs() (out []string) {
	as, _ := net.InterfaceAddrs()
	for _, a := range as {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() && len(out) < 4 {
			out = append(out, n.IP.String())
		}
	}
	return
}

func (h *Hub) serveQR(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	t := h.qrText()
	h.mu.Unlock()
	if t == "" {
		http.NotFound(w, r)
		return
	}
	c, err := qr.Encode(t, qr.M)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	c.Scale = 6
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(c.PNG())
}

func (h *Hub) pairQR(c net.Conn, m Msg, remote bool) {
	ok := false
	h.change(func() {
		if h.qrKey != "" && time.Now().Before(h.pairUntil) && m.ID != "" && len(m.ID) <= 64 &&
			subtle.ConstantTimeCompare([]byte(h.qrKey), []byte(m.Key)) == 1 {
			ok, h.qrKey = true, "" // works once
		}
	})
	if !ok {
		writeMsg(c, Msg{T: "denied", Text: "That code is no longer valid. Click Pair on the PC and scan again."})
		return
	}
	if remote {
		// It only got here through the tunnel, so it needs the tunnel.
		if err := h.store.setAway(true); err != nil {
			h.event("Could not save the settings: %v", err)
		}
	}
	h.finishPair(c, m.ID, clip(m.Name, 60))
}
