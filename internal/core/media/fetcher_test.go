package media_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/core/media"
	"github.com/ismd/linktheca/internal/core/netsafe"
	"github.com/stretchr/testify/require"
)

// loopbackClient lets the fetcher reach httptest servers, which listen on
// loopback, an address the production client refuses.
func loopbackClient() *http.Client {
	return netsafe.NewClient(netsafe.Options{Timeout: 5 * time.Second, AllowPrivate: true})
}

// pngBody is a byte slice whose first bytes are the PNG signature, which is all
// http.DetectContentType looks at.
var pngBody = append([]byte("\x89PNG\r\n\x1a\n"), []byte("payload bytes")...)

func TestFetchWritesUnderConfiguredDir(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(pngBody)
	}))
	defer srv.Close()

	dir := t.TempDir()
	fetcher := media.NewFetcher(dir, loopbackClient())

	img, err := fetcher.Fetch(context.Background(), srv.URL+"/preview.png")
	require.NoError(t, err)
	require.NotEmpty(t, img.Filename)

	// The returned name is relative to the images subdirectory of the configured dir
	saved := filepath.Join(dir, "images", img.Filename)
	body, err := os.ReadFile(saved)
	require.NoError(t, err)
	require.Equal(t, pngBody, body)

	// Nothing is written outside the configured dir
	require.NoDirExists(t, "media")
}

// In the bundled deployment the backend writes these files and a separate nginx
// container, running under a different user, reads them off the shared volume.
// The default 0600 of a temp file would make every asset a 403 there.
func TestFetchWritesWorldReadableFiles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(pngBody)
	}))
	defer srv.Close()

	dir := t.TempDir()
	fetcher := media.NewFetcher(dir, loopbackClient())

	img, err := fetcher.Fetch(context.Background(), srv.URL+"/preview.png")
	require.NoError(t, err)

	info, err := os.Stat(filepath.Join(media.ImagesDir(dir), img.Filename))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0644), info.Mode().Perm())

	favicon, err := fetcher.FetchFavicon(context.Background(), "habr.com", srv.URL+"/icon.png")
	require.NoError(t, err)

	info, err = os.Stat(filepath.Join(media.FaviconsDir(dir), favicon.Filename))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0644), info.Mode().Perm())
}

func TestFetchRejectsNonImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<!DOCTYPE html><html><body>not an image</body></html>"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	fetcher := media.NewFetcher(dir, loopbackClient())

	_, err := fetcher.Fetch(context.Background(), srv.URL+"/preview.png")
	require.Error(t, err)

	// A rejected download leaves no leftovers behind
	entries, err := os.ReadDir(filepath.Join(dir, "images"))
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestFetchFaviconIsKeyedByHost(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write(pngBody)
	}))
	defer srv.Close()

	dir := t.TempDir()
	fetcher := media.NewFetcher(dir, loopbackClient())

	first, err := fetcher.FetchFavicon(context.Background(), "habr.com", srv.URL+"/icon.png")
	require.NoError(t, err)
	require.Equal(t, "habr.com.png", first.Filename)

	saved := filepath.Join(media.FaviconsDir(dir), "habr.com.png")
	body, err := os.ReadFile(saved)
	require.NoError(t, err)
	require.Equal(t, pngBody, body)
	require.Equal(t, 1, hits)

	// A second article from the same site reuses the stored file, even though it
	// declares a different favicon URL — no second download
	second, err := fetcher.FetchFavicon(context.Background(), "habr.com", srv.URL+"/other-icon.png")
	require.NoError(t, err)
	require.Equal(t, "habr.com.png", second.Filename)
	require.Equal(t, 1, hits, "favicon must not be downloaded twice for the same host")

	// A different site is fetched separately
	other, err := fetcher.FetchFavicon(context.Background(), "example.com", srv.URL+"/icon.png")
	require.NoError(t, err)
	require.Equal(t, "example.com.png", other.Filename)
	require.Equal(t, 2, hits)
}

func TestFetchFaviconRejectsUnusableHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(pngBody)
	}))
	defer srv.Close()

	dir := t.TempDir()
	fetcher := media.NewFetcher(dir, loopbackClient())

	// The host becomes a filename, so it must never carry path separators
	for _, host := range []string{"", ".", "..", "../../etc/passwd", "host/../..", "a\\b"} {
		_, err := fetcher.FetchFavicon(context.Background(), host, srv.URL+"/icon.png")
		require.Error(t, err, "host %q", host)
	}
}

func TestFetchRejectsNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	fetcher := media.NewFetcher(t.TempDir(), loopbackClient())

	_, err := fetcher.Fetch(context.Background(), srv.URL+"/gone.png")
	require.Error(t, err)
}

// serveBytes returns the URL of a server answering every request with body.
func serveBytes(t *testing.T, body []byte) string {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	return srv.URL
}

func TestFetchRecognizesAVIF(t *testing.T) {
	tests := map[string]struct {
		header string
		ok     bool
	}{
		"major brand":      {"\x00\x00\x00\x1cftypavif\x00\x00\x00\x00mif1avifmiaf", true},
		"animation":        {"\x00\x00\x00\x18ftypavis\x00\x00\x00\x00msf1miaf", true},
		"compatible brand": {"\x00\x00\x00\x18ftypmif1\x00\x00\x00\x00miafavif", true},
		"HEIC":             {"\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic", false},
		"past the box":     {"\x00\x00\x00\x14ftypheic\x00\x00\x00\x00mif1avif", false},
		"truncated":        {"\x00\x00\x00\x1cftypavif", false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			fetcher := media.NewFetcher(t.TempDir(), loopbackClient())

			img, err := fetcher.Fetch(context.Background(), serveBytes(t, []byte(tt.header)))
			if !tt.ok {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			require.Equal(t, ".avif", filepath.Ext(img.Filename))
		})
	}
}
