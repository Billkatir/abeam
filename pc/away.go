package main

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unsafe"

	"github.com/coder/websocket"
	"golang.org/x/sys/windows"
)

// Away from home the phone reaches this PC through a Cloudflare quick tunnel
// that this PC opens itself. The usual pinned TLS runs inside it, so
// Cloudflare only carries scrambled bytes. Pairing there needs the QR code.
//
// The tunnel's address changes. The phone learns it over the normal link, or
// from an encrypted note on ntfy.sh that only the paired phone can read.

const (
	mailboxURL  = "https://ntfy.sh/"
	mailboxPost = 8 * time.Hour // notes are kept for 12
)

func mailboxTopic(secret string) string {
	s := sha256.Sum256([]byte("abeam-mailbox|" + secret))
	return hex.EncodeToString(s[:16])
}

func mailboxAEAD(secret string) cipher.AEAD {
	k := sha256.Sum256([]byte("abeam-away-key|" + secret))
	b, _ := aes.NewCipher(k[:])
	a, _ := cipher.NewGCM(b)
	return a
}

type note struct {
	URL  string `json:"u"`
	Time int64  `json:"t"`
}

func sealNote(secret string, n note) string {
	a := mailboxAEAD(secret)
	b, _ := json.Marshal(n)
	nonce := make([]byte, a.NonceSize())
	rand.Read(nonce)
	return base64.StdEncoding.EncodeToString(a.Seal(nonce, nonce, b, nil))
}

func (h *Hub) pokeAway() {
	select {
	case h.awayPoke <- struct{}{}:
	default:
	}
}

func (h *Hub) setAwayState(url, state string) {
	h.change(func() { h.awayURL, h.awayState = url, state })
	h.tellAway()
}

func (h *Hub) tellAway() {
	h.mu.Lock()
	u := h.awayURL
	h.mu.Unlock()
	if on := h.store.away(); !on {
		h.send(Msg{T: "away", Time: time.Now().Unix()})
	} else if u != "" {
		h.send(Msg{T: "away", Data: u, Time: time.Now().Unix()})
	}
}

// wantTunnel: while the switch is on and a phone is paired, or during pairing.
func (h *Hub) wantTunnel() bool {
	h.mu.Lock()
	pairing := time.Now().Before(h.pairUntil)
	h.mu.Unlock()
	return pairing || h.store.away() && h.store.phone() != nil
}

func (h *Hub) runAway() {
	wait := 15 * time.Second
	for {
		if !h.wantTunnel() {
			h.setAwayState("", "")
			<-h.awayPoke
			continue
		}
		h.setAwayState("", "Starting…")
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan error, 1)
		renew := make(chan struct{}, 1)
		began := time.Now()
		go func() { done <- h.tunnel(ctx, renew) }()
		var err error
		for running := true; running; {
			select {
			case <-h.awayPoke:
				if h.wantTunnel() {
					// Keep the address: a phone that just paired is about to use it.
					select {
					case renew <- struct{}{}:
					default:
					}
					h.tellAway()
					continue
				}
				stop()
				<-done
				running = false
			case err = <-done:
				running = false
			}
		}
		stop()
		if err == nil {
			continue
		}
		log.Print("tunnel: ", err)
		h.setAwayState("", "Not reachable right now, trying again.")
		if time.Since(began) > 10*time.Minute {
			wait = 15 * time.Second
		}
		select {
		case <-time.After(wait):
		case <-h.awayPoke:
		}
		wait = min(wait*2, 10*time.Minute) // Cloudflare limits how often one may ask
	}
}

// awayHandler turns WebSocket connections into ordinary ones for the hub.
func (h *Hub) awayHandler(path string) (http.Handler, error) {
	cfg, err := h.store.tlsConfig()
	if err != nil {
		return nil, err
	}
	slots := make(chan struct{}, 16)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			w.WriteHeader(http.StatusNoContent) // our own health check
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		c := tls.Server(websocket.NetConn(ctx, ws, websocket.MessageBinary), cfg)
		defer c.Close()
		h.handle(c, true)
	}), nil
}

var tunnelAddr = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

func (h *Hub) tunnel(ctx context.Context, renew <-chan struct{}) error {
	path := "/" + randHex(16)
	handler, err := h.awayHandler(path)
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(l)
	defer srv.Close()

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cfg := filepath.Join(h.store.dir, "tunnel.yml")
	if err := os.WriteFile(cfg, []byte("no-autoupdate: true\n"), 0o600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, exe, tunnelArg, cfg, "http://"+l.Addr().String())
	for _, e := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(e), "TUNNEL_") { // meant for the user's own cloudflared
			cmd.Env = append(cmd.Env, e)
		}
	}
	errs, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	dieWithUs(cmd.Process.Pid)
	defer cmd.Wait()
	defer cmd.Process.Kill()

	found, up, gone := make(chan string, 1), make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(gone)
		s := bufio.NewScanner(errs)
		s.Buffer(nil, 1<<20)
		for s.Scan() {
			if u := tunnelAddr.FindString(s.Text()); u != "" {
				select {
				case found <- u:
				default:
				}
			}
			if strings.Contains(s.Text(), "Registered tunnel connection") {
				select {
				case up <- struct{}{}:
				default:
				}
			}
			if strings.Contains(s.Text(), "ERR") {
				log.Print("cloudflared: ", clip(s.Text(), 300))
			}
		}
	}()
	var url string
	limit := time.After(45 * time.Second)
	for ready := false; url == "" || !ready; {
		select {
		case url = <-found:
		case <-up:
			ready = true
		case <-gone:
			return errors.New("the tunnel program stopped")
		case <-ctx.Done():
			return ctx.Err()
		case <-limit:
			return errors.New("no tunnel within 45 seconds")
		}
	}
	waitForName(ctx, strings.TrimPrefix(url, "https://"))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	url += path
	h.setAwayState(url, "Ready")
	post := func() {
		p := h.store.phone()
		if p == nil || !h.store.away() {
			return
		}
		if err := postNote(ctx, p.Secret, url); err != nil && ctx.Err() == nil {
			log.Print("mailbox: ", err)
		}
	}
	post()
	check := time.NewTicker(time.Minute)
	defer check.Stop()
	last, bad := time.Now(), 0
	for {
		select {
		case <-gone:
			return errors.New("the tunnel program stopped")
		case <-ctx.Done():
			return ctx.Err()
		case <-renew:
			post()
		case <-check.C:
			// After sleep or a long outage the address may be gone for good.
			if err := reach(ctx, url); err != nil {
				if bad++; bad >= 4 {
					return fmt.Errorf("address no longer works: %w", err)
				}
			} else {
				bad = 0
			}
			if time.Now().Round(0).Sub(last.Round(0)) > mailboxPost {
				last = time.Now()
				post()
			}
		}
	}
}

var web = &http.Client{Timeout: 20 * time.Second}

func reach(ctx context.Context, url string) error {
	q, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	r, err := web.Do(q)
	if err != nil {
		return err
	}
	r.Body.Close()
	if r.StatusCode != http.StatusNoContent {
		return errors.New(r.Status)
	}
	return nil
}

// waitForName returns once the new address is in the DNS. A phone that asks too
// early remembers "no such name" for a minute. It asks the zone's own servers,
// so that asking early here doesn't make a shared resolver remember that either.
func waitForName(ctx context.Context, host string) {
	ctx, stop := context.WithTimeout(ctx, 30*time.Second) // some networks block this; then go on
	defer stop()
	_, zone, _ := strings.Cut(host, ".")
	ns, err := net.DefaultResolver.LookupNS(ctx, zone)
	if err != nil || len(ns) == 0 {
		log.Print("tunnel name check skipped: ", err)
		return
	}
	n := 0
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		n++
		var d net.Dialer
		return d.DialContext(ctx, network, net.JoinHostPort(strings.TrimSuffix(ns[n%len(ns)].Host, "."), "53"))
	}}
	began := time.Now()
	for {
		if a, err := r.LookupIP(ctx, "ip4", host+"."); err == nil && len(a) > 0 {
			log.Printf("tunnel name ready after %.1f s", time.Since(began).Seconds())
			return
		}
		select {
		case <-ctx.Done():
			log.Print("tunnel name not confirmed, going on")
			return
		case <-time.After(time.Second):
		}
	}
}

func postNote(ctx context.Context, secret, url string) error {
	body := sealNote(secret, note{url, time.Now().Unix()})
	q, err := http.NewRequestWithContext(ctx, "POST", mailboxURL+mailboxTopic(secret), strings.NewReader(body))
	if err != nil {
		return err
	}
	q.Header.Set("Firebase", "no")
	r, err := web.Do(q)
	if err != nil {
		return err
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return errors.New(r.Status)
	}
	return nil
}

var ourJob windows.Handle

// dieWithUs makes Windows end the child when this program ends, however it ends.
func dieWithUs(pid int) {
	if ourJob == 0 {
		j, err := windows.CreateJobObject(nil, nil)
		if err != nil {
			return
		}
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		windows.SetInformationJobObject(j, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
		ourJob = j
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(p)
	if err := windows.AssignProcessToJobObject(ourJob, p); err != nil {
		log.Print("tunnel job: ", err)
	}
}
