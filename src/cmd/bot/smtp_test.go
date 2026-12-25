package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/textproto"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type testMailbox struct {
	port        int
	envelope    chan string
	data        chan []byte
	connections atomic.Int32
	mode        atomic.Value
}

func checkDeliveryFailureLogs(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("@kindle.com")) {
		t.Fatal("SMTP log contains a recipient address")
	}
	var messages []string
	var downloadError, validationError bool
	for line := range bytes.Lines(data) {
		var event struct {
			Component, Level, Msg, Stage, Reason, Error string
			Code                                        int    `json:"smtp_code"`
			Status                                      string `json:"enhanced_status"`
		}
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		if event.Component == "telegram" {
			downloadError = downloadError || (event.Level == "ERROR" && strings.Contains(event.Error, "download book: file download returned HTTP 404"))
			validationError = validationError || (event.Level == "WARN" && strings.Contains(event.Error, "open EPUB ZIP"))
		}
		if event.Component != "smtp" {
			continue
		}
		if event.Level != "ERROR" || event.Stage != "acknowledgement" {
			t.Fatalf("unexpected SMTP event: %+v", event)
		}
		switch event.Msg {
		case "SMTP delivery failed":
			if event.Code != 554 || event.Status != "5.7.1" {
				t.Fatalf("missing rejection codes: %+v", event)
			}
		case "SMTP acceptance unconfirmed":
			if event.Reason != "connection closed by peer" {
				t.Fatalf("unexpected reason: %+v", event)
			}
		}
		messages = append(messages, event.Msg)
	}
	if !downloadError || !validationError {
		t.Fatalf("missing diagnostic for download (%t) or validation (%t)", downloadError, validationError)
	}
	if strings.Join(messages, ", ") != "SMTP delivery failed, SMTP acceptance unconfirmed" {
		t.Fatalf("unexpected SMTP events: %v", messages)
	}
}

func openMailbox(t *testing.T) *testMailbox {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	box := &testMailbox{port: listener.Addr().(*net.TCPAddr).Port, envelope: make(chan string, 10), data: make(chan []byte, 10)}
	box.mode.Store("accept")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			box.connections.Add(1)
			err = box.receive(conn)
			_ = conn.Close()
			if err != nil {
				t.Errorf("test SMTP: %v", err)
			}
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); <-done })
	return box
}

func (b *testMailbox) receive(conn net.Conn) error {
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	reader := textproto.NewReader(bufio.NewReader(conn))
	var recipient string
	response := "220 test SMTP"
	for {
		if _, err := fmt.Fprintf(conn, "%s\r\n", response); err != nil {
			return err
		}
		line, err := reader.ReadLine()
		if err != nil {
			return err
		}
		verb, argument, _ := strings.Cut(line, " ")
		switch verb {
		case "EHLO", "HELO", "MAIL":
			response = "250 OK"
		case "RCPT":
			recipient = argument
			response = "250 OK"
		case "DATA":
			if _, err := io.WriteString(conn, "354 Go ahead\r\n"); err != nil {
				return err
			}
			data, err := reader.ReadDotBytes()
			if err == io.ErrUnexpectedEOF && b.mode.Load() == "abort" {
				return nil
			}
			if err != nil {
				return err
			}
			switch b.mode.Load() {
			case "drop":
				return nil
			case "reject":
				_, err := fmt.Fprintf(conn, "554 5.7.1 delivery refused for %s\r\n", recipient)
				return err
			default:
				b.envelope <- recipient
				b.data <- data
				response = "250 accepted"
			}
		case "QUIT":
			_, err := io.WriteString(conn, "221 closing\r\n")
			return err
		default:
			return fmt.Errorf("unexpected SMTP command %q", verb)
		}
	}
}

func (b *testMailbox) checkBook(t *testing.T, to, name string, book []byte) {
	t.Helper()
	if got := b.readBook(t, to, name); !bytes.Equal(got, book) {
		t.Fatalf("attachment mismatch: length=%d", len(got))
	}
}

func (b *testMailbox) readBook(t *testing.T, to, name string) []byte {
	t.Helper()
	return b.readBooks(t, to, name)[0]
}

func (b *testMailbox) readBooks(t *testing.T, to string, names ...string) [][]byte {
	t.Helper()
	if got := <-b.envelope; got != "TO:<"+to+">" {
		t.Fatalf("unexpected envelope: %s", got)
	}
	m, err := mail.ReadMessage(bytes.NewReader(<-b.data))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("To") != to || m.Header.Get("From") != "sender@example.org" {
		t.Fatal("unexpected message addresses")
	}
	_, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(m.Body, params["boundary"])
	var contents [][]byte
	for _, name := range names {
		part, err := parts.NextPart()
		if err != nil {
			t.Fatal(err)
		}
		if part.FileName() != name || part.Header.Get("Content-Type") != "application/epub+zip" {
			t.Fatal("unexpected attachment headers", part.Header)
		}
		got, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
		if err != nil {
			t.Fatal(err)
		}
		contents = append(contents, got)
	}
	if _, err := parts.NextPart(); err != io.EOF {
		t.Fatalf("unexpected extra attachment, err=%v", err)
	}
	return contents
}
