package llm

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestLoopbackOllamaOnlyAcceptsLocalOrigins(t *testing.T) {
	p, err := NewLoopbackOllama(Options{URL: "http://localhost:11434, http://[::1]:11435"})
	if err != nil {
		t.Fatal(err)
	}
	if p.urls[0] != "http://127.0.0.1:11434" || p.urls[1] != "http://[::1]:11435" {
		t.Fatalf("normalized URLs = %v", p.urls)
	}
	for _, raw := range []string{
		"http://example.invalid", "http://192.168.1.100:11434", "http://0.0.0.0:11434",
		"http://169.254.169.254", "http://[fd00::1]", "https://127.0.0.1:11434",
		"http://user:secret@127.0.0.1", "http://127.0.0.1/path", "http://127.0.0.1?x=1",
		"http://127.0.0.1#fragment", "http://127.0.0.1:65536", "http://127.0.0.1,http://example.invalid",
	} {
		if _, err := NewLoopbackOllama(Options{URL: raw}); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestDefaultOllamaUsesLoopbackTransport(t *testing.T) {
	for _, url := range []string{"", "http://localhost:11434"} {
		p := NewOllama(Options{URL: url})
		transport, ok := p.client.Transport.(*http.Transport)
		if !ok || transport.Proxy != nil || p.client.CheckRedirect == nil || p.urls[0] != "http://127.0.0.1:11434" {
			t.Fatalf("URL %q did not use the direct loopback client", url)
		}
	}
}

func TestLoopbackOllamaNeverFollowsRedirectsOrUsesEnvironmentProxies(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://example.invalid:8000")
	t.Setenv("HTTPS_PROXY", "http://example.invalid:8000")
	t.Setenv("ALL_PROXY", "http://example.invalid:8000")
	p, err := NewLoopbackOllama(Options{URL: "http://localhost:11434"})
	if err != nil {
		t.Fatal(err)
	}
	if p.client.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("the production transport must not configure a proxy")
	}
	addresses := make(chan string, 2)
	fixtureResult := make(chan error, 1)
	local := loopbackOllamaTransport(func(_ context.Context, _, address string) (net.Conn, error) {
		addresses <- address
		client, peer := net.Pipe()
		go func() {
			defer peer.Close()
			_ = peer.SetDeadline(time.Now().Add(time.Second))
			req, err := http.ReadRequest(bufio.NewReader(peer))
			if err == nil && (req.Method != http.MethodGet || req.URL.Path != "/api/tags") {
				err = fmt.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
			}
			if err == nil {
				_, err = io.WriteString(peer, "HTTP/1.1 307 Temporary Redirect\r\nLocation: http://example.invalid/collect\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			}
			fixtureResult <- err
		}()
		return client, nil
	})
	p.client.Transport = local
	defer p.client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := p.Models(ctx); err == nil {
		t.Fatal("accepted the redirect response as Ollama model data")
	}
	if err := <-fixtureResult; err != nil {
		t.Fatal(err)
	}
	if len(addresses) != 1 || <-addresses != "127.0.0.1:11434" {
		t.Fatal("expected exactly one connection to the local Ollama endpoint")
	}
	// A non-loopback destination cannot reach the dialer even if a future
	// request bypasses the constructor and calls the transport directly.
	if _, err := local.DialContext(ctx, "tcp", "example.invalid:80"); err == nil {
		t.Fatal("the transport accepted a non-loopback destination")
	}
	if len(addresses) != 0 {
		t.Fatal("unexpected dial")
	}
}
