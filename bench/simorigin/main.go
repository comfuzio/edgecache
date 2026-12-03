// simorigin is a stand-in for a typical CMS / news site, used by the
// benchmarks. Every HTML page costs what a real dynamic page costs: a database
// wait plus real CPU work to render, with a limited worker pool (like a Node,
// PHP-FPM or Python app server). Requests beyond the pool queue up.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var (
	addr      = flag.String("addr", ":8081", "listen address")
	pages     = flag.Int("pages", 500, "number of article pages")
	dbWait    = flag.Duration("db", 25*time.Millisecond, "simulated database time per page")
	cpuRounds = flag.Int("cpu", 80000, "sha256 rounds per page (simulated template CPU work)")
	workers   = flag.Int("workers", 16, "max pages rendered at the same time")

	pool     chan struct{}
	requests atomic.Int64
	down     atomic.Bool
	articles []string
	css, js  []byte
	images   [20][]byte
)

// text makes size bytes of varied text from a 400-word vocabulary. It
// compresses about 3x with gzip, like real article HTML, CSS and JS (a
// repeated sentence would compress ~100x and flatter the cache).
func text(r *rand.Rand, size int, sep string) string {
	vocab := make([]string, 400)
	for i := range vocab {
		b := make([]byte, 3+r.IntN(8))
		for j := range b {
			b[j] = "abcdefghijklmnopqrstuvwxyz"[r.IntN(26)]
		}
		vocab[i] = string(b)
	}
	var sb strings.Builder
	for sb.Len() < size {
		sb.WriteString(vocab[r.IntN(len(vocab))])
		sb.WriteString(sep)
		if r.IntN(12) == 0 {
			fmt.Fprintf(&sb, "%d%s", r.IntN(100000), sep)
		}
	}
	return sb.String()
}

func main() {
	flag.Parse()
	pool = make(chan struct{}, *workers)
	r := rand.New(rand.NewPCG(1, 2))
	articles = make([]string, *pages+1)
	for i := range articles {
		articles[i] = text(r, 48<<10, " ") // ~48 KB of article text
	}
	css = []byte(text(r, 80<<10, "{margin:0}\n")) // ~80 KB
	js = []byte(text(r, 250<<10, "();\n"))        // ~250 KB
	for i := range images {
		images[i] = make([]byte, 120<<10) // incompressible, like a real JPEG
		for j := range images[i] {
			images[i][j] = byte(rand.IntN(256))
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/__origin/stats", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]int64{"requests": requests.Load()})
	})
	mux.HandleFunc("/__origin/reset", func(w http.ResponseWriter, r *http.Request) { requests.Store(0) })
	mux.HandleFunc("/__origin/down", func(w http.ResponseWriter, r *http.Request) {
		down.Store(r.URL.Query().Get("on") == "1")
	})
	mux.HandleFunc("/", counted(page))
	mux.HandleFunc("/sitemap.xml", counted(sitemap))
	mux.HandleFunc("/static/app.css", counted(static(css, "text/css")))
	mux.HandleFunc("/static/app.js", counted(static(js, "text/javascript")))
	mux.HandleFunc("/img/", counted(image))
	log.Printf("simorigin on %s: %d pages, db=%s, cpu=%d rounds, %d workers", *addr, *pages, *dbWait, *cpuRounds, *workers)
	log.Fatal(http.ListenAndServe(*addr, mux))
}

func counted(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if down.Load() {
			http.Error(w, "origin down", http.StatusServiceUnavailable)
			return
		}
		h(w, r)
	}
}

func page(w http.ResponseWriter, r *http.Request) {
	n := 0
	if rest, ok := strings.CutPrefix(r.URL.Path, "/news/"); ok {
		v, err := strconv.Atoi(rest)
		if err != nil || v < 1 || v > *pages {
			http.NotFound(w, r)
			return
		}
		n = v
	} else if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	pool <- struct{}{} // wait for a free worker, like a real app server
	defer func() { <-pool }()

	time.Sleep(*dbWait)
	sum := sha256.Sum256([]byte(r.URL.Path))
	for range *cpuRounds {
		sum = sha256.Sum256(sum[:])
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Typical CMS header on public pages: "always ask me again".
	w.Header().Set("Cache-Control", "no-cache, must-revalidate, max-age=0")
	fmt.Fprintf(w, `<!doctype html><html><head><title>Article %d</title><link rel="stylesheet" href="/static/app.css"></head><body>`, n)
	fmt.Fprintf(w, `<h1>Article %d</h1><p>render %x</p><article>%s</article>`, n, sum[:4], articles[n])
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(w, `<a href="/news/%d">Related %d</a> `, (n+i)%*pages+1, i)
	}
	fmt.Fprint(w, `<script src="/static/app.js"></script></body></html>`)
}

func sitemap(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/xml")
	fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><urlset>`)
	for i := 1; i <= *pages; i++ {
		fmt.Fprintf(w, `<url><loc>http://%s/news/%d</loc></url>`, r.Host, i)
	}
	fmt.Fprint(w, `</urlset>`)
}

func static(body []byte, ct string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "public, max-age=31536000")
		w.Write(body)
	}
}

func image(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/img/"), ".jpg"))
	if err != nil || n < 0 || n >= len(images) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "public, max-age=31536000")
	w.Write(images[n])
}
