package opds

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"kindell_send_tg_bot/src/internal/config"
)

func TestAuthorsFromPublicationMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = io.WriteString(w, `{"links":[{"rel":"search","href":"/find{?query,title,author}","type":"application/opds+json"}]}`)
		case "/find":
			if title := r.URL.Query().Get("title"); title != "" {
				_, _ = io.WriteString(w, `{"publications":[{"metadata":{"title":"First","author":"Second"},"links":[{"rel":"http://opds-spec.org/acquisition","href":"first.epub"}]},{"metadata":{"title":"Second"},"links":[{"rel":"http://opds-spec.org/acquisition","href":"second.epub"}]}]}`)
				return
			}
			if r.URL.Query().Get("author") != "Author" {
				t.Error("missing author parameter")
			}
			_, _ = io.WriteString(w, `{"links":[{"rel":"next","href":"/more"}],"publications":[{"metadata":{"title":"First","author":["A. Author","Coauthor"],"belongsTo":{"series":{"name":"Cycle"}}},"links":[{"rel":"http://opds-spec.org/acquisition","href":"first.epub"}]}]}`)
		case "/more":
			for i, author := range []string{"A. Author", "Someone Else"} {
				if i == 0 {
					_, _ = io.WriteString(w, `{"publications":[`)
				} else {
					_, _ = io.WriteString(w, ",")
				}
				_, _ = fmt.Fprintf(w, `{"metadata":{"title":"Volume %d","author":%q,"belongsTo":{"series":["Cycle"]}},"links":[{"rel":"http://opds-spec.org/acquisition","href":"%d.epub"}]}`, i, author, i)
			}
			_, _ = io.WriteString(w, "]}")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	var cfg config.Config
	cfg.OPDS.Catalogs = []config.Catalog{{Name: "catalog", URL: server.URL}}
	c, err := newClient(cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	titles, failed := c.Search(t.Context(), "Second")
	if len(failed) != 0 || len(titles) != 1 || titles[0].Title != "Second" {
		t.Fatal("expected only the title match")
	}
	authors, failed := c.SearchAuthors(t.Context(), "Author")
	if len(failed) != 0 || len(authors.Items) != 2 {
		t.Fatalf("authors=%d failed=%v", len(authors.Items), failed)
	}
	series, err := authors.Items[0].Series(t.Context())
	if err != nil || len(series.Items) != 1 || series.Items[0].Name != "Cycle" {
		t.Fatalf("series=%d err=%v", len(series.Items), err)
	}
	books, err := series.Items[0].Books(t.Context())
	if err != nil || len(books.Items) != 2 || books.Items[1].Title != "Volume 0" {
		t.Fatalf("books=%d err=%v", len(books.Items), err)
	}
}
