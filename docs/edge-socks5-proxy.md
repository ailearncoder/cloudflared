# Routing cloudflared behind a SOCKS5 proxy

`cloudflared` can route all of its outbound traffic through a SOCKS5 proxy.
This is useful in restricted networks where direct egress to the Cloudflare
edge, DNS, and control-plane endpoints is blocked, but a SOCKS5 proxy is
allowed.

## Enabling

### CLI flag

```bash
cloudflared tunnel run --token-file /etc/cloudflared/token \
  --edge-socks5-proxy socks5://127.0.0.1:1080
```

The URL supports optional credentials:

```bash
--edge-socks5-proxy socks5://user:password@127.0.0.1:1080
```

### Environment variable

If the flag is not set, the conventional `ALL_PROXY` (or `all_proxy`) and then
`HTTPS_PROXY` environment variables are consulted. Only SOCKS5 URLs
(`socks5://` or `socks5h://`) are accepted:

```bash
export ALL_PROXY=socks5://127.0.0.1:1080
cloudflared tunnel run --token-file /etc/cloudflared/token
```

Config file equivalent:

```yaml
edge-socks5-proxy: socks5://user:password@127.0.0.1:1080
```

(also settable via the `TUNNEL_EDGE_SOCKS5_PROXY` environment variable).

## What is routed through the proxy

| Traffic | Path |
|---|---|
| Edge connections | HTTP/2 (TLS) edge connections via SOCKS5 `CONNECT` |
| Edge DNS discovery | SRV + A/AAAA lookups via DNS-over-HTTPS to 1.1.1.1, over the proxy |
| Feature-selector TXT record | `cfd-features.argotunnel.com` TXT lookup via the same DoH path |
| Bootstrap metadata | `api.cftunnel.com` requests over the proxy |
| Auto-update check + download | `update.argotunnel.com` and release downloads over the proxy |

All of the above use a single SOCKS5 proxy URL. The edge DNS discovery,
bootstrap, update, and feature-selector paths were historically hard-coded to
system UDP DNS or direct dialing; they now follow the proxy so that a tunnel
works end-to-end in an environment where only the proxy has network access.

## Important behavior

### QUIC is not supported over the proxy

SOCKS5's `CONNECT` command only forwards TCP. QUIC runs over UDP and cannot be
tunneled through a plain SOCKS5 proxy. When the proxy is enabled, the edge
transport is **forced to HTTP/2** regardless of the `--protocol` flag. HTTP/2
is fully supported and is the recommended edge protocol.

### No-proxy behavior is unchanged

When the proxy is not configured, the tunnel behaves exactly as before:
direct TCP dialing (honouring `--edge-bind-address`), the system DNS resolver
with the existing DoT fallback, and `HTTP(S)_PROXY` handling by the standard
library for control-plane HTTP clients.

### Pre-checks

Connectivity pre-checks run with the proxy applied to the DNS and HTTP/2
probes. The QUIC probe will fail under the proxy (expected, since QUIC is
disabled); this is reported in the pre-check table but does not block startup.

### Invalid proxy configuration fails fast

A non-SOCKS scheme (e.g. `http://`) or a malformed URL causes startup to fail
with a clear error instead of silently bypassing the proxy.

## Limitation and alternatives

- SOCKS5 proxies that do not support UDP cannot carry QUIC or raw UDP edge
  traffic. If you need QUIC, use a transparent proxy (e.g. `tun2socks`) or a
  UDP-capable proxy instead.
- When running under a proxy that only forwards TCP, ensure your environment
  can still reach the proxy host itself, and that DNS over the proxy is
  allowed (the feature uses DNS-over-HTTPS to 1.1.1.1).
