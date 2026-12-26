package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Phone is the one paired phone. Pairing again replaces it.
type Phone struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Secret string `json:"secret"`
}

type Store struct {
	mu    sync.Mutex
	dir   string
	Cert  []byte `json:"cert"`
	Key   []byte `json:"key"`
	Phone *Phone `json:"phone,omitempty"`
	// UIToken is the secret part of the window address. Keeping it lets an open
	// window carry on after a restart.
	UIToken string `json:"uiToken,omitempty"`
	// Away keeps a tunnel open so the phone can connect from other networks.
	Away bool `json:"away,omitempty"`
	// NoClipSync stops sending what is copied here to the phone.
	NoClipSync bool `json:"noClipSync,omitempty"`
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func openStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir}
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err == nil {
		// Never regenerate over a damaged file: that would silently unpair.
		return s, json.Unmarshal(b, s)
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "tether"},
		NotBefore:    time.Now().Add(-24 * time.Hour),
		NotAfter:     time.Now().AddDate(30, 0, 0),
	}
	if s.Cert, err = x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key); err != nil {
		return nil, err
	}
	if s.Key, err = x509.MarshalECPrivateKey(key); err != nil {
		return nil, err
	}
	return s, s.save()
}

func (s *Store) save() error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	p := filepath.Join(s.dir, "config.json")
	if err := os.WriteFile(p+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

func (s *Store) phone() *Phone {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Phone
}

func (s *Store) setPhone(p *Phone) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Phone = p
	return s.save()
}

func (s *Store) uiToken() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.UIToken != "" {
		return s.UIToken, nil
	}
	s.UIToken = randHex(24)
	return s.UIToken, s.save()
}

func (s *Store) away() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Away
}

func (s *Store) setAway(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Away = on
	return s.save()
}

func (s *Store) clipSync() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.NoClipSync
}

func (s *Store) setClipSync(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.NoClipSync = !on
	return s.save()
}

// fingerprint identifies this PC. The phone pins it.
func (s *Store) fingerprint() string {
	h := sha256.Sum256(s.Cert)
	return hex.EncodeToString(h[:])
}

func (s *Store) tlsConfig() (*tls.Config, error) {
	key, err := x509.ParseECPrivateKey(s.Key)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{s.Cert}, PrivateKey: key}},
		MinVersion:   tls.VersionTLS12,
	}, nil
}
