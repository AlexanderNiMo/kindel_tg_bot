package opds

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"mime"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"kindell_send_tg_bot/src/internal/diagnostic"
)

type link struct {
	Title string `xml:"title,attr"`
	Href  string `xml:"href,attr" json:"href"`
	Type  string `xml:"type,attr" json:"type"`
	Rel   string `xml:"rel,attr" json:"-"`
	Base  string `xml:"http://www.w3.org/XML/1998/namespace base,attr" json:"-"`
}

type entry struct {
	ID              string
	Authors, Series []string
	Title, Author   string
	Links           []link
	Base            string
}

type feed struct {
	Links   []link
	Entries []entry
	Base    string
}

func readFeed(data []byte) (feed, error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if len(data) > 0 && data[0] == '{' {
		return readJSONFeed(data)
	}
	var atom struct {
		XMLName xml.Name `xml:"feed"`
		Base    string   `xml:"http://www.w3.org/XML/1998/namespace base,attr"`
		Links   []link   `xml:"link"`
		Entries []struct {
			ID      string   `xml:"id"`
			Title   string   `xml:"title"`
			Series  string   `xml:"http://calibre.kovidgoyal.net/2009/metadata series"`
			Authors []string `xml:"author>name"`
			Links   []link   `xml:"link"`
			Base    string   `xml:"http://www.w3.org/XML/1998/namespace base,attr"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(data, &atom); err != nil {
		return feed{}, diagnostic.Describe("invalid Atom catalog feed", err)
	}
	f := feed{Links: atom.Links, Base: atom.Base}
	for _, a := range atom.Entries {
		f.Entries = append(f.Entries, entry{ID: a.ID, Title: a.Title, Authors: a.Authors, Author: strings.Join(a.Authors, ", "), Series: []string{a.Series}, Links: a.Links, Base: a.Base})
	}
	return f, nil
}

type jsonLink struct {
	Href, Type string
	Rel        json.RawMessage
}

func linksFromJSON(raw []jsonLink) []link {
	var out []link
	for _, l := range raw {
		var rels []string
		if len(l.Rel) > 0 && l.Rel[0] == '"' {
			var r string
			if json.Unmarshal(l.Rel, &r) == nil {
				rels = []string{r}
			}
		} else {
			_ = json.Unmarshal(l.Rel, &rels)
		}
		out = append(out, link{Href: l.Href, Type: l.Type, Rel: strings.Join(rels, " ")})
	}
	return out
}

type publication struct {
	Metadata struct {
		Title     json.RawMessage
		Author    json.RawMessage
		BelongsTo struct{ Series json.RawMessage }
	}
	Links []jsonLink
}

// Readium titles and contributor names may be strings or language maps.
func localized(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var translations map[string]string
	if json.Unmarshal(raw, &translations) != nil {
		return ""
	}
	for _, lang := range append([]string{"ru", "en"}, slices.Sorted(maps.Keys(translations))...) {
		if text := translations[lang]; text != "" {
			return text
		}
	}
	return ""
}

func contributorNames(raw json.RawMessage) []string {
	items := []json.RawMessage{raw}
	if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil
		}
	}
	var names []string
	for _, item := range items {
		var name string
		if len(item) > 0 && item[0] == '{' {
			var author struct{ Name json.RawMessage }
			if err := json.Unmarshal(item, &author); err == nil {
				name = localized(author.Name)
			}
		} else if len(item) > 0 && item[0] == '"' {
			name = localized(item)
		}
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

func readJSONFeed(data []byte) (feed, error) {
	var raw struct {
		Links        []jsonLink
		Publications []publication
		Groups       []struct{ Publications []publication }
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return feed{}, diagnostic.Describe("invalid OPDS JSON feed", err)
	}
	f := feed{Links: linksFromJSON(raw.Links)}
	for _, g := range raw.Groups {
		raw.Publications = append(raw.Publications, g.Publications...)
	}
	for _, p := range raw.Publications {
		authors := contributorNames(p.Metadata.Author)
		f.Entries = append(f.Entries, entry{Title: localized(p.Metadata.Title), Authors: authors, Author: strings.Join(authors, ", "), Series: contributorNames(p.Metadata.BelongsTo.Series), Links: linksFromJSON(p.Links)})
	}
	return f, nil
}

func resolve(base *url.URL, refs ...string) (*url.URL, error) {
	for _, ref := range refs {
		if ref != "" {
			u, err := base.Parse(ref)
			if err != nil {
				return nil, diagnostic.Describe("invalid catalog link", err)
			}
			base = u
		}
	}
	return base, nil
}

var variable = regexp.MustCompile(`\{([^{}]+)\}`)

// OpenSearch uses {searchTerms}; OPDS 2 uses RFC 6570 query expansion.
func expand(template, query, field string) (string, bool) {
	used := false
	invalid := false
	expanded := variable.ReplaceAllStringFunc(template, func(token string) string {
		expr := token[1 : len(token)-1]
		if expr[0] == '?' || expr[0] == '&' {
			vars := strings.Split(expr[1:], ",")
			if slices.Contains(vars, field) {
				used = true
				return expr[:1] + field + "=" + url.QueryEscape(query)
			}
			for _, name := range vars {
				if name == "query" || name == "searchTerms" {
					used = true
					return expr[:1] + name + "=" + url.QueryEscape(query)
				}
			}
			return ""
		}
		if strings.TrimSuffix(strings.TrimPrefix(expr, "atom:"), "?") == field {
			used = true
			return strings.ReplaceAll(url.QueryEscape(query), "+", "%20")
		}
		if expr == "searchTerms" || expr == "searchTerms?" || expr == "query" {
			used = true
			return strings.ReplaceAll(url.QueryEscape(query), "+", "%20")
		}
		if !strings.HasSuffix(expr, "?") {
			invalid = true
		}
		return ""
	})
	return expanded, used && !invalid && !strings.ContainsAny(expanded, "{}")
}

func (c *catalog) search(ctx context.Context, query string) ([]Book, error) {
	results, base, err := c.searchFeed(ctx, query, "title")
	if err != nil {
		return nil, err
	}
	// Keyword-only catalogs may also match the author or description.
	results.Entries = slices.DeleteFunc(results.Entries, func(e entry) bool { return !matchesWords(e.Title, query) })
	return c.books(results, base, ResultLimit), nil
}

func (c *catalog) searchFeed(ctx context.Context, query, field string) (feed, *url.URL, error) {
	data, base, err := c.metadata(ctx, c.root)
	if err != nil {
		return feed{}, nil, fmt.Errorf("open catalog: %w", err)
	}
	root, err := readFeed(data)
	if err != nil {
		return feed{}, nil, err
	}
	// An Atom catalog can advertise a navigation search as well as a book-only OpenSearch descriptor.
	if field == "author" {
		// Keep the advertised order within each group.
		direct := make([]link, 0, len(root.Links))
		var descriptors []link
		for _, l := range root.Links {
			media, _, _ := mime.ParseMediaType(l.Type)
			if media == "application/opensearchdescription+xml" {
				descriptors = append(descriptors, l)
			} else {
				direct = append(direct, l)
			}
		}
		root.Links = append(direct, descriptors...)
	}
	for _, l := range root.Links {
		if !hasRel(l.Rel, "search") || l.Href == "" {
			continue
		}
		scope, err := resolve(base, root.Base, l.Base)
		if err != nil {
			return feed{}, nil, err
		}
		template := l.Href
		media, _, _ := mime.ParseMediaType(l.Type)
		if media == "application/opensearchdescription+xml" {
			descriptor, err := resolve(scope, l.Href)
			if err != nil {
				return feed{}, nil, err
			}
			data, scope, err = c.metadata(ctx, descriptor)
			if err != nil {
				return feed{}, nil, fmt.Errorf("read OpenSearch descriptor: %w", err)
			}
			template, err = openSearchTemplate(data, query, field)
			if err != nil {
				return feed{}, nil, err
			}
		}
		href, ok := expand(template, query, field)
		if !ok {
			continue
		}
		target, err := resolve(scope, href)
		if err != nil {
			return feed{}, nil, err
		}
		data, base, err = c.metadata(ctx, target)
		if err != nil {
			return feed{}, nil, fmt.Errorf("fetch search results: %w", err)
		}
		results, err := readFeed(data)
		if err != nil {
			return feed{}, nil, err
		}
		return results, base, nil
	}
	return feed{}, nil, errors.New("catalog has no supported search link")
}

func openSearchTemplate(data []byte, query, field string) (string, error) {
	var desc struct {
		XMLName xml.Name `xml:"OpenSearchDescription"`
		URLs    []struct {
			Type     string `xml:"type,attr"`
			Template string `xml:"template,attr"`
		} `xml:"Url"`
	}
	if err := xml.Unmarshal(data, &desc); err != nil {
		return "", diagnostic.Describe("invalid OpenSearch descriptor", err)
	}

	for _, u := range desc.URLs {
		t, _, _ := mime.ParseMediaType(u.Type)
		if t == "application/atom+xml" || t == "application/opds+json" {
			if _, ok := expand(u.Template, query, field); ok {
				return u.Template, nil
			}
		}
	}
	return "", nil
}

func hasRel(rels, want string) bool {
	for _, r := range strings.Fields(rels) {
		if r == want {
			return true
		}
	}
	return false
}

func (c *catalog) books(f feed, base *url.URL, limit int) []Book {
	const acquisition = "http://opds-spec.org/acquisition"
	var out []Book
	for _, e := range f.Entries {
		title := strings.TrimSpace(e.Title)
		if title == "" {
			continue
		}
		b := Book{Title: title, Author: e.Author, Library: c.name, source: c}
		for _, l := range e.Links {
			if l.Href == "" || (!hasRel(l.Rel, acquisition) && !hasRel(l.Rel, acquisition+"/open-access")) {
				continue
			}
			u, err := resolve(base, f.Base, e.Base, l.Base, l.Href)
			if err != nil || !c.allowed(u) {
				continue
			}
			media, _, _ := mime.ParseMediaType(l.Type)
			ext := ""
			switch media {
			case "application/epub+zip":
				ext = ".epub"
			case "application/fb2+xml", "application/x-fictionbook+xml", "application/x-fictionbook", "application/x-fb2":
				ext = ".fb2"
			case "", "application/octet-stream":
				ext = strings.ToLower(path.Ext(u.Path))
			}
			if ext == ".epub" || ext == ".fb2" {
				b.Extension, b.link = ext, u
				if ext == ".epub" {
					break
				}
			}
		}
		if b.link != nil {
			out = append(out, b)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out
}
