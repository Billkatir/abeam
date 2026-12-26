package main

import (
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPhotos(t *testing.T) {
	h, dial := start(t)
	sec := pairUp(t, h, dial)
	ctl := dial()
	ask(t, ctl, Msg{T: "hello", ID: "p1", Secret: sec})
	var opened atomic.Int32
	reply := func(c net.Conn, m Msg, body string) {
		m.Size = int64(len(body))
		writeMsg(c, m)
		io.WriteString(c, body)
	}
	go func() { // a small fake phone
		for {
			m, err := readMsg(ctl)
			if err != nil {
				return
			}
			if m.T != "getmedia" {
				continue
			}
			n := opened.Add(1)
			c := dial()
			writeMsg(c, Msg{T: "media", ID: "p1", Secret: sec})
			go func() {
				for {
					r, err := readMsg(c)
					if err != nil {
						return
					}
					if n == 1 && r.T == "thumb" { // this connection dies
						c.Close()
						return
					}
					switch {
					case r.Key == "404":
						writeMsg(c, Msg{T: "info", Text: "That photo is gone."})
					case r.T == "part":
						film := "0123456789"
						from := min(int(r.Off), len(film))
						reply(c, Msg{T: "ok", Off: int64(len(film)), Data: "video/mp4"}, film[from:min(from+int(r.Size), len(film))])
					case r.T == "list":
						reply(c, Msg{T: "ok"}, `[{"id":"7"}]`)
					case r.T == "full":
						reply(c, Msg{T: "ok", Name: "a.jpg"}, "original")
					case r.Key == "8":
						reply(c, Msg{T: "ok", Data: "image/svg+xml"}, "<svg/>")
					default:
						reply(c, Msg{T: "ok", Data: "image/jpeg"}, "jpeg"+r.Key)
					}
				}
			}()
		}
	}()
	u, err := h.startUI()
	if err != nil {
		t.Fatal(err)
	}
	get := func(p string) (int, string, string) {
		r, err := http.Get(u + p)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, r.Header.Get("Content-Type"), string(b)
	}
	if c, _, b := get("photos"); c != 200 || b != `[{"id":"7"}]` {
		t.Fatal(c, b)
	}
	if c, ct, b := get("thumb?id=7&v=1"); c != 200 || ct != "image/jpeg" || b != "jpeg7" {
		t.Fatal("must retry after a dead connection: ", c, ct, b)
	}
	if _, ct, _ := get("view?id=8"); ct != "application/octet-stream" {
		t.Fatal("svg must not be served as a picture: ", ct)
	}
	if c, _, b := get("view?id=404"); c != 409 || !strings.Contains(b, "gone") {
		t.Fatal(c, b)
	}
	for _, x := range []struct {
		ask, want, head string
		code            int
	}{{"bytes=0-", "0123456789", "bytes 0-9/10", 206}, {"bytes=4-6", "456", "bytes 4-6/10", 206}, {"bytes=8-", "89", "bytes 8-9/10", 206}, {"bytes=10-", "", "bytes */10", 416}} {
		q, _ := http.NewRequest("GET", u+"video?id=v5", nil)
		q.Header.Set("Range", x.ask)
		r, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != x.code || string(b) != x.want || r.Header.Get("Content-Range") != x.head {
			t.Fatalf("%s: %d %q %q", x.ask, r.StatusCode, b, r.Header.Get("Content-Range"))
		}
	}
	if c, _, _ := get("view?id=../x"); c != 404 {
		t.Fatal(c)
	}
	if r, err := http.Post(u+"save?id=7", "", nil); err != nil || r.StatusCode != 200 {
		t.Fatal(r, err)
	}
	es, _ := os.ReadDir(h.downloads)
	if len(es) != 1 || es[0].Name() != "a.jpg" {
		t.Fatal(es)
	}
	if n := opened.Load(); n > mediaConns {
		t.Fatalf("opened %d connections for one-at-a-time use", n)
	}
}
