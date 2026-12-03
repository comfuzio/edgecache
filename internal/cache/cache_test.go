package cache

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func entry(key string, size int) *Entry {
	now := time.Now()
	return &Entry{Key: key, Status: 200, Header: http.Header{}, Body: make([]byte, size), StoredAt: now, FreshUntil: now.Add(time.Minute)}
}

func TestSetGetDelete(t *testing.T) {
	c := New(1 << 20)
	c.Set(entry("a", 10))
	if c.Get("a") == nil {
		t.Fatal("missing a")
	}
	if !c.Delete("a") || c.Get("a") != nil {
		t.Fatal("delete failed")
	}
	if c.Stats().UsedBytes != 0 {
		t.Fatalf("used bytes leaked: %d", c.Stats().UsedBytes)
	}
}

func TestEvictsWithinBudget(t *testing.T) {
	c := New(1 << 20)
	for i := range 500 {
		c.Set(entry(fmt.Sprint("k", i), 10_000))
	}
	if s := c.Stats(); s.UsedBytes > s.MaxBytes || s.Evictions == 0 {
		t.Fatalf("over budget or no evictions: %+v", s)
	}
}

func TestRefusesHugeObject(t *testing.T) {
	c := New(1 << 20)
	if c.Set(entry("big", 600_000)) {
		t.Fatal("stored an entry larger than a quarter of the budget")
	}
}

func TestDeletePrefix(t *testing.T) {
	c := New(1 << 20)
	c.Set(entry("https://s/news/1", 1))
	c.Set(entry("https://s/news/2", 1))
	c.Set(entry("https://s/about", 1))
	if n := c.DeletePrefix("https://s/news/"); n != 2 {
		t.Fatalf("purged %d, want 2", n)
	}
}

func TestWriteGzipAnd304(t *testing.T) {
	body := []byte(strings.Repeat("hello edgecache ", 200))
	e := entry("x", 0)
	e.Body, e.Gzip, e.ETag = body, Compress(body), ETagFor(body)
	e.Header.Set("Content-Type", "text/html")

	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Encoding", "gzip, br")
	w := httptest.NewRecorder()
	Write(w, r, e, "HIT")
	if w.Header().Get("Content-Encoding") != "gzip" || w.Body.Len() >= len(body) {
		t.Fatal("expected gzip body")
	}

	r = httptest.NewRequest("GET", "/", nil)
	r.Header.Set("If-None-Match", e.ETag)
	w = httptest.NewRecorder()
	Write(w, r, e, "HIT")
	if w.Code != http.StatusNotModified {
		t.Fatalf("got %d, want 304", w.Code)
	}
}

func TestAcceptsGzip(t *testing.T) {
	for in, want := range map[string]bool{"gzip": true, "br, gzip;q=0.5": true, "gzip;q=0": false, "identity": false, "*": true} {
		if AcceptsGzip(in) != want {
			t.Errorf("AcceptsGzip(%q) != %v", in, want)
		}
	}
}
