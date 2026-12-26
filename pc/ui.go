package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"time"
)

const uiPort = 47802

//go:embed ui.html
var page []byte

type uiState struct {
	Connected bool   `json:"connected"`
	Phone     string `json:"phone"`
	Battery   int    `json:"battery"`
	Charging  bool   `json:"charging"`
	Pairing   bool   `json:"pairing"`
	QR        string `json:"qr"` // changes when the picture does
	Anywhere  bool   `json:"anywhere"`
	PairName  string `json:"pairName"`
	PairCode  string `json:"pairCode"`
	Event     string `json:"event"`
	EventAt   int64  `json:"eventAt"`
	Remote    bool   `json:"remote"`
	Away      bool   `json:"away"`
	AwayState string `json:"awayState"`
	PhotosVer int    `json:"photosVer"`
	Notifs    []Msg  `json:"notifs"`
}

func (h *Hub) state() uiState {
	p, away := h.store.phone(), h.store.away()
	h.mu.Lock()
	defer h.mu.Unlock()
	s := uiState{Connected: h.cur != nil, Battery: h.battery, Charging: h.charging,
		Pairing: time.Now().Before(h.pairUntil), Event: h.lastEvent, EventAt: h.eventAt.UnixMilli(), PhotosVer: h.photosVer, Remote: h.cur != nil && h.cur.remote, Away: away, AwayState: h.awayState, Notifs: []Msg{}}
	if t := h.qrText(); t != "" {
		sum := sha256.Sum256([]byte(t))
		s.QR, s.Anywhere = hex.EncodeToString(sum[:6]), h.awayURL != ""
	}
	if p != nil {
		s.Phone = p.Name
	}
	if h.pair != nil && h.pair.Code != "" {
		s.PairName, s.PairCode = h.pair.Name, h.pair.Code
	}
	for _, n := range h.notifs {
		s.Notifs = append(s.Notifs, n)
	}
	sort.Slice(s.Notifs, func(i, j int) bool { return s.Notifs[i].Time > s.Notifs[j].Time })
	return s
}

func (h *Hub) startPairing() {
	h.change(func() { h.pairUntil, h.qrKey = time.Now().Add(pairFor), randHex(16) })
	h.pokeAway() // the code should work from other networks too
	time.AfterFunc(pairFor+time.Second, func() {
		h.change(func() {})
		h.pokeAway()
	})
}

// syncClipboard sends text to the phone when it is copied here. Checking a
// counter twice a second costs nothing and needs no hidden window.
func (h *Hub) syncClipboard() {
	seq := clipSeq()
	for range time.Tick(500 * time.Millisecond) {
		n := clipSeq()
		if n == seq {
			continue
		}
		seq = n
		if !h.store.clipSync() {
			continue
		}
		s, err := getClipboard(true)
		if err != nil || s == "" || len(s) > maxFrame/8 {
			continue // not text, private, or too big
		}
		h.mu.Lock()
		same := s == h.lastClip
		h.lastClip = s
		h.mu.Unlock()
		if !same {
			h.send(Msg{T: "clip", Text: s, Quiet: true})
		}
	}
}

// startUI serves the window on loopback. The random path and the Host check
// keep web pages and other users of this PC out.
func (h *Hub) startUI() (string, error) {
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", uiPort))
	if err != nil {
		// Taken by another program: any free port still works.
		if l, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
			return "", err
		}
	}
	token, err := h.store.uiToken()
	if err != nil {
		return "", err
	}
	host := l.Addr().String()
	root := "/" + token + "/"
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+root+"{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'")
		w.Write(page)
	})
	mux.HandleFunc("GET "+root+"events", h.events)
	h.photoRoutes(mux, root)
	mux.HandleFunc("GET "+root+"qr.png", h.serveQR)
	logo := appIcon()
	mux.HandleFunc("GET "+root+"logo.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(logo)
	})
	mux.HandleFunc("GET "+root+"icon", func(w http.ResponseWriter, r *http.Request) {
		if p := h.iconPath(r.FormValue("pkg")); p != "" {
			w.Header().Set("Content-Type", "image/png")
			http.ServeFile(w, r, p)
			return
		}
		http.NotFound(w, r)
	})
	post := func(name string, f func(r *http.Request) error) {
		mux.HandleFunc("POST "+root+name, func(w http.ResponseWriter, r *http.Request) {
			if err := f(r); err != nil {
				http.Error(w, err.Error(), http.StatusConflict)
			}
		})
	}
	post("pair", func(*http.Request) error { h.startPairing(); return nil })
	post("answer", func(r *http.Request) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.pair != nil && h.pair.Code == r.URL.Query().Get("code") {
			select {
			case h.pair.answer <- r.URL.Query().Get("ok") == "1":
			default:
			}
		}
		return nil
	})
	post("unpair", func(*http.Request) error { h.unpair(); return nil })
	post("away", func(r *http.Request) error {
		if err := h.store.setAway(r.URL.Query().Get("on") == "1"); err != nil {
			return err
		}
		h.pokeAway()
		return nil
	})
	post("clip", func(*http.Request) error { return h.send(Msg{T: "getclip"}) })
	post("ring", func(r *http.Request) error { return h.send(Msg{T: "ring", On: r.URL.Query().Get("on") == "1"}) })
	post("msg", func(r *http.Request) error {
		var m Msg
		if err := json.NewDecoder(io.LimitReader(r.Body, maxFrame)).Decode(&m); err != nil {
			return err
		}
		if m.T != "reply" && m.T != "dismiss" {
			return fmt.Errorf("unknown action")
		}
		return h.send(m)
	})
	post("file", func(r *http.Request) error {
		f, err := os.CreateTemp("", "tether-*")
		if err != nil {
			return err
		}
		_, err = io.Copy(f, r.Body)
		if e := f.Close(); err == nil {
			err = e
		}
		if err == nil {
			err = h.offer(f.Name(), safeName(r.URL.Query().Get("name")))
		}
		if err != nil {
			os.Remove(f.Name())
		}
		return err
	})
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	}))
	return "http://" + host + root, nil
}

func (h *Hub) events(w http.ResponseWriter, r *http.Request) {
	c := make(chan struct{}, 1)
	h.change(func() { h.subs[c] = true })
	defer h.change(func() { delete(h.subs, c) })
	w.Header().Set("Content-Type", "text/event-stream")
	io.WriteString(w, "retry: 1000\n\n")
	for {
		b, _ := json.Marshal(h.state())
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		select {
		case <-c:
		case <-r.Context().Done():
			return
		}
	}
}
