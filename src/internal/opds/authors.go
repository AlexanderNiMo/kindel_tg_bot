package opds

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Next loads another catalog page only when the reader asks for it.
type Page[T any] struct {
	Items []T
	Next  func(context.Context) (Page[T], error)
}

type Author struct {
	Name, Library string
	Series        func(context.Context) (Page[Series], error)
}

type Series struct {
	Name  string
	Books func(context.Context) (Page[Book], error)
}

func (c *catalog) loadFeed(ctx context.Context, u *url.URL) (feed, *url.URL, error) {
	data, base, err := c.metadata(ctx, u)
	if err != nil {
		return feed{}, nil, fmt.Errorf("fetch OPDS page: %w", err)
	}
	f, err := readFeed(data)
	return f, base, err
}

func (c *catalog) feedLink(f feed, e entry, base *url.URL, match func(link) bool) *url.URL {
	for _, l := range e.Links {
		media, _, _ := mime.ParseMediaType(l.Type)
		if l.Href == "" || (media != "" && media != "application/atom+xml" && media != "application/opds+json") || !match(l) {
			continue
		}
		u, err := resolve(base, f.Base, e.Base, l.Base, l.Href)
		if err == nil && c.allowed(u) {
			return u
		}
	}
	return nil
}

func (c *catalog) next(f feed, base *url.URL) *url.URL {
	return c.feedLink(f, entry{Links: f.Links}, base, func(l link) bool { return hasRel(l.Rel, "next") })
}

func browsePage[T any](c *catalog, f feed, base *url.URL, items func(feed, *url.URL) []T) Page[T] {
	p := Page[T]{Items: items(f, base)}
	if u := c.next(f, base); u != nil && u.String() != base.String() {
		p.Next = func(ctx context.Context) (Page[T], error) {
			f, b, err := c.loadFeed(ctx, u)
			if err != nil {
				return Page[T]{}, err
			}
			return browsePage(c, f, b, items), nil
		}
	}
	return p
}

// Combine initial hits from each library, then offer their remaining pages.
func mergePages[T any](pages []Page[T]) Page[T] {
	var out Page[T]
	for i, p := range pages {
		out.Items = append(out.Items, p.Items...)
		if out.Next == nil && p.Next != nil {
			out.Next = func(ctx context.Context) (Page[T], error) {
				next, err := p.Next(ctx)
				if err != nil {
					return Page[T]{}, err
				}
				remaining := []Page[T]{next}
				for _, other := range pages[i+1:] {
					remaining = append(remaining, Page[T]{Next: other.Next})
				}
				return mergePages(remaining), nil
			}
		}
	}
	return out
}

func (c *Client) SearchAuthors(ctx context.Context, query string) (Page[Author], []string) {
	pages, failed := queryCatalogs(ctx, c, 25*time.Second, "OPDS author search failed", func(ctx context.Context, lib *catalog) (Page[Author], error) { return lib.authors(ctx, query) })
	return mergePages(pages), failed
}

func matchesWords(text, query string) bool {
	text = strings.ToLower(text)
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

func plainLink(l link) bool { return l.Rel == "" || l.Rel == "subsection" }

func seriesIndexLabel(title string) bool {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "книги по сериям", "книги автора по сериям", "по сериям", "серии", "series", "books by series":
		return true
	}
	return false
}

func (c *catalog) authors(ctx context.Context, query string) (Page[Author], error) {
	f, base, err := c.searchFeed(ctx, query, "author")
	if err != nil {
		return Page[Author]{}, err
	}
	for _, e := range f.Entries {
		if e.ID != "tag:search:author" && !strings.EqualFold(e.Title, "Поиск авторов") {
			continue
		}
		if u := c.feedLink(f, e, base, plainLink); u != nil {
			f, base, err = c.loadFeed(ctx, u)
			if err != nil {
				return Page[Author]{}, err
			}
			break
		}
	}
	first, firstBase := f, base
	return browsePage(c, f, base, func(f feed, b *url.URL) []Author {
		var authors []Author
		seen := map[string]bool{}
		for _, e := range f.Entries {
			if len(e.Authors) == 0 && matchesWords(e.Title, query) {
				if u := c.feedLink(f, e, b, func(l link) bool { return seriesIndexLabel(l.Title) }); u != nil {
					authors = append(authors, Author{e.Title, c.name, func(ctx context.Context) (Page[Series], error) { return c.seriesAt(ctx, u) }})
					continue
				}
				if u := c.feedLink(f, e, b, plainLink); u != nil {
					authors = append(authors, Author{e.Title, c.name, func(ctx context.Context) (Page[Series], error) { return c.authorPage(ctx, u) }})
					continue
				}
			}
			for _, name := range e.Authors {
				if seen[name] || !matchesWords(name, query) {
					continue
				}
				seen[name] = true
				authors = append(authors, Author{name, c.name, func(ctx context.Context) (Page[Series], error) { return c.metadataSeries(ctx, name, first, firstBase) }})
			}
		}
		return authors
	}), nil
}

func (c *catalog) authorPage(ctx context.Context, u *url.URL) (Page[Series], error) {
	f, b, err := c.loadFeed(ctx, u)
	if err != nil {
		return Page[Series]{}, err
	}
	for _, e := range f.Entries {
		if !strings.HasSuffix(e.ID, ":sequences") && !seriesIndexLabel(e.Title) {
			continue
		}
		if index := c.feedLink(f, e, b, plainLink); index != nil {
			return c.seriesAt(ctx, index)
		}
	}
	return c.metadataSeries(ctx, "", f, b)
}

func (c *catalog) seriesAt(ctx context.Context, u *url.URL) (Page[Series], error) {
	f, b, err := c.loadFeed(ctx, u)
	if err != nil {
		return Page[Series]{}, err
	}
	return browsePage(c, f, b, func(f feed, base *url.URL) []Series {
		var list []Series
		for _, e := range f.Entries {
			u := c.feedLink(f, e, base, plainLink)
			if u == nil || e.Title == "" {
				continue
			}
			list = append(list, Series{e.Title, func(ctx context.Context) (Page[Book], error) {
				f, b, err := c.loadFeed(ctx, u)
				if err != nil {
					return Page[Book]{}, err
				}
				return browsePage(c, f, b, func(f feed, b *url.URL) []Book { return c.books(f, b, 0) }), nil
			}})
		}
		return list
	}), nil
}

// Some catalogs expose series membership on publications instead of navigation links.
func (c *catalog) metadataSeries(ctx context.Context, author string, f feed, base *url.URL) (Page[Series], error) {
	groups := map[string][]Book{}
	var names []string
	visited := map[string]bool{}
	for {
		if visited[base.String()] {
			return Page[Series]{}, errors.New("cycle in author catalog pagination")
		}
		visited[base.String()] = true
		for _, e := range f.Entries {
			if author != "" && !slices.Contains(e.Authors, author) {
				continue
			}
			books := c.books(feed{Base: f.Base, Entries: []entry{e}}, base, 1)
			for _, name := range e.Series {
				if name == "" || len(books) == 0 {
					continue
				}
				if _, ok := groups[name]; !ok {
					names = append(names, name)
				}
				groups[name] = append(groups[name], books[0])
			}
		}
		next := c.next(f, base)
		if next == nil {
			break
		}
		var err error
		f, base, err = c.loadFeed(ctx, next)
		if err != nil {
			return Page[Series]{}, err
		}
	}
	var list []Series
	for _, name := range names {
		books := groups[name]
		list = append(list, Series{name, func(context.Context) (Page[Book], error) { return Page[Book]{Items: books}, nil }})
	}
	return Page[Series]{Items: list}, nil
}
