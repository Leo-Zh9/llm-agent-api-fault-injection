package target

import "testing"

func TestReservedPortIsNotHandedOutAgain(t *testing.T) {
	port, lock, err := reservePort()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lockPort(port); ok {
		t.Fatalf("port %s was claimed twice", port)
	}
	lock.Close()
	again, ok := lockPort(port)
	if !ok {
		t.Fatalf("port %s stayed claimed after release", port)
	}
	again.Close()
}
