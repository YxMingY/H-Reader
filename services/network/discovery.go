package network

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	dns "golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

const service = "_hreader._tcp.local."

func announcement(name string, port int, ip net.IP) ([]byte, error) {
	instance := dns.MustNewName(name + "." + service)
	host := dns.MustNewName(name + ".local.")
	record := func(n dns.Name, body dns.ResourceBody) dns.Resource {
		return dns.Resource{Header: dns.ResourceHeader{Name: n, Class: dns.ClassINET, TTL: 30}, Body: body}
	}
	msg := dns.Message{Header: dns.Header{Response: true, Authoritative: true}, Answers: []dns.Resource{
		record(dns.MustNewName(service), &dns.PTRResource{PTR: instance}),
		record(instance, &dns.SRVResource{Port: uint16(port), Target: host}),
		record(instance, &dns.TXTResource{TXT: []string{"v=1"}}),
	}}
	if v4 := ip.To4(); v4 != nil {
		msg.Additionals = []dns.Resource{record(host, &dns.AResource{A: [4]byte(v4)})}
	} else {
		msg.Additionals = []dns.Resource{record(host, &dns.AAAAResource{AAAA: [16]byte(ip.To16())})}
	}
	return msg.Pack()
}

// Accept the endpoint only on the sender's address. Discovery is never a trust decision.
func parseEntry(msg *dns.Message) (string, int) {
	var instance string
	var port int
	for _, rr := range msg.Answers {
		if r, ok := rr.Body.(*dns.SRVResource); ok && rr.Header.TTL > 0 && strings.HasSuffix(rr.Header.Name.String(), "."+service) {
			instance = rr.Header.Name.String()
			port = int(r.Port)
			break
		}
	}
	name := strings.TrimSuffix(instance, "."+service)
	if !validName(name) || port == 0 {
		return "", 0
	}
	for _, rr := range msg.Answers {
		if r, ok := rr.Body.(*dns.TXTResource); ok && rr.Header.Name.String() == instance && len(r.TXT) == 1 && r.TXT[0] == "v=1" {
			return name, port
		}
	}
	return "", 0
}

func (m *Manager) discover() {
	// Rejoin multicast groups when interfaces change, and expire stale entries.
	for m.ctx.Err() == nil {
		ctx, cancel := context.WithCancel(m.ctx)
		m.Lock()
		name, port := m.cfg.Name, m.port
		m.Unlock()
		interfaces, _ := net.Interfaces()
		count := 0
		var failure error
		for _, iface := range interfaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagMulticast == 0 || iface.Flags&net.FlagPointToPoint != 0 {
				continue
			}
			addrs, _ := iface.Addrs()
			for _, addr := range addrs {
				n, ok := addr.(*net.IPNet)
				if !ok || !n.IP.IsPrivate() {
					continue
				}
				if err := m.join(ctx, &iface, n, name, port); err == nil {
					count++
				} else {
					failure = err
				}
			}
		}
		m.Lock()
		m.warning = ""
		if count == 0 {
			m.warning = "未找到可用的局域网接口，可手动连接"
			if failure != nil {
				m.warning = "局域网发现失败，请检查网络和本地网络权限。" + failure.Error()
			}
		}
		m.Unlock()
		timer := time.NewTimer(12 * time.Second)
		select {
		case <-m.ctx.Done():
		case <-m.refresh:
		case <-timer.C:
		}
		timer.Stop()
		cancel()
		m.Lock()
		for a, t := range m.seen {
			if time.Since(t) > 25*time.Second {
				delete(m.nearby, a)
				delete(m.seen, a)
			}
		}
		m.Unlock()
	}
}

func (m *Manager) join(ctx context.Context, iface *net.Interface, n *net.IPNet, name string, port int) error {
	network := "udp4"
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	if n.IP.To4() == nil {
		network = "udp6"
		group.IP = net.ParseIP("ff02::fb")
		group.Zone = iface.Name
	}
	sock, err := net.ListenMulticastUDP(network, iface, group)
	if err != nil {
		return err
	}
	if network == "udp4" {
		c := ipv4.NewPacketConn(sock)
		c.SetMulticastLoopback(true)
		c.SetMulticastTTL(255)
	} else {
		c := ipv6.NewPacketConn(sock)
		c.SetMulticastLoopback(true)
		c.SetMulticastHopLimit(255)
	}
	context.AfterFunc(ctx, func() { sock.Close() })
	reply, err := announcement(name, port, n.IP)
	if err != nil {
		sock.Close()
		return err
	}
	query := dns.Message{Questions: []dns.Question{{Name: dns.MustNewName(service), Type: dns.TypePTR, Class: dns.ClassINET}}}
	data, _ := query.Pack()
	if _, err := sock.WriteToUDP(data, group); err != nil {
		sock.Close()
		return err
	}
	// A simultaneous startup can fall inside the peer's response rate limit.
	time.AfterFunc(1200*time.Millisecond, func() {
		if ctx.Err() == nil {
			sock.WriteToUDP(data, group)
		}
	})
	go func() {
		defer sock.Close()
		var last time.Time
		send := func() {
			if port != 0 && time.Since(last) > time.Second {
				sock.WriteToUDP(reply, group)
				last = time.Now()
			}
		}
		send()
		buf := make([]byte, 4096)
		for {
			size, src, err := sock.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if src.Port != 5353 || !n.Contains(src.IP) {
				continue
			}
			var msg dns.Message
			if msg.Unpack(buf[:size]) != nil {
				continue
			}
			if !msg.Response {
				for _, q := range msg.Questions {
					if q.Name.String() == service && q.Type == dns.TypePTR {
						send()
					}
				}
				continue
			}
			label, p := parseEntry(&msg)
			if p == 0 || p == port && src.IP.Equal(n.IP) {
				continue
			}
			a := net.JoinHostPort(src.IP.String(), strconv.Itoa(p))
			m.Lock()
			if len(m.nearby) < 256 || m.nearby[a] != "" {
				m.nearby[a] = label
				m.seen[a] = time.Now()
			}
			m.Unlock()
		}
	}()
	return nil
}

// Verify discovery candidates against saved certificate identities before associating addresses.
func (m *Manager) verifyNearby() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		m.Lock()
		for id, peer := range m.cfg.Peers {
			for addr, name := range m.nearby {
				key := id + "|" + addr
				if name != peer.Name || addr == peer.Address || time.Since(m.probes[key]) < 30*time.Second {
					continue
				}
				select {
				case m.slots <- struct{}{}:
					m.probes[key] = time.Now()
					go m.verifyNearbyAddress(id, name, addr)
				default:
				}
			}
		}
		for key, last := range m.probes {
			if time.Since(last) > time.Minute {
				delete(m.probes, key)
			}
		}
		m.Unlock()
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) verifyNearbyAddress(id, name, addr string) {
	defer func() { <-m.slots }()
	ctx, cancel := context.WithTimeout(m.ctx, 3*time.Second)
	defer cancel()
	dialer := tls.Dialer{Config: &tls.Config{
		Certificates: []tls.Certificate{m.cert}, MinVersion: tls.VersionTLS13,
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || fingerprint(state.PeerCertificates[0]) != id {
				return errors.New("device identity mismatch")
			}
			return nil
		},
	}}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return
	}
	conn.Close()
	m.Lock()
	defer m.Unlock()
	peer, ok := m.cfg.Peers[id]
	if !ok || peer.Name != name || m.nearby[addr] != name || m.owner(addr, id) != "" || m.ctx.Err() != nil {
		return
	}
	if peer.Address != addr {
		peer.Address = addr
		if err := m.savePeer(id, peer); err != nil {
			m.notify(err.Error())
		}
	}
}
