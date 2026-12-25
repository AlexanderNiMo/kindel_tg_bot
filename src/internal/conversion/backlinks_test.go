package conversion

import (
	"archive/zip"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/beevik/etree"
)

func TestBacklinks(t *testing.T) {
	dir := t.TempDir()
	raw := filepath.Join(dir, "raw.epub")
	f, err := os.Create(raw)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	// First citation already has a return. The second needs one, and the
	// generated ID must avoid an existing ID on the same page.
	pages := map[string]string{
		"Text/chapter.xhtml": `<html><body><p id="kindle-noteref-1"><a id="known" href="../Notes/n.xhtml#n">1</a><a href="../Notes/n.xhtml#n">2</a><a href="https://example.org/#n">external</a></p></body></html>`,
		"Notes/n.xhtml":      `<html><body><h1 id="n">Note</h1><p><a href="../Text/chapter.xhtml#known">Back</a></p></body></html>`,
		"nav.xhtml":          `<html><body><nav><a href="Notes/n.xhtml#n">Navigation</a></nav></body></html>`,
	}
	for name, body := range pages {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "result.epub")
	if err := finishCalibreBook(t.Context(), raw, out, calibreInput{notes: map[string]bool{"n": true}}); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	read := func(name string) *etree.Document {
		t.Helper()
		data, err := fs.ReadFile(&reader.Reader, name)
		if err != nil {
			t.Fatal(err)
		}
		doc := etree.NewDocument()
		if err := doc.ReadFromBytes(data); err != nil {
			t.Fatal(err)
		}
		return doc
	}
	chapter := read("Text/chapter.xhtml")
	if chapter.FindElement("//a[@id='kindle-noteref-2'][@href='../Notes/n.xhtml#n']") == nil {
		t.Fatal("missing unique citation anchor")
	}
	note := read("Notes/n.xhtml")
	if len(note.FindElements("//a")) != 2 || note.FindElement("//a[@href='../Text/chapter.xhtml#kindle-noteref-2']") == nil {
		t.Fatal("incorrect return links")
	}
	if read("nav.xhtml").FindElement("//a[@id]") != nil || chapter.FindElement("//a[@href='https://example.org/#n'][@id]") != nil {
		t.Fatal("modified unrelated link")
	}
}
