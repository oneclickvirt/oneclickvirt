package utils

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type lifecycleSSHTransport struct {
	ssh.Conn
	done   chan struct{}
	once   sync.Once
	opens  atomic.Int32
	closes atomic.Int32
}

func (c *lifecycleSSHTransport) Wait() error { <-c.done; return nil }
func (c *lifecycleSSHTransport) Close() error {
	c.once.Do(func() { c.closes.Add(1); close(c.done) })
	return nil
}
func (c *lifecycleSSHTransport) OpenChannel(string, []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	c.opens.Add(1)
	return nil, nil, &ssh.OpenChannelError{Reason: ssh.ResourceShortage, Message: "MaxSessions"}
}

func TestSSHSessionRejectionDoesNotRetireSharedTransport(t *testing.T) {
	transport := &lifecycleSSHTransport{done: make(chan struct{})}
	client := &SSHClient{client: &ssh.Client{Conn: transport}}
	defer client.Close()
	for i := 0; i < 5; i++ {
		if !client.IsHealthy() {
			t.Fatal("live transport considered unhealthy")
		}
	}
	if transport.opens.Load() != 0 {
		t.Fatal("health check consumed a session slot")
	}
	if _, err := client.ExecuteRaw("true", time.Second); err == nil {
		t.Fatal("expected MaxSessions rejection")
	}
	if transport.opens.Load() != 1 {
		t.Fatal("session rejection was retried")
	}
	if transport.closes.Load() != 0 {
		t.Fatal("session rejection closed shared SSH connection")
	}
	if err := client.Reconnect(); err != nil {
		t.Fatal(err)
	}
	if transport.closes.Load() != 0 {
		t.Fatal("recovery retired healthy transport")
	}
}

func TestSSHCloseIsTerminalAndRaceSafe(t *testing.T) {
	transport := &lifecycleSSHTransport{done: make(chan struct{})}
	client := &SSHClient{client: &ssh.Client{Conn: transport}}
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			client.IsHealthy()
			client.GetUnderlyingClient()
			client.Close()
		}()
	}
	wg.Wait()
	if client.IsHealthy() || client.GetUnderlyingClient() != nil {
		t.Fatal("closed transport remained usable")
	}
	if err := client.Reconnect(); err == nil {
		t.Fatal("closed wrapper was resurrected")
	}
	if transport.closes.Load() != 1 {
		t.Fatal("transport closed more than once")
	}
}

func TestSSHRetiredTransportWaitsForAllActiveLeases(t *testing.T) {
	transport := &lifecycleSSHTransport{done: make(chan struct{})}
	client := &SSHClient{
		client:     &ssh.Client{Conn: &lifecycleSSHTransport{done: make(chan struct{})}},
		activeUses: 2,
		retired: []retiredSSHTransport{{
			client: &ssh.Client{Conn: transport},
		}},
	}

	client.endUse()
	if got := transport.closes.Load(); got != 0 {
		t.Fatalf("retired transport closed while another lease was active: %d", got)
	}
	client.endUse()
	if got := transport.closes.Load(); got != 1 {
		t.Fatalf("retired transport close count = %d, want 1 after final lease", got)
	}
}

type stalledSSHChannel struct{ *lifecycleSSHTransport }

func (s *stalledSSHChannel) OpenChannel(string, []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	s.opens.Add(1)
	<-s.done
	return nil, nil, net.ErrClosed
}
func TestSSHTunnelChannelOpenDeadline(t *testing.T) {
	tr := &stalledSSHChannel{&lifecycleSSHTransport{done: make(chan struct{})}}
	client := &SSHClient{client: &ssh.Client{Conn: tr}}
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := client.DialContext(ctx, "tcp", "127.0.0.1:18000"); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SSH channel ignored deadline")
	}
	if !client.IsHealthy() || client.activeUses != 0 || tr.opens.Load() != 1 {
		t.Fatal("cancelled channel left an active lease or closed the shared transport")
	}
}
