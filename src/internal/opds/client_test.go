package opds

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"kindell_send_tg_bot/src/internal/book"
	"kindell_send_tg_bot/src/internal/config"
)

func TestSearchAcrossCatalogsAndDownloadOrigins(t *testing.T) {
	var downloads atomic.Int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		_, _ = fmt.Fprint(w, "sample")
	}))
	defer cdn.Close()
	const terms = "Тест + & /"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/catalog/feed", http.StatusFound)
		case "/catalog/feed":
			_, _ = fmt.Fprint(w, `{"links":[{"rel":["search"],"href":"results{?query,author}","templated":true,"type":"application/opds+json"}]}`)
		case "/catalog/results":
			if r.URL.Query().Get("query") != terms {
				t.Error("wrong query")
			}
			_, _ = fmt.Fprintf(w, `{"groups":[{"publications":[{"metadata":{"title":{"ru":"Книга Тест + & /"},"author":["Петров",{"name":"Иванов"}]},"links":[{"rel":"http://opds-spec.org/acquisition","href":"fb2","type":"application/fb2+xml"},{"rel":["http://opds-spec.org/acquisition/open-access"],"href":"download","type":"application/epub+zip"}]},{"metadata":{"title":"External FB2 Тест + & /"},"links":[{"rel":"http://opds-spec.org/acquisition","href":"%s/book.fb2"}]},{"metadata":{"title":"Preview"},"links":[{"rel":"http://opds-spec.org/acquisition/sample","href":"preview.epub"}]}]}]}`, cdn.URL)
		case "/catalog/download":
			http.Redirect(w, r, cdn.URL+"/book", http.StatusTemporaryRedirect)
		default:
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	// The second catalog must send its feed, search and redirected download through its own proxy.
	var proxied atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.IsAbs() || r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("reader:proxy-secret")) {
			http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
			return
		}
		proxied.Add(1)
		switch "http://" + r.URL.Host {
		case server.URL:
			server.Config.Handler.ServeHTTP(w, r)
		case cdn.URL:
			cdn.Config.Handler.ServeHTTP(w, r)
		default:
			t.Error("unexpected proxy target")
			http.NotFound(w, r)
		}
	}))
	defer proxy.Close()
	var cfg config.Config
	cfg.OPDS.Catalogs = []config.Catalog{{Name: "Closed origin", URL: server.URL + "/start"}, {Name: "With CDN", URL: server.URL + "/start", AllowedOrigins: []string{cdn.URL}, Proxy: config.CatalogProxy{Proxy: config.Proxy{URL: proxy.URL, Username: "reader", Password: "proxy-secret"}}}, {Name: "Offline", URL: server.URL + "/offline"}}
	client, err := newClient(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	books, failed := client.Search(t.Context(), terms)
	if len(books) != 3 || len(failed) != 1 || failed[0] != "Offline" {
		t.Fatalf("books=%d failed=%v", len(books), failed)
	}
	if books[0].Author != "Петров, Иванов" || books[0].Title != "Книга Тест + & /" || books[0].Extension != ".epub" || books[2].Extension != ".fb2" {
		t.Fatal("incorrect metadata or acquisition link")
	}
	if _, err := books[0].Download(t.Context(), io.Discard); err == nil || downloads.Load() != 0 {
		t.Fatal("followed disallowed redirect")
	}
	var out strings.Builder
	if _, err := books[1].Download(t.Context(), &out); err != nil || out.String() != "sample" {
		t.Fatalf("CDN download: %v", err)
	}
	if proxied.Load() != 5 {
		t.Fatalf("expected 5 proxied requests for the second library only, got %d", proxied.Load())
	}
}
func TestCatalogGuards(t *testing.T) {
	for _, spec := range []config.Catalog{{Name: "Local file", URL: "file:///book"}, {Name: "Credentials", URL: "https://name:password@example.org"}, {Name: "Invalid origin", URL: "https://example.org", AllowedOrigins: []string{"https://example.net/path"}}} {
		var cfg config.Config
		cfg.OPDS.Catalogs = []config.Catalog{spec}
		if _, err := newClient(cfg, slog.Default()); err == nil {
			t.Fatal("accepted invalid catalog configuration")
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(book.MaxSize+1))
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	var cfg config.Config
	cfg.OPDS.Catalogs = []config.Catalog{{Name: "books", URL: server.URL}}
	c, err := newClient(cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	lib := c.catalogs[0]
	if _, err := (Book{source: lib, link: lib.root}).Download(t.Context(), io.Discard); !errors.Is(err, book.ErrTooLarge) {
		t.Fatalf("expected size limit: %v", err)
	}
}
