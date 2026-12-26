package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// An open window must keep working after the app restarts.
func TestWindowAddressSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	path := func() string {
		s, err := openStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		u, err := newHub(s, t.TempDir()).startUI()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"", "logo.png"} {
			r, err := http.Get(u + p)
			if err != nil || r.StatusCode != 200 {
				t.Fatalf("%q: %v %v", p, r, err)
			}
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			if len(b) < 200 {
				t.Fatalf("%q: only %d bytes", p, len(b))
			}
		}
		return u[strings.LastIndex(strings.TrimSuffix(u, "/"), "/"):]
	}
	if a, b := path(), path(); a != b {
		t.Fatalf("address changed: %s %s", a, b)
	}
}
