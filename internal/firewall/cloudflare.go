package firewall

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// cloudflareDefault is Cloudflare's published edge ranges, built in so the
// firewall works offline. In Cloudflare-only mode they are refreshed daily
// from cloudflare.com/ips-v4 and /ips-v6.
var cloudflareDefault = []string{
	"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22",
	"141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20",
	"197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13",
	"104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
	"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32",
	"2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
}

func (f *Firewall) refreshCloudflare(ctx context.Context, logf func(string, ...any)) {
	client := &http.Client{Timeout: 10 * time.Second}
	var all []netip.Prefix
	for _, u := range f.cfRefreshURL {
		list, err := fetchRanges(ctx, client, u)
		if err != nil {
			logf("cloudflare ranges refresh failed, keeping current list", "url", u, "err", err)
			return
		}
		all = append(all, list...)
	}
	// Sanity check before swapping: a captive portal or truncated answer must
	// never shrink the list to nothing and lock everyone out.
	if len(all) < 10 {
		logf("cloudflare ranges refresh returned too few ranges, keeping current list", "count", len(all))
		return
	}
	f.cf.Store(&all)
	logf("cloudflare ranges refreshed", "count", len(all))
}

func fetchRanges(ctx context.Context, client *http.Client, u string) ([]netip.Prefix, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	var out []netip.Prefix
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 64<<10))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		p, err := netip.ParsePrefix(line)
		if err != nil {
			return nil, fmt.Errorf("bad range %q", line)
		}
		out = append(out, p.Masked())
	}
	return out, sc.Err()
}
