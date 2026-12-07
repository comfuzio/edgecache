// ecbench runs the EdgeCache benchmark suite: the same traffic against the
// origin directly and through EdgeCache, then writes a Markdown and JSON report.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	direct = flag.String("direct", "http://origin:8081", "origin base URL")
	cached = flag.String("cached", "http://edgecache:8080", "EdgeCache base URL")
	nginx  = flag.String("nginx", "http://nginx:8090", "tuned nginx proxy_cache base URL (empty = skip)")
	admin  = flag.String("admin", "http://edgecache:9090", "EdgeCache admin URL")
	token  = flag.String("token", "bench", "EdgeCache admin token")
	pages  = flag.Int("pages", 500, "pages the origin has")
	dur    = flag.Duration("d", 15*time.Second, "duration of each run")
	outDir = flag.String("out", "/out", "where to write results.md and results.json")
	note   = flag.String("note", "", "setup description for the report")
)

type Result struct {
	Scenario    string           `json:"scenario"`
	Target      string           `json:"target"`
	Concurrency int              `json:"concurrency"`
	Requests    int64            `json:"requests"`
	Errors      int64            `json:"errors"`
	RPS         float64          `json:"rps"`
	P50         float64          `json:"p50_ms"`
	P90         float64          `json:"p90_ms"`
	P99         float64          `json:"p99_ms"`
	Max         float64          `json:"max_ms"`
	AvgBytes    int64            `json:"avg_bytes"`
	XCache      map[string]int64 `json:"x_cache,omitempty"`
	OriginReqs  int64            `json:"origin_requests"`
}

type pathFn func(r *rand.Rand, z *rand.Zipf) string

func main() {
	flag.Parse()
	log.SetFlags(log.Ltime)
	waitUp(*direct + "/__origin/stats")
	waitUp(*admin + "/healthz")
	waitWarm()
	if *nginx != "" {
		waitUp(*nginx + "/")
		warmNginx()
	}

	var results []Result
	add := func(r Result) {
		log.Printf("%-34s %-9s c=%-4d %9.0f req/s  p50 %7.2fms  p99 %8.2fms  err %d  origin %d",
			r.Scenario, r.Target, r.Concurrency, r.RPS, r.P50, r.P99, r.Errors, r.OriginReqs)
		results = append(results, r)
	}
	// caches runs a scenario through EdgeCache and (if set) nginx.
	caches := func(name string, conc int, fn pathFn, d time.Duration) {
		add(run(name, "edgecache", *cached, conc, fn, d))
		if *nginx != "" {
			add(run(name, "nginx", *nginx, conc, fn, d))
		}
	}
	both := func(name string, conc int, fn pathFn, d time.Duration) {
		add(run(name, "direct", *direct, conc, fn, d))
		caches(name, conc, fn, d)
	}

	zipfPage := func(r *rand.Rand, z *rand.Zipf) string { return fmt.Sprintf("/news/%d", z.Uint64()+1) }
	staticMix := func(r *rand.Rand, z *rand.Zipf) string {
		switch n := r.Intn(10); {
		case n < 2:
			return "/static/app.css"
		case n < 4:
			return "/static/app.js"
		default:
			return fmt.Sprintf("/img/%d.jpg", r.Intn(20))
		}
	}

	// 1. Article pages, popular-heavy (Zipf) traffic like a real news site.
	for _, c := range []int{10, 50, 200} {
		both("Pages (Zipf over 500)", c, zipfPage, *dur)
	}
	// 2. Static files (CSS, JS, images).
	both("Static files", 100, staticMix, *dur)

	// 3. Cold cache: everything purged, warmer gets no head start.
	purgeAll()
	add(run("Cold cache, first 15s", "edgecache", *cached, 200, zipfPage, *dur))

	// 4. Thundering herd: 1000 visitors ask for one uncached page at once.
	purgeAll()
	add(herd(1000, "edgecache", *cached, fmt.Sprintf("/news/%d", *pages)))
	if *nginx != "" {
		// nginx can't be purged; a query string it has never seen is a fresh key.
		add(herd(1000, "nginx", *nginx, fmt.Sprintf("/news/%d?herd=%d", *pages, time.Now().UnixNano())))
	}

	// 5. Origin down for longer than the page TTL, so cached copies expire
	// during the outage and must be served stale. Re-warm first: the herd
	// step purged everything.
	adminReq("POST", "/warm", nil)
	time.Sleep(10 * time.Second)
	setDown(true)
	both("Origin down (503) for 25s", 50, zipfPage, 25*time.Second)
	setDown(false)

	// 6. Cache-busting attempts.
	caches("Bust with random utm_source", 50, func(r *rand.Rand, z *rand.Zipf) string {
		return fmt.Sprintf("/news/%d?utm_source=%d", z.Uint64()+1, r.Int63())
	}, 10*time.Second)
	caches("Bust with random ?x=", 50, func(r *rand.Rand, z *rand.Zipf) string {
		return fmt.Sprintf("/news/%d?x=%d", z.Uint64()+1, r.Int63())
	}, 10*time.Second)

	write(results)
}

func run(scenario, target, base string, conc int, next pathFn, d time.Duration) Result {
	resetOrigin()
	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			MaxIdleConns: conc * 2, MaxIdleConnsPerHost: conc * 2, MaxConnsPerHost: conc,
			DisableCompression: true, IdleConnTimeout: time.Minute,
		},
	}
	defer client.CloseIdleConnections()

	type worker struct {
		lat    []time.Duration
		errs   int64
		bytes  int64
		xcache map[string]int64
	}
	ws := make([]*worker, conc)
	deadline := time.Now().Add(d)
	start := time.Now()
	var wg sync.WaitGroup
	for i := range ws {
		w := &worker{xcache: map[string]int64{}}
		ws[i] = w
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			r := rand.New(rand.NewSource(seed))
			z := rand.NewZipf(r, 1.1, 1, uint64(*pages-1))
			for time.Now().Before(deadline) {
				req, _ := http.NewRequest(http.MethodGet, base+next(r, z), nil)
				req.Header.Set("Accept-Encoding", "gzip") // like every browser
				req.Header.Set("User-Agent", "ecbench/1.0")
				t0 := time.Now()
				resp, err := client.Do(req)
				if err != nil {
					w.errs++
					w.lat = append(w.lat, time.Since(t0))
					continue
				}
				n, _ := io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				w.lat = append(w.lat, time.Since(t0))
				w.bytes += n
				if resp.StatusCode >= 400 {
					w.errs++
				}
				if xc := resp.Header.Get("X-Cache"); xc != "" {
					w.xcache[xc]++
				}
			}
		}(int64(i) + time.Now().UnixNano())
	}
	wg.Wait()
	elapsed := time.Since(start)

	res := Result{Scenario: scenario, Target: target, Concurrency: conc, XCache: map[string]int64{}}
	var all []time.Duration
	var bytes int64
	for _, w := range ws {
		all = append(all, w.lat...)
		res.Errors += w.errs
		bytes += w.bytes
		for k, v := range w.xcache {
			res.XCache[k] += v
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	res.Requests = int64(len(all))
	res.RPS = float64(len(all)) / elapsed.Seconds()
	if len(all) > 0 {
		pct := func(p float64) float64 { return ms(all[min(len(all)-1, int(float64(len(all))*p))]) }
		res.P50, res.P90, res.P99, res.Max = pct(0.50), pct(0.90), pct(0.99), ms(all[len(all)-1])
		res.AvgBytes = bytes / int64(len(all))
	}
	res.OriginReqs = originRequests()
	return res
}

// herd fires n requests for the same uncached page at the same instant.
func herd(n int, target, base, path string) Result {
	resetOrigin()
	client := &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: n, MaxConnsPerHost: n}}
	var wg sync.WaitGroup
	var mu sync.Mutex
	lat := make([]time.Duration, 0, n)
	var errs int64
	gate := make(chan struct{})
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			t0 := time.Now()
			req, _ := http.NewRequest(http.MethodGet, base+path, nil)
			req.Header.Set("Accept-Encoding", "gzip")
			resp, err := client.Do(req)
			d := time.Since(t0)
			mu.Lock()
			defer mu.Unlock()
			lat = append(lat, d)
			if err != nil {
				errs++
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 {
				errs++
			}
		}()
	}
	start := time.Now()
	close(gate)
	wg.Wait()
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	return Result{
		Scenario: fmt.Sprintf("Thundering herd (%d at once)", n), Target: target, Concurrency: n,
		Requests: int64(n), Errors: errs, RPS: float64(n) / time.Since(start).Seconds(),
		P50: ms(lat[n/2]), P90: ms(lat[n*9/10]), P99: ms(lat[n*99/100]), Max: ms(lat[n-1]),
		OriginReqs: originRequests(),
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func waitUp(u string) {
	for i := 0; ; i++ {
		if resp, err := http.Get(u); err == nil {
			resp.Body.Close()
			return
		}
		if i > 120 {
			log.Fatalf("%s never came up", u)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func adminReq(method, path string, body any) map[string]any {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, *admin+path, rd)
	req.Header.Set("Authorization", "Bearer "+*token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Fatalf("admin %s: %v", path, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return out
}

func waitWarm() {
	log.Printf("waiting for EdgeCache to warm %d pages from the sitemap...", *pages)
	for i := 0; i < 240; i++ {
		if w, ok := adminReq("GET", "/stats", nil)["warm"].(map[string]any); ok {
			log.Printf("warm-up done: %v pages in %v", w["warmed"], w["duration"])
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	log.Fatal("warm-up never finished")
}

// warmNginx requests every page and static file once, as EdgeCache's sitemap
// warmer does for it, so both caches start full.
func warmNginx() {
	log.Printf("warming nginx with %d pages...", *pages)
	paths := []string{"/", "/static/app.css", "/static/app.js"}
	for i := range 20 {
		paths = append(paths, fmt.Sprintf("/img/%d.jpg", i))
	}
	for i := 1; i <= *pages; i++ {
		paths = append(paths, fmt.Sprintf("/news/%d", i))
	}
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for _, p := range paths {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			if resp, err := http.Get(*nginx + p); err == nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}()
	}
	wg.Wait()
}

func purgeAll() { adminReq("POST", "/purge", map[string]bool{"all": true}) }

func resetOrigin() {
	if resp, err := http.Get(*direct + "/__origin/reset"); err == nil {
		resp.Body.Close()
	}
}

func setDown(on bool) {
	v := "0"
	if on {
		v = "1"
	}
	if resp, err := http.Get(*direct + "/__origin/down?on=" + v); err == nil {
		resp.Body.Close()
	}
}

func originRequests() int64 {
	resp, err := http.Get(*direct + "/__origin/stats")
	if err != nil {
		return -1
	}
	defer resp.Body.Close()
	var s struct{ Requests int64 }
	json.NewDecoder(resp.Body).Decode(&s)
	return s.Requests // the stats endpoint itself is not counted
}

func write(results []Result) {
	os.MkdirAll(*outDir, 0o755)
	j, _ := json.MarshalIndent(results, "", "  ")
	os.WriteFile(filepath.Join(*outDir, "results.json"), j, 0o644)

	var b strings.Builder
	fmt.Fprintf(&b, "# EdgeCache benchmark results\n\n%s\n\nRun: %s\n\n", *note, time.Now().UTC().Format("2006-01-02 15:04 UTC"))
	b.WriteString("| Scenario | Target | Conc. | Req/s | p50 ms | p90 ms | p99 ms | Errors | Avg bytes | Origin reqs | X-Cache |\n")
	b.WriteString("|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---|\n")
	for _, r := range results {
		var xc []string
		for k, v := range r.XCache {
			xc = append(xc, fmt.Sprintf("%s %d", k, v))
		}
		sort.Strings(xc)
		fmt.Fprintf(&b, "| %s | %s | %d | %.0f | %.2f | %.2f | %.2f | %d | %d | %d | %s |\n",
			r.Scenario, r.Target, r.Concurrency, r.RPS, r.P50, r.P90, r.P99, r.Errors, r.AvgBytes, r.OriginReqs, strings.Join(xc, ", "))
	}
	os.WriteFile(filepath.Join(*outDir, "results.md"), []byte(b.String()), 0o644)
	fmt.Println(b.String())
}
