package edgetransport

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// unpackQuery reads and unpacks the DNS query from a request body.
func unpackQuery(t *testing.T, req *http.Request) dnsmessage.Message {
	t.Helper()
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	var query dnsmessage.Message
	require.NoError(t, query.Unpack(body))
	require.Len(t, query.Questions, 1)
	return query
}

// respond builds an HTTP response wrapping the given packed DNS message.
func respond(req *http.Request, packed []byte) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     http.Header{"Content-Type": []string{"application/dns-message"}},
		Body:       io.NopCloser(bytes.NewReader(packed)),
		Request:    req,
	}
}

func TestResolverLookupSRV(t *testing.T) {
	t.Parallel()

	r := &Resolver{
		serverURL: "https://fake",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				query := unpackQuery(t, req)
				q := query.Questions[0]
				srv := dnsmessage.Resource{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: dnsmessage.TypeSRV, Class: dnsmessage.ClassINET},
					Body: &dnsmessage.SRVResource{
						Target:   dnsmessage.MustNewName("region1.v2.argotunnel.com."),
						Port:     7844,
						Priority: 1,
						Weight:   1,
					},
				}
				resp := dnsmessage.Message{
					Header:    dnsmessage.Header{ID: query.ID, Response: true, RecursionDesired: true},
					Questions: []dnsmessage.Question{q},
					Answers:   []dnsmessage.Resource{srv},
				}
				packed, err := resp.Pack()
				require.NoError(t, err)
				return respond(req, packed), nil
			}),
		},
	}

	_, addrs, err := r.LookupSRV(context.Background(), "v2-origintunneld", "tcp", "argotunnel.com")
	require.NoError(t, err)
	require.Len(t, addrs, 1)
	assert.Equal(t, "region1.v2.argotunnel.com.", addrs[0].Target)
	assert.Equal(t, uint16(7844), addrs[0].Port)
}

func TestResolverLookupIP(t *testing.T) {
	t.Parallel()

	r := &Resolver{
		serverURL: "https://fake",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				query := unpackQuery(t, req)
				q := query.Questions[0]

				var body dnsmessage.ResourceBody
				if q.Type == dnsmessage.TypeA {
					var a dnsmessage.AResource
					copy(a.A[:], net.ParseIP("10.0.0.1").To4())
					body = &a
				} else {
					var aaaa dnsmessage.AAAAResource
					copy(aaaa.AAAA[:], net.ParseIP("2606:4700:a0::1").To16())
					body = &aaaa
				}
				answer := dnsmessage.Resource{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: dnsmessage.ClassINET},
					Body:   body,
				}
				resp := dnsmessage.Message{
					Header:    dnsmessage.Header{ID: query.ID, Response: true, RecursionDesired: true},
					Questions: []dnsmessage.Question{q},
					Answers:   []dnsmessage.Resource{answer},
				}
				packed, err := resp.Pack()
				require.NoError(t, err)
				return respond(req, packed), nil
			}),
		},
	}

	ips, err := r.LookupIP(context.Background(), "region1.v2.argotunnel.com")
	require.NoError(t, err)
	require.Len(t, ips, 2, "expected one A and one AAAA address")
	assert.NotNil(t, ips[0].To4(), "A address should come first")
	assert.Nil(t, ips[1].To4(), "AAAA address should come second")
}

func TestResolverStatusError(t *testing.T) {
	t.Parallel()

	r := &Resolver{
		serverURL: "https://fake",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Status:     "500 Internal Server Error",
					Body:       http.NoBody,
					Request:    req,
				}, nil
			}),
		},
	}

	_, _, err := r.LookupSRV(context.Background(), "v2-origintunneld", "tcp", "argotunnel.com")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "500")
}

func TestResolverLookupTXT(t *testing.T) {
	t.Parallel()

	r := &Resolver{
		serverURL: "https://fake",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				query := unpackQuery(t, req)
				q := query.Questions[0]
				require.Equal(t, dnsmessage.TypeTXT, q.Type)

				txt := dnsmessage.Resource{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: dnsmessage.TypeTXT, Class: dnsmessage.ClassINET},
					Body:   &dnsmessage.TXTResource{TXT: []string{`{"dv3_2":50}`}},
				}
				resp := dnsmessage.Message{
					Header:    dnsmessage.Header{ID: query.ID, Response: true, RecursionDesired: true},
					Questions: []dnsmessage.Question{q},
					Answers:   []dnsmessage.Resource{txt},
				}
				packed, err := resp.Pack()
				require.NoError(t, err)
				return respond(req, packed), nil
			}),
		},
	}

	txts, err := r.LookupTXT(context.Background(), "cfd-features.argotunnel.com")
	require.NoError(t, err)
	require.Len(t, txts, 1)
	assert.Equal(t, `{"dv3_2":50}`, txts[0])
}

func TestResolverLookupTXTEmpty(t *testing.T) {
	t.Parallel()

	r := &Resolver{
		serverURL: "https://fake",
		httpClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				query := unpackQuery(t, req)
				q := query.Questions[0]
				resp := dnsmessage.Message{
					Header:    dnsmessage.Header{ID: query.ID, Response: true, RecursionDesired: true},
					Questions: []dnsmessage.Question{q},
				}
				packed, err := resp.Pack()
				require.NoError(t, err)
				return respond(req, packed), nil
			}),
		},
	}

	txts, err := r.LookupTXT(context.Background(), "cfd-features.argotunnel.com")
	require.NoError(t, err)
	assert.Empty(t, txts)
}
