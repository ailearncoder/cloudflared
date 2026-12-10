package edgetransport

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewDialerDirect(t *testing.T) {
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")
	t.Setenv("HTTPS_PROXY", "")

	d, err := NewDialer("", nil)
	require.NoError(t, err)
	require.NotNil(t, d)

	// Direct dialer must be usable for a real local connection.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	conn, err := d.DialContext(context.Background(), "tcp", ln.Addr().String())
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}

func TestNewDialerRejectsNonSOCKS(t *testing.T) {
	_, err := NewDialer("http://127.0.0.1:8080", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only socks5 is supported")
}

func TestNewDialerRejectsBadURL(t *testing.T) {
	_, err := NewDialer("://bad", nil)
	require.Error(t, err)
}

func TestProxyFromEnv(t *testing.T) {
	t.Setenv("ALL_PROXY", "socks5://proxy:1080")
	t.Setenv("HTTPS_PROXY", "socks5://ignored:1080")
	assert.Equal(t, "socks5://proxy:1080", ProxyFromEnv())

	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "socks5://lower:1080")
	assert.Equal(t, "socks5://lower:1080", ProxyFromEnv())

	t.Setenv("all_proxy", "")
	assert.Equal(t, "socks5://ignored:1080", ProxyFromEnv())
}
