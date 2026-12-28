package modelproxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// The ledger is an append-only file shared by every stutter process that is
// given its path. A request's worst case is reserved before it is sent and
// replaced by its real cost only when a complete reply arrives, so a failed or
// cut-off reply, or a process that died, stays counted at the worst case.
type ledgerLine struct {
	ID    string    `json:"id"`
	Kind  string    `json:"kind"` // reserve | settle
	Nano  nanoUSD   `json:"nano_usd"`
	Model string    `json:"model,omitempty"`
	Time  time.Time `json:"time"`
}

type ledger struct{ path string }

// locked runs f with the ledger open and exclusively locked.
func (l ledger) locked(f func(*os.File, []byte) error) error {
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(l.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock %s: %w", l.path, err)
	}
	defer syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	b, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	return f(file, b)
}

func total(b []byte) (nanoUSD, error) {
	amounts := map[string]nanoUSD{}
	settled := map[string]bool{}
	lines := bytes.Split(b, []byte("\n"))
	// The last element is empty, or a line a dying process never finished:
	// an unfinished reserve was never sent, and an unfinished settle leaves
	// its reserve standing.
	for i, line := range lines[:len(lines)-1] {
		if len(line) == 0 {
			continue
		}
		var e ledgerLine
		if err := json.Unmarshal(line, &e); err != nil || e.Nano < 0 {
			return 0, fmt.Errorf("line %d is unreadable; refusing to spend", i+1)
		}
		if e.Kind == "settle" {
			amounts[e.ID], settled[e.ID] = e.Nano, true
		} else if !settled[e.ID] {
			amounts[e.ID] = e.Nano
		}
	}
	var sum nanoUSD
	for _, n := range amounts {
		sum += n
	}
	return sum, nil
}

// dropFragment removes a last line that a dying process never finished, so that
// the next append does not seal it into a complete line nobody can read. The
// caller holds the lock on f and has its contents in b.
func dropFragment(f *os.File, b []byte) error {
	if len(b) == 0 || b[len(b)-1] == '\n' {
		return nil
	}
	return f.Truncate(int64(bytes.LastIndexByte(b, '\n') + 1))
}

func write(f *os.File, before []byte, e ledgerLine) error {
	e.Time = time.Now().UTC()
	b, _ := json.Marshal(e)
	b = append(b, '\n')
	if err := dropFragment(f, before); err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		return err
	}
	return f.Sync()
}

func (l ledger) spent() (sum nanoUSD, err error) {
	err = l.locked(func(_ *os.File, b []byte) error {
		sum, err = total(b)
		return err
	})
	return sum, err
}

// reserve records cost against budget, or refuses.
func (l ledger) reserve(id, model string, cost, budget nanoUSD) error {
	return l.locked(func(f *os.File, b []byte) error {
		sum, err := total(b)
		if err != nil {
			return fmt.Errorf("spend ledger %s: %w", l.path, err)
		}
		if cost > budget-sum {
			return fmt.Errorf("spend cap: this request could cost %s, and %s of the %s budget is already spent or reserved (ledger %s)", cost, sum, budget, l.path)
		}
		return write(f, b, ledgerLine{ID: id, Kind: "reserve", Nano: cost, Model: model})
	})
}

func (l ledger) settle(id, model string, cost nanoUSD) error {
	return l.locked(func(f *os.File, b []byte) error {
		return write(f, b, ledgerLine{ID: id, Kind: "settle", Nano: cost, Model: model})
	})
}
