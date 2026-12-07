package proxy

import (
	"mime"
	"net/http"
	"strings"
)

// pageRef names one cached page: how to fetch it again and which version.
type pageRef struct {
	scheme, host, pq string
	// variant is the Cookie header holding only the site's vary cookies
	// ("lang=en"), or "" for the default version.
	variant string
}

// key is the cache key. Versions of a page share its key as a prefix
// ("https://h/p#lang=en"), so purging a URL can reach all of them.
func (r pageRef) key() string {
	k := r.scheme + "://" + r.host + r.pq
	if r.variant != "" {
		k += "#" + r.variant
	}
	return k
}

const maxVaryValue = 64

// variantOf builds the version of the page a request asks for from the
// site's vary cookies. ok is false when a vary cookie carries a value we
// won't key on (too long, odd characters): such requests are passed through
// instead of minting cache entries.
func (s *site) variantOf(r *http.Request) (variant string, ok bool) {
	if len(s.varyCookies) == 0 {
		return "", true
	}
	var parts []string
	for _, name := range s.varyCookies {
		for _, c := range r.Cookies() {
			if !strings.EqualFold(c.Name, name) {
				continue
			}
			if c.Value == "" {
				break
			}
			if !safeVaryValue(c.Value) {
				return "", false
			}
			parts = append(parts, name+"="+c.Value)
			break
		}
	}
	return strings.Join(parts, "; "), true
}

func safeVaryValue(v string) bool {
	if len(v) > maxVaryValue {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func (s *site) isVaryCookie(name string) bool {
	for _, v := range s.varyCookies {
		if strings.EqualFold(v, name) {
			return true
		}
	}
	return false
}

func isEventStream(h http.Header) bool {
	mt, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	return mt == "text/event-stream"
}
