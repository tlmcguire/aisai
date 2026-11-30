package llm

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// LoopbackOllama exposes only a loopback connection to a local Ollama daemon.
type LoopbackOllama struct {
	*OllamaProvider
}

// NewLoopbackOllama accepts HTTP origins on loopback IPs. It maps localhost
// directly to 127.0.0.1 and uses neither DNS, environment proxies, nor redirects.
func NewLoopbackOllama(opts Options) (*LoopbackOllama, error) {
	urls := splitURLs(opts.URL)
	for i, raw := range urls {
		normalized, err := loopbackOllamaURL(raw)
		if err != nil {
			return nil, err
		}
		urls[i] = normalized
	}
	opts.URL = strings.Join(urls, ",")
	p := NewOllama(opts)
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	p.client = &http.Client{
		Timeout: p.opts.Timeout, Transport: loopbackOllamaTransport(dialer.DialContext),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &LoopbackOllama{OllamaProvider: p}, nil
}

func loopbackOllamaURL(raw string) (string, error) {
	const invalid = "offline Ollama requires HTTP loopback origins without credentials, paths, or query parameters"
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return "", errors.New(invalid)
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	if !isLoopbackIP(host) {
		return "", errors.New(invalid)
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	value, err := strconv.ParseUint(port, 10, 16)
	if err != nil || value == 0 {
		return "", errors.New("offline Ollama requires a valid port")
	}
	return "http://" + net.JoinHostPort(host, port), nil
}

func isLoopbackIP(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Zone() == "" && ip.Unmap().IsLoopback()
}

func loopbackOllamaTransport(dial func(context.Context, string, string) (net.Conn, error)) *http.Transport {
	return &http.Transport{
		MaxIdleConns: 8, IdleConnTimeout: 90 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(address)
			if err != nil || !isLoopbackIP(host) {
				return nil, errors.New("offline Ollama refused a connection outside loopback")
			}
			return dial(ctx, network, address)
		},
	}
}
