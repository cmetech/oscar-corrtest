package historyqual_test

import (
	"context"
	"encoding/json"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// AC-1/7: phase timing uses the normal profile endpoint and records before sending.
func TestGuardTransportRetainsOldStartAndRecordsDynamicExpiry(t *testing.T) {
	p, _ := historyqual.CompileGuards("wire", "lab", time.Now().Add(-30*time.Second))
	e := p.Events[1]
	phase, err := historyqual.PrepareGuardOffer(p, e, time.Now().UTC().Truncate(time.Second).Add(-2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	entries := []historyqual.Entry{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(entries) != 1 || entries[0].Kind != "offer" {
			t.Error("offer not durable before HTTP")
		}
		var got historyqual.Request
		_ = json.NewDecoder(r.Body).Decode(&got)
		if !got.StartsAt.Equal(p.Start) || !got.EndsAt.Equal(phase.ExpiresAt) || got.Labels["severity"] != "warning" {
			t.Error("wrong source request")
		}
		w.Header().Set("X-Oscar-Profile-Revision", "a823e17c4f3e3d33ffdebae28165b5835ab3255f37be8f0c6c745d8dabc92284")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	input, err := historyqual.NewIngress(server.URL+"/webhookreceiver/webhook/corrtest_ordinary_v1", "key")
	if err != nil {
		t.Fatal(err)
	}
	if err := input.SendGuard(context.Background(), p, e, phase, func(row historyqual.Entry) error { entries = append(entries, row); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[1].Outcome != "accepted" {
		t.Fatal(entries)
	}
}
