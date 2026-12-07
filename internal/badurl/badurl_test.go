package badurl

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"testing"
)

func serve(t *testing.T, status int) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })}
	go srv.Serve(Listen(ln, status))
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

func status(t *testing.T, addr, requestLine string) string {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte(requestLine + "\r\nHost: x\r\n\r\n"))
	line, _ := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSpace(line)
}

func TestBadEscapeGets404(t *testing.T) {
	addr := serve(t, 404)
	if got := status(t, addr, "GET /news/%E0%A4%A HTTP/1.1"); got != "HTTP/1.1 404 Not Found" {
		t.Fatalf("bad escape: %q", got)
	}
	if got := status(t, addr, "GET /news/%zz HTTP/1.1"); got != "HTTP/1.1 404 Not Found" {
		t.Fatalf("bad escape: %q", got)
	}
	// Other malformed requests keep their 400.
	if got := status(t, addr, "GET /ok HTTP/9.9"); !strings.Contains(got, "400") && !strings.Contains(got, "505") {
		t.Fatalf("bad version: %q", got)
	}
	if got := status(t, addr, "GET /fine%20page HTTP/1.1"); got != "HTTP/1.1 200 OK" {
		t.Fatalf("good request: %q", got)
	}
	// Keep-alive: a good request, then a bad one on the same connection.
	c, _ := net.Dial("tcp", addr)
	defer c.Close()
	c.Write([]byte("GET /a HTTP/1.1\r\nHost: x\r\n\r\nGET /%zz HTTP/1.1\r\nHost: x\r\n\r\n"))
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("first: %v %v", resp, err)
	}
	resp.Body.Close()
	resp, err = http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != 404 {
		t.Fatalf("second: %v %v", resp, err)
	}
}

func TestStatus400LeavesListenerAlone(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	if Listen(ln, 400) != ln || Listen(ln, 0) != ln {
		t.Fatal("listener wrapped for 400/0")
	}
}
