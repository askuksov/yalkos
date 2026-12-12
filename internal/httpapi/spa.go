package httpapi

import (
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
)

// assets serves hashed build files from UI with long-lived caching; missing files are 404.
// The build stores brotli (.br) and gzip (.gz) copies next to text files; they are sent
// with Content-Encoding when the client accepts them and are never served by their own name.
func assets(ui fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if strings.HasSuffix(name, ".br") || strings.HasSuffix(name, ".gz") {
			http.NotFound(w, r)
			return
		}
		info, err := fs.Stat(ui, name)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Vary", "Accept-Encoding")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")

		// The header may come as several lines; together they form one list.
		br, gz := acceptsEncodings(strings.Join(r.Header.Values("Accept-Encoding"), ","))
		for _, v := range []struct {
			ok       bool
			suffix   string
			encoding string
		}{{br, ".br", "br"}, {gz, ".gz", "gzip"}} {
			if !v.ok {
				continue
			}
			if serveFile(w, r, ui, name+v.suffix, name, v.encoding) {
				return
			}
		}
		if !serveFile(w, r, ui, name, name, "") {
			// An error must not be cached for a year like the file it stands for.
			w.Header().Del("Cache-Control")
			http.Error(w, "file cannot be read", http.StatusInternalServerError)
		}
	})
}

// serveFile sends file path of ui under the name original (which sets Content-Type).
// It reports false, having written nothing, when the file cannot be opened or seeked.
func serveFile(w http.ResponseWriter, r *http.Request, ui fs.FS, path, original, encoding string) bool {
	f, err := ui.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		return false
	}
	if encoding != "" {
		w.Header().Set("Content-Encoding", encoding)
	}
	http.ServeContent(w, r, original, info.ModTime(), rs)
	return true
}

// acceptsEncodings reports whether an Accept-Encoding header allows brotli and gzip.
// A coding with q=0 is refused; "*" covers the codings the header does not name.
func acceptsEncodings(header string) (br, gzip bool) {
	var brSet, gzipSet, star, starSet bool
	for _, part := range strings.Split(header, ",") {
		params := strings.Split(part, ";")
		coding := strings.ToLower(strings.TrimSpace(params[0]))
		ok := qualityAboveZero(params[1:])
		switch coding {
		case "br":
			br, brSet = ok, true
		case "gzip":
			gzip, gzipSet = ok, true
		case "*":
			star, starSet = ok, true
		}
	}
	if starSet {
		if !brSet {
			br = star
		}
		if !gzipSet {
			gzip = star
		}
	}
	return br, gzip
}

// qualityAboveZero reads the q parameter of one Accept-Encoding entry; missing or malformed q counts as 1.
func qualityAboveZero(params []string) bool {
	for _, p := range params {
		key, value, found := strings.Cut(strings.TrimSpace(p), "=")
		if !found || !strings.EqualFold(strings.TrimSpace(key), "q") {
			continue
		}
		q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			return true
		}
		return q > 0
	}
	return true
}

// spaIndex answers every other GET with index.html so client-side routes work on reload.
func spaIndex(ui fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		index, err := fs.ReadFile(ui, "index.html")
		if err != nil {
			http.Error(w, "web UI is not built", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	})
}
