package target

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// lockPort claims port against other stutter processes until the returned file
// is closed. A service binds its port some time after stutter picks it, and if
// two runs pick the same one, the loser's health check is answered by the
// winner's service.
func lockPort(port string) (*os.File, error) {
	dir := filepath.Join(os.TempDir(), fmt.Sprintf("stutter-ports-%d", os.Getuid()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, port), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// reservePort picks a free port that no other run holds.
func reservePort() (string, *os.File, error) {
	var lastErr error
	for range 50 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", nil, err
		}
		_, port, _ := net.SplitHostPort(l.Addr().String())
		lock, err := lockPort(port)
		l.Close()
		if err == nil {
			return port, lock, nil
		}
		lastErr = err
	}
	return "", nil, fmt.Errorf("no port to reserve for the service: %w", lastErr)
}
