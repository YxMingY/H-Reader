package network

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptrace"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

func (m *Manager) Connect(host string, port int) error {
	return m.connectUser(host, port, false)
}

func (m *Manager) ConnectManual(host string, port int) error {
	return m.connectUser(host, port, true)
}

func retryableDial(err error) bool {
	var n net.Error
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) ||
		(errors.As(err, &n) && n.Timeout())
}

func (m *Manager) connectUser(host string, port int, savePublic bool) error {
	a, err := address(host, port)
	if err != nil {
		return err
	}
	m.Lock()
	id := m.owner(a, "")
	m.Unlock()
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		last = m.dialModeTimeout(a, id, true, savePublic, 10*time.Second)
		if last == nil || errors.Is(last, mismatch) || m.ctx.Err() != nil {
			return last
		}
		if !retryableDial(last) {
			break
		}
	}
	if errors.Is(last, context.DeadlineExceeded) {
		return errors.New("连接或握手超时，请检查对方是否在线后重试")
	}
	return fmt.Errorf("连接或握手失败，请重试（%w）", last)
}

func (m *Manager) dial(a, id string, pair bool) error {
	return m.dialMode(a, id, pair, false)
}

func (m *Manager) dialMode(a, id string, pair, manual bool) error {
	return m.dialModeTimeout(a, id, pair, manual, 3*time.Second)
}

func (m *Manager) dialModeTimeout(a, id string, pair, manual bool, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(m.ctx, timeout)
	defer cancel()
	// Self-signed identities are pinned by SPKI. Unknown keys require manual SAS confirmation.
	cfg := &tls.Config{Certificates: []tls.Certificate{m.cert}, MinVersion: tls.VersionTLS13, InsecureSkipVerify: true, VerifyConnection: func(s tls.ConnectionState) error {
		got := fingerprint(s.PeerCertificates[0])
		if got == m.id {
			return errors.New("不能连接本机")
		}
		if id != "" && got != id {
			return mismatch
		}
		return nil
	}}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	url := "wss://" + a + route
	if pair {
		url += "?pair=1"
	}
	// Capture the endpoint actually selected by DNS and the TCP dialer.
	var endpoint string
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) { endpoint = info.Conn.RemoteAddr().String() },
	})
	c, r, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		return err
	}
	go m.session(c, r.TLS, true, pair, manual, a, endpoint)
	return nil
}

func (m *Manager) reconnect() {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		m.Lock()
		for id, p := range m.cfg.Peers {
			if m.busy[id] || m.pending != nil || m.online[id] != nil {
				continue
			}
			m.busy[id] = true
			found := maps.Clone(m.nearby)
			go func() {
				defer func() { m.Lock(); delete(m.busy, id); m.Unlock() }()
				m.retry(id, p, found)
			}()
		}
		m.Unlock()
		select {
		case <-m.ctx.Done():
			return
		case <-m.wake:
		case <-tick.C:
		}
	}
}

func (m *Manager) retry(id string, p Peer, found map[string]string) {
	targets := []string{p.Public, p.Address}
	for addr, name := range found {
		if name == p.Name {
			targets = append(targets, addr)
		}
	}
	seen := map[string]bool{}
	for _, a := range targets {
		if a == "" || seen[a] {
			continue
		}
		seen[a] = true
		m.Lock()
		ok := m.cfg.Peers[id] == p && m.online[id] == nil
		m.Unlock()
		if !ok {
			return
		}
		err := m.dial(a, id, false)
		if err == nil {
			return
		}
		if a == p.Public {
			m.Lock()
			if m.cfg.Peers[id].Public == a {
				status := "上次连接失败"
				if errors.Is(err, mismatch) {
					status = "身份不匹配"
				}
				if m.publicStatus[id] != status {
					log.Printf("network peer=%.8s public_dial_failed cause=%T", id, err)
				}
				m.publicStatus[id] = status
			}
			m.Unlock()
		}
		if errors.Is(err, mismatch) {
			m.Lock()
			if time.Since(m.last["mismatch:"+id]) > 30*time.Second {
				m.notify(p.Name + " " + mismatch.Error())
				m.last["mismatch:"+id] = time.Now()
			}
			m.Unlock()
			if a == p.Public {
				return
			}
		}
	}
}
