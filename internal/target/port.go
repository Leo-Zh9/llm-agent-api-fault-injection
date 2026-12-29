package target

import (
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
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

// Service ports come from below the ranges Linux (32768 up) and macOS (49152
// up) assign by default to ":0" listeners and outgoing connections. The port
// stays unbound until the service starts, so one from those ranges could go to
// another run's model server, whose 404 passes the health check and then
// answers every request of the replay.
const (
	firstPort = 10000
	lastPort  = 32767
)

// reservePort picks a free port that no other run holds.
func reservePort() (string, *os.File, error) {
	var lastErr error
	for range 200 {
		port := strconv.Itoa(firstPort + rand.IntN(lastPort-firstPort+1))
		lock, err := lockPort(port)
		if err != nil {
			lastErr = err
			continue
		}
		if portFree(port) {
			return port, lock, nil
		}
		lock.Close()
		lastErr = fmt.Errorf("port %s is in use", port)
	}
	return "", nil, fmt.Errorf("no port to reserve for the service: %w", lastErr)
}

// portFree reports whether a service could bind port and be the one to answer
// on it. macOS lets 127.0.0.1 be bound next to a listener on all addresses,
// so binding alone does not show that nothing answers there.
func portFree(port string) bool {
	addr := net.JoinHostPort("127.0.0.1", port)
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	l.Close()
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		c.Close()
	}
	return err != nil
}
