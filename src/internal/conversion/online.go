package conversion

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/beevik/etree"
	"golang.org/x/text/language"

	"kindell_send_tg_bot/src/internal/book"
	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/diagnostic"
	"kindell_send_tg_bot/src/internal/epub"
)

type bookIdentity struct {
	Title, Language, ISBN string
	Authors               []string
}

// Read the FB2 identity itself: conversion tools may invent a title from the
// temporary filename or supply a default language for an unlabelled book.
func readIdentity(ctx context.Context, filename string) (id bookIdentity, err error) {
	f, err := os.Open(filename)
	if err != nil {
		return id, err
	}
	defer diagnostic.Close(f, "close FB2 metadata", &err)
	d := book.NewFB2Decoder(f)
	for ctx.Err() == nil {
		t, err := d.Token()
		if err == io.EOF {
			return id, nil
		}
		if err != nil {
			return id, err
		}
		el, ok := t.(xml.StartElement)
		if !ok {
			continue
		}
		switch el.Name.Local {
		case "FictionBook":
		case "description":
			var desc struct {
				Title    string      `xml:"title-info>book-title"`
				Authors  []fb2Person `xml:"title-info>author"`
				Language string      `xml:"title-info>lang"`
				ISBN     string      `xml:"publish-info>isbn"`
			}
			if err := d.DecodeElement(&desc, &el); err != nil {
				return id, err
			}
			id = bookIdentity{Title: strings.TrimSpace(desc.Title), Language: baseLanguage(desc.Language), ISBN: isbn13(desc.ISBN)}
			for _, p := range desc.Authors {
				if name := p.name(); name != "" {
					id.Authors = append(id.Authors, name)
				}
			}
			return id, nil
		case "body", "binary":
			return id, nil
		default:
			if err := d.Skip(); err != nil {
				return id, err
			}
		}
	}
	return id, ctx.Err()
}

// Canonicalize checksum-valid ISBN-10 and ISBN-13 identifiers for edition matching.
func isbn13(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "URN:ISBN:"), "ISBN:")
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '-' {
			return -1
		}
		return r
	}, s)
	switch len(s) {
	case 10:
		sum := 0
		for i, c := range []byte(s) {
			d := int(c) - '0'
			if i == 9 && c == 'X' {
				d = 10
			} else if d < 0 || d > 9 {
				return ""
			}
			sum += (10 - i) * d
		}
		if sum%11 != 0 {
			return ""
		}
		s = "978" + s[:9]
	case 13:
		if !strings.HasPrefix(s, "978") && !strings.HasPrefix(s, "979") {
			return ""
		}
	default:
		return ""
	}
	sum := 0
	for i, c := range []byte(s[:12]) {
		if c < '0' || c > '9' {
			return ""
		}
		sum += int(c-'0') * (1 + 2*(i%2))
	}
	valid := s[:12] + strconv.Itoa((10-sum%10)%10)
	if len(s) == 13 && s != valid {
		return ""
	}
	return valid
}

func baseLanguage(s string) string {
	tag, err := language.Parse(strings.TrimSpace(s))
	if err != nil || tag == language.Und {
		return ""
	}
	base, _, _ := tag.Raw()
	return base.String()
}

func matchText(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }), " ")
}

type onlineRecord struct {
	Title    string `xml:"http://purl.org/dc/elements/1.1/ title"`
	Creators []struct {
		Name string `xml:",chardata"`
		Role string `xml:"role,attr"`
	} `xml:"http://purl.org/dc/elements/1.1/ creator"`
	Languages   []string `xml:"http://purl.org/dc/elements/1.1/ language"`
	Identifiers []struct {
		Scheme string `xml:"scheme,attr"`
		Value  string `xml:",chardata"`
	} `xml:"http://purl.org/dc/elements/1.1/ identifier"`
	Publisher   string   `xml:"http://purl.org/dc/elements/1.1/ publisher"`
	Description string   `xml:"http://purl.org/dc/elements/1.1/ description"`
	Date        string   `xml:"http://purl.org/dc/elements/1.1/ date"`
	Subjects    []string `xml:"http://purl.org/dc/elements/1.1/ subject"`
	Meta        []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"content,attr"`
	} `xml:"meta"`
}

func (r onlineRecord) isbns() []string {
	var ids []string
	for _, field := range r.Identifiers {
		if field.Scheme != "" && !strings.EqualFold(field.Scheme, "ISBN") {
			continue
		}
		if n := isbn13(field.Value); n != "" {
			ids = append(ids, n)
		}
	}
	return ids
}

func (r onlineRecord) matches(id bookIdentity) bool {
	var langs []string
	for _, s := range r.Languages {
		if lang := baseLanguage(s); lang != "" {
			langs = append(langs, lang)
		}
	}
	sameLanguage := slices.Contains(langs, id.Language)
	if id.ISBN != "" {
		return slices.Contains(r.isbns(), id.ISBN) && (id.Language == "" || len(langs) == 0 || sameLanguage)
	}
	if !sameLanguage || matchText(id.Title) == "" || matchText(id.Title) != matchText(r.Title) {
		return false
	}
	var got, want []string
	for _, c := range r.Creators {
		if c.Role == "" || c.Role == "aut" {
			got = append(got, matchText(c.Name))
		}
	}
	for _, a := range id.Authors {
		want = append(want, matchText(a))
	}
	slices.Sort(got)
	slices.Sort(want)
	return len(want) > 0 && slices.Equal(got, want)
}

type opfBuffer struct{ buf bytes.Buffer }

func (b *opfBuffer) Write(p []byte) (int, error) {
	if len(p) > (1<<20)-b.buf.Len() {
		return 0, errors.New("online OPF exceeds 1 MiB")
	}
	return b.buf.Write(p)
}

func fetchRecord(ctx context.Context, cfg config.OnlineMetadata, id bookIdentity, coverPath string) (*onlineRecord, error) {
	args := []string{"--opf", "--timeout=" + strconv.FormatInt(max(1, int64(cfg.Timeout/time.Second)), 10)}
	if id.ISBN != "" {
		args = append(args, "--isbn="+id.ISBN)
	} else {
		if id.Title == "" || len(id.Authors) == 0 || id.Language == "" {
			return nil, nil
		}
		args = append(args, "--title="+id.Title, "--authors="+strings.Join(id.Authors, " & "))
	}
	for _, plugin := range cfg.Plugins {
		args = append(args, "--allowed-plugin="+plugin)
	}
	if coverPath != "" {
		args = append(args, "--cover="+coverPath)
	}
	cmd := exec.CommandContext(ctx, "fetch-ebook-metadata", args...)
	// Calibre plugins may launch worker processes of their own.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 250 * time.Millisecond
	var out opfBuffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("fetch-ebook-metadata: %w", err)
	}
	var opf struct {
		XMLName xml.Name     `xml:"package"`
		Record  onlineRecord `xml:"metadata"`
	}
	if err := xml.Unmarshal(out.buf.Bytes(), &opf); err != nil {
		return nil, errors.New("invalid OPF from fetch-ebook-metadata")
	}
	if !opf.Record.matches(id) {
		return nil, nil
	}
	return &opf.Record, nil
}

// The locally validated EPUB remains publishable throughout optional enrichment.
func enrichOnline(parent context.Context, cfg config.OnlineMetadata, input, local, output string) (updated bool, err error) {
	ctx, cancel := context.WithTimeout(parent, cfg.Timeout)
	defer cancel()
	id, err := readIdentity(ctx, input)
	if err != nil {
		return false, fmt.Errorf("read edition identity: %w", err)
	}
	z, err := zip.OpenReader(local)
	if err != nil {
		return false, err
	}
	defer diagnostic.Close(z, "close local EPUB", &err)
	name, data, err := epub.ReadPackage(&z.Reader)
	if err != nil {
		return false, err
	}
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(data); err != nil {
		return false, err
	}
	meta := doc.FindElement("./package/metadata")
	if meta == nil {
		return false, nil
	}
	coverPath := ""
	if cfg.DownloadCover && !hasCover(doc) {
		coverPath = filepath.Join(filepath.Dir(output), "online-cover")
	}
	record, err := fetchRecord(ctx, cfg, id, coverPath)
	if err != nil || record == nil {
		return false, err
	}
	changed := record.fill(doc, meta)
	var extra map[string][]byte
	if coverPath != "" {
		extra = addOnlineCover(doc, &z.Reader, name, coverPath)
	}
	if !changed && len(extra) == 0 {
		return false, nil
	}
	if err := writeBook(ctx, z.File, map[string]*etree.Document{name: doc}, extra, output); err != nil {
		return false, err
	}
	if err := validateConverted(output); err != nil {
		return false, err
	}
	return true, ctx.Err()
}
