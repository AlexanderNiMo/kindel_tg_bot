package conversion

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"kindell_send_tg_bot/src/internal/book"
	"kindell_send_tg_bot/src/internal/diagnostic"
)

type calibre struct{}

func (calibre) Convert(ctx context.Context, input, output string) (err error) {
	// Keep the extracted cover, raw EPUB and Calibre's intermediate files private to this attempt.
	work, err := os.MkdirTemp(filepath.Dir(output), "calibre-*")
	if err != nil {
		return err
	}
	defer func() {
		if cleanupErr := os.RemoveAll(work); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("remove Calibre working directory: %w", cleanupErr))
		}
	}()
	f, err := os.Open(input)
	if err != nil {
		return err
	}
	defer diagnostic.Close(f, "close Calibre input", &err)
	meta, err := readCalibreInput(ctx, f, work)
	if err != nil {
		return fmt.Errorf("read Calibre input: %w", err)
	}
	raw := filepath.Join(work, "converted.epub")
	args := []string{input, raw, "--epub-version", "3", "--no-inline-fb2-toc"}
	if meta.cover != "" {
		args = append(args, "--cover", meta.cover)
	} else {
		args = append(args, "--no-default-epub-cover")
	}
	cmd := exec.CommandContext(ctx, "ebook-convert", args...)
	cmd.Dir = work
	cmd.Env = append(cmd.Environ(), "CALIBRE_TEMP_DIR="+work)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ebook-convert: %w", err)
	}
	if len(meta.notes) == 0 && !meta.metadata.available() {
		return os.Rename(raw, output)
	}
	if err := finishCalibreBook(ctx, raw, output, meta); err != nil {
		return fmt.Errorf("finish Calibre EPUB: %w", err)
	}
	return nil
}

type calibreInput struct {
	metadata fb2Metadata
	cover    string
	notes    map[string]bool
}

const xlink = "http://www.w3.org/1999/xlink"

// The FB2 schema places the description before the bodies and embedded binaries.
func readCalibreInput(ctx context.Context, r io.Reader, dir string) (calibreInput, error) {
	result := calibreInput{notes: make(map[string]bool)}
	dec := book.NewFB2Decoder(r)
	var coverID string
	depth := 0
	inNotes := false
	for {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return result, err
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch {
			case depth == 1 && el.Name.Local == "description":
				var desc struct {
					Title struct {
						fb2Metadata
						Image struct {
							Href string `xml:"http://www.w3.org/1999/xlink href,attr"`
						} `xml:"coverpage>image"`
					} `xml:"title-info"`
				}
				if err := dec.DecodeElement(&desc, &el); err != nil {
					return result, err
				}
				result.metadata = desc.Title.fb2Metadata
				if href := desc.Title.Image.Href; href != "" {
					if !strings.HasPrefix(href, "#") || len(href) == 1 {
						return result, errors.New("expected an embedded FB2 cover")
					}
					coverID = href[1:]
				}
				continue
			case depth == 1 && el.Name.Local == "binary" && coverID != "" && attr(el, "", "id") == coverID:
				var encoded string
				if err := dec.DecodeElement(&encoded, &el); err != nil {
					return result, err
				}
				result.cover, err = writeCover(dir, encoded)
				if err != nil {
					return result, err
				}
				continue
			case depth == 1 && el.Name.Local == "body":
				inNotes = attr(el, "", "name") == "notes"
			case inNotes && el.Name.Local == "section":
				if id := attr(el, "", "id"); id != "" {
					result.notes[id] = true
				}
			case el.Name.Local == "a" && attr(el, "", "type") == "note":
				if href := attr(el, xlink, "href"); strings.HasPrefix(href, "#") && len(href) > 1 {
					result.notes[href[1:]] = true
				}
			}
			depth++
		case xml.EndElement:
			depth--
			if depth == 1 && el.Name.Local == "body" {
				inNotes = false
			}
		}
	}
	if coverID != "" && result.cover == "" {
		return result, errors.New("missing embedded FB2 cover")
	}
	return result, nil
}

func attr(el xml.StartElement, space, local string) string {
	for _, a := range el.Attr {
		if a.Name.Space == space && a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

func writeCover(dir, encoded string) (string, error) {
	encoded = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		}
		return r
	}, encoded)
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("decode cover: %w", err)
	}
	// Choose the extension from the payload, never from a user-controlled ID.
	ext := ""
	switch http.DetectContentType(data) {
	case "image/png":
		ext = ".png"
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	case "image/webp":
		ext = ".webp"
	default:
		var svg struct {
			XMLName xml.Name `xml:"http://www.w3.org/2000/svg svg"`
		}
		if err := xml.NewDecoder(bytes.NewReader(data)).Decode(&svg); err != nil {
			return "", errors.New("unsupported embedded cover format")
		}
		ext = ".svg"
	}
	name := filepath.Join(dir, "cover"+ext)
	return name, os.WriteFile(name, data, 0600)
}
