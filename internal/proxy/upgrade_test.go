package proxy

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/comfuzio/edgecache/internal/cache"
	"github.com/comfuzio/edgecache/internal/config"
	"github.com/comfuzio/edgecache/internal/firewall"
)

// A WebSocket-style upgraded connection must outlive the server's
// ReadTimeout: dashboards and live pages keep sockets open for hours.
func TestUpgradedConnectionOutlivesReadTimeout(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		rw.Flush()
		io.Copy(conn, rw) // echo
	}))
	defer origin.Close()

	cfg := config.Defaults()
	cfg.Origin = origin.URL
	cfg.Firewall.RateLimitRPS = 0
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	fw, _ := firewall.New(cfg.Firewall, cfg.AllowedHosts)
	p, _ := New(cfg, cache.New(64<<20), fw, nil)
	srv := httptest.NewUnstartedServer(p)
	srv.Config.ReadTimeout = 300 * time.Millisecond
	srv.Config.ReadHeaderTimeout = 300 * time.Millisecond
	srv.Start()
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write([]byte("GET /ws HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n"))
	br := bufio.NewReader(conn)
	status, _ := br.ReadString('\n')
	if !strings.Contains(status, "101") {
		t.Fatalf("no upgrade: %q", status)
	}
	for {
		line, _ := br.ReadString('\n')
		if line == "\r\n" || line == "" {
			break
		}
	}
	time.Sleep(time.Second) // well past ReadTimeout
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write([]byte("ping\n")); err != nil {
		t.Fatalf("write after timeout: %v", err)
	}
	got, err := br.ReadString('\n')
	if err != nil || got != "ping\n" {
		t.Fatalf("upgraded connection died after ReadTimeout: %q %v", got, err)
	}
}
