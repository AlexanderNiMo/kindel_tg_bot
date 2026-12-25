package conversion

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beevik/etree"

	"kindell_send_tg_bot/src/internal/epub"
)

func TestEnrichMetadata(t *testing.T) {
	doc := etree.NewDocument()
	err := doc.ReadFromString(`<package xmlns="http://www.idpf.org/2007/opf"><metadata xmlns:d="http://purl.org/dc/elements/1.1/">
<d:creator id="author">Иван Тестов</d:creator><meta property="file-as" refines="#author">Авторская сортировка</meta>
<d:subject>SF</d:subject><d:contributor>Переводчик</d:contributor></metadata><manifest><item id="fb2-meta-1"/></manifest></package>`)
	if err != nil {
		t.Fatal(err)
	}
	meta := fb2Metadata{Authors: []fb2Person{{First: "Иван", Last: "Тестов"}}, Translators: []fb2Person{{Nickname: "Переводчик"}, {Nickname: "Переводчик"}}, Genres: []string{"sf"}, Keywords: "SF,  Море & берег; море & берег"}
	if !meta.enrich(doc) || meta.enrich(doc) {
		t.Fatal("expected a single idempotent metadata update")
	}
	if len(doc.FindElements("//subject")) != 2 || len(doc.FindElements("//contributor")) != 1 {
		t.Fatal("duplicate OPF values")
	}
	if role := doc.FindElement("//meta[@property='role']"); role == nil || role.Text() != "trl" || role.SelectAttrValue("refines", "") != "#fb2-meta-2" {
		t.Fatal("missing translator role or duplicate XML id")
	}
	if got := doc.FindElement("//meta[@property='file-as']").Text(); got != "Авторская сортировка" {
		t.Fatalf("sort overwritten: %q", got)
	}
}

func TestCalibreMetadataInEPUB(t *testing.T) {
	if _, err := exec.LookPath("ebook-convert"); err != nil {
		t.Skip("requires ebook-convert on PATH")
	}
	source, err := os.ReadFile("../../../testdata/converters/chapters-and-note.fb2")
	if err != nil {
		t.Fatal(err)
	}
	rich := strings.NewReplacer("<coverpage>", `<annotation><p>Книга о море.</p></annotation><keywords>море, МОРЕ; ветер &amp; волны</keywords><coverpage>`,
		"</title-info>", `<translator><first-name>Алла</first-name><last-name>Белая</last-name></translator><sequence name="Книги моря" number="2"/></title-info>`,
		"</description>", `<publish-info><publisher>Пример</publisher><isbn>978-0-306-40615-7</isbn></publish-info></description>`).Replace(string(source))
	dir := t.TempDir()
	in, out := filepath.Join(dir, "book.fb2"), filepath.Join(t.ArtifactDir(), "book.epub")
	if err := os.WriteFile(in, []byte(rich), 0600); err != nil {
		t.Fatal(err)
	}
	if err := (calibre{}).Convert(t.Context(), in, out); err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = z.Close() }()
	_, data, err := epub.ReadPackage(&z.Reader)
	if err != nil {
		t.Fatal(err)
	}
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(data); err != nil {
		t.Fatal(err)
	}
	meta := doc.FindElement("./package/metadata")
	if meta == nil {
		t.Fatal("EPUB has no metadata")
	}
	for tag, want := range map[string]string{"title": "Проверочная книга", "creator": "Иван Тестов", "language": "ru", "description": "Книга о море.", "publisher": "Пример", "identifier": "ISBN:978-0-306-40615-7", "contributor": "Алла Белая", "meta[@property='belongs-to-collection']": "Книги моря", "meta[@property='group-position']": "2", "meta[@property='file-as']": "Тестов, Иван"} {
		var found bool
		for el := range meta.FindElementsSeq("./" + tag) {
			if el.Text() == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing %s %q", tag, want)
		}
	}
	tags := map[string]int{}
	for _, el := range meta.SelectElements("subject") {
		tags[strings.ToLower(el.Text())]++
	}
	for _, s := range []string{"sf", "море", "ветер & волны"} {
		if tags[s] != 1 {
			t.Errorf("subject %q occurs %d times", s, tags[s])
		}
	}
	for _, el := range meta.SelectElements("contributor") {
		if el.Text() == "Алла Белая" {
			role := meta.FindElement("./meta[@property='role'][@refines='#" + el.SelectAttrValue("id", "") + "']")
			if role == nil || role.Text() != "trl" || role.SelectAttrValue("scheme", "") != "marc:relators" {
				t.Error("missing translator role")
			}
		}
	}
}
