package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestAwayConnection(t *testing.T) {
	h, dial := start(t)
	sec := pairUp(t, h, dial)
	x, err := h.awayHandler("/secret")
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(x)
	defer s.Close()
	if err := reach(context.Background(), s.URL+"/secret"); err != nil {
		t.Fatal(err)
	}
	if reach(context.Background(), s.URL+"/wrong") == nil {
		t.Fatal("wrong path must fail")
	}
	away := func() net.Conn {
		ws, _, err := websocket.Dial(context.Background(), strings.Replace(s.URL, "http", "ws", 1)+"/secret", nil)
		if err != nil {
			t.Fatal(err)
		}
		c := tls.Client(websocket.NetConn(context.Background(), ws, websocket.MessageBinary), &tls.Config{InsecureSkipVerify: true})
		c.SetDeadline(time.Now().Add(10 * time.Second))
		t.Cleanup(func() { c.Close() })
		return c
	}
	h.change(func() { h.pairUntil = time.Now().Add(time.Minute) })
	if r := ask(t, away(), Msg{T: "pair", ID: "evil", Name: "x"}); r.T != "denied" {
		t.Fatalf("pairing over the internet must be refused, got %+v", r)
	}
	if r := ask(t, away(), Msg{T: "hello", ID: "p1", Secret: "nope"}); r.T != "denied" {
		t.Fatalf("got %+v", r)
	}
	if r := ask(t, away(), Msg{T: "hello", ID: "p1", Secret: sec}); r.T != "ok" {
		t.Fatalf("got %+v", r)
	}
	wait(t, h, "remote session", func() bool { return h.cur != nil && h.cur.remote })
}

func TestNoteOnlyOpensWithTheSecret(t *testing.T) {
	b, _ := base64.StdEncoding.DecodeString(sealNote("s", note{"https://a/b", 5}))
	a := mailboxAEAD("s")
	p, err := a.Open(nil, b[:12], b[12:], nil)
	var n note
	if err != nil || json.Unmarshal(p, &n) != nil || n.URL != "https://a/b" || n.Time != 5 {
		t.Fatal(n, err)
	}
	if _, err := mailboxAEAD("other").Open(nil, b[:12], b[12:], nil); err == nil {
		t.Fatal("opened with the wrong secret")
	}
}
