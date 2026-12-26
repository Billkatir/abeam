package main

import (
	"context"
	"crypto/tls"
	"net"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestPairByQR(t *testing.T) {
	h, dial := start(t)
	x, err := h.awayHandler("/s")
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(x)
	defer s.Close()
	away := func() net.Conn {
		ws, _, err := websocket.Dial(context.Background(), strings.Replace(s.URL, "http", "ws", 1)+"/s", nil)
		if err != nil {
			t.Fatal(err)
		}
		c := tls.Client(websocket.NetConn(context.Background(), ws, websocket.MessageBinary), &tls.Config{InsecureSkipVerify: true})
		c.SetDeadline(time.Now().Add(10 * time.Second))
		t.Cleanup(func() { c.Close() })
		return c
	}
	key := func() string {
		h.startPairing()
		h.mu.Lock()
		defer h.mu.Unlock()
		u, err := url.Parse(h.qrText())
		if err != nil || u.Query().Get("f") != h.store.fingerprint() {
			t.Fatal(u, err)
		}
		return u.Query().Get("k")
	}
	try := func(c net.Conn, k string) Msg { return ask(t, c, Msg{T: "pairqr", ID: "p1", Name: "Test", Key: k}) }

	if r := try(away(), ""); r.T != "denied" {
		t.Fatalf("no pairing in progress: got %+v", r)
	}
	k := key()
	for _, bad := range []string{"", "guess"} {
		if r := try(away(), bad); r.T != "denied" {
			t.Fatalf("wrong key: got %+v", r)
		}
	}
	h.change(func() { h.pairUntil = time.Now().Add(-time.Second) })
	if r := try(away(), k); r.T != "denied" {
		t.Fatalf("expired: got %+v", r)
	}
	k = key()
	r := try(away(), k)
	if r.T != "paired" || r.Secret == "" || !h.store.away() {
		t.Fatalf("got %+v", r)
	}
	if r := try(away(), k); r.T != "denied" {
		t.Fatalf("used twice: got %+v", r)
	}
	if r := ask(t, away(), Msg{T: "hello", ID: "p1", Secret: r.Secret}); r.T != "ok" {
		t.Fatalf("got %+v", r)
	}
	// On the same Wi-Fi the away switch is left as it was.
	h.store.setAway(false)
	if r := try(dial(), key()); r.T != "paired" || h.store.away() {
		t.Fatalf("got %+v", r)
	}
}
