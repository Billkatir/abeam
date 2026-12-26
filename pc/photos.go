package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// Photos travel on their own connections, opened by the phone when asked and
// closed after a quiet minute, so browsing never holds up notifications.
const (
	mediaConns = 3
	mediaIdle  = time.Minute
	maxThumb   = 4 << 20
	videoPart  = 2 << 20 // how much of a video is fetched at a time
)

// phoneError is a problem the phone reported; the connection is still fine.
type phoneError string

func (e phoneError) Error() string { return string(e) }

type mediaJob struct {
	ctx  context.Context
	run  func(net.Conn) error
	done chan error
}

// mediaWorker serves jobs over one connection from the phone.
func (h *Hub) mediaWorker(c net.Conn) {
	h.mu.Lock()
	h.mediaLive++
	if h.mediaPending > 0 {
		h.mediaPending--
	}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.mediaLive--
		h.mu.Unlock()
	}()
	idle := time.NewTimer(mediaIdle)
	defer idle.Stop()
	for {
		select {
		case j := <-h.mediaJobs:
			if j.ctx.Err() != nil { // scrolled past before we got to it
				j.done <- j.ctx.Err()
				continue
			}
			err := j.run(idleConn{c})
			j.done <- err
			var pe phoneError
			if err != nil && !errors.As(err, &pe) {
				return // the stream may be out of step
			}
			idle.Reset(mediaIdle)
		case <-idle.C:
			return
		}
	}
}

func (h *Hub) wantWorker() error {
	h.mu.Lock()
	if h.cur == nil {
		h.mu.Unlock()
		return errors.New("phone is not connected")
	}
	if h.mediaPending > 0 && time.Since(h.mediaAsked) > 8*time.Second {
		h.mediaPending = 0 // those never came
	}
	more := h.mediaLive+h.mediaPending < mediaConns
	if more {
		h.mediaPending++
		h.mediaAsked = time.Now()
	}
	h.mu.Unlock()
	if more {
		return h.send(Msg{T: "getmedia"})
	}
	return nil
}

// media asks the phone for something and hands the answer to use. It tries
// again on a fresh connection if an old one died, unless use already started.
func (h *Hub) media(ctx context.Context, ask Msg, use func(m Msg, body io.Reader) error) error {
	var err error
	for i := 0; i < mediaConns+1; i++ {
		started := false
		j := mediaJob{ctx: ctx, done: make(chan error, 1), run: func(c net.Conn) error {
			if err := writeMsg(c, ask); err != nil {
				return err
			}
			m, err := readMsg(c)
			if err != nil {
				return err
			}
			if m.T != "ok" || m.Size < 0 {
				return phoneError(m.Text)
			}
			started = true
			body := &io.LimitedReader{R: c, N: m.Size}
			if err := use(m, body); err != nil {
				return err
			}
			if body.N != 0 {
				return io.ErrUnexpectedEOF
			}
			return nil
		}}
		select {
		case h.mediaJobs <- j:
		default:
			if err := h.wantWorker(); err != nil {
				return err
			}
			select {
			case h.mediaJobs <- j:
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(20 * time.Second):
				return errors.New("the phone did not answer")
			}
		}
		err = <-j.done
		var pe phoneError
		if err == nil || started || ctx.Err() != nil || errors.As(err, &pe) {
			return err
		}
	}
	return err
}

// Videos have a v in front.
var photoID = regexp.MustCompile(`^v?[0-9]{1,19}$`)

var byteRange = regexp.MustCompile(`^bytes=([0-9]{1,18})-([0-9]{0,18})$`)

// Only plain pictures are ever shown as such; anything else can't run here.
var webImage = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true, "image/gif": true}

var webVideo = map[string]bool{"video/mp4": true, "video/webm": true, "video/quicktime": true, "video/3gpp": true, "video/x-matroska": true}

// video answers each request with one small part, whatever was asked for. The
// player then asks for the next, so skipping around never waits for the rest.
func (h *Hub) video(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("id")
	if !photoID.MatchString(id) || id[0] != 'v' {
		http.NotFound(w, r)
		return
	}
	ask := Msg{T: "part", Key: id, Size: videoPart}
	if g := byteRange.FindStringSubmatch(r.Header.Get("Range")); g != nil {
		ask.Off, _ = strconv.ParseInt(g[1], 10, 64)
		if g[2] != "" {
			last, _ := strconv.ParseInt(g[2], 10, 64)
			if last < ask.Off {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			ask.Size = min(ask.Size, last-ask.Off+1)
		}
	}
	var got Msg
	var b []byte
	err := h.media(r.Context(), ask, func(m Msg, body io.Reader) (err error) {
		if m.Size > videoPart {
			return errors.New("part too large")
		}
		got = m
		b, err = io.ReadAll(body)
		return err
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if len(b) == 0 { // past the end
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", got.Off))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if !webVideo[got.Data] {
		got.Data = "application/octet-stream"
	}
	w.Header().Set("Content-Type", got.Data)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", ask.Off, ask.Off+int64(len(b))-1, got.Off))
	w.WriteHeader(http.StatusPartialContent)
	w.Write(b)
}

func (h *Hub) photoRoutes(mux *http.ServeMux, root string) {
	fail := func(w http.ResponseWriter, err error) { http.Error(w, err.Error(), http.StatusConflict) }
	mux.HandleFunc("GET "+root+"photos", func(w http.ResponseWriter, r *http.Request) {
		err := h.media(r.Context(), Msg{T: "list"}, func(_ Msg, body io.Reader) error {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			_, err := io.Copy(w, body)
			return err
		})
		if err != nil {
			fail(w, err)
		}
	})
	picture := func(what, cache string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			id := r.FormValue("id")
			if !photoID.MatchString(id) {
				http.NotFound(w, r)
				return
			}
			err := h.media(r.Context(), Msg{T: what, Key: id}, func(m Msg, body io.Reader) error {
				if !webImage[m.Data] {
					m.Data = "application/octet-stream"
				}
				head := func() {
					w.Header().Set("Content-Type", m.Data)
					w.Header().Set("X-Content-Type-Options", "nosniff")
					w.Header().Set("Cache-Control", cache)
				}
				if what == "thumb" {
					// Read it whole first: a cancelled request then costs no reconnect.
					if m.Size > maxThumb {
						return errors.New("thumbnail too large")
					}
					b, err := io.ReadAll(body)
					if err != nil {
						return err
					}
					head()
					w.Write(b)
					return nil
				}
				head()
				_, err := io.Copy(w, body)
				return err
			})
			if err != nil {
				fail(w, err)
			}
		}
	}
	// The address of a thumbnail includes the photo's version, so it can be kept.
	mux.HandleFunc("GET "+root+"thumb", picture("thumb", "private, max-age=31536000, immutable"))
	mux.HandleFunc("GET "+root+"view", picture("view", "private, max-age=600"))
	mux.HandleFunc("GET "+root+"video", h.video)
	mux.HandleFunc("POST "+root+"save", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		if !photoID.MatchString(id) {
			http.NotFound(w, r)
			return
		}
		if err := h.savePhoto(r.Context(), id); err != nil {
			fail(w, err)
		}
	})
}

func (h *Hub) savePhoto(ctx context.Context, id string) error {
	return h.media(ctx, Msg{T: "full", Key: id}, func(m Msg, body io.Reader) error {
		if err := os.MkdirAll(h.downloads, 0o755); err != nil {
			return err
		}
		f, err := createUnique(h.downloads, safeName(m.Name))
		if err != nil {
			return err
		}
		n, err := io.Copy(f, body)
		if e := f.Close(); err == nil {
			err = e
		}
		if err == nil && n != m.Size {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			os.Remove(f.Name())
			return err
		}
		h.event("Saved %s in Downloads\\Abeam", filepath.Base(f.Name()))
		return nil
	})
}
