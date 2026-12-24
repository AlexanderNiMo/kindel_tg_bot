package opds

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"kindell_send_tg_bot/src/internal/book"
	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/diagnostic"
	"kindell_send_tg_bot/src/internal/httpproxy"
)

const ResultLimit = 10

type catalog struct {
	name    string
	root    *url.URL
	origins map[string]bool
	http    *http.Client
}

type Client struct {
	catalogs []*catalog
	logger   *slog.Logger
}

type Book struct {
	Title, Author, Library, Extension string
	source                            *catalog
	link                              *url.URL
}

func origin(u *url.URL) string { return u.Scheme + "://" + strings.ToLower(u.Host) }

func (c *catalog) allowed(u *url.URL) bool {
	return u != nil && u.User == nil && c.origins[origin(u)]
}

func newClient(cfg config.Config, logger *slog.Logger) (*Client, error) {
	result := &Client{logger: logger.With("component", "opds")}
	names := map[string]bool{}
	for i, spec := range cfg.OPDS.Catalogs {
		name := strings.TrimSpace(spec.Name)
		if name == "" || len([]rune(name)) > 80 || names[name] || strings.ContainsAny(name, "\r\n") {
			return nil, fmt.Errorf("opds.catalogs[%d]: expected a unique name of 1–80 characters", i)
		}
		names[name] = true
		c := &catalog{name: name, origins: make(map[string]bool)}
		for j, raw := range append([]string{spec.URL}, spec.AllowedOrigins...) {
			u, err := url.Parse(raw)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
				return nil, fmt.Errorf("opds.catalogs[%d]: expected HTTP(S) URL without credentials or fragment", i)
			}
			if j == 0 {
				c.root = u
			} else if (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
				return nil, fmt.Errorf("opds.catalogs[%d]: allowed_origins must contain origins only", i)
			}
			c.origins[origin(u)] = true
		}
		transport, err := httpproxy.NewTransport(spec.Proxy.Proxy)
		if err != nil {
			return nil, fmt.Errorf("opds.catalogs[%d]: %w", i, err)
		}
		c.http = &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || !c.allowed(req.URL) {
				return errors.New("redirect outside catalog origins or redirect limit reached")
			}
			return nil
		}}
		result.catalogs = append(result.catalogs, c)
	}
	return result, nil
}

func (c *Client) Names() []string {
	var names []string
	for _, catalog := range c.catalogs {
		names = append(names, catalog.name)
	}
	return names
}

func (c *catalog) get(ctx context.Context, u *url.URL) (*http.Response, error) {
	if !c.allowed(u) {
		return nil, errors.New("URL outside configured catalog origins")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, diagnostic.Describe("invalid catalog request", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		reason := diagnostic.NetworkReason(err)
		if reason == "" {
			reason = "catalog request or redirect failed"
		}
		return nil, diagnostic.Describe(reason, err)
	}
	if resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("catalog returned %w", book.HTTPError(resp))
		diagnostic.Close(resp.Body, "close catalog response", &err)
		return nil, err
	}
	return resp, nil
}

func (c *catalog) metadata(ctx context.Context, u *url.URL) (data []byte, base *url.URL, err error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	resp, err := c.get(ctx, u)
	if err != nil {
		return nil, nil, err
	}
	defer diagnostic.Close(resp.Body, "close catalog feed", &err)
	const limit = 2 << 20
	data, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read catalog feed: %w", err)
	}
	if len(data) > limit {
		return nil, nil, errors.New("catalog feed exceeds 2 MiB")
	}
	return data, resp.Request.URL, nil
}

func (b Book) Download(ctx context.Context, dst io.Writer) (n int64, err error) {
	resp, err := b.source.get(ctx, b.link)
	if err != nil {
		return 0, fmt.Errorf("fetch OPDS acquisition: %w", err)
	}
	defer diagnostic.Close(resp.Body, "close OPDS acquisition", &err)
	return book.CopyLimited(dst, resp.Body, resp.ContentLength)
}

// Search queries libraries independently and interleaves their results in config order.
func (c *Client) Search(ctx context.Context, query string) ([]Book, []string) {
	batches, failed := queryCatalogs(ctx, c, 15*time.Second, "OPDS search failed", func(ctx context.Context, lib *catalog) ([]Book, error) { return lib.search(ctx, query) })
	var books []Book
	for j := 0; j < ResultLimit; j++ {
		for _, b := range batches {
			if j < len(b) {
				books = append(books, b[j])
				if len(books) == ResultLimit {
					return books, failed
				}
			}
		}
	}
	return books, failed
}

func queryCatalogs[T any](ctx context.Context, c *Client, timeout time.Duration, failure string, query func(context.Context, *catalog) (T, error)) ([]T, []string) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	results := make([]T, len(c.catalogs))
	errs := make([]error, len(c.catalogs))
	var wg sync.WaitGroup
	for i, lib := range c.catalogs {
		wg.Go(func() { results[i], errs[i] = query(ctx, lib) })
	}
	wg.Wait()
	var failed []string
	for i, err := range errs {
		if err != nil {
			name := c.catalogs[i].name
			failed = append(failed, name)
			c.logger.WarnContext(ctx, failure, "library", name, "error", err)
		}
	}
	return results, failed
}
