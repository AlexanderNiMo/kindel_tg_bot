package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-telegram/bot/models"

	"kindell_send_tg_bot/src/internal/epub"
)

// Use installed converters when available. On a Go-only development machine
// the two command adapters produce a known EPUB so the full mail path still runs.
func installTestConverters(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	t.Setenv("TEST_CALLS", calls)
	sample := filepath.Join(bin, "fixture.epub")
	if err := os.WriteFile(sample, testBook(t), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_EPUB", sample)
	for _, tool := range []struct{ name, fail, real, dst string }{
		{"fbc", "FAIL_FBC", "REAL_FBC", "$5"}, {"ebook-convert", "FAIL_CALIBRE", "REAL_CALIBRE", "$2"},
	} {
		real, _ := exec.LookPath(tool.name)
		t.Setenv(tool.real, real)
		script := "#!/bin/sh\necho " + tool.name + " >> \"$TEST_CALLS\"\n" +
			"[ \"$" + tool.fail + "\" != 1 ] || exit 1\n" +
			"if [ -n \"$" + tool.real + "\" ]; then exec \"$" + tool.real + "\" \"$@\"; fi\n" +
			"exec cp \"$TEST_EPUB\" \"" + tool.dst + "\"\n"
		if err := os.WriteFile(filepath.Join(bin, tool.name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return calls
}

func checkFB2Delivery(t *testing.T, box *testMailbox, tmp string, send func(*testing.T, models.Document, string)) {
	t.Helper()
	calls := installTestConverters(t)
	for _, tc := range []struct {
		name, id, failCalibre, failFBC, smtp, reply, calls string
		connections                                        int32
	}{
		{"primary", "fiction", "0", "0", "accept", "Письмо отправлено", "ebook-convert", 1},
		{"fallback", "fiction", "1", "0", "accept", "Письмо отправлено", "ebook-convert fbc", 1},
		{"both failed", "fiction", "1", "1", "accept", "Не удалось преобразовать FB2", "ebook-convert fbc", 0},
		{"renamed EPUB", "good", "0", "0", "accept", "Не удалось проверить FB2", "", 0},
		{"SMTP rejection", "fiction", "0", "0", "reject", "Не удалось отправить письмо", "ebook-convert", 1},
		{"lost SMTP acknowledgement", "fiction", "1", "0", "drop", "не подтвердил", "ebook-convert fbc", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAIL_FBC", tc.failFBC)
			t.Setenv("FAIL_CALIBRE", tc.failCalibre)
			if err := os.WriteFile(calls, nil, 0600); err != nil {
				t.Fatal(err)
			}
			box.mode.Store(tc.smtp)
			before := box.connections.Load()
			send(t, models.Document{FileID: tc.id, FileName: "Подборка/Рассказы.Fb2"}, tc.reply)
			trace, err := os.ReadFile(calls)
			if err != nil || strings.Join(strings.Fields(string(trace)), " ") != tc.calls {
				t.Fatalf("converter calls %q, want %q, err=%v", trace, tc.calls, err)
			}
			if n := box.connections.Load() - before; n != tc.connections {
				t.Fatalf("SMTP connections: got %d, want %d", n, tc.connections)
			}
			if tc.smtp == "accept" && tc.connections == 1 {
				got := box.readBook(t, "changed@kindle.com", "Рассказы.epub")
				if err := epub.Validate3(bytes.NewReader(got), int64(len(got))); err != nil {
					t.Fatalf("invalid mailed EPUB: %v", err)
				}
				if err := os.WriteFile(filepath.Join(t.ArtifactDir(), "attachment.epub"), got, 0600); err != nil {
					t.Fatal(err)
				}

			}
			remaining, err := filepath.Glob(filepath.Join(tmp, "kindle-book-*"))
			if err != nil || len(remaining) != 0 {
				t.Fatalf("temporary files %v, err=%v", remaining, err)
			}
			logs, err := filepath.Glob(filepath.Join(tmp, "fbc*.log"))
			if err != nil || len(logs) != 0 {
				t.Fatalf("converter logs left in TMPDIR: %v, err=%v", logs, err)
			}

		})
	}
}
