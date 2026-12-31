package client

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestServerGreetingFraming(t *testing.T) {
	for _, tc := range []struct {
		name   string
		writes []string
		want   string
	}{
		{"split line", []string{"* OK IMAP", "4rev1 ready\r\n"}, "* OK IMAP4rev1 ready\r\n"},
		{"first line only", []string{"first\r\nsecond\r\n"}, "first\r\n"},
		{"EOF", []string{"hello"}, "hello"},
		{"size limit", []string{strings.Repeat("x", 1300)}, strings.Repeat("x", 1024)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := net.Pipe()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer s.Close()
				for _, chunk := range tc.writes {
					if _, err := io.WriteString(s, chunk); err != nil {
						return
					}
				}
			}()
			got, err := exchangeNetworkBody(c, "", true, time.Second)
			_ = c.Close()
			<-done
			if err != nil || string(got) != tc.want {
				t.Errorf("got %q, err=%v; want %q", got, err, tc.want)
			}
		})
	}
}
