package smtpmail

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

// serve plays a mail server for one message and returns what it was sent.
func serve(t *testing.T, refuse bool) (string, <-chan string) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	out := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		say := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		say("220 test")
		var got strings.Builder
		data := false
		for in := bufio.NewScanner(conn); in.Scan(); {
			line := in.Text()
			got.WriteString(line + "\n")
			switch {
			case data && line == ".":
				data = false
				say("250 stored")
				out <- got.String()
			case data:
			case strings.HasPrefix(line, "RCPT") && refuse:
				say("550 no such user")
			case line == "DATA":
				data = true
				say("354 go on")
			case line == "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	return l.Addr().String(), out
}

func TestSend(t *testing.T) {
	addr, got := serve(t, false)
	s, err := New(addr, "", "", "Alerts <alerts@example.com>")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send("Ann <ann@example.com>", "Alarm\r\nBcc: x@example.com", "80 °C\n.\nend"); err != nil {
		t.Fatal(err)
	}
	select {
	case text := <-got:
		for _, want := range []string{"MAIL FROM:<alerts@example.com>", "RCPT TO:<ann@example.com>", "Subject: Alarm  Bcc: x@example.com\n", "80 =C2=B0C", "end"} {
			if !strings.Contains(text, want) {
				t.Errorf("missing %q in\n%s", want, text)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing arrived")
	}
}

func TestRefused(t *testing.T) {
	addr, _ := serve(t, true)
	s, _ := New(addr, "", "", "alerts@example.com")
	if err := s.Send("ann@example.com", "x", "y"); err == nil || !strings.Contains(err.Error(), "no such user") {
		t.Errorf("got %v", err)
	}
	if _, err := New("mail.example.com", "", "", "a@example.com"); err == nil {
		t.Error("an address without a port was accepted")
	}
}
