package conversion

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"go.uber.org/fx"

	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/epub"
)

type converterFunc func(context.Context, string, string) error

func (fn converterFunc) Convert(ctx context.Context, input, output string) error {
	return fn(ctx, input, output)
}

func testEPUB(t *testing.T, version string) []byte {
	t.Helper()
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	for name, content := range map[string]string{
		"mimetype":               epub.MediaType,
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="package.opf"/></rootfiles></container>`,
		"package.opf":            `<package version="` + version + `"/>`,
	} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestClientAttempts(t *testing.T) {
	good := testEPUB(t, "3.0")
	old := testEPUB(t, "2.0")
	write := func(data []byte) converterFunc {
		return func(_ context.Context, _, out string) error { return os.WriteFile(out, data, 0600) }
	}
	processError := errors.New("process failed")
	fail := func(_ context.Context, _, out string) error {
		if err := os.WriteFile(out, good, 0600); err != nil {
			return err
		}
		return processError
	}
	timeout := func(ctx context.Context, _, _ string) error { <-ctx.Done(); return ctx.Err() }
	for _, tc := range []struct {
		name                  string
		first                 converterFunc
		attempts, calls       int
		invalid, cancelParent bool
		wantErr               error
	}{
		{name: "primary success", first: write(good), attempts: 2, calls: 1},
		{name: "process error with a partial file", first: fail, attempts: 2, calls: 2},
		{name: "invalid EPUB", first: write([]byte("bad")), attempts: 2, calls: 2},
		{name: "EPUB 2", first: write(old), attempts: 2, calls: 2},
		{name: "attempt timeout", first: timeout, attempts: 2, calls: 2},
		{name: "attempt limit", first: fail, attempts: 1, calls: 1, wantErr: processError},
		{name: "parent cancelled during attempt", first: write(good), attempts: 2, calls: 1, cancelParent: true, wantErr: context.Canceled},
		{name: "invalid FB2", attempts: 2, calls: 0, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			in, out := filepath.Join(dir, "book.fb2"), filepath.Join(dir, "result.epub")
			data := "<FictionBook/>"
			if tc.invalid {
				data += "invalid"
			}
			if err := os.WriteFile(in, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var paths []string
			record := func(fn converterFunc) converterFunc {
				return func(ctx context.Context, in, staged string) error {
					paths = append(paths, staged)
					if tc.cancelParent {
						cancel()
					}
					return fn(ctx, in, staged)
				}
			}
			settings := config.Conversion{MaxAttempts: tc.attempts, AttemptTimeout: time.Minute}
			if tc.name == "attempt timeout" {
				settings.AttemptTimeout = 25 * time.Millisecond
			}
			client := Client{logger: slog.Default(), settings: settings, converters: []Converter{record(tc.first), record(write(good))}}
			err := client.Convert(ctx, in, out)
			if tc.invalid && err == nil {
				t.Fatal("accepted invalid FB2")
			}
			if !tc.invalid && !errors.Is(err, tc.wantErr) {
				t.Fatalf("convert: %v", err)
			}
			if len(paths) != tc.calls {
				t.Fatalf("attempt paths: %v", paths)
			}
			if len(paths) == 2 && paths[0] == paths[1] {
				t.Fatal("attempts shared output path")
			}
			for _, p := range paths {
				if _, e := os.Stat(p); !errors.Is(e, os.ErrNotExist) {
					t.Fatalf("staging path %s: %v", p, e)
				}
			}
			got, readErr := os.ReadFile(out)
			if err != nil {
				if !errors.Is(readErr, os.ErrNotExist) {
					t.Fatal("published failed output")
				}
				return
			}
			if readErr != nil || !bytes.Equal(got, good) {
				t.Fatal("unexpected output")
			}
		})
	}
}

// Runs in the converter image, or locally when fbc is installed.
func TestFBCConversion(t *testing.T) {
	if _, err := exec.LookPath("fbc"); err != nil {
		t.Skip("requires fbc v2.2.1 on PATH")
	}
	// Exercise the real fbc through the production fallback path on every host.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ebook-convert"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var client *Client
	cfg := config.Config{Conversion: config.Conversion{MaxAttempts: 2, AttemptTimeout: time.Minute}}
	app := fx.New(fx.NopLogger, fx.Supply(cfg, slog.Default()), Module, fx.Populate(&client))
	if err := app.Err(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "book.epub")
	err := client.Convert(t.Context(), "../../../testdata/converters/chapters-and-note.fb2", out)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = z.Close() }()
	for _, file := range z.File {
		if filepath.Ext(file.Name) != ".xhtml" {
			continue
		}
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("Первый абзац.")) {
			return
		}
	}
	t.Fatal("first chapter missing")
}
