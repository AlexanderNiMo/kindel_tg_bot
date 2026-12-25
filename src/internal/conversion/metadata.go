package conversion

import (
	"strconv"
	"strings"

	"github.com/beevik/etree"
)

type fb2Metadata struct {
	Authors     []fb2Person `xml:"author"`
	Translators []fb2Person `xml:"translator"`
	Genres      []string    `xml:"genre"`
	Keywords    string      `xml:"keywords"`
}

type fb2Person struct {
	First    string `xml:"first-name"`
	Middle   string `xml:"middle-name"`
	Last     string `xml:"last-name"`
	Nickname string `xml:"nickname"`
}

func cleanName(parts ...string) string {
	return strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
}

func (p fb2Person) name() string {
	if name := cleanName(p.First, p.Middle, p.Last); name != "" {
		return name
	}
	return cleanName(p.Nickname)
}

func (m fb2Metadata) available() bool {
	return len(m.Authors)+len(m.Translators)+len(m.Genres) > 0 || strings.TrimSpace(m.Keywords) != ""
}

// enrich supplements the OPF written by Calibre, retaining its manifest,
// package identifier and existing metadata refinements.
func (m fb2Metadata) enrich(doc *etree.Document) bool {
	meta := doc.FindElement("./package/metadata")
	if meta == nil {
		return false
	}

	subjects := make(map[string]bool)
	contributors := make(map[string]*etree.Element)
	sorts := make(map[string]*etree.Element)
	translatorRole := make(map[string]bool)
	for _, e := range meta.ChildElements() {
		value := strings.TrimSpace(e.Text())
		if e.NamespaceURI() == dcNamespace {
			switch e.Tag {
			case "subject":
				subjects[strings.ToLower(value)] = true
			case "contributor":
				contributors[strings.ToLower(cleanName(value))] = e
			}
		} else if e.Tag == "meta" {
			ref := e.SelectAttrValue("refines", "")
			switch e.SelectAttrValue("property", "") {
			case "file-as":
				sorts[ref] = e
			case "role":
				if value == "trl" {
					translatorRole[ref] = true
				}
			}
		}
	}

	changed := false
	addSubject := func(subject string) {
		subject = strings.TrimSpace(subject)
		key := strings.ToLower(subject)
		if subject != "" && !subjects[key] {
			addDC(meta, "subject", subject)
			changed = true
			subjects[key] = true
		}
	}
	for _, s := range m.Genres {
		addSubject(s)
	}
	for _, s := range strings.FieldsFunc(m.Keywords, func(r rune) bool { return r == ',' || r == ';' }) {
		addSubject(s)
	}

	ids := make(map[string]bool)
	for el := range doc.FindElementsSeq("//*[@id]") {
		ids[el.SelectAttrValue("id", "")] = true
	}
	nextID := 1
	refine := func(e *etree.Element, property, value string) *etree.Element {
		id := e.SelectAttrValue("id", "")
		if id == "" {
			for {
				id = "fb2-meta-" + strconv.Itoa(nextID)
				nextID++
				if !ids[id] {
					break
				}
			}
			e.CreateAttr("id", id)
			ids[id] = true
		}
		r := meta.CreateElement("meta")
		r.Space = meta.Space
		r.CreateAttr("refines", "#"+id)
		r.CreateAttr("property", property)
		r.SetText(value)
		changed = true
		return r
	}

	authorSort := make(map[string]string)
	for _, a := range m.Authors {
		last, given := cleanName(a.Last), cleanName(a.First, a.Middle)
		if last != "" && given != "" {
			authorSort[strings.ToLower(a.name())] = last + ", " + given
		}
	}
	for _, e := range meta.SelectElements("creator") {
		if e.NamespaceURI() != dcNamespace {
			continue
		}
		sortAs := authorSort[strings.ToLower(cleanName(e.Text()))]
		if sortAs == "" {
			continue
		}
		old := sorts["#"+e.SelectAttrValue("id", "")]
		if old == nil {
			refine(e, "file-as", sortAs)
		} else if s := strings.TrimSpace(old.Text()); s == "" || strings.EqualFold(s, "Unknown") {
			old.SetText(sortAs)
			changed = true
		}
	}
	for _, p := range m.Translators {
		name := p.name()
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		e := contributors[key]
		if e == nil {
			e = addDC(meta, "contributor", name)
			changed = true
			contributors[key] = e
		}
		if !translatorRole["#"+e.SelectAttrValue("id", "")] {
			refine(e, "role", "trl").CreateAttr("scheme", "marc:relators")
			translatorRole["#"+e.SelectAttrValue("id", "")] = true
		}
	}
	return changed
}
