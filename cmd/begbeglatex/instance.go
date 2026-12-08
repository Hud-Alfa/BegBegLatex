package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/fsutil"
	"github.com/begbeglatex/begbeglatex/internal/server"
)

// instance is the single-instance lock file. It holds the session token, so it is private
// to the user (0600).
type instance struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

// Lock timing. A starting instance creates the lock before it serves HTTP, so a lock that
// does not answer yet is only treated as stale once it is older than lockStartGrace.
const (
	lockProbeTimeout = 2 * time.Second
	lockStartGrace   = 15 * time.Second
	lockRetryEvery   = 200 * time.Millisecond
	lockAcquireLimit = 30 * time.Second
)

func readInstance(path string) (instance, bool) {
	var i instance
	found, err := fsutil.ReadJSON(path, &i)
	if !found || err != nil || i.Port <= 0 || i.Port > 65535 || i.Token == "" {
		return instance{}, false
	}
	return i, true
}

// liveInstance reports a running instance recorded in path. A stale file (crash, reboot) or a
// different program now owning the port fails the token check and is ignored.
func liveInstance(path string) (instance, bool) {
	i, ok := readInstance(path)
	if !ok {
		return instance{}, false
	}
	return i, i.answers(lockProbeTimeout)
}

func (i instance) answers(timeout time.Duration) bool {
	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(i.Port)+"/api/info", nil)
	if err != nil {
		return false
	}
	req.Header.Set(server.TokenHeader, i.Token)
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var info struct{ Version string }
	return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&info) == nil
}

// launchNonce asks the running instance for a launch nonce, authenticated with the token
// from the lock file.
func (i instance) launchNonce() (string, error) {
	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(i.Port)+"/api/launch-nonce", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set(server.TokenHeader, i.Token)
	resp, err := (&http.Client{Timeout: lockProbeTimeout}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var body struct{ Nonce string }
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("launch nonce: HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&body); err != nil || body.Nonce == "" {
		return "", errors.New("launch nonce: unreadable response")
	}
	return body.Nonce, nil
}

// acquire takes the lock at path for i. If another instance holds it and answers, acquire
// returns that instance with ok=false; it gives up after wait. Creation is O_EXCL, so of
// two instances started at once exactly one wins; the other waits for the winner to answer
// and then defers to it.
func (i instance) acquire(path string, wait time.Duration) (other instance, ok bool, err error) {
	data, err := json.Marshal(i)
	if err != nil {
		return instance{}, false, err
	}
	deadline := time.Now().Add(wait)
	for {
		created, err := createExclusive(path, data)
		if err != nil {
			return instance{}, false, err
		}
		if created {
			return instance{}, true, nil
		}
		raw, _ := os.ReadFile(path)
		if cur, ok := liveInstance(path); ok {
			return cur, false, nil
		}
		st, err := os.Stat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue // released meanwhile
		case err != nil:
			return instance{}, false, err
		case time.Since(st.ModTime()) > lockStartGrace:
			removeIfUnchanged(path, raw)
			continue
		}
		if time.Now().After(deadline) {
			return instance{}, false, fmt.Errorf("lock file %s is held by an instance that does not answer", path)
		}
		time.Sleep(lockRetryEvery)
	}
}

func createExclusive(path string, data []byte) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(path)
		return false, werr
	}
	return true, nil
}

// removeIfUnchanged deletes a stale lock only if it still holds what was judged stale, so a
// lock another starter has just created in its place survives. A narrow race remains between
// the re-read and the remove; a second instance it lets through is harmless beyond the
// duplicate window.
func removeIfUnchanged(path string, stale []byte) {
	if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, stale) {
		os.Remove(path)
	}
}

// remove deletes the lock file unless a newer instance has replaced it meanwhile.
func (i instance) remove(path string) {
	if cur, ok := readInstance(path); ok && cur.Token == i.Token {
		os.Remove(path)
	}
}
