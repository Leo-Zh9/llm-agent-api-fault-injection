package pgproxy

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

// The upstream may be any TCP host, not only 127.0.0.1.
func TestProxyDialsTCPHost(t *testing.T) {
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	p, err := New("localhost", port, true)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	startup := []byte{0, 0, 0, 9, 0, 3, 0, 0, 0}
	c, err := net.Dial("tcp", p.TCPAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write(startup)
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
	s, err := ln.Accept()
	if err != nil {
		t.Fatalf("the proxy never dialed the upstream: %v", err)
	}
	defer s.Close()
	got := make([]byte, len(startup))
	s.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(s, got); err != nil || !bytes.Equal(got, startup) {
		t.Fatalf("got %v %v", got, err)
	}
}
