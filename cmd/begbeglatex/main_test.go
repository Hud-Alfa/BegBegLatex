package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/server"
)

func TestBrowserCommand(t *testing.T) {
	const url = "http://127.0.0.1:5000/#n=abc"
	yes := func(string) bool { return true }
	no := func(string) bool { return false }
	cases := []struct {
		goos   string
		exists func(string) bool
		want   []string
	}{
		{"darwin", yes, []string{"open", "-na", "Google Chrome", "--args", "--app=" + url}},
		{"darwin", no, []string{"open", url}},
		{"windows", no, []string{"rundll32", "url.dll,FileProtocolHandler", url}},
		{"linux", no, []string{"xdg-open", url}},
	}
	for _, c := range cases {
		if got := browserCommand(c.goos, url, c.exists); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q, want %q", c.goos, got, c.want)
		}
	}
}

func TestIdleTimer(t *testing.T) {
	var fired atomic.Int32
	it := newIdleTimer(50*time.Millisecond, 30*time.Millisecond, func() { fired.Add(1) })
	it.Clients(1)
	time.Sleep(100 * time.Millisecond)
	if fired.Load() != 0 {
		t.Fatal("fired while a client was connected")
	}
	it.Clients(0)
	it.Clients(1) // a reload reconnects before the grace period ends
	time.Sleep(60 * time.Millisecond)
	if fired.Load() != 0 {
		t.Fatal("fired after a reconnect")
	}
	it.Clients(0)
	time.Sleep(100 * time.Millisecond)
	if fired.Load() != 1 {
		t.Fatalf("fired %d times after the last client left", fired.Load())
	}

	var never atomic.Int32
	newIdleTimer(20*time.Millisecond, time.Hour, func() { never.Add(1) })
	time.Sleep(80 * time.Millisecond)
	if never.Load() != 1 {
		t.Fatal("did not fire when no client ever connected")
	}
}

func TestRotatingLog(t *testing.T) {
	p := filepath.Join(t.TempDir(), "app.log")
	l, err := openLog(p, 100)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("x", 39) + "\n"
	for range 5 {
		if _, err := l.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	l.Close()
	cur, _ := os.ReadFile(p)
	old, _ := os.ReadFile(p + ".1")
	if len(cur) > 100 || len(old) > 100 || len(cur)+len(old) < 3*len(line) {
		t.Fatalf("current %d bytes, rotated %d bytes", len(cur), len(old))
	}

	// A file already over the limit is rotated on open.
	os.WriteFile(p, []byte(strings.Repeat("y", 200)), 0o600)
	l, err = openLog(p, 100)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	if st, _ := os.Stat(p); st.Size() != 0 {
		t.Fatalf("log not rotated on open: %d bytes", st.Size())
	}
}

func TestLiveInstance(t *testing.T) {
	const token = "tok"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(server.TokenHeader) != token {
			http.Error(w, `{"code":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/info":
			w.Write([]byte(`{"version":"dev"}`))
		case "POST /api/launch-nonce":
			w.Write([]byte(`{"nonce":"n1"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	port := ts.Listener.Addr().(*net.TCPAddr).Port
	lock := filepath.Join(t.TempDir(), "instance.json")

	if _, ok := liveInstance(lock); ok {
		t.Fatal("missing lock file reported live")
	}
	writeLock(t, lock, instance{Port: port, Token: "stale"})
	if _, ok := liveInstance(lock); ok {
		t.Fatal("instance with a wrong token reported live")
	}
	inst := instance{Port: port, Token: token}
	writeLock(t, lock, inst)
	got, ok := liveInstance(lock)
	if !ok || got.Token != token {
		t.Fatalf("live instance = %+v, %v", got, ok)
	}
	if n, err := got.launchNonce(); err != nil || n != "n1" {
		t.Fatalf("launch nonce = %q, %v", n, err)
	}
	if _, err := (instance{Port: port, Token: "stale"}).launchNonce(); err == nil {
		t.Fatal("launch nonce with a wrong token succeeded")
	}

	writeLock(t, lock, instance{Port: port, Token: "newer"})
	inst.remove(lock)
	if _, err := os.Stat(lock); err != nil {
		t.Fatal("removed a lock file owned by another instance")
	}
	(instance{Port: port, Token: "newer"}).remove(lock)
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatal("own lock file not removed")
	}
}

func writeLock(t *testing.T, path string, i instance) {
	t.Helper()
	data, _ := json.Marshal(i)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireIsExclusive(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "instance.json")
	const n = 8
	var wins atomic.Int32
	var wg sync.WaitGroup
	for k := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Nobody serves port 1, so losers wait out their short limit and give up.
			i := instance{Port: 1, Token: fmt.Sprint("tok", k)}
			if _, ok, _ := i.acquire(lock, 300*time.Millisecond); ok {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d instances acquired the lock, want 1", wins.Load())
	}
}

func TestAcquireTakesOverStaleLock(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "instance.json")
	writeLock(t, lock, instance{Port: 1, Token: "dead"})
	old := time.Now().Add(-time.Hour)
	os.Chtimes(lock, old, old)

	me := instance{Port: 2, Token: "me"}
	if _, ok, err := me.acquire(lock, time.Second); err != nil || !ok {
		t.Fatalf("acquire over a stale lock: ok=%v err=%v", ok, err)
	}
	if cur, _ := readInstance(lock); cur.Token != "me" {
		t.Fatalf("lock holds %+v", cur)
	}
}

func TestAcquireDefersToLiveInstance(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"version":"dev"}`))
	}))
	defer ts.Close()
	port := ts.Listener.Addr().(*net.TCPAddr).Port
	lock := filepath.Join(t.TempDir(), "instance.json")
	writeLock(t, lock, instance{Port: port, Token: "running"})

	other, ok, err := (instance{Port: 2, Token: "me"}).acquire(lock, time.Second)
	if err != nil || ok || other.Token != "running" {
		t.Fatalf("acquire = %+v, %v, %v", other, ok, err)
	}
}
