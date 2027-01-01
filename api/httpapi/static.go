package httpapi

import (
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// The built SPA, served by the same process as the API.
//
// Same origin is not a convenience here. The owner cookie is the whole access
// control (see package session) and the client fetches "/api/pours" with no
// base URL at all, so putting the app on a second origin would mean CORS,
// SameSite=None and credentialed fetches — three ways for a visitor's
// collection to silently become someone else's or nobody's.

// All ceremony views and checkout returns use /. Only serve real files
// elsewhere, never a directory listing or a successful SPA fallback.
func staticHandler(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clean := path.Clean("/" + r.URL.Path)
		w.Header().Set("Cache-Control", "no-cache")
		if clean == "/proof.html" || ((clean == "/" || clean == "/index.html") && r.URL.RawQuery != "") {
			w.Header().Set("X-Robots-Tag", "noindex")
			w.Header().Set("Cache-Control", "private, no-store")
		}
		if r.URL.Path != clean || !fileExists(dir, clean) {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(clean, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})
}

// fileExists reports whether the cleaned URL path names a regular file under
// dir. Directories do not count: http.FileServer would answer them with a
// listing or a redirect to index.html, and neither is what a stray path means.
func fileExists(dir, clean string) bool {
	if clean == "/" {
		clean = "/index.html"
	}
	info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(clean, "/"))))
	return err == nil && info.Mode().IsRegular()
}
