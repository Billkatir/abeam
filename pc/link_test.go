package main

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func start(t *testing.T) (*Hub, func() net.Conn) {
	t.Helper()
	s, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := newHub(s, t.TempDir())
	cfg, err := s.tlsConfig()
	if err != nil {
		t.Fatal(err)
	}
	l, err := tls.Listen("tcp4", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go h.serve(l)
	return h, func() net.Conn {
		c, err := tls.Dial("tcp4", l.Addr().String(), &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(10 * time.Second))
		t.Cleanup(func() { c.Close() })
		return c
	}
}

func ask(t *testing.T, c net.Conn, m Msg) Msg {
	t.Helper()
	if err := writeMsg(c, m); err != nil {
		t.Fatal(err)
	}
	return next(t, c)
}

func next(t *testing.T, c net.Conn) Msg {
	t.Helper()
	for {
		r, err := readMsg(c)
		if err != nil {
			t.Fatal(err)
		}
		if r.T != "away" { // sent on its own after every connect
			return r
		}
	}
}

func wait(t *testing.T, h *Hub, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 300; i++ {
		h.mu.Lock()
		ok := f()
		h.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out: " + what)
}

func pairUp(t *testing.T, h *Hub, dial func() net.Conn) string {
	t.Helper()
	h.change(func() { h.pairUntil = time.Now().Add(time.Minute) })
	c := dial()
	com := ask(t, c, Msg{T: "pair", ID: "p1", Name: "Test"})
	n := randHex(32)
	rev := ask(t, c, Msg{T: "nonce", N: n})
	if s := sha256.Sum256([]byte(rev.N)); hex.EncodeToString(s[:]) != com.N {
		t.Fatal("commitment does not match")
	}
	want := pairCode(h.store.fingerprint(), n, rev.N)
	wait(t, h, "same code", func() bool { return h.pair != nil && h.pair.Code == want })
	h.pair.answer <- true
	r := ask(t, c, Msg{T: "confirm"})
	if r.T != "paired" || r.Secret == "" {
		t.Fatalf("got %+v", r)
	}
	return r.Secret
}

func TestPairNeedsPairingMode(t *testing.T) {
	_, dial := start(t)
	if r := ask(t, dial(), Msg{T: "pair", ID: "x", Name: "x"}); r.T != "denied" {
		t.Fatalf("got %+v", r)
	}
}

func TestPairNeedsPCApproval(t *testing.T) {
	h, dial := start(t)
	h.change(func() { h.pairUntil = time.Now().Add(time.Minute) })
	c := dial()
	ask(t, c, Msg{T: "pair", ID: "p1", Name: "Test"})
	ask(t, c, Msg{T: "nonce", N: randHex(32)})
	wait(t, h, "code", func() bool { return h.pair != nil && h.pair.Code != "" })
	h.pair.answer <- false
	if r := ask(t, c, Msg{T: "confirm"}); r.T != "denied" || h.store.phone() != nil {
		t.Fatalf("got %+v", r)
	}
}

func TestWrongSecretDenied(t *testing.T) {
	h, dial := start(t)
	pairUp(t, h, dial)
	for _, typ := range []string{"hello", "file", "get"} {
		if r := ask(t, dial(), Msg{T: typ, ID: "p1", Secret: "nope"}); r.T != "denied" {
			t.Fatalf("%s: got %+v", typ, r)
		}
	}
}

func TestNotificationsAndReconnect(t *testing.T) {
	h, dial := start(t)
	sec := pairUp(t, h, dial)
	a := dial()
	if r := ask(t, a, Msg{T: "hello", ID: "p1", Secret: sec}); r.T != "ok" {
		t.Fatalf("got %+v", r)
	}
	writeMsg(a, Msg{T: "notif", Key: "k", Title: "hi", Quiet: true})
	wait(t, h, "notif", func() bool { return h.notifs["k"].Title == "hi" })
	h.send(Msg{T: "reply", Key: "k", Text: "yo"})
	if r := next(t, a); r.T != "reply" || r.Text != "yo" {
		t.Fatalf("got %+v", r)
	}
	// A second connection replaces a stale one, and must stay the live one.
	b := dial()
	ask(t, b, Msg{T: "hello", ID: "p1", Secret: sec})
	if _, err := readMsg(a); err == nil {
		t.Fatal("stale connection should be closed")
	}
	writeMsg(b, Msg{T: "status", Bat: 55})
	wait(t, h, "status", func() bool { return h.battery == 55 && h.cur != nil && len(h.notifs) == 0 })
}

func TestFilesBothWays(t *testing.T) {
	h, dial := start(t)
	sec := pairUp(t, h, dial)
	for _, want := range []string{"a.txt", "a (1).txt"} {
		c := dial()
		writeMsg(c, Msg{T: "file", ID: "p1", Secret: sec, Name: "../..\\a.txt", Size: 5})
		io.WriteString(c, "hello")
		if r := next(t, c); r.T != "ok" {
			t.Fatalf("got %+v", r)
		}
		_ = want
	}
	es, _ := os.ReadDir(h.downloads)
	if len(es) != 2 {
		t.Fatalf("want 2 files, got %v", es)
	}
	ctl := dial()
	ask(t, ctl, Msg{T: "hello", ID: "p1", Secret: sec})
	tmp := filepath.Join(t.TempDir(), "x")
	os.WriteFile(tmp, []byte("world"), 0o600)
	if err := h.offer(tmp, "x.txt"); err != nil {
		t.Fatal(err)
	}
	o := next(t, ctl)
	g := dial()
	r := ask(t, g, Msg{T: "get", ID: "p1", Secret: sec, Key: o.Key})
	b := make([]byte, r.Size)
	io.ReadFull(g, b)
	writeMsg(g, Msg{T: "ok"})
	if string(b) != "world" || r.Name != "x.txt" {
		t.Fatalf("got %q %+v", b, r)
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{"": "file_", "..": "file_", "CON.txt": "file_CON.txt", "a:b.txt": "a_b.txt", "ok.jpg": "ok.jpg"} {
		if got := safeName(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestGetClipboardAsksPhone(t *testing.T) {
	h, dial := start(t)
	sec := pairUp(t, h, dial)
	c := dial()
	ask(t, c, Msg{T: "hello", ID: "p1", Secret: sec})
	if err := h.send(Msg{T: "getclip"}); err != nil {
		t.Fatal(err)
	}
	if r := next(t, c); r.T != "getclip" {
		t.Fatalf("got %+v", r)
	}
}
