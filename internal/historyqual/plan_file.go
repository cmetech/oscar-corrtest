package historyqual

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
)

// ReadPlan reads a private, bounded, generated schedule without accepting edits.
func ReadPlan(path string) (Plan, error) {
	var p Plan
	f, err := privateFile(path, 1<<20)
	if err != nil {
		return p, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return p, fmt.Errorf("cannot read bounded plan")
	}
	if err := strictJSON(raw, &p); err != nil {
		return Plan{}, fmt.Errorf("invalid plan document")
	}
	if err := p.Validate(); err != nil {
		return Plan{}, err
	}
	return p, nil
}

// WritePlan exclusively creates an operator-owned schedule.
func WritePlan(path string, p Plan) error {
	if err := p.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	// #nosec G304 -- Explicit operator output path; exclusive creation and private mode prevent overwrite.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("cannot create new private plan")
	}
	defer f.Close()
	if _, err := f.Write(append(raw, '\n')); err != nil {
		return err
	}
	return f.Sync()
}
