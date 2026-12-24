package book

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"
)

func TestValidateFB2(t *testing.T) {
	const book = "<FictionBook><body>Книга</body></FictionBook>"
	cp1251, err := charmap.Windows1251.NewEncoder().String(`<?xml version="1.0" encoding="windows-1251"?>` + book)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, file, content string
		valid               bool
	}{
		{"UTF-8 BOM", "book.FB2", "\ufeff" + book + "\n", true},
		{"Windows-1251", "book.fb2", cp1251, true},
		{"wrong extension", "book.epub", book, false},
		{"wrong root", "book.fb2", "<OtherBook/>", false},
		{"truncated", "book.fb2", "<FictionBook><body>", false},
		{"malformed after body", "book.fb2", book + "<", false},
		{"extra root", "book.fb2", book + book, false},
		{"extra text", "book.fb2", book + "after", false},
		{"no root", "book.fb2", "<?xml version=\"1.0\"?>", false},
		{"unknown charset", "book.fb2", `<?xml version="1.0" encoding="unknown"?>` + book, false},
		{"invalid UTF-8", "book.fb2", strings.Replace(book, "Книга", "\xff", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.file)
			if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			if err := ValidateFB2(t.Context(), path); (err == nil) != tc.valid {
				t.Fatalf("validate: %v", err)
			}
		})
	}
}

func TestFB2SizeLimit(t *testing.T) {
	const root = "<FictionBook/>"
	data := bytes.Repeat([]byte(" "), MaxSize+1)
	copy(data, root)
	for _, n := range []int{MaxSize, MaxSize + 1} {
		path := filepath.Join(t.TempDir(), "book.fb2")
		if err := os.WriteFile(path, data[:n], 0600); err != nil {
			t.Fatal(err)
		}
		if err := ValidateFB2(t.Context(), path); (err == nil) != (n == MaxSize) {
			t.Fatalf("size %d: %v", n, err)
		}
	}
}
