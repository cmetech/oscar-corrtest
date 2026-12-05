package oscar_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestNotifierNamesReadsEveryPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/notifiers" || r.URL.Query().Get("perPage") != "100" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if r.URL.Query().Get("page") == "1" {
			fmt.Fprint(w, `{"total_records":101,"records":[`)
			for i := 0; i < 100; i++ {
				if i > 0 {
					fmt.Fprint(w, ",")
				}
				fmt.Fprintf(w, `{"name":"n%d","type":"email"}`, i)
			}
			fmt.Fprint(w, `]}`)
			return
		}
		fmt.Fprint(w, `{"total_records":101,"records":[{"name":"ops-webhook","type":"webhook"}]}`)
	}))
	defer server.Close()
	names, err := newClient(t, server.URL).NotifierNames(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 101 || names[100] != "ops-webhook" {
		t.Fatalf("names = %v", names)
	}
}

func TestNotifierNamesEmptyTargetIsKnownEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"total_records":0,"records":[]}`)
	}))
	defer server.Close()
	names, err := newClient(t, server.URL).NotifierNames(context.Background())
	if err != nil || names == nil || !reflect.DeepEqual(names, []string{}) {
		t.Fatalf("names = %#v err = %v", names, err)
	}
}

func TestNotifierNamesErrorIsReported(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	if _, err := newClient(t, server.URL).NotifierNames(context.Background()); err == nil {
		t.Fatal("expected error")
	}
}
