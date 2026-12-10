package edgetransport

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	dohServerName = "cloudflare-dns.com"
	dohServerURL  = "https://cloudflare-dns.com/dns-query"
	dohTimeout    = 15 * time.Second
)

// Resolver resolves DNS queries over the configured transport (SOCKS5 proxy or
// direct), so that both the edge IP discovery and the A/AAAA lookups of the SRV
// targets respect the user's proxy configuration.
type Resolver struct {
	serverURL  string
	dialAddr   string
	httpClient *http.Client
}

// NewResolver builds a DNS-over-HTTPS resolver that dials 1.1.1.1 through the
// provided edge transport dialer.
func NewResolver(dialer Dialer) *Resolver {
	return newResolver(dialer, dohServerURL, "1.1.1.1:443")
}

func newResolver(dialer Dialer, serverURL, dialAddr string) *Resolver {
	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, dialAddr)
		},
		TLSClientConfig:   &tls.Config{ServerName: dohServerName},
		ForceAttemptHTTP2: true,
	}
	return &Resolver{
		serverURL: serverURL,
		dialAddr:  dialAddr,
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   dohTimeout,
		},
	}
}

// LookupSRV resolves SRV records for the service via DoH.
func (r *Resolver) LookupSRV(ctx context.Context, service, proto, name string) (string, []*net.SRV, error) {
	fqdn := "_" + service + "._" + proto + "." + name + "."
	msg := newMessage(fqdn, dnsmessage.TypeSRV)
	resp, err := r.exchange(ctx, msg)
	if err != nil {
		return "", nil, err
	}

	cname, addrs, err := srvFromResponse(resp, fqdn)
	if err != nil {
		return "", nil, err
	}
	return cname, addrs, nil
}

// LookupTXT resolves TXT records for the given name via DoH.
func (r *Resolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	fqdn := name
	if len(fqdn) == 0 || fqdn[len(fqdn)-1] != '.' {
		fqdn += "."
	}
	msg := newMessage(fqdn, dnsmessage.TypeTXT)
	resp, err := r.exchange(ctx, msg)
	if err != nil {
		return nil, err
	}
	return txtFromResponse(resp), nil
}

// LookupIP resolves A and AAAA records for host via DoH. It mirrors the
// ordering semantics of net.LookupIP by returning A records first, which lets
// the caller derive the system address-family preference as before.
func (r *Resolver) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	fqdn := host
	if len(fqdn) == 0 || fqdn[len(fqdn)-1] != '.' {
		fqdn += "."
	}

	// A first so the first address reflects IPv4 when both families exist.
	aMsg := newMessage(fqdn, dnsmessage.TypeA)
	aResp, err := r.exchange(ctx, aMsg)
	if err != nil {
		return nil, err
	}
	aIPs, err := ipsFromAResponse(aResp, fqdn)
	if err != nil {
		return nil, err
	}

	aaaaMsg := newMessage(fqdn, dnsmessage.TypeAAAA)
	aaaaResp, err := r.exchange(ctx, aaaaMsg)
	if err != nil {
		return nil, err
	}
	aaaaIPs, err := ipsFromAAAAResponse(aaaaResp, fqdn)
	if err != nil {
		return nil, err
	}

	return append(aIPs, aaaaIPs...), nil
}

func (r *Resolver) exchange(ctx context.Context, msg []byte) (*dnsmessage.Message, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.serverURL, bytes.NewReader(msg))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("doh query returned status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, err
	}

	var dnsResp dnsmessage.Message
	if err := dnsResp.Unpack(body); err != nil {
		return nil, fmt.Errorf("unpack doh response: %w", err)
	}
	if dnsResp.ID != binary.BigEndian.Uint16(msg[0:2]) {
		return nil, fmt.Errorf("doh response id mismatch")
	}
	if dnsResp.RCode != dnsmessage.RCodeSuccess {
		return nil, fmt.Errorf("doh query failed with rcode %v", dnsResp.RCode)
	}
	return &dnsResp, nil
}

func newMessage(fqdn string, qtype dnsmessage.Type) []byte {
	id := uint16(time.Now().UnixNano())
	msg := &dnsmessage.Message{
		Header: dnsmessage.Header{ID: id, RecursionDesired: true},
		Questions: []dnsmessage.Question{
			{Name: dnsmessage.MustNewName(fqdn), Type: qtype, Class: dnsmessage.ClassINET},
		},
	}
	packed, err := msg.Pack()
	if err != nil {
		// MustNewName already validated the name; an ID-only header cannot fail.
		panic(err)
	}
	return packed
}

func srvFromResponse(resp *dnsmessage.Message, fqdn string) (string, []*net.SRV, error) {
	var cname string
	var addrs []*net.SRV
	for _, a := range resp.Answers {
		switch body := a.Body.(type) {
		case *dnsmessage.SRVResource:
			srv := &net.SRV{
				Target:   body.Target.String(),
				Port:     body.Port,
				Priority: body.Priority,
				Weight:   body.Weight,
			}
			addrs = append(addrs, srv)
		case *dnsmessage.CNAMEResource:
			cname = body.CNAME.String()
		}
	}
	if len(addrs) == 0 {
		return "", nil, fmt.Errorf("no SRV records found for %s", fqdn)
	}
	return cname, addrs, nil
}

func ipsFromAResponse(resp *dnsmessage.Message, fqdn string) ([]net.IP, error) {
	var ips []net.IP
	for _, a := range resp.Answers {
		if ar, ok := a.Body.(*dnsmessage.AResource); ok {
			ips = append(ips, net.IP(ar.A[:]))
		}
	}
	return ips, nil
}

func ipsFromAAAAResponse(resp *dnsmessage.Message, fqdn string) ([]net.IP, error) {
	var ips []net.IP
	for _, a := range resp.Answers {
		if aa, ok := a.Body.(*dnsmessage.AAAAResource); ok {
			ips = append(ips, net.IP(aa.AAAA[:]))
		}
	}
	return ips, nil
}

func txtFromResponse(resp *dnsmessage.Message) []string {
	var txts []string
	for _, a := range resp.Answers {
		if tr, ok := a.Body.(*dnsmessage.TXTResource); ok {
			// Concatenate the character-strings of a single TXT record into one
			// value, matching net.Resolver.LookupTXT semantics for joined RDATA.
			var b []byte
			for _, s := range tr.TXT {
				b = append(b, s...)
			}
			txts = append(txts, string(b))
		}
	}
	return txts
}
