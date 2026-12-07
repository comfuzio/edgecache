// Package badurl changes the status Go's HTTP server gives requests whose
// path has a broken %-escape ("/news/%E0%A4%A"). The server refuses those
// before any handler runs, with a canned "400 Bad Request". Scanners and old
// links produce them all day; a site usually wants them to look like any
// other missing page (404), which is what nginx-fronted sites answered.
//
// The listener keeps the tail of what each connection read, and when the
// server writes its canned 400 it checks the last request line: only a bad
// escape turns the answer into the configured status.
package badurl

import (
	"bytes"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

const keep = 8 << 10 // bytes of each connection's input kept for the check

const errorHeaders = "\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n"

var canned400 = []byte("HTTP/1.1 400 Bad Request" + errorHeaders + "400 Bad Request")

// Listen wraps ln so bad-escape requests get status (0 or 400 = unchanged).
func Listen(ln net.Listener, status int) net.Listener {
	if status == 0 || status == http.StatusBadRequest {
		return ln
	}
	text := strconv.Itoa(status) + " " + http.StatusText(status)
	return &listener{Listener: ln, reply: []byte("HTTP/1.1 " + text + errorHeaders + text)}
}

type listener struct {
	net.Listener
	reply []byte
}

func (l *listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &conn{Conn: c, reply: l.reply}, nil
}

type conn struct {
	net.Conn
	reply []byte
	mu    sync.Mutex
	tail  []byte
}

func (c *conn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.mu.Lock()
		c.tail = append(c.tail, b[:n]...)
		if len(c.tail) > keep {
			c.tail = append(c.tail[:0], c.tail[len(c.tail)-keep:]...)
		}
		c.mu.Unlock()
	}
	return n, err
}

func (c *conn) Write(b []byte) (int, error) {
	if bytes.Equal(b, canned400) {
		c.mu.Lock()
		bad := badEscape(c.tail)
		c.mu.Unlock()
		if bad {
			if _, err := c.Conn.Write(c.reply); err != nil {
				return 0, err
			}
			return len(b), nil
		}
	}
	return c.Conn.Write(b)
}

// badEscape reports whether the last request line in data has a path Go
// refuses for a broken %-escape.
func badEscape(data []byte) bool {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		method, rest, ok := strings.Cut(lines[i], " ")
		if !ok || method == "" || strings.ToUpper(method) != method {
			continue
		}
		uri, proto, ok := strings.Cut(rest, " ")
		if !ok || !strings.HasPrefix(proto, "HTTP/") {
			continue
		}
		_, err := url.ParseRequestURI(uri)
		return err != nil && strings.Contains(err.Error(), "invalid URL escape")
	}
	return false
}
