package mailer

import (
	"bytes"
	"errors"
	"log/slog"
	"net/textproto"
	"strings"
	"testing"
	"testing/iotest"
)

func TestSMTPFailurePreservesCauseAndMIMEStep(t *testing.T) {
	var output bytes.Buffer
	sender := Sender{logger: slog.New(slog.NewJSONHandler(&output, nil))}
	cause := errors.New("private-address@kindle.com")
	err := writeMessage(t.Context(), &bytes.Buffer{}, "from@example.org", "to@kindle.com", []Attachment{{"private.epub", iotest.ErrReader(cause)}})
	if err == nil {
		t.Fatal("expected attachment read error")
	}
	got := sender.failure(t.Context(), "write_message", err)
	if !errors.Is(got, cause) || !strings.Contains(output.String(), "stream EPUB attachment") {
		t.Fatalf("lost MIME diagnostics: %v", got)
	}
	reply := &textproto.Error{Code: 550, Msg: "5.1.1 rejected private-address@kindle.com"}
	got = sender.failure(t.Context(), "rcpt_to", reply)
	if !errors.Is(got, reply) || !strings.Contains(got.Error(), "rcpt_to: SMTP 550 5.1.1") {
		t.Fatalf("lost SMTP diagnostics: %v", got)
	}
	if strings.Contains(output.String(), "private") || strings.Contains(got.Error(), "private") {
		t.Fatal("private message data in diagnostics")
	}
}
