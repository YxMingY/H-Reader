package network

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"time"

	"hreader/services/storage"
)

type Peer struct {
	Confirmed bool   `json:",omitempty"`
	Libraries string `json:",omitempty"`
	AllowSync bool   `json:",omitempty"`
	AutoSync  bool   `json:",omitempty"`

	Chats                 string `json:",omitempty"`
	Excluded              string `json:",omitempty"` // Comma-separated library UUIDs. Keep Peer comparable.
	Name, Address, Public string
	Generation            string `json:",omitempty"`
}

type settings struct {
	Key            []byte
	Certificate    []byte
	Name           string
	Port           int
	Public         bool
	SkipSyncChecks bool `json:",omitempty"`
	Peers          map[string]Peer
}

func load(path string) (settings, tls.Certificate, error) {
	var s settings
	var cert tls.Certificate
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		s.Key = make([]byte, ed25519.SeedSize)
		rand.Read(s.Key)
		s.Name = fmt.Sprintf("H-Reader-%x", randBytes(3))
		s.Peers = make(map[string]Peer)
		s.Port = 19132
	} else if err != nil {
		return s, cert, err
	} else if err = json.Unmarshal(b, &s); err != nil {
		return s, cert, err
	}
	if len(s.Key) != ed25519.SeedSize || s.Peers == nil {
		return s, cert, errors.New("设备身份文件损坏")
	}
	key := ed25519.NewKeyFromSeed(s.Key)
	leaf, err := x509.ParseCertificate(s.Certificate)
	if err != nil || time.Until(leaf.NotAfter) < 30*24*time.Hour || !key.Public().(ed25519.PublicKey).Equal(leaf.PublicKey) {
		t := &x509.Certificate{SerialNumber: new(big.Int).SetBytes(randBytes(16)), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(2, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature}
		s.Certificate, err = x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
		if err != nil {
			return s, cert, err
		}
		if err = storage.WriteJSON(path, s); err != nil {
			return s, cert, err
		}
	}
	return s, tls.Certificate{Certificate: [][]byte{s.Certificate}, PrivateKey: key}, nil
}

func randBytes(n int) []byte { b := make([]byte, n); rand.Read(b); return b }

func fingerprint(c *x509.Certificate) string {
	return fmt.Sprintf("%x", sha256.Sum256(c.RawSubjectPublicKeyInfo))
}
