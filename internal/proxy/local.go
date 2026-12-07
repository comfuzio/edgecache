package proxy

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/comfuzio/edgecache/internal/config"
	"github.com/comfuzio/edgecache/internal/firewall"
)

// staticDir serves one URL prefix from a local folder.
type staticDir struct {
	prefix       string
	hosts        map[string]bool // nil = every host
	root         *os.Root        // confines every open to the folder (no ../, no symlinks out)
	cacheControl string
}

func newStaticDirs(dirs []config.StaticDir) ([]*staticDir, error) {
	var out []*staticDir
	for _, d := range dirs {
		root, err := os.OpenRoot(d.Dir)
		if err != nil {
			return nil, fmt.Errorf("static_dirs %s: %w", d.Prefix, err)
		}
		sd := &staticDir{prefix: d.Prefix, root: root,
			cacheControl: "public, max-age=" + strconv.FormatInt(int64(d.MaxAge.Seconds()), 10)}
		if d.Immutable {
			sd.cacheControl += ", immutable"
		}
		if len(d.Hosts) > 0 {
			sd.hosts = map[string]bool{}
			for _, h := range d.Hosts {
				sd.hosts[h] = true
			}
		}
		out = append(out, sd)
	}
	return out, nil
}

// serveLocal answers requests under a static_dirs prefix from the folder.
// The origin never sees them; files that don't exist are a 404 here.
func (p *Proxy) serveLocal(w http.ResponseWriter, r *http.Request) bool {
	if len(p.static) == 0 {
		return false
	}
	var sd *staticDir
	for _, d := range p.static {
		if strings.HasPrefix(r.URL.Path, d.prefix) && (d.hosts == nil || d.hosts[hostOnly(r.Host)]) {
			sd = d
			break
		}
	}
	if sd == nil {
		return false
	}
	h := w.Header()
	h.Set("X-Cache", "LOCAL")
	p.addSecurityHeaders(h)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return true
	}
	// path.Clean on an absolute path cannot climb above "/"; os.Root refuses
	// anything that would leave the folder anyway.
	name := strings.TrimPrefix(path.Clean(r.URL.Path), strings.TrimSuffix(sd.prefix, "/"))
	name = strings.TrimPrefix(name, "/")
	if name == "" || name == "." || strings.HasSuffix(r.URL.Path, "/") {
		http.NotFound(w, r) // no folder listings
		return true
	}
	f, err := sd.root.Open(name)
	if err != nil {
		// Missing, unreadable or outside the folder: all look the same.
		http.NotFound(w, r)
		return true
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return true
	}
	h.Set("Cache-Control", sd.cacheControl)
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
	return true
}

func (p *Proxy) closeStatic() {
	for _, d := range p.static {
		d.root.Close()
	}
}

// appsecAll says whether the WAF sees every request, cache hits included.
func (p *Proxy) appsecAll() bool { return p.CrowdSec.AppSecAll() }

// appsecBlocks asks the CrowdSec AppSec WAF about r and answers the visitor
// itself when it says block (and the site's firewall is enforcing). Errors
// let the request through.
func (p *Proxy) appsecBlocks(w http.ResponseWriter, r *http.Request, s *site, d firewall.Decision) bool {
	if !p.CrowdSec.AppSecEnabled() {
		return false
	}
	v, err := p.CrowdSec.Check(r, d.ClientIP)
	if err != nil {
		p.logAppSec(err)
		return false
	}
	if !v.Block {
		return false
	}
	nd := s.fw.Block(r, d, v.Status, "appsec")
	if nd.Allowed {
		return false // log mode
	}
	http.Error(w, http.StatusText(v.Status), v.Status)
	return true
}

// logAppSec reports AppSec failures at most once a minute.
func (p *Proxy) logAppSec(err error) {
	now := time.Now().Unix()
	if last := p.appsecLogged.Load(); now-last < 60 || !p.appsecLogged.CompareAndSwap(last, now) {
		return
	}
	if p.Logf != nil {
		p.Logf("crowdsec appsec failed; letting requests through", "err", err)
	}
}

// flushWriter flushes after every write, so events reach the visitor as
// the origin sends them.
type flushWriter struct {
	w  io.Writer
	rc *http.ResponseController
}

func (f flushWriter) Write(b []byte) (int, error) {
	n, err := f.w.Write(b)
	if err == nil {
		err = f.rc.Flush()
		if errors.Is(err, http.ErrNotSupported) {
			err = nil
		}
	}
	return n, err
}
