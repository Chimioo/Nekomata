package obs

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"time"
)

// CheckOutboundHost rejects DNS resolutions that touch private ranges.
// allowLoopback=true keeps local sidecars working (hook http, MCP
// streamable HTTP on 127.0.0.1/::1) while still blocking LAN/cloud-metadata
// (10/8, 172.16/12, 192.168/16, 169.254/16, ...). Providers and web_fetch
// use allowLoopback=false (vendor APIs are always public).
func CheckOutboundHost(ctx context.Context, host string, allowLoopback bool) error {
	if host == "" {
		return fmt.Errorf("empty host denied")
	}
	if ip := net.ParseIP(host); ip != nil {
		return checkIP(ip, allowLoopback)
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(lctx, host)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", host, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("resolve %s: no addresses", host)
	}
	for _, ip := range ips {
		if err := checkIP(ip.IP, allowLoopback); err != nil {
			return err
		}
	}
	return nil
}

func checkIP(ip net.IP, allowLoopback bool) error {
	if ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return fmt.Errorf("private network address denied (SSRF protection)")
	}
	if ip.IsLoopback() {
		if !allowLoopback {
			return fmt.Errorf("private network address denied (SSRF protection)")
		}
		return nil
	}
	if ip.IsPrivate() {
		return fmt.Errorf("private network address denied (SSRF protection)")
	}
	return nil
}

// PinnedDialer resolves once, validates every answer, and dials the first
// public IP literally. Pinning the connection to the validated IP closes the
// check-then-use DNS-rebinding window; SNI/Host still carry the original name
// so TLS and virtual hosts keep working.
func PinnedDialer(allowLoopback bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if ip := net.ParseIP(host); ip != nil {
			if err := checkIP(ip, allowLoopback); err != nil {
				return nil, err
			}
			return d.DialContext(ctx, network, addr)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		var first net.IP
		for _, a := range ips {
			if err := checkIP(a.IP, allowLoopback); err != nil {
				return nil, err
			}
			if first == nil {
				first = a.IP
			}
		}
		if first == nil {
			return nil, fmt.Errorf("resolve %s: no addresses", host)
		}
		return d.DialContext(ctx, network, net.JoinHostPort(first.String(), port))
	}
}

// NewSSRFClient returns an http.Client that validates the request host before
// send, pins the dial to a validated IP, and re-validates redirect targets.
func NewSSRFClient(timeout time.Duration, allowLoopback bool) *http.Client {
	tr := &http.Transport{
		DialContext:           PinnedDialer(allowLoopback),
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			if err := CheckOutboundHost(req.Context(), req.URL.Hostname(), allowLoopback); err != nil {
				return err
			}
			return nil
		},
	}
}

// GuardedClient wraps an existing client with pre-send host validation.
// Pinned dialing only applies when we construct the transport; for injected
// clients (tests, custom transports) this at least keeps the resolve-time
// check so private hosts never reach Do.
func GuardedDo(c *http.Client, req *http.Request, allowLoopback bool) (*http.Response, error) {
	if err := CheckOutboundHost(req.Context(), req.URL.Hostname(), allowLoopback); err != nil {
		return nil, err
	}
	doer := c
	if doer == nil {
		doer = http.DefaultClient
	}
	if doer.CheckRedirect == nil {
		clone := *doer
		clone.CheckRedirect = func(r *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			return CheckOutboundHost(r.Context(), r.URL.Hostname(), allowLoopback)
		}
		doer = &clone
	}
	_ = tls.VersionTLS12
	return doer.Do(req)
}
