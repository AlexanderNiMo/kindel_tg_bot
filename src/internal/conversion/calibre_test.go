package conversion

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"image"
	"image/jpeg"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beevik/etree"
	"go.uber.org/fx"
	"golang.org/x/text/encoding/charmap"

	"kindell_send_tg_bot/src/internal/book"
	"kindell_send_tg_bot/src/internal/config"
)

func TestCalibreInput(t *testing.T) {
	const desc = `<description><title-info><coverpage><image l:href="#../../cover"/></coverpage></title-info></description>`
	const binary = `<binary id="../../cover" content-type="image/jpeg"> iVBO Rw0KGgo= </binary>`
	for _, tc := range []struct {
		name, content string
		wantErr       bool
	}{
		{"PNG magic wins over name and MIME", desc + binary, false},
		{"no cover", "", false},
		{"missing cover", desc, true},
		{"bad base64", desc + strings.Replace(binary, "iVBO", "????", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			in := `<FictionBook xmlns:l="http://www.w3.org/1999/xlink">` + tc.content + `<body name="notes"><section id="n"/></body></FictionBook>`
			meta, err := readCalibreInput(t.Context(), strings.NewReader(in), dir)
			if (err != nil) != tc.wantErr {
				t.Fatalf("metadata: %v", err)
			}
			if err != nil {
				return
			}
			if !meta.notes["n"] {
				t.Fatal("missing note section")
			}
			if tc.content == "" {
				if meta.cover != "" {
					t.Fatal("unexpected cover")
				}
				return
			}
			if meta.cover != filepath.Join(dir, "cover.png") {
				t.Fatalf("cover: %s", meta.cover)
			}
		})
	}
}

// Run with the official Calibre on PATH. With go test -artifacts, the resulting
// books are retained for independent EPUBCheck validation.
func TestCalibreFallback(t *testing.T) {
	if _, err := exec.LookPath("ebook-convert"); err != nil {
		t.Skip("requires ebook-convert on PATH")
	}
	fixture, err := os.ReadFile("../../../testdata/converters/chapters-and-note.fb2")
	if err != nil {
		t.Fatal(err)
	}
	source := string(fixture)
	const coverPage = `<coverpage><image l:href="#cover.png"/></coverpage>`
	start := strings.Index(source, "<binary")
	b64Start := start + strings.Index(source[start:], ">") + 1
	end := strings.Index(source, "</binary>")
	pngData, err := base64.StdEncoding.DecodeString(source[b64Start:end])
	if err != nil {
		t.Fatal(err)
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewGray(image.Rect(0, 0, 120, 160)), nil); err != nil {
		t.Fatal(err)
	}
	jpegBook := strings.NewReplacer("cover.png", "cover.jpg", "image/png", "image/jpeg", source[b64Start:end], base64.StdEncoding.EncodeToString(jpg.Bytes())).Replace(source)
	without := strings.Replace(source[:start]+source[end+len("</binary>"):], coverPage, "", 1)
	twoRefs := strings.Replace(source, "Второй абзац.", "Второй абзац. "+`<a type="note" l:href="#note1">[2]</a>`, 1)
	cp1251, err := charmap.Windows1251.NewEncoder().String(strings.Replace(source, "UTF-8", "windows-1251", 1))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Conversion: config.Conversion{MaxAttempts: 2, AttemptTimeout: time.Minute}}
	var client *Client
	app := fx.New(fx.NopLogger, fx.Supply(cfg, slog.Default()), Module, fx.Populate(&client))
	if err := app.Err(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, input string
		cover       []byte
		refs        int
	}{
		{"png", source, pngData, 1}, {"jpeg", jpegBook, jpg.Bytes(), 1}, {"no-cover", without, nil, 1},
		{"two-citations", twoRefs, pngData, 2}, {"cp1251", cp1251, pngData, 1},
		{"limit", source + strings.Repeat(" ", book.MaxSize-len(source)), pngData, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stub := []byte("#!/bin/sh\necho called >> \"$FBC_MARKER\"\nexit 1\n")
			if err := os.WriteFile(filepath.Join(dir, "fbc"), stub, 0700); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(dir, "calls")
			t.Setenv("FBC_MARKER", marker)
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			in, out := filepath.Join(dir, "book.fb2"), filepath.Join(t.ArtifactDir(), tc.name+".epub")
			if err := os.WriteFile(in, []byte(tc.input), 0600); err != nil {
				t.Fatal(err)
			}
			if err := client.Convert(t.Context(), in, out); err != nil {
				t.Fatal(err)
			}
			if calls, err := os.ReadFile(marker); err != nil || string(calls) != "called\n" {
				t.Fatal("expected one primary attempt")
			}
			checkCalibreBook(t, out, tc.cover, tc.refs)
		})
	}
}

func checkCalibreBook(t *testing.T, filename string, cover []byte, refs int) {
	t.Helper()
	z, err := zip.OpenReader(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = z.Close() }()
	var citations, returns []fragment
	ids := map[fragment]bool{}
	text := ""
	foundCover := false
	for _, f := range z.File {
		if path.Ext(f.Name) != ".opf" && path.Ext(f.Name) != ".xhtml" {
			continue
		}
		doc := etree.NewDocument()
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		_, err = doc.ReadFrom(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		for el := range doc.FindElementsSeq("//*") {
			id := el.SelectAttrValue("id", "")
			if id != "" {
				ids[fragment{f.Name, id}] = true
			}
			switch el.Tag {
			case "p":
				text += el.Text()
			case "item":
				if el.SelectAttrValue("properties", "") != "cover-image" {
					continue
				}
				foundCover = true
				data, err := fs.ReadFile(z, path.Join(path.Dir(f.Name), el.SelectAttrValue("href", "")))
				if err != nil || !bytes.Equal(data, cover) {
					t.Fatal("embedded cover differs from source")
				}
			case "a":
				to, ok := resolveFragment(f.Name, el.SelectAttrValue("href", ""))
				if !ok {
					continue
				}
				if to.id == "note1" {
					if id == "" {
						t.Fatal("citation has no anchor")
					}
					citations = append(citations, fragment{f.Name, id})
				}
				if el.Text() == "↩" {
					if doc.FindElement("//*[@id='note1']") == nil {
						t.Fatal("return link outside note document")
					}
					returns = append(returns, to)
				}
			}
		}
	}
	if foundCover != (cover != nil) {
		t.Fatalf("cover present: %v", foundCover)
	}
	for _, want := range []string{"Первый абзац.", "Второй абзац.", "Текст примечания."} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %s", want)
		}
	}
	if len(citations) != refs || len(returns) != refs {
		t.Fatalf("citations %v, returns %v", citations, returns)
	}
	for _, c := range citations {
		count := 0
		for _, r := range returns {
			if c == r {
				count++
			}
		}
		if !ids[c] || count != 1 {
			t.Fatalf("expected one return to %v, got %v", c, returns)
		}
	}
}
