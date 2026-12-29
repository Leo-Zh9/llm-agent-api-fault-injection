package target

import "testing"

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
