package endpoint

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/TwiN/gatus/v5/client"
	sshconfig "github.com/TwiN/gatus/v5/config/endpoint/ssh"
	"golang.org/x/crypto/ssh"
)

func TestEvaluateSSHCommandTimeout(t *testing.T) {
	for _, stall := range []string{"channel-open", "exec-reply", "command-exit"} {
		t.Run(stall, func(t *testing.T) {
			t.Parallel()
			address, reached := startSSHCommandTestServer(t, stall, 0)
			e := &Endpoint{
				Name:         "SSH health check",
				URL:          "ssh://" + address,
				SSHConfig:    &sshconfig.Config{Username: "test", Password: "test"},
				ClientConfig: &client.Config{Timeout: 250 * time.Millisecond},
				Body:         `{"command":"health"}`,
				Conditions:   []Condition{"[CONNECTED] == true", "[STATUS] == 0"},
			}
			if err := e.ValidateAndSetDefaults(); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			result := e.EvaluateHealth()
			elapsed := time.Since(start)
			select {
			case <-reached:
			default:
				t.Fatal("server did not reach the intended stalled phase")
			}
			if elapsed > 2*time.Second {
				t.Errorf("configured 250ms timeout did not bound SSH command: took %s", elapsed)
			}
			if result.Success || !result.Connected || len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "context deadline exceeded") {
				t.Errorf("expected a connected but unsuccessful probe with a timeout error; got %+v", result)
			}
		})
	}
}

func TestEvaluateSSHCommandExitStatus(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		exitCode  uint32
		condition Condition
	}{
		{name: "zero", exitCode: 0, condition: "[STATUS] == 0"},
		{name: "nonzero", exitCode: 7, condition: "[STATUS] == 7"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()
			address, _ := startSSHCommandTestServer(t, "", scenario.exitCode)
			e := &Endpoint{
				Name:         "SSH health check",
				URL:          "ssh://" + address,
				SSHConfig:    &sshconfig.Config{Username: "test", Password: "test"},
				ClientConfig: &client.Config{Timeout: 2 * time.Second},
				Body:         `{"command":"health"}`,
				Conditions:   []Condition{scenario.condition, "[CONNECTED] == true", "[BODY] == healthy"},
			}
			if err := e.ValidateAndSetDefaults(); err != nil {
				t.Fatal(err)
			}
			result := e.EvaluateHealth()
			if !result.Success || !result.Connected || result.HTTPStatus != int(scenario.exitCode) || string(result.Body) != "healthy" || len(result.Errors) != 0 {
				t.Fatalf("unexpected SSH result: %+v", result)
			}
		})
	}
}

// startSSHCommandTestServer uses only local SSH traffic. It either completes a
// command, or deliberately never replies in the requested phase. A backup
// deadline prevents the regression test from hanging on the unfixed client.
func startSSHCommandTestServer(t *testing.T, stall string, exitCode uint32) (string, <-chan struct{}) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{
		PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil },
	}
	serverConfig.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	reached := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
		server, channels, requests, err := ssh.NewServerConn(conn, serverConfig)
		if err != nil {
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(requests)
		newChannel, ok := <-channels
		if !ok {
			return
		}
		if stall == "channel-open" {
			close(reached)
			for range channels {
			}
			return
		}
		channel, requests, err := newChannel.Accept()
		if err != nil {
			return
		}
		defer channel.Close()
		req, ok := <-requests
		if !ok || req.Type != "exec" {
			return
		}
		if stall == "exec-reply" {
			close(reached)
			for range requests {
			}
			return
		}
		if err := req.Reply(true, nil); err != nil {
			return
		}
		close(reached)
		if stall == "command-exit" {
			for range requests {
			}
			return
		}
		if _, err := channel.Write([]byte("healthy")); err != nil {
			return
		}
		_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{exitCode}))
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return listener.Addr().String(), reached
}
