package historyqual_test

import (
	"context"
	"errors"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIngressRecordsBeforeSendingAndRequiresPinnedAcknowledgment(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Now().UTC(), 2, 15, 10)
	recorded := false
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !recorded {
			t.Error("network preceded durable request record")
		}
		if r.Header.Get("X-API-Key") != "SECRET" || r.Header.Get("If-Match") != `"`+oscar.OrdinaryProfileHash+`"` {
			t.Error("missing ingress contract")
		}
		w.Header().Set("X-Oscar-Profile-Revision", oscar.OrdinaryProfileHash)
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()
	client, err := historyqual.NewIngress(server.URL+"/api/v1/webhookreceiver/webhook/corrtest_ordinary_v1", "SECRET")
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Send(context.Background(), p, p.Events[0], func(historyqual.Entry) error { return errors.New("disk full") }); err == nil || calls != 0 {
		t.Fatal("recording failure sent traffic", err, calls)
	}
	entries := []historyqual.Entry{}
	if err := client.Send(context.Background(), p, p.Events[0], func(e historyqual.Entry) error { recorded = true; entries = append(entries, e); return nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(entries) != 2 || entries[0].Request == nil || entries[1].Outcome != "accepted" {
		t.Fatal(calls, entries)
	}
}

func TestIngressRejectsRedirectAndUnpinnedResponse(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Now().UTC(), 2, 15, 10)
	redirected := false
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected = true }))
	defer destination.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	client, _ := historyqual.NewIngress(server.URL+"/api/v1/webhookreceiver/webhook/corrtest_ordinary_v1", "SECRET")
	if err := client.Send(context.Background(), p, p.Events[0], func(historyqual.Entry) error { return nil }); err == nil || redirected {
		t.Fatal("redirect accepted or credential forwarded", err)
	}
	if _, err := historyqual.NewIngress("http://not-loopback.example/api/v1/webhookreceiver/webhook/corrtest_ordinary_v1", "secret"); err == nil {
		t.Fatal("insecure remote transport")
	}
}
