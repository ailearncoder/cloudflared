package access

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/urfave/cli/v2"

	cfdflags "github.com/cloudflare/cloudflared/cmd/cloudflared/flags"
	"github.com/cloudflare/cloudflared/edgetransport"
)

const accessProxyEnv = "TUNNEL_EDGE_SOCKS5_PROXY"

func newAccessProxyFlag(envVars ...string) *cli.StringFlag {
	return &cli.StringFlag{
		Name:    cfdflags.EdgeSOCKS5Proxy,
		Usage:   "Route Access authentication and WebSocket traffic through a proxy, e.g. socks5://127.0.0.1:1080 or http://127.0.0.1:8080.",
		EnvVars: envVars,
	}
}

func newAccessContext(ctx context.Context, proxyURL string) (context.Context, error) {
	if proxyURL == "" {
		return ctx, nil
	}

	transport, err := edgetransport.NewHTTPTransport(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("invalid --%s: %w", cfdflags.EdgeSOCKS5Proxy, err)
	}
	return edgetransport.WithHTTPTransport(ctx, transport), nil
}

func accessProxyURL(c *cli.Context) string {
	for _, ctx := range c.Lineage() {
		if slices.Contains(ctx.LocalFlagNames(), cfdflags.EdgeSOCKS5Proxy) {
			return ctx.String(cfdflags.EdgeSOCKS5Proxy)
		}
	}
	return os.Getenv(accessProxyEnv)
}

// access curl forwards its arguments to curl. Consume the Access proxy option
// before the application URL, leaving curl's arguments intact.
func parseCurlProxy(args []string, proxyURL string) ([]string, string, error) {
	if len(args) == 0 {
		return args, proxyURL, nil
	}
	flag := "--" + cfdflags.EdgeSOCKS5Proxy
	name, value, hasValue := strings.Cut(args[0], "=")
	if name != flag {
		return args, proxyURL, nil
	}
	if hasValue {
		return args[1:], value, nil
	}
	if len(args) < 2 {
		return nil, "", fmt.Errorf("%s requires a proxy URL", flag)
	}
	return args[2:], args[1], nil
}

func curlProxyArgs(proxyURL string) ([]string, error) {
	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("malformed curl proxy URL")
	}
	// Give curl the same endpoint and DNS behavior as the Access transport.
	defaultPort := "1080"
	switch u.Scheme {
	case "http":
		defaultPort = "80"
	case "https":
		defaultPort = "443"
	case "socks5":
		u.Scheme = "socks5h"
	}
	if u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), defaultPort)
	}
	return []string{"--proxy", u.String(), "--noproxy", ""}, nil
}
