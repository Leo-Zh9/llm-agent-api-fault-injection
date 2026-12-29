package target

import (
	"net"
	"strconv"
	"testing"
)

func TestReservedPortIsNotHandedOutAgain(t *testing.T) {
	port, lock, err := reservePort()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockPort(port); err == nil {
		t.Fatalf("port %s was claimed twice", port)
	}
	lock.Close()
	again, err := lockPort(port)
	if err != nil {
		t.Fatalf("port %s stayed claimed after release: %v", port, err)
	}
	again.Close()
}

// A port the system assigns by itself could go to another run's model server
// before the service binds it.
func TestReservedPortIsNotOneTheSystemAssigns(t *testing.T) {
	for range 100 {
		port, lock, err := reservePort()
		if err != nil {
			t.Fatal(err)
		}
		lock.Close()
		if n, _ := strconv.Atoi(port); n < firstPort || n > lastPort {
			t.Fatalf("reserved port %s", port)
		}
	}
}

func TestPortInUseIsNotFree(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "0.0.0.0"} {
		l, err := net.Listen("tcp4", host+":0")
		if err != nil {
			t.Fatal(err)
		}
		_, port, _ := net.SplitHostPort(l.Addr().String())
		if portFree(port) {
			t.Errorf("port %s is free while %s listens on it", port, host)
		}
		l.Close()
	}
}
