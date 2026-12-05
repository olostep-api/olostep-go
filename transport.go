package olostep

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"
)

// Settings of the default transport.
const (
	dialTimeout           = 30 * time.Second
	dialKeepAlive         = 30 * time.Second
	tlsHandshakeTimeout   = 10 * time.Second
	idleConnTimeout       = 90 * time.Second
	expectContinueTimeout = time.Second
	maxIdleConns          = 100
	maxIdleConnsPerHost   = maxIdleConns
)

// mutatingMethods are sent at most once.
var mutatingMethods = map[string]bool{
	http.MethodPost: true, http.MethodPatch: true, http.MethodPut: true, http.MethodDelete: true,
}

func transport(configured http.RoundTripper) http.RoundTripper {
	if configured != nil {
		return configured
	}
	return newTransport()
}

// newTransport builds the default transport. It speaks HTTP/1.1 only: the
// HTTP/2 transport can resend a request without calling the Proxy
// function, so it could bypass sendOnce.
func newTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: dialTimeout, KeepAlive: dialKeepAlive}
	return &http.Transport{
		Proxy:                 sendOnce,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     false,
		TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
		MaxIdleConns:          maxIdleConns,
		MaxIdleConnsPerHost:   maxIdleConnsPerHost,
		IdleConnTimeout:       idleConnTimeout,
		TLSHandshakeTimeout:   tlsHandshakeTimeout,
		ExpectContinueTimeout: expectContinueTimeout,
	}
}

// attemptsKey marks the context of a mutation with a counter of send attempts.
type attemptsKey struct{}

// sendOnce is the Proxy function of the default transport. The HTTP/1.1
// transport calls it before each attempt, also before an automatic retry
// on a reused connection. It refuses the second attempt of a mutation, so
// that the transport cannot send it twice.
//
// It never uses a proxy for plain HTTP or for a loopback IP address,
// because a proxy would receive the API key in clear text. For other
// hosts, it reads the proxy from the environment, like the standard
// transport.
func sendOnce(r *http.Request) (*url.URL, error) {
	if attempts, ok := r.Context().Value(attemptsKey{}).(*atomic.Int32); ok && attempts.Add(1) > 1 {
		return nil, errSecondAttempt
	}
	if r.URL.Scheme == "http" || isLoopbackIP(r.URL.Hostname()) {
		return nil, nil
	}
	return http.ProxyFromEnvironment(r)
}

func refuseRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
