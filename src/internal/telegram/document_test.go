package telegram

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Stream an unadvertised length so the byte limit must be enforced during the copy.
func TestDownloadSizeBoundary(t *testing.T) {
	chunk := make([]byte, 32*1024)
	for _, n := range []int64{maxBookSize, maxBookSize + 1} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush()
			for left := n; left > 0; {
				written, err := w.Write(chunk[:min(left, int64(len(chunk)))])
				if err != nil {
					return
				}
				left -= int64(written)
			}
		}))
		size, err := download(t.Context(), server.URL, io.Discard)
		server.Close()
		if n == maxBookSize && (err != nil || size != n) {
			t.Fatalf("at limit: size=%d err=%v", size, err)
		}
		if n > maxBookSize && !errors.Is(err, errTooLarge) {
			t.Fatalf("over limit: %v", err)
		}
	}
}
