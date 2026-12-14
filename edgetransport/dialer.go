package edgetransport

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"

	"golang.org/x/net/proxy"
)

// Dialer abstracts the TCP dialing used for edge connections and proxied DNS
// discovery. Implementations must be safe for concurrent use.
type Dialer interface {
	// DialContext connects to the given address using the provided context.
	// network is always "tcp".
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// HTTPClient returns an *http.Client routed through the dialer's transport when
// the dialer supports it (i.e. it is a SOCKS5 dialer). For direct dialing it
// returns nil, signalling callers to keep their default client, which already
// honours HTTP(S)_PROXY through the standard library.
func HTTPClient(d Dialer) *http.Client {
	if provider, ok := d.(TransportProvider); ok {
		return &http.Client{Transport: provider.Transport()}
	}
	return nil
}

// TransportProvider is implemented by dialers that can expose an
// *http.Transport routed through the same underlying transport. The zero value
// is nil.
type TransportProvider interface {
	Transport() *http.Transport
}

type httpTransportContextKey struct{}

// WithHTTPTransport stores a transport in ctx for HTTP clients created by
// packages that share an outbound proxy configuration.
func WithHTTPTransport(ctx context.Context, transport http.RoundTripper) context.Context {
	return context.WithValue(ctx, httpTransportContextKey{}, transport)
}

// HTTPTransport returns the transport stored in ctx, or nil when callers
// should retain the standard library's default environment-aware transport.
func HTTPTransport(ctx context.Context) http.RoundTripper {
	transport, _ := ctx.Value(httpTransportContextKey{}).(http.RoundTripper)
	return transport
}

// NewHTTPTransport returns an HTTP transport that dials every request through
// proxyURL. HTTP(S) proxies use net/http's proxy support, while SOCKS5 proxies
// reuse the same dialer as tunnel edge connections.
func NewHTTPTransport(proxyURL string) (*http.Transport, error) {
	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("malformed proxy URL")
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("proxy URL has no host")
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("proxy URL must specify a proxy without a path, query, or fragment")
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	switch u.Scheme {
	case "http", "https":
		transport.Proxy = http.ProxyURL(u)
	case "socks5", "socks5h":
		if u.Port() == "" {
			u.Host = net.JoinHostPort(u.Hostname(), "1080")
		}
		dialer, err := NewDialer(u.String(), nil)
		if err != nil {
			return nil, err
		}
		transport.Proxy = nil
		transport.DialContext = dialer.DialContext
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q: use http, https, socks5, or socks5h", u.Scheme)
	}
	return transport, nil
}

// NewDialer returns a Dialer that dials through the given SOCKS5 proxy URL, or
// a direct dialer bound to localIP when the URL is empty. The URL may be
// specified explicitly (e.g. "socks5://user:pass@127.0.0.1:1080"); when empty,
// the conventional ALL_PROXY / HTTPS_PROXY environment variables are
// consulted. Invalid or non-SOCKS proxy URLs are reported as errors so
// misconfiguration fails fast rather than silently bypassing the proxy.
// localIP is only honoured for direct dialing; proxied connections use the
// proxy's own source address.
func NewDialer(proxyURL string, localIP net.IP) (Dialer, error) {
	if proxyURL == "" {
		proxyURL = proxyURLFromEnv()
	}
	if proxyURL == "" {
		return NewDirectDialer(localIP), nil
	}
	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("parse proxy URL %q: %w", proxyURL, err)
	}
	if u.Scheme != "socks5" && u.Scheme != "socks5h" {
		return nil, fmt.Errorf("unsupported proxy scheme %q: only socks5 is supported", u.Scheme)
	}

	var auth *proxy.Auth
	if u.User != nil {
		auth = &proxy.Auth{User: u.User.Username()}
		if p, ok := u.User.Password(); ok {
			auth.Password = p
		}
	}

	d, err := proxy.SOCKS5("tcp", u.Host, auth, proxy.Direct)
	if err != nil {
		return nil, fmt.Errorf("create socks5 dialer: %w", err)
	}
	ctxDialer, ok := d.(proxy.ContextDialer)
	if !ok {
		return nil, fmt.Errorf("socks5 dialer does not support context dialing")
	}
	return &socksDialer{ctxDialer: ctxDialer}, nil
}

func proxyURLFromEnv() string {
	if v := ProxyFromEnv(); v != "" {
		return v
	}
	return ""
}

// ProxyFromEnv returns the SOCKS5 proxy URL configured via the conventional
// ALL_PROXY / HTTPS_PROXY environment variables, or an empty string when none
// is set.
func ProxyFromEnv() string {
	if v := os.Getenv("ALL_PROXY"); v != "" {
		return v
	}
	if v := os.Getenv("all_proxy"); v != "" {
		return v
	}
	return os.Getenv("HTTPS_PROXY")
}

// NewDirectDialer returns a dialer that connects directly, optionally binding
// the local source address to localIP.
func NewDirectDialer(localIP net.IP) Dialer {
	d := net.Dialer{}
	if localIP != nil {
		d.LocalAddr = &net.TCPAddr{IP: localIP, Port: 0}
	}
	return directDialer{dialer: d}
}

// directDialer dials directly without a proxy.
type directDialer struct {
	dialer net.Dialer
}

func (d directDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.dialer.DialContext(ctx, network, address)
}

// socksDialer dials through a SOCKS5 proxy.
type socksDialer struct {
	ctxDialer proxy.ContextDialer
}

func (d *socksDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.ctxDialer.DialContext(ctx, network, address)
}

// Transport returns an *http.Transport whose TCP connections are dialed
// through the same SOCKS5 proxy. Callers that need an http.Client can wrap it;
// callers that already own a client (and only need a transport) can reuse it
// directly.
func (d *socksDialer) Transport() *http.Transport {
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return d.ctxDialer.DialContext(ctx, network, address)
		},
	}
}
