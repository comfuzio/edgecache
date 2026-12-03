package assets

import (
	"bytes"
	"html"
	"regexp"
	"strings"
)

var (
	// Only media tags are touched, so scripts and links are never redirected.
	mediaTagRe = regexp.MustCompile(`(?is)<(?:img|source|video)\b[^>]*>`)
	urlAttrRe  = regexp.MustCompile(`(?i)(\s(?:src|poster|data-src|data-lazy-src)\s*=\s*)(["'])(https://[^"'\s<>]+)(["'])`)
	srcsetRe   = regexp.MustCompile(`(?i)(\s(?:srcset|data-srcset)\s*=\s*)(["'])([^"'<>]+)(["'])`)
	ytIframeRe = regexp.MustCompile(`(?is)<iframe\b[^>]*?\ssrc\s*=\s*["']https?://(?:www\.)?youtube(?:-nocookie)?\.com/embed/([A-Za-z0-9_-]{11})[^"']*["'][^>]*>\s*</iframe>`)
	bodyEndRe  = regexp.MustCompile(`(?i)</body\s*>`)
)

// RewriteHTML points allowlisted third-party images at our local copies and,
// when enabled, swaps YouTube iframes for a click-to-play facade.
func (a *Assets) RewriteHTML(doc []byte) []byte {
	if a.ytFacade {
		doc = a.youtubeFacade(doc)
	}
	if !a.rewrite {
		return doc
	}
	return mediaTagRe.ReplaceAllFunc(doc, func(tag []byte) []byte {
		tag = urlAttrRe.ReplaceAllFunc(tag, func(m []byte) []byte {
			p := urlAttrRe.FindSubmatch(m)
			if local, ok := a.URL(html.UnescapeString(string(p[3]))); ok {
				return concat(p[1], p[2], []byte(local), p[4])
			}
			return m
		})
		return srcsetRe.ReplaceAllFunc(tag, func(m []byte) []byte {
			p := srcsetRe.FindSubmatch(m)
			return concat(p[1], p[2], []byte(a.rewriteSrcset(string(p[3]))), p[4])
		})
	})
}

func (a *Assets) rewriteSrcset(v string) string {
	parts := strings.Split(v, ",")
	for i, part := range parts {
		fields := strings.Fields(part)
		if len(fields) == 0 {
			continue
		}
		if local, ok := a.URL(html.UnescapeString(fields[0])); ok {
			fields[0] = local
			parts[i] = " " + strings.Join(fields, " ")
		}
	}
	return strings.TrimSpace(strings.Join(parts, ","))
}

func (a *Assets) youtubeFacade(doc []byte) []byte {
	replaced := false
	doc = ytIframeRe.ReplaceAllFunc(doc, func(iframe []byte) []byte {
		id := string(ytIframeRe.FindSubmatch(iframe)[1])
		thumb := "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg"
		if local, ok := a.URL(thumb); ok {
			thumb = local
		}
		replaced = true
		// The original iframe waits, unloaded, inside <template>; yt.js puts it
		// back (with autoplay) on click. No inline script or style is used, so
		// strict Content-Security-Policy headers keep working.
		return concat(
			[]byte(`<div class="ec-yt" data-ec-yt><img src="`), []byte(html.EscapeString(thumb)),
			[]byte(`" alt="Play video" loading="lazy" decoding="async"><button type="button" aria-label="Play video"></button><template>`),
			iframe, []byte(`</template></div>`),
		)
	})
	if !replaced {
		return doc
	}
	tag := []byte(`<script src="` + ScriptPath + `" defer></script>`)
	locs := bodyEndRe.FindAllIndex(doc, -1)
	if len(locs) == 0 {
		return append(doc, tag...)
	}
	at := locs[len(locs)-1][0]
	return concat(doc[:at], tag, doc[at:])
}

func concat(parts ...[]byte) []byte {
	return bytes.Join(parts, nil)
}
