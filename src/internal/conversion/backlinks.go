package conversion

import (
	"archive/zip"
	"context"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/beevik/etree"

	"kindell_send_tg_bot/src/internal/diagnostic"
	"kindell_send_tg_bot/src/internal/epub"
)

// Calibre splits chapters into XHTML files and resolves links before it writes the
// EPUB. Use those final paths and IDs so every return points to its own citation.
type fragment struct{ file, id string }

func resolveFragment(file, href string) (fragment, bool) {
	u, err := url.Parse(href)
	if err != nil || u.Scheme != "" || u.Host != "" || u.RawQuery != "" || u.Fragment == "" || strings.HasPrefix(u.Path, "/") {
		return fragment{}, false
	}
	if u.Path != "" {
		file = path.Join(path.Dir(file), u.Path)
	}
	return fragment{file, u.Fragment}, true
}

type citation struct {
	file string
	link *etree.Element
	note fragment
}

func finishCalibreBook(ctx context.Context, input, output string, meta calibreInput) (err error) {
	z, err := zip.OpenReader(input)
	if err != nil {
		return err
	}
	defer diagnostic.Close(z, "close Calibre EPUB", &err)
	changed := map[string]*etree.Document{}
	if meta.metadata.available() {
		name, data, err := epub.ReadPackage(&z.Reader)
		if err != nil {
			return err
		}
		doc := etree.NewDocument()
		if err := doc.ReadFromBytes(data); err != nil {
			return fmt.Errorf("decode Calibre package: %w", err)
		}
		if meta.metadata.enrich(doc) {
			changed[name] = doc
		}
	}
	if len(meta.notes) > 0 {
		if err := addNoteBacklinks(ctx, z.File, meta.notes, changed); err != nil {
			return err
		}
	}
	if len(changed) == 0 {
		return os.Rename(input, output)
	}
	return writeBook(ctx, z.File, changed, nil, output)
}

func addNoteBacklinks(ctx context.Context, files []*zip.File, notes map[string]bool, changed map[string]*etree.Document) error {
	docs := map[string]*etree.Document{}
	anchors := map[fragment]*etree.Element{}
	type linkDestination struct {
		from string
		to   fragment
	}
	existing := map[linkDestination]bool{}
	var citations []citation
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if path.Ext(f.Name) != ".xhtml" {
			continue
		}
		doc := etree.NewDocument()
		r, err := f.Open()
		if err != nil {
			return err
		}
		_, err = doc.ReadFrom(r)
		diagnostic.Close(r, "close XHTML entry", &err)
		if err != nil {
			return err
		}
		docs[f.Name] = doc
		for el := range doc.FindElementsSeq("//*") {
			if id := el.SelectAttrValue("id", ""); id != "" {
				anchors[fragment{f.Name, id}] = el
			}
			if el.Tag != "a" {
				continue
			}
			to, ok := resolveFragment(f.Name, el.SelectAttrValue("href", ""))
			if !ok {
				continue
			}
			existing[linkDestination{f.Name, to}] = true
			if notes[to.id] && !inNavigation(el) {
				citations = append(citations, citation{f.Name, el, to})
			}
		}
	}
	groups := map[fragment]*etree.Element{}
	seq := 0
	for _, ref := range citations {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := anchors[ref.note]
		if target == nil {
			return fmt.Errorf("missing Calibre note target %s#%s", ref.note.file, ref.note.id)
		}
		id := ref.link.SelectAttrValue("id", "")
		if id != "" && existing[linkDestination{ref.note.file, fragment{ref.file, id}}] {
			continue
		}
		if id == "" {
			for {
				seq++
				id = fmt.Sprintf("kindle-noteref-%d", seq)
				if anchors[fragment{ref.file, id}] == nil {
					break
				}
			}
			ref.link.CreateAttr("id", id)
			changed[ref.file] = docs[ref.file]
		}
		group := groups[ref.note]
		if group == nil {
			group = etree.NewElement("span")
			// A target can be an empty anchor or a section heading.
			if target.Tag == "body" {
				target.InsertChildAt(0, group)
			} else {
				target.Parent().InsertChildAt(target.Index()+1, group)
			}
			groups[ref.note] = group
		}
		relative, err := filepath.Rel(filepath.Dir(ref.note.file), ref.file)
		if err != nil {
			return err
		}
		href := url.URL{Path: filepath.ToSlash(relative), Fragment: id}
		group.CreateText(" ")
		a := group.CreateElement("a")
		a.CreateAttr("href", href.String())
		a.SetText("↩")
		changed[ref.note.file] = docs[ref.note.file]
	}
	return nil
}

func inNavigation(el *etree.Element) bool {
	for node := el.Parent(); node != nil; node = node.Parent() {
		if node.Tag == "nav" {
			return true
		}
	}
	return false
}

// Copy untouched entries verbatim, including the first, uncompressed mimetype.
func writeBook(ctx context.Context, files []*zip.File, changed map[string]*etree.Document, extra map[string][]byte, output string) (err error) {
	f, err := os.Create(output)
	if err != nil {
		return err
	}
	defer diagnostic.Close(f, "close rewritten EPUB", &err)
	w := zip.NewWriter(f)
	for _, entry := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Calibre stores a compressed empty stream for explicit directories.
		// zip.Writer.Copy cannot write that stream to a directory entry.
		if entry.FileInfo().IsDir() {
			header := entry.FileHeader
			if _, err := w.CreateHeader(&header); err != nil {
				return err
			}
			continue
		}
		doc := changed[entry.Name]
		if doc == nil {
			if err := w.Copy(entry); err != nil {
				return err
			}
			continue
		}
		header := entry.FileHeader
		dst, err := w.CreateHeader(&header)
		if err != nil {
			return err
		}
		if _, err := doc.WriteTo(dst); err != nil {
			return err
		}
	}
	for name, data := range extra {
		dst, err := w.Create(name)
		if err != nil {
			return err
		}
		if _, err := dst.Write(data); err != nil {
			return err
		}
	}
	return w.Close()
}
