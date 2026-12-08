package main

import (
	"encoding/json"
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
	return i, i.answers(2 * time.Second)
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

func (i instance) write(path string) error {
	data, err := json.Marshal(i)
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, data, 0o600)
}

// remove deletes the lock file unless a newer instance has replaced it meanwhile.
func (i instance) remove(path string) {
	if cur, ok := readInstance(path); ok && cur.Token == i.Token {
		os.Remove(path)
	}
}
