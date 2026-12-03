package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrUnsafeURL means a URL typed into the backoffice may not be fetched by the
// server: not https, or it points at a private or internal address.
var ErrUnsafeURL = errors.New("url must be https and public")

// safeHTTPClient returns a client for fetching URLs an admin typed (audio
// files to check, evaluation photos). It refuses non-https URLs and, at
// connect time and for every redirect, any address that is loopback, private,
// link-local or unspecified, so the backoffice cannot be used to reach the
// server's own network.
func safeHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil {
					return nil, err
				}
				for _, ip := range ips {
					if !publicIP(ip.IP) {
						return nil, ErrUnsafeURL
					}
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
			},
			TLSHandshakeTimeout: 5 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" {
				return ErrUnsafeURL
			}
			return nil
		},
	}
}

func publicIP(ip net.IP) bool {
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast())
}

func checkHTTPSURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil, ErrUnsafeURL
	}
	return u, nil
}

// AudioChecker verifies that an audio URL typed into the backoffice is
// reachable and is audio.
type AudioChecker interface {
	Check(ctx context.Context, rawURL string) error
}

type httpAudioChecker struct{ client *http.Client }

// NewHTTPAudioChecker is the production checker: a HEAD request through the
// safe client, expecting 2xx and an audio content type.
func NewHTTPAudioChecker() AudioChecker {
	return httpAudioChecker{client: safeHTTPClient(8 * time.Second)}
}

func (c httpAudioChecker) Check(ctx context.Context, rawURL string) error {
	u, err := checkHTTPSURL(rawURL)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.HasPrefix(ct, "audio/") && !strings.HasPrefix(ct, "application/octet-stream") && !strings.HasPrefix(ct, "video/mp4") {
		return fmt.Errorf("not audio (%s)", ct)
	}
	return nil
}
