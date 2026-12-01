package historyqual

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxLedgerBytes = 128 << 20

type Ledger struct {
	observationOnly bool
	mu              sync.Mutex
	file            *os.File
	sequence        int
	size            int
}

func planDigest(p Plan) string {
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func NewLedger(directory string, p Plan) (*Ledger, error) {
	if p.Validate() != nil {
		return nil, fmt.Errorf("invalid qualification plan")
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		return nil, fmt.Errorf("evidence directory must be new")
	}
	raw, _ := json.Marshal(p)
	// #nosec G304 -- Fixed filename in newly created operator-owned private directory; exclusive creation.
	planFile, err := os.OpenFile(filepath.Join(directory, "plan.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	_, writeErr := planFile.Write(raw)
	syncErr := planFile.Sync()
	closeErr := planFile.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return nil, fmt.Errorf("cannot durably save qualification plan")
	}
	// #nosec G304 -- Fixed ledger filename in newly created private directory; exclusive creation.
	file, err := os.OpenFile(filepath.Join(directory, "events.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	ledger := &Ledger{file: file}
	if err := ledger.Append(Entry{Kind: "start", PlanDigest: planDigest(p)}); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	// Persist the new directory entries before granting a recorder to the sender.
	// #nosec G304 -- Reopen newly created operator directory solely for durability sync.
	dir, err := os.Open(directory)
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	err = errors.Join(dir.Sync(), dir.Close())
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return ledger, nil
}
func (l *Ledger) Append(entry Entry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return fmt.Errorf("evidence ledger closed")
	}
	if l.observationOnly && entry.Kind != "cleanup-observation" {
		return fmt.Errorf("recollection ledger cannot append offers or mutations")
	}
	entry.Sequence = l.sequence + 1
	entry.At = time.Now().UTC()
	raw, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("cannot serialize evidence record")
	}
	raw = append(raw, '\n')
	if len(raw) > maxCollectionBytes || l.size+len(raw) > maxLedgerBytes {
		return fmt.Errorf("bounded evidence ledger is full")
	}
	if _, err := l.file.Write(raw); err != nil {
		return fmt.Errorf("cannot persist evidence record")
	}
	if err := l.file.Sync(); err != nil {
		return fmt.Errorf("cannot sync evidence record")
	}
	l.sequence++
	l.size += len(raw)
	return nil
}
func (l *Ledger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

func privateFile(path string, maxSize int64) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxSize {
		return nil, fmt.Errorf("evidence file must be private, regular and bounded")
	}
	// #nosec G304 -- Explicit operator evidence path validated above as private, regular and bounded.
	return os.Open(path)
}

// ReadLedger returns valid preceding records alongside an interrupted-tail error,
// allowing an INCONCLUSIVE bundle to preserve evidence after interruption.
func ReadLedger(directory string) (Plan, []Entry, error) {
	var p Plan
	f, err := privateFile(filepath.Join(directory, "plan.json"), 1<<20)
	if err != nil {
		return p, nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	err = errors.Join(err, f.Close())
	if err != nil || len(data) > 1<<20 || strictJSON(data, &p) != nil || p.Validate() != nil {
		return p, nil, fmt.Errorf("invalid saved plan")
	}
	f, err = privateFile(filepath.Join(directory, "events.jsonl"), maxLedgerBytes)
	if err != nil {
		return p, nil, err
	}
	defer f.Close()
	entries := []Entry{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), maxCollectionBytes)
	for scanner.Scan() {
		var entry Entry
		if strictJSON(scanner.Bytes(), &entry) != nil || entry.Sequence != len(entries)+1 || entry.At.IsZero() || (len(entries) > 0 && entry.At.Before(entries[len(entries)-1].At)) {
			return p, entries, fmt.Errorf("malformed, reordered or incomplete evidence ledger")
		}
		if len(entries) == 0 && (entry.Kind != "start" || entry.PlanDigest != planDigest(p)) {
			return p, entries, fmt.Errorf("ledger does not match saved plan")
		}
		entries = append(entries, entry)
	}
	if scanner.Err() != nil || len(entries) == 0 {
		return p, entries, fmt.Errorf("incomplete evidence ledger")
	}
	return p, entries, nil
}

// OpenObservationLedger permits only read-only cleanup snapshots, never offers.
func OpenObservationLedger(directory string) (*Ledger, Plan, error) {
	p, entries, err := ReadLedger(directory)
	if err != nil {
		return nil, p, err
	}
	finished := false
	for _, e := range entries {
		if e.Kind == "run-finished" {
			finished = true
		}
	}
	if !finished {
		return nil, p, fmt.Errorf("run has no terminal ledger record; preserve interrupted evidence")
	}
	path := filepath.Join(directory, "events.jsonl")
	info, err := os.Lstat(path)
	if err != nil {
		return nil, p, err
	}
	// #nosec G304 -- Append only to original validated private operator ledger; no create or truncate.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, p, err
	}
	return &Ledger{file: f, sequence: len(entries), size: int(info.Size()), observationOnly: true}, p, nil
}
