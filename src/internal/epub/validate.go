package epub

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"kindell_send_tg_bot/src/internal/diagnostic"
)

const MediaType = "application/epub+zip"

// Validate checks the EPUB container and its default package without extracting book content.
func Validate(r io.ReaderAt, size int64) error {
	return validate(r, size, false)
}

// Validate3 additionally checks the version of a generated EPUB package.
func Validate3(r io.ReaderAt, size int64) error {
	return validate(r, size, true)
}

func validate(r io.ReaderAt, size int64, requireVersion3 bool) error {
	archive, err := zip.NewReader(r, size)
	if err != nil {
		return fmt.Errorf("open EPUB ZIP: %w", err)
	}
	mime, err := readEntry(archive, "mimetype", int64(len(MediaType)))
	if err != nil {
		return fmt.Errorf("read EPUB mimetype: %w", err)
	}
	if string(mime) != MediaType {
		return errors.New("invalid EPUB mimetype")
	}

	_, data, err := ReadPackage(archive)
	if err != nil {
		return err
	}
	var pkg struct {
		XMLName xml.Name `xml:"package"`
		Version string   `xml:"version,attr"`
	}
	if err := decodeXML(data, &pkg); err != nil {
		return fmt.Errorf("decode EPUB package: %w", err)
	}
	if requireVersion3 && pkg.Version != "3.0" {
		return errors.New("expected EPUB 3 package")
	}
	return nil
}

// ReadPackage locates the default package via the container and bounds the XML size.
func ReadPackage(archive *zip.Reader) (string, []byte, error) {
	container, err := readEntry(archive, "META-INF/container.xml", 1<<20)
	if err != nil {
		return "", nil, fmt.Errorf("read EPUB container.xml: %w", err)
	}
	var index struct {
		XMLName xml.Name `xml:"container"`
		Roots   []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := decodeXML(container, &index); err != nil {
		return "", nil, fmt.Errorf("decode EPUB container.xml: %w", err)
	}
	if len(index.Roots) == 0 {
		return "", nil, errors.New("missing EPUB rootfile")
	}
	name := index.Roots[0].Path
	if !fs.ValidPath(name) || name == "." || strings.Contains(name, "\\") {
		return "", nil, errors.New("invalid EPUB rootfile path")
	}
	data, err := readEntry(archive, name, 8<<20)
	if err != nil {
		return "", nil, fmt.Errorf("read EPUB package: %w", err)
	}
	return name, data, nil
}

func readEntry(archive *zip.Reader, name string, limit int64) (data []byte, err error) {
	file, err := archive.Open(name)
	if err != nil {
		return nil, err
	}
	defer diagnostic.Close(file, "close EPUB entry", &err)
	data, err = io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("EPUB entry %q exceeds size limit", name)
	}
	return data, nil
}

// DecodeElement validates the root name via XMLName. Scan through EOF as well:
// encoding/xml.Decode alone accepts additional top-level elements and text.
func decodeXML(data []byte, root any) error {
	decoder := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	found := false
	for {
		token, err := decoder.Token()
		if err == io.EOF && found {
			return nil
		}
		if err != nil {
			return err
		}
		switch tok := token.(type) {
		case xml.StartElement:
			if found {
				return errors.New("multiple XML roots")
			}
			if err := decoder.DecodeElement(root, &tok); err != nil {
				return err
			}
			found = true
		case xml.CharData:
			if len(bytes.TrimSpace(tok)) != 0 {
				return errors.New("text outside XML root")
			}
		}
	}
}
