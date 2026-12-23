package restart

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestScheduleDebouncesToOneRestart(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/containers/authelia/restart") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	r, err := New("tcp://"+strings.TrimPrefix(srv.URL, "http://"), "authelia", 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	r.Schedule()
	r.Schedule()
	r.Schedule()
	if !r.Status().Pending {
		t.Fatal("expected pending restart")
	}
	time.Sleep(200 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("restarts = %d, want 1", got)
	}
	if s := r.Status(); s.Pending || s.LastRestart == nil {
		t.Fatalf("unexpected status %+v", s)
	}
}

func TestRestartErrorKeepsPending(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer srv.Close()
	r, _ := New("tcp://"+strings.TrimPrefix(srv.URL, "http://"), "authelia", time.Hour)
	r.Schedule()
	if err := r.RestartNow(); err == nil {
		t.Fatal("expected error")
	}
	if s := r.Status(); !s.Pending || s.LastError == "" {
		t.Fatalf("unexpected status %+v", s)
	}
}

func TestDisabled(t *testing.T) {
	r, err := New("", "", time.Second)
	if err != nil || r != nil {
		t.Fatalf("got %v %v", r, err)
	}
	r.Schedule() // nil-safe
	if r.Status().Enabled {
		t.Fatal("expected disabled")
	}
}
