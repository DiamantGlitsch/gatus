package endpoint

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/TwiN/gatus/v5/client"
)

func TestEvaluateStreamBanner(t *testing.T) {
	const banner = "* OK IMAP4rev1 ready\r\n"
	cert, err := tls.LoadX509KeyPair("../../testdata/cert.pem", "../../testdata/cert.key")
	if err != nil {
		t.Fatal(err)
	}
	for _, scheme := range []string{"tcp", "tls"} {
		for _, tc := range []struct {
			name, request, reply string
			conditions           []Condition
			store                map[string]string
			wantBody             string
			wantSuccess          bool
		}{
			{"greeting", "", banner, []Condition{"[CONNECTED] == true", "[BODY] == pat(*IMAP4rev1*)"}, nil, banner, true},
			{"store", "", banner, []Condition{"[CONNECTED] == true"}, map[string]string{"greeting": "[BODY]"}, banner, true},
			{"connect-only", "", "", []Condition{"[CONNECTED] == true"}, nil, "", true},
			{"request-reply", "PING\r\n", "PONG\r\n", []Condition{"[BODY] == PONG"}, nil, "PONG\r\n", true},
			{"no-greeting", "", "", []Condition{"[BODY] == pat(*IMAP4rev1*)"}, nil, "", false},
		} {
			t.Run(scheme+"/"+tc.name, func(t *testing.T) {
				l, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer l.Close()
				if scheme == "tls" {
					l = tls.NewListener(l, &tls.Config{Certificates: []tls.Certificate{cert}})
				}
				done := make(chan error, 1)
				go func() {
					conn, err := l.Accept()
					if err != nil {
						done <- err
						return
					}
					defer conn.Close()
					_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
					if tc.request != "" {
						buf := make([]byte, len(tc.request))
						if _, err = io.ReadFull(conn, buf); err != nil || string(buf) != tc.request {
							done <- fmt.Errorf("read request %q: %v", buf, err)
							return
						}
					}
					if tc.reply != "" {
						if _, err = io.WriteString(conn, tc.reply); err != nil {
							done <- err
							return
						}
					}
					// Any application bytes other than the configured request are a failure.
					var b [1]byte
					n, err := conn.Read(b[:])
					if n != 0 || err != io.EOF {
						done <- fmt.Errorf("expected client close, received %d bytes: %v", n, err)
						return
					}
					done <- nil
				}()
				timeout := 5 * time.Second
				if tc.name == "no-greeting" {
					timeout = 1500 * time.Millisecond
				}
				e := Endpoint{
					Name: "mail", URL: scheme + "://" + l.Addr().String(),
					Body: tc.request, Conditions: tc.conditions, Store: tc.store,
					ClientConfig: &client.Config{Insecure: true, Timeout: timeout},
				}
				if scheme == "tls" && tc.wantSuccess {
					e.Conditions = append(append([]Condition(nil), e.Conditions...), "[CERTIFICATE_EXPIRATION] > 72h")
				}
				if err := e.ValidateAndSetDefaults(); err != nil {
					t.Fatal(err)
				}
				r := e.EvaluateHealth()
				if err := <-done; err != nil {
					t.Error(err)
				}
				if r.Success != tc.wantSuccess || string(r.Body) != tc.wantBody {
					t.Errorf("success=%t, body=%q; want %t, %q. conditions=%+v errors=%v", r.Success, r.Body, tc.wantSuccess, tc.wantBody, r.ConditionResults, r.Errors)
				}
			})
		}
	}
}
