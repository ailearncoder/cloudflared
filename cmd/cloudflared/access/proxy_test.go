package access

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"
)

func TestAccessProxyFlag(t *testing.T) {
	const (
		envProxy    = "socks5://env.example:1080"
		parentProxy = "http://parent.example:8080"
		childProxy  = "socks5h://child.example:1080"
		flag        = "--edge-socks5-proxy"
	)
	t.Setenv(accessProxyEnv, envProxy)

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"environment", []string{"ssh"}, envProxy},
		{"parent flag", []string{flag, parentProxy, "ssh"}, parentProxy},
		{"subcommand flag", []string{flag, parentProxy, "ssh", flag, childProxy}, childProxy},
		{"explicit empty flag", []string{"ssh", flag + "="}, ""},
		{"curl flag", []string{flag, parentProxy, "curl", flag + "=" + childProxy, "https://app.example", "-I"}, childProxy},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := cli.NewApp()
			app.Commands = Commands()
			for _, subcommand := range app.Commands[0].Subcommands {
				subcommand.Action = func(ctx *cli.Context) error {
					proxyURL := accessProxyURL(ctx)
					if ctx.Command.Name == "curl" {
						args, selectedProxy, err := parseCurlProxy(ctx.Args().Slice(), proxyURL)
						require.NoError(t, err)
						assert.Equal(t, []string{"https://app.example", "-I"}, args)
						proxyURL = selectedProxy
					}
					assert.Equal(t, tc.want, proxyURL)
					return nil
				}
			}
			require.NoError(t, app.RunContext(t.Context(), append([]string{"cloudflared", "access"}, tc.args...)))
		})
	}
}

func TestCurlProxyArgs(t *testing.T) {
	t.Parallel()
	for proxyURL, want := range map[string]string{
		"http://proxy.example":         "http://proxy.example:80",
		"https://[::1]":                "https://[::1]:443",
		"socks5://proxy.example":       "socks5h://proxy.example:1080",
		"socks5h://proxy.example:9000": "socks5h://proxy.example:9000",
	} {
		t.Run(proxyURL, func(t *testing.T) {
			t.Parallel()
			args, err := curlProxyArgs(proxyURL)
			require.NoError(t, err)
			assert.Equal(t, []string{"--proxy", want, "--noproxy", ""}, args)
		})
	}
}
