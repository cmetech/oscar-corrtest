package historyqual

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

const maxCollectionBytes = 16 << 20

func collectionDecoder(r io.Reader) (*json.Decoder, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxCollectionBytes+1))
	if err != nil || len(data) > maxCollectionBytes {
		return nil, fmt.Errorf("collection exceeds bounded output or could not be read")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d, nil
}

func DecodeReceipts(p Plan, input io.Reader, observed time.Time, limit int) ([]Receipt, error) {
	if p.Validate() != nil || observed.IsZero() || limit < 1 || limit > 50000 {
		return nil, fmt.Errorf("invalid receipt collection context")
	}
	d, err := collectionDecoder(input)
	if err != nil {
		return nil, err
	}
	type envelope struct {
		Kind string      `json:"kind"`
		Rows *int        `json:"rows"`
		Row  *ReceiptRow `json:"row"`
	}
	var header envelope
	if d.Decode(&header) != nil || header.Kind != "window" || header.Row != nil || header.Rows == nil || *header.Rows < 0 || *header.Rows > limit {
		return nil, fmt.Errorf("missing or truncated receipt window")
	}
	result := []Receipt{}
	seen := map[string]bool{}
	rows := 0
	for {
		var item envelope
		if err := d.Decode(&item); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("malformed receipt projection")
		}
		rows++
		if rows > *header.Rows || item.Kind != "receipt" || item.Rows != nil || item.Row == nil {
			return nil, fmt.Errorf("receipt projection exceeds its window")
		}
		if item.Row.FanIn != nil {
			// Match ledger encoding so JSON spacing/escaping cannot mimic changed facts.
			decision, err := json.Marshal(item.Row.FanIn.Decision)
			if err != nil {
				return nil, fmt.Errorf("malformed receipt policy decision")
			}
			item.Row.FanIn.Decision = decision
		}
		fact, owned, err := attributeReceipt(p, *item.Row, observed)
		if err != nil {
			return nil, err
		}
		if !owned {
			continue
		}
		if seen[fact.ID] {
			return nil, fmt.Errorf("duplicate receipt projection")
		}
		seen[fact.ID] = true
		result = append(result, fact)
	}
	return result, nil
}

func strictJSON(raw []byte, value any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return err
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return fmt.Errorf("unexpected trailing JSON")
	}
	return nil
}

func DecodeHistories(p Plan, input io.Reader, limit int) ([]History, []Pair, error) {
	bad := func() ([]History, []Pair, error) {
		return nil, nil, fmt.Errorf("incomplete, foreign or malformed History projection")
	}
	if p.Validate() != nil || limit < 1 || limit > 5000 {
		return bad()
	}
	d, err := collectionDecoder(input)
	if err != nil {
		return nil, nil, err
	}
	type envelope struct {
		Kind string          `json:"kind"`
		Rows *int            `json:"rows"`
		Row  json.RawMessage `json:"row"`
	}
	var header envelope
	if d.Decode(&header) != nil || header.Kind != "historyWindow" || len(header.Row) != 0 || header.Rows == nil || *header.Rows < 0 || *header.Rows > limit {
		return bad()
	}
	sources := map[string]bool{}
	for _, e := range p.Events {
		sources[e.Request(p).Labels["oscar_test_event_id"]] = true
	}
	histories := []History{}
	pairs := []Pair{}
	ids := map[string]bool{}
	pairPhase := false
	for {
		var item envelope
		if err := d.Decode(&item); err == io.EOF {
			break
		} else if err != nil {
			return bad()
		}
		if item.Rows != nil || len(item.Row) == 0 {
			return bad()
		}
		switch item.Kind {
		case "history":
			var h History
			if pairPhase || strictJSON(item.Row, &h) != nil || h.ID == "" || ids[h.ID] || !sources[h.Source] || h.Fingerprint == "" || (h.Status != "firing" && h.Status != "resolved") {
				return bad()
			}
			ids[h.ID] = true
			histories = append(histories, h)
			if len(histories) > *header.Rows {
				return bad()
			}
		case "pair":
			pairPhase = true
			var pair Pair
			if strictJSON(item.Row, &pair) != nil || !ids[pair.HistoryID] || pair.Fingerprint == "" || pair.Start.IsZero() || len(pairs) >= 50000 {
				return bad()
			}
			pairs = append(pairs, pair)
		default:
			return bad()
		}
	}
	if len(histories) != *header.Rows {
		return bad()
	}
	return histories, pairs, nil
}
