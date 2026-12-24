package epub

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	const container = `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="Book/book.opf"/></rootfiles></container>`
	const pkg = `<package xmlns="http://www.idpf.org/2007/opf"></package>`
	for _, tc := range []struct {
		name, mime, index, opf string
		valid                  bool
	}{
		{"valid", MediaType, container, pkg, true},
		{"wrong mimetype", "text/plain", container, pkg, false},
		{"missing mimetype", "", container, pkg, false},
		{"missing container", MediaType, "", pkg, false},
		{"invalid container", MediaType, "<container", pkg, false},
		{"missing rootfile", MediaType, container, "", false},
		{"extra XML root", MediaType, container, pkg + pkg, false},
		{"incorrect package", MediaType, container, "<book/>", false},
		{"invalid XML", MediaType, container, "<package><broken></package>", false},
		{"oversized container", MediaType, container + strings.Repeat(" ", 1<<20), pkg, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			archive := zip.NewWriter(&buf)
			for name, content := range map[string]string{"mimetype": tc.mime, "META-INF/container.xml": tc.index, "Book/book.opf": tc.opf} {
				if content == "" {
					continue
				}
				w, err := archive.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(w, content); err != nil {
					t.Fatal(err)
				}
			}
			if err := archive.Close(); err != nil {
				t.Fatal(err)
			}
			r := bytes.NewReader(buf.Bytes())
			if err := Validate(r, r.Size()); (err == nil) != tc.valid {
				t.Fatalf("validation error=%v", err)
			}
		})
	}
	if Validate(strings.NewReader("not a ZIP"), 9) == nil {
		t.Fatal("accepted non-ZIP input")
	}
}
