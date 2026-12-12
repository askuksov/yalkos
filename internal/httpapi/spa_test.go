package httpapi

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestAcceptsEncodings(t *testing.T) {
	cases := []struct {
		header   string
		br, gzip bool
	}{
		{"", false, false},
		{"gzip", false, true},
		{"br", true, false},
		{"gzip, deflate, br", true, true},
		{"gzip, br;q=0", false, true},
		{"GZIP ; q=0.0, BR", true, false},
		{"*", true, true},
		{"*, gzip;q=0", true, false},
		{"*;q=0", false, false},
		{"identity", false, false},
		{"br;q=0.5", true, false},
	}
	for _, c := range cases {
		br, gz := acceptsEncodings(c.header)
		if br != c.br || gz != c.gzip {
			t.Errorf("acceptsEncodings(%q) = (%v, %v), want (%v, %v)", c.header, br, gz, c.br, c.gzip)
		}
	}
}

// compressedUI holds fake precompressed variants; bodies are markers, not real compressed data.
func compressedUI() fstest.MapFS {
	return fstest.MapFS{
		"index.html":            {Data: []byte(indexHTML)},
		"assets/app.js":         {Data: []byte("console.log(1)")},
		"assets/app.js.br":      {Data: []byte("BR")},
		"assets/app.js.gz":      {Data: []byte("GZ")},
		"assets/only-gz.css":    {Data: []byte("a{}")},
		"assets/only-gz.css.gz": {Data: []byte("GZCSS")},
		"assets/logo.svg":       {Data: []byte("<svg/>")},
		"assets/logo.svg.br":    {Data: []byte("BRSVG")},
		"assets/orphan.js.br":   {Data: []byte("X")},
	}
}

func getAsset(t *testing.T, method, path, acceptEncoding string, extra map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	h := newTestRouter(t, func(d *Deps) { d.UI = compressedUI() })
	req := httptest.NewRequest(method, path, nil)
	if acceptEncoding != "" {
		req.Header.Set("Accept-Encoding", acceptEncoding)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func checkAsset(t *testing.T, rec *httptest.ResponseRecorder, code int, body, encoding, typePrefix string) {
	t.Helper()
	if rec.Code != code || rec.Body.String() != body {
		t.Fatalf("→ %d %q, want %d %q", rec.Code, rec.Body.String(), code, body)
	}
	if ce := rec.Header().Get("Content-Encoding"); ce != encoding {
		t.Errorf("Content-Encoding = %q, want %q", ce, encoding)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, typePrefix) {
		t.Errorf("Content-Type = %q, want prefix %q", ct, typePrefix)
	}
	if v := rec.Header().Get("Vary"); v != "Accept-Encoding" {
		t.Errorf("Vary = %q, want Accept-Encoding", v)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", cc)
	}
}

func TestAssetBrotli(t *testing.T) {
	rec := getAsset(t, http.MethodGet, "/assets/app.js", "gzip, br", nil)
	checkAsset(t, rec, 200, "BR", "br", "text/javascript")
}

func TestAssetGzip(t *testing.T) {
	rec := getAsset(t, http.MethodGet, "/assets/app.js", "gzip, deflate, br;q=0", nil)
	checkAsset(t, rec, 200, "GZ", "gzip", "text/javascript")
}

func TestAssetIdentity(t *testing.T) {
	rec := getAsset(t, http.MethodGet, "/assets/app.js", "", nil)
	checkAsset(t, rec, 200, "console.log(1)", "", "text/javascript")
}

func TestAssetVariantMissing(t *testing.T) {
	rec := getAsset(t, http.MethodGet, "/assets/only-gz.css", "br", nil)
	checkAsset(t, rec, 200, "a{}", "", "text/css")
	rec = getAsset(t, http.MethodGet, "/assets/only-gz.css", "br, gzip", nil)
	checkAsset(t, rec, 200, "GZCSS", "gzip", "text/css")
}

func TestAssetSVGContentType(t *testing.T) {
	rec := getAsset(t, http.MethodGet, "/assets/logo.svg", "br", nil)
	checkAsset(t, rec, 200, "BRSVG", "br", "image/svg+xml")
}

func TestAssetHeadAndRange(t *testing.T) {
	rec := getAsset(t, http.MethodHead, "/assets/app.js", "br", nil)
	checkAsset(t, rec, 200, "", "br", "text/javascript")
	rec = getAsset(t, http.MethodGet, "/assets/app.js", "br", map[string]string{"Range": "bytes=0-0"})
	checkAsset(t, rec, http.StatusPartialContent, "B", "br", "text/javascript")
}

func TestAssetAcceptEncodingOverSeveralLines(t *testing.T) {
	h := newTestRouter(t, func(d *Deps) { d.UI = compressedUI() })
	req := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
	req.Header.Add("Accept-Encoding", "*")
	req.Header.Add("Accept-Encoding", "br;q=0")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	checkAsset(t, rec, 200, "GZ", "gzip", "text/javascript")
}

func TestAssetVariantPathsNotFound(t *testing.T) {
	for _, p := range []string{"/assets/app.js.br", "/assets/app.js.gz", "/assets/orphan.js"} {
		rec := getAsset(t, http.MethodGet, p, "br, gzip", nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s → %d, want 404", p, rec.Code)
		}
	}
}

// noSeekFS hides Seek from opened files, so an asset exists but cannot be served.
type noSeekFS struct{ fstest.MapFS }

func (f noSeekFS) Open(name string) (fs.File, error) {
	file, err := f.MapFS.Open(name)
	if err != nil {
		return nil, err
	}
	return struct{ fs.File }{file}, nil
}

func TestAssetUnreadableNotCached(t *testing.T) {
	h := newTestRouter(t, func(d *Deps) { d.UI = noSeekFS{compressedUI()} })
	rec := do(h, http.MethodGet, "/assets/app.js")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("→ %d, want 500", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "" {
		t.Errorf("Cache-Control = %q on an error, want none", cc)
	}
}
