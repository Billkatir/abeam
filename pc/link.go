package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	tcpPort   = 47800
	udpPort   = 47801
	maxFrame  = 1 << 20
	pingEvery = 30 * time.Second
	deadAfter = 75 * time.Second
	pingAway  = 50 * time.Second // kinder to mobile data
)

// Msg is every message on the wire: a 4-byte big-endian length, then JSON.
type Msg struct {
	T      string `json:"t"`
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	Secret string `json:"secret,omitempty"`
	N      string `json:"n,omitempty"`
	Key    string `json:"key,omitempty"`
	Pkg    string `json:"pkg,omitempty"`
	App    string `json:"app,omitempty"`
	Title  string `json:"title,omitempty"`
	Text   string `json:"text,omitempty"`
	Reply  bool   `json:"reply,omitempty"`
	Quiet  bool   `json:"quiet,omitempty"`
	Time   int64  `json:"time,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Off    int64  `json:"off,omitempty"`
	Bat    int    `json:"bat,omitempty"`
	On     bool   `json:"on,omitempty"`
	Data   string `json:"data,omitempty"`
}

func readMsg(r io.Reader) (m Msg, err error) {
	var h [4]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	n := binary.BigEndian.Uint32(h[:])
	if n > maxFrame {
		return m, errors.New("frame too large")
	}
	b := make([]byte, n)
	if _, err = io.ReadFull(r, b); err != nil {
		return
	}
	return m, json.Unmarshal(b, &m)
}

func writeMsg(w io.Writer, m Msg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(b) > maxFrame {
		return errors.New("message too large")
	}
	out := make([]byte, 4+len(b))
	binary.BigEndian.PutUint32(out, uint32(len(b)))
	copy(out[4:], b)
	_, err = w.Write(out)
	return err
}

type session struct {
	c      net.Conn
	remote bool
	mu     sync.Mutex
}

func (s *session) send(m Msg) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err := writeMsg(s.c, m)
	if err != nil {
		s.c.Close()
	}
	return err
}

type pairing struct {
	Name, Code string
	answer     chan bool
}

type outFile struct{ path, name string }

// Hub owns all live state.
type Hub struct {
	store     *Store
	downloads string

	mu        sync.Mutex
	cur       *session
	notifs    map[string]Msg
	battery   int
	charging  bool
	pairUntil time.Time
	pair      *pairing
	qrKey     string
	files     map[string]outFile
	lastEvent string
	eventAt   time.Time
	lastClip  string // last text shared either way, so it never bounces back
	subs      map[chan struct{}]bool

	awayPoke  chan struct{}
	awayURL   string
	awayState string

	mediaJobs    chan mediaJob
	mediaLive    int
	mediaPending int
	mediaAsked   time.Time
	photosVer    int // goes up when the phone's photos change

	onNotif func(Msg)
	onGone  func(key string)
	onInfo  func(title, body string)
}

func newHub(s *Store, downloads string) *Hub {
	return &Hub{store: s, downloads: downloads, notifs: map[string]Msg{}, files: map[string]outFile{}, mediaJobs: make(chan mediaJob), awayPoke: make(chan struct{}, 1),
		subs: map[chan struct{}]bool{}, onNotif: func(Msg) {}, onGone: func(string) {}, onInfo: func(string, string) {}}
}

// change edits state under the lock and tells the window to redraw.
func (h *Hub) change(f func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f()
	for c := range h.subs {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

func (h *Hub) event(format string, a ...any) {
	s := fmt.Sprintf(format, a...)
	log.Print(s)
	h.change(func() { h.lastEvent, h.eventAt = s, time.Now() })
}

func (h *Hub) send(m Msg) error {
	h.mu.Lock()
	s := h.cur
	h.mu.Unlock()
	if s == nil {
		return errors.New("phone is not connected")
	}
	return s.send(m)
}

func (h *Hub) listen() (net.Listener, error) {
	cfg, err := h.store.tlsConfig()
	if err != nil {
		return nil, err
	}
	return tls.Listen("tcp4", fmt.Sprintf(":%d", tcpPort), cfg)
}

func (h *Hub) serve(l net.Listener) {
	slots := make(chan struct{}, 32) // strangers on the network can't pile up connections
	for {
		c, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(200 * time.Millisecond)
			continue
		}
		slots <- struct{}{}
		go func() {
			defer func() { <-slots }()
			defer c.Close()
			h.handle(c, false)
		}()
	}
}

// discover answers phones asking which address this PC has now.
func (h *Hub) discover() {
	c, err := net.ListenPacket("udp4", fmt.Sprintf(":%d", udpPort))
	if err != nil {
		log.Print("discovery off: ", err)
		return
	}
	host, _ := os.Hostname()
	reply, _ := json.Marshal(map[string]any{"name": host, "id": h.store.fingerprint(), "port": tcpPort})
	buf := make([]byte, 64)
	for {
		n, from, err := c.ReadFrom(buf)
		if err != nil {
			time.Sleep(200 * time.Millisecond) // Windows reports ICMP errors here
			continue
		}
		if string(buf[:n]) == "ABEAM?" {
			c.WriteTo(reply, from)
		}
	}
}

func (h *Hub) authed(m Msg) bool {
	p := h.store.phone()
	return p != nil && p.ID == m.ID && subtle.ConstantTimeCompare([]byte(p.Secret), []byte(m.Secret)) == 1
}

func (h *Hub) handle(c net.Conn, remote bool) {
	c.SetDeadline(time.Now().Add(15 * time.Second))
	m, err := readMsg(c)
	if err != nil {
		return
	}
	if m.T == "pair" && !remote { // pairing needs both devices in the same place
		h.doPair(c, m)
		return
	}
	if m.T == "pairqr" {
		h.pairQR(c, m, remote)
		return
	}
	if !h.authed(m) {
		writeMsg(c, Msg{T: "denied"})
		return
	}
	switch m.T {
	case "hello":
		h.control(c, remote)
	case "file":
		h.receive(c, m)
	case "media":
		c.SetDeadline(time.Time{})
		h.mediaWorker(c)
	case "get":
		h.deliver(c, m.Key)
	}
}

// pairCode is what both screens show. It depends on the certificate each side
// actually saw, so somebody in the middle makes the codes differ.
func pairCode(fp, phoneNonce, pcNonce string) string {
	s := sha256.Sum256([]byte("abeam-pair|" + fp + "|" + phoneNonce + "|" + pcNonce))
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(s[:4])%1000000)
}

func (h *Hub) doPair(c net.Conn, m Msg) {
	p := &pairing{Name: clip(m.Name, 60), answer: make(chan bool, 1)}
	ok := false
	h.change(func() {
		if h.pair == nil && time.Now().Before(h.pairUntil) && m.ID != "" && len(m.ID) <= 64 {
			h.pair, ok = p, true
		}
	})
	if !ok {
		writeMsg(c, Msg{T: "denied", Text: "Click Pair a phone on the PC first."})
		return
	}
	defer h.change(func() { h.pair = nil })

	// The PC commits to its nonce before it sees the phone's, so neither side
	// can search for a nonce that gives a chosen code.
	mine := randHex(32)
	sum := sha256.Sum256([]byte(mine))
	if writeMsg(c, Msg{T: "commit", N: hex.EncodeToString(sum[:])}) != nil {
		return
	}
	n, err := readMsg(c)
	if err != nil || n.T != "nonce" || len(n.N) != 64 {
		return
	}
	if writeMsg(c, Msg{T: "reveal", N: mine}) != nil {
		return
	}
	h.change(func() { p.Code = pairCode(h.store.fingerprint(), n.N, mine) })

	c.SetDeadline(time.Now().Add(90 * time.Second))
	phoneOK := make(chan bool, 1)
	go func() {
		r, err := readMsg(c)
		phoneOK <- err == nil && r.T == "confirm"
	}()
	for i := 0; i < 2; i++ {
		var yes bool
		select {
		case yes = <-phoneOK:
		case yes = <-p.answer:
		case <-time.After(90 * time.Second):
		}
		if !yes {
			writeMsg(c, Msg{T: "denied", Text: "Pairing was cancelled."})
			return
		}
	}
	h.finishPair(c, m.ID, p.Name)
}

func (h *Hub) finishPair(c net.Conn, id, name string) {
	phone := &Phone{ID: id, Name: name, Secret: randHex(32)}
	if err := h.store.setPhone(phone); err != nil {
		h.event("Could not save the pairing: %v", err)
		return
	}
	host, _ := os.Hostname()
	writeMsg(c, Msg{T: "paired", Secret: phone.Secret, Name: host, Time: time.Now().Unix()})
	h.change(func() {
		h.pairUntil, h.qrKey = time.Time{}, ""
		if h.cur != nil {
			h.cur.c.Close() // the phone this one replaces
		}
	})
	h.event("Paired with %s", phone.Name)
	h.pokeAway()
}

func (h *Hub) unpair() {
	if err := h.store.setPhone(nil); err != nil {
		h.event("Could not unpair: %v", err)
		return
	}
	h.send(Msg{T: "unpaired"}) // so the phone doesn't keep trying
	h.change(func() {
		if h.cur != nil {
			h.cur.c.Close()
		}
	})
	h.event("Phone unpaired")
	h.startPairing() // also keeps the tunnel, so the next code works at once
}

func (h *Hub) control(c net.Conn, remote bool) {
	s := &session{c: c, remote: remote}
	c.SetDeadline(time.Time{})
	if s.send(Msg{T: "ok"}) != nil {
		return
	}
	h.change(func() {
		if h.cur != nil {
			h.cur.c.Close() // the newest connection wins; the old one is stale
		}
		h.cur = s
		h.notifs = map[string]Msg{}
		h.mediaPending = 0
		h.photosVer++ // may have changed while away
	})
	if remote {
		h.event("Phone connected over the internet")
	} else {
		h.event("Phone connected")
	}
	h.tellAway()
	stop := make(chan struct{})
	go func() {
		every := pingEvery
		if remote {
			every = pingAway
		}
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				s.send(Msg{T: "ping"})
			case <-stop:
				return
			}
		}
	}()
	var err error
	for {
		c.SetReadDeadline(time.Now().Add(deadAfter))
		var m Msg
		if m, err = readMsg(c); err != nil {
			break
		}
		h.incoming(m)
	}
	close(stop)
	mine := false
	h.change(func() {
		if h.cur == s {
			h.cur, mine = nil, true
		}
	})
	if mine {
		h.event("Phone disconnected (%v)", err)
	}
}

func (h *Hub) incoming(m Msg) {
	switch m.T {
	case "notif":
		h.change(func() { h.notifs[m.Key] = m })
		if !m.Quiet {
			h.onNotif(m)
		}
	case "gone":
		h.change(func() { delete(h.notifs, m.Key) })
		h.onGone(m.Key)
	case "photos":
		h.change(func() { h.photosVer++ })
	case "unpaired":
		h.unpair()
	case "status":
		h.change(func() { h.battery, h.charging = m.Bat, m.On })
	case "icon":
		if p := h.iconPath(m.Pkg); p != "" {
			if b, err := base64.StdEncoding.DecodeString(m.Data); err == nil {
				os.MkdirAll(filepath.Dir(p), 0o700)
				os.WriteFile(p, b, 0o600)
			}
		}
	case "info":
		h.event("%s", clip(m.Text, 200))
		h.onInfo("Phone", clip(m.Text, 200))
	case "getclip":
		s, err := getClipboard(true)
		if err != nil {
			h.send(Msg{T: "info", Text: "PC: " + err.Error()})
			return
		}
		h.send(Msg{T: "clip", Text: s})
	case "clip":
		h.mu.Lock()
		h.lastClip = m.Text
		h.mu.Unlock()
		if err := setClipboard(m.Text); err != nil {
			h.event("Could not set the clipboard: %v", err)
			return
		}
		h.event("Copied from phone. Paste it anywhere.")
		h.onInfo("Copied from phone", clip(m.Text, 120))
	}
}

var pkgName = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)*$`)

func (h *Hub) iconPath(pkg string) string {
	if len(pkg) > 150 || !pkgName.MatchString(pkg) {
		return ""
	}
	return filepath.Join(h.store.dir, "icons", "app_"+pkg+".png")
}

var badChars = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)
var reserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com\d|lpt\d)(\.|$)`)

func safeName(n string) string {
	n = strings.Trim(badChars.ReplaceAllString(n, "_"), ". ")
	if r := []rune(n); len(r) > 120 {
		n = string(r[len(r)-120:]) // keep the end, it has the extension
	}
	if n == "" || reserved.MatchString(n) {
		n = "file_" + n
	}
	return n
}

// createUnique never overwrites a file that is already there.
func createUnique(dir, name string) (*os.File, error) {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 0; i < 1000; i++ {
		n := name
		if i > 0 {
			n = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		f, err := os.OpenFile(filepath.Join(dir, n), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if !os.IsExist(err) {
			return f, err
		}
	}
	return nil, errors.New("too many files with that name")
}

// idleConn gives a long transfer a fresh deadline on every read and write.
type idleConn struct{ net.Conn }

func (c idleConn) Read(b []byte) (int, error) {
	c.SetDeadline(time.Now().Add(30 * time.Second))
	return c.Conn.Read(b)
}
func (c idleConn) Write(b []byte) (int, error) {
	c.SetDeadline(time.Now().Add(30 * time.Second))
	return c.Conn.Write(b)
}

func (h *Hub) receive(c net.Conn, m Msg) {
	if m.Size < 0 {
		return
	}
	if err := os.MkdirAll(h.downloads, 0o755); err != nil {
		h.event("Could not create %s: %v", h.downloads, err)
		return
	}
	f, err := createUnique(h.downloads, safeName(m.Name))
	if err != nil {
		h.event("Could not save %s: %v", m.Name, err)
		return
	}
	conn := idleConn{c}
	_, err = io.CopyN(f, conn, m.Size)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(f.Name())
		h.event("Receiving %s failed: %v", m.Name, err)
		return
	}
	writeMsg(conn, Msg{T: "ok"})
	h.event("Received %s", filepath.Base(f.Name()))
	h.onInfo("File from phone", filepath.Base(f.Name()))
}

// offer tells the phone a file is waiting. The phone fetches it on its own
// connection, so a big file never holds up notifications.
func (h *Hub) offer(path, name string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	id := randHex(16)
	h.change(func() { h.files[id] = outFile{path, name} })
	err = h.send(Msg{T: "offer", Key: id, Name: name, Size: st.Size()})
	if err != nil {
		h.change(func() { delete(h.files, id) })
	}
	return err
}

func (h *Hub) deliver(c net.Conn, id string) {
	h.mu.Lock()
	o, ok := h.files[id]
	delete(h.files, id)
	h.mu.Unlock()
	if !ok {
		return
	}
	defer os.Remove(o.path) // always our own temporary copy
	f, err := os.Open(o.path)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return
	}
	conn := idleConn{c}
	if err = writeMsg(conn, Msg{T: "file", Name: o.name, Size: st.Size()}); err == nil {
		if _, err = io.Copy(conn, f); err == nil {
			var r Msg
			if r, err = readMsg(conn); err == nil && r.T != "ok" {
				err = errors.New("phone could not save it")
			}
		}
	}
	if err != nil {
		h.event("Sending %s failed: %v", o.name, err)
		return
	}
	h.event("Sent %s", o.name)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
