package conversion

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"image"
	"image/png"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beevik/etree"
	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/epub"
)

const sampleRecord = `<package><metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
<dc:title>Море</dc:title><dc:creator opf:role="aut">Анна Белая</dc:creator><dc:language>rus</dc:language>
<dc:identifier opf:scheme="ISBN">0-306-40615-2</dc:identifier><dc:description>Об островах</dc:description><dc:publisher>Каталог</dc:publisher>
<dc:subject>оcean</dc:subject><dc:date>2001-02-03T00:00:00Z</dc:date><meta name="calibre:series" content="Архипелаг"/><meta name="calibre:series_index" content="2"/>
</metadata></package>`

func TestOnlineEditionMatch(t *testing.T) {
	var opf struct {
		Record onlineRecord `xml:"metadata"`
	}
	if err := xml.Unmarshal([]byte(sampleRecord), &opf); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id   bookIdentity
		want bool
	}{
		{bookIdentity{ISBN: "9780306406157", Language: "ru"}, true},
		{bookIdentity{ISBN: "9780306406157", Language: "en"}, false},
		{bookIdentity{ISBN: "9780141439518", Title: "Море", Authors: []string{"Анна Белая"}, Language: "ru"}, false},
		{bookIdentity{Title: " МОРЕ ", Authors: []string{"Анна Белая"}, Language: "ru"}, true},
		{bookIdentity{Title: "Море", Authors: []string{"Иван Белый"}, Language: "ru"}, false},
		{bookIdentity{Title: "Море", Authors: []string{"Анна Белая"}, Language: "en"}, false},
		{bookIdentity{Title: "Море", Authors: []string{"Анна Белая"}}, false},
	} {
		if got := opf.Record.matches(tc.id); got != tc.want {
			t.Errorf("%+v: got %t", tc.id, got)
		}
	}
	if isbn13("9780306406158") != "" || isbn13("0-8044-2957-X") != "9780804429573" {
		t.Fatal("incorrect ISBN validation")
	}
}

func TestOptionalOnlineConversion(t *testing.T) {
	dir := t.TempDir()
	fb := filepath.Join(dir, "book.fb2")
	const source = `<FictionBook><description><title-info><book-title>Море</book-title><author><first-name>Анна</first-name><last-name>Белая</last-name></author><lang>ru</lang></title-info><publish-info><isbn>9780306406157</isbn></publish-info></description></FictionBook>`
	fixture := filepath.Join(dir, "local.epub")
	f, err := os.Create(fixture)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, e := range []struct{ name, data string }{
		{"mimetype", epub.MediaType}, {"META-INF/container.xml", `<container><rootfiles><rootfile full-path="Book/main.opf"/></rootfiles></container>`},
		{"Book/main.opf", `<package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Море</dc:title><dc:publisher>Издатель FB2</dc:publisher></metadata><manifest/></package>`},
	} {
		w, err := z.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(w, e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("ebook-convert", "#!/bin/sh\ncp \"$LOCAL_EPUB\" \"$2\"\n")
	write("fetch-ebook-metadata", `#!/bin/sh
printf '%s\n' "$@" > "$TRACE"
case "$MODE" in fail) exit 1;; slow) exec sleep 15;; malformed) echo '<broken'; exit 0;; esac
for arg do
    case "$arg" in --cover=*) cp "$ART" "${arg#--cover=}";; esac
done
cat "$RECORD"
`)
	art := filepath.Join(dir, "art.png")
	f, err = os.Create(art)
	if err != nil {
		t.Fatal(err)
	}
	if err = png.Encode(f, image.NewGray(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ART", art)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LOCAL_EPUB", fixture)
	t.Setenv("RECORD", filepath.Join(dir, "record"))
	for _, mode := range []string{"isbn", "title", "mismatch", "fail", "slow", "malformed", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			caseDir := t.TempDir()
			trace := filepath.Join(caseDir, "calls")
			t.Setenv("MODE", mode)
			t.Setenv("TRACE", trace)
			in := source
			card := sampleRecord
			if mode == "title" {
				in = strings.ReplaceAll(in, "<isbn>9780306406157</isbn>", "")
			}
			if mode == "mismatch" {
				card = strings.ReplaceAll(card, "0-306-40615-2", "9780141439518")
			}
			write("book.fb2", in)
			write("record", card)
			timeout := 2 * time.Second
			if mode == "slow" {
				timeout = 50 * time.Millisecond
			}
			cfg := config.Config{Conversion: config.Conversion{MaxAttempts: 1, AttemptTimeout: time.Second, OnlineMetadata: config.OnlineMetadata{Enabled: mode != "disabled", Timeout: timeout, DownloadCover: true, Plugins: []string{"Google"}}}}
			client := newClient(cfg, fbc{}, calibre{}, slog.New(slog.DiscardHandler))
			out := filepath.Join(caseDir, "sent.epub")
			if err := client.Convert(t.Context(), fb, out); err != nil {
				t.Fatal(err)
			}
			args, err := os.ReadFile(trace)
			if mode == "disabled" {
				if !os.IsNotExist(err) {
					t.Fatal("lookup ran while disabled")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				q := "--isbn=9780306406157"
				if mode == "title" {
					q = "--title=Море\n--authors=Анна Белая"
				}
				if !strings.Contains(string(args), q) || !strings.Contains(string(args), "--allowed-plugin=Google") {
					t.Fatalf("incorrect query: %q", args)
				}
			}
			if mode != "isbn" && mode != "title" {
				want, _ := os.ReadFile(fixture)
				got, err := os.ReadFile(out)
				if err != nil || !bytes.Equal(want, got) {
					t.Fatal("local book changed after skipped enrichment")
				}
				return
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
			d := etree.NewDocument()
			if err = d.ReadFromBytes(data); err != nil {
				t.Fatal(err)
			}
			for _, value := range []string{"Об островах", "Издатель FB2", "2001-02-03", "Архипелаг", "urn:isbn:9780306406157"} {
				if !bytes.Contains(data, []byte(value)) {
					t.Errorf("missing %s", value)
				}
			}
			if bytes.Contains(data, []byte("Каталог")) {
				t.Fatal("overwrote publisher")
			}
			if !hasCover(d) {
				t.Fatal("missing cover")
			}
			img, err := fs.ReadFile(z, "Book/online-cover.png")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := png.Decode(bytes.NewReader(img)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCancelledLookup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := fetchRecord(ctx, config.OnlineMetadata{}, bookIdentity{ISBN: "9780306406157"}, "")
	if err != context.Canceled {
		t.Fatalf("cancelled lookup: %v", err)
	}
}
