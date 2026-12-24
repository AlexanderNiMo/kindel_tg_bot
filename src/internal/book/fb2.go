package book

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/text/encoding/charmap"

	"kindell_send_tg_bot/src/internal/diagnostic"
)

// MaxSize is the inclusive limit for uploaded books, in bytes.
const MaxSize = 20_000_000

// ValidateFB2 checks the downloaded file before any converter sees it.
func ValidateFB2(ctx context.Context, path string) (err error) {
	if !strings.EqualFold(filepath.Ext(path), ".fb2") {
		return errors.New("expected .fb2 extension")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer diagnostic.Close(f, "close FB2 input", &err)
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > MaxSize {
		return errors.New("expected a regular FB2 file of at most 20 MB")
	}
	input := &io.LimitedReader{R: f, N: MaxSize + 1}
	decoder := NewFB2Decoder(input)

	depth := 0
	found := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		token, err := decoder.Token()
		if input.N == 0 {
			return errors.New("FB2 exceeds size limit")
		}
		if err == io.EOF {
			if !found {
				return errors.New("missing FictionBook root")
			}
			return nil
		}
		if err != nil {
			return err
		}
		switch t := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if found || t.Name.Local != "FictionBook" {
					return errors.New("expected a single FictionBook root")
				}
				found = true
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.Trim(t, " \t\r\n")) != 0 {
				return errors.New("text outside FictionBook root")
			}
		}
	}
}

// NewFB2Decoder reads the same encodings during validation and conversion.
func NewFB2Decoder(input io.Reader) *xml.Decoder {
	buffer := bufio.NewReader(input)
	if prefix, _ := buffer.Peek(3); bytes.Equal(prefix, []byte("\xef\xbb\xbf")) {
		_, _ = buffer.Discard(3)
	}
	decoder := xml.NewDecoder(buffer)
	decoder.CharsetReader = func(label string, r io.Reader) (io.Reader, error) {
		switch strings.ToLower(label) {
		case "windows-1251", "cp1251":
			return charmap.Windows1251.NewDecoder().Reader(r), nil
		default:
			return nil, fmt.Errorf("unsupported FB2 encoding %q", label)
		}
	}
	return decoder
}
