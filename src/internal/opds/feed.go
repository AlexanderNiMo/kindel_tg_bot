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
	Href string `xml:"href,attr" json:"href"`
	Type string `xml:"type,attr" json:"type"`
	Rel  string `xml:"rel,attr" json:"-"`
	Base string `xml:"http://www.w3.org/XML/1998/namespace base,attr" json:"-"`
}

type entry struct {
	Title, Author string
	Links         []link
	Base          string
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
			Title   string   `xml:"title"`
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
		f.Entries = append(f.Entries, entry{a.Title, strings.Join(a.Authors, ", "), a.Links, a.Base})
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
		Title  json.RawMessage
		Author json.RawMessage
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

func contributors(raw json.RawMessage) string {
	items := []json.RawMessage{raw}
	if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &items); err != nil {
			return ""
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
	return strings.Join(names, ", ")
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
		f.Entries = append(f.Entries, entry{Title: localized(p.Metadata.Title), Author: contributors(p.Metadata.Author), Links: linksFromJSON(p.Links)})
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
func expand(template, query string) (string, bool) {
	used := false
	invalid := false
	expanded := variable.ReplaceAllStringFunc(template, func(token string) string {
		expr := token[1 : len(token)-1]
		if expr[0] == '?' || expr[0] == '&' {
			for _, name := range strings.Split(expr[1:], ",") {
				if name == "query" || name == "searchTerms" {
					used = true
					return expr[:1] + name + "=" + url.QueryEscape(query)
				}
			}
			return ""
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
	data, base, err := c.metadata(ctx, c.root)
	if err != nil {
		return nil, fmt.Errorf("open catalog: %w", err)
	}
	root, err := readFeed(data)
	if err != nil {
		return nil, err
	}
	for _, l := range root.Links {
		if !hasRel(l.Rel, "search") || l.Href == "" {
			continue
		}
		scope, err := resolve(base, root.Base, l.Base)
		if err != nil {
			return nil, err
		}
		template := l.Href
		media, _, _ := mime.ParseMediaType(l.Type)
		if media == "application/opensearchdescription+xml" {
			descriptor, err := resolve(scope, l.Href)
			if err != nil {
				return nil, err
			}
			data, scope, err = c.metadata(ctx, descriptor)
			if err != nil {
				return nil, fmt.Errorf("read OpenSearch descriptor: %w", err)
			}
			template, err = openSearchTemplate(data, query)
			if err != nil {
				return nil, err
			}
		}
		href, ok := expand(template, query)
		if !ok {
			continue
		}
		target, err := resolve(scope, href)
		if err != nil {
			return nil, err
		}
		data, base, err = c.metadata(ctx, target)
		if err != nil {
			return nil, fmt.Errorf("fetch search results: %w", err)
		}
		results, err := readFeed(data)
		if err != nil {
			return nil, err
		}
		return c.books(results, base), nil
	}
	return nil, errors.New("catalog has no supported search link")
}

func openSearchTemplate(data []byte, query string) (string, error) {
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
			if _, ok := expand(u.Template, query); ok {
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

func (c *catalog) books(f feed, base *url.URL) []Book {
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
			if len(out) >= ResultLimit {
				break
			}
		}
	}
	return out
}
