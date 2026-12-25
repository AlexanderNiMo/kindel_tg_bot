package conversion

import (
	"archive/zip"
	"bytes"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/beevik/etree"
)

const dcNamespace = "http://purl.org/dc/elements/1.1/"

func dcValues(meta *etree.Element, tag string) []string {
	var values []string
	for e := range meta.SelectElementsSeq(tag) {
		if s := strings.TrimSpace(e.Text()); e.NamespaceURI() == dcNamespace && s != "" {
			values = append(values, s)
		}
	}
	return values
}

func addDC(meta *etree.Element, tag, value string) *etree.Element {
	el := meta.CreateElement("dc:" + tag)
	if el.NamespaceURI() != dcNamespace {
		el.CreateAttr("xmlns:dc", dcNamespace)
	}
	el.SetText(value)
	return el
}

func newPackageID(doc *etree.Document, base string) string {
	id := base
	for i := 1; doc.FindElement("//*[@id='"+id+"']") != nil; i++ {
		id = base + "-" + strconv.Itoa(i)
	}
	return id
}

func (r onlineRecord) fill(doc *etree.Document, meta *etree.Element) bool {
	changed := false
	for _, f := range []struct{ tag, value string }{{"description", r.Description}, {"publisher", r.Publisher}, {"date", publicationDate(r.Date)}} {
		if value := strings.TrimSpace(f.value); value != "" && len(dcValues(meta, f.tag)) == 0 {
			addDC(meta, f.tag, value)
			changed = true
		}
	}
	if len(dcValues(meta, "subject")) == 0 {
		seen := map[string]bool{}
		for _, s := range r.Subjects {
			value := strings.TrimSpace(s)
			key := strings.ToLower(value)
			if value != "" && !seen[key] {
				addDC(meta, "subject", value)
				seen[key] = true
				changed = true
			}
		}
	}
	hasISBN := false
	for _, s := range dcValues(meta, "identifier") {
		if isbn13(s) != "" {
			hasISBN = true
			break
		}
	}
	if ids := r.isbns(); !hasISBN && len(ids) > 0 {
		addDC(meta, "identifier", "urn:isbn:"+ids[0])
		changed = true
	}
	if meta.FindElement("./meta[@property='belongs-to-collection']") == nil {
		var series, position string
		for _, m := range r.Meta {
			switch m.Name {
			case "calibre:series":
				series = strings.TrimSpace(m.Value)
			case "calibre:series_index":
				position = strings.TrimSpace(m.Value)
			}
		}
		if series != "" {
			id := newPackageID(doc, "online-series")
			entry := meta.CreateElement("meta")
			entry.Space = meta.Space
			entry.CreateAttr("property", "belongs-to-collection")
			entry.CreateAttr("id", id)
			entry.SetText(series)
			refine := func(property, value string) {
				e := meta.CreateElement("meta")
				e.Space = meta.Space
				e.CreateAttr("property", property)
				e.CreateAttr("refines", "#"+id)
				e.SetText(value)
			}
			refine("collection-type", "series")
			if n, err := strconv.ParseFloat(position, 64); err == nil && n > 0 && n < 1e9 {
				refine("group-position", strconv.FormatFloat(n, 'f', -1, 64))
			}
			changed = true
		}
	}
	return changed
}

func publicationDate(s string) string {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339, time.DateOnly, "2006-01", "2006"} {
		if d, err := time.Parse(layout, s); err == nil && d.Year() > 100 {
			if layout == time.RFC3339 {
				return d.Format(time.DateOnly)
			}
			return s
		}
	}
	return ""
}

func hasCover(doc *etree.Document) bool {
	if doc.FindElement("./package/metadata/meta[@name='cover']") != nil {
		return true
	}
	for el := range doc.FindElementsSeq("./package/manifest/item") {
		if slices.Contains(strings.Fields(el.SelectAttrValue("properties", "")), "cover-image") {
			return true
		}
	}
	return false
}

// Only embed a decoded, bounded raster image. Invalid or absent cover art
// does not prevent applying the matched textual metadata.
func addOnlineCover(doc *etree.Document, z *zip.Reader, opfPath, filename string) map[string][]byte {
	manifest := doc.FindElement("./package/manifest")
	if manifest == nil {
		return nil
	}
	f, err := os.Open(filename)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	const limit = 5 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return nil
	}
	info, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") || int64(info.Width)*int64(info.Height) > 16_000_000 {
		return nil
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return nil
	}
	id := newPackageID(doc, "online-cover")
	href := id + "." + format
	used := make(map[string]bool, len(z.File))
	for _, entry := range z.File {
		used[entry.Name] = true
	}
	for i := 1; used[path.Join(path.Dir(opfPath), href)]; i++ {
		href = id + "-" + strconv.Itoa(i) + "." + format
	}
	item := manifest.CreateElement("item")
	item.Space = manifest.Space
	item.CreateAttr("id", id)
	item.CreateAttr("href", href)
	item.CreateAttr("media-type", "image/"+format)
	item.CreateAttr("properties", "cover-image")
	return map[string][]byte{path.Join(path.Dir(opfPath), href): data}
}
