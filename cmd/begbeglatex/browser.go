package main

import (
	"os"
	"os/exec"
	"runtime"
)

const chromeApp = "/Applications/Google Chrome.app"

// browserCommand returns the argv that opens url. On macOS, Chrome is preferred in --app mode
// so the editor gets its own window without tabs and an address bar.
func browserCommand(goos, url string, exists func(string) bool) []string {
	switch goos {
	case "darwin":
		if exists(chromeApp) {
			return []string{"open", "-na", "Google Chrome", "--args", "--app=" + url}
		}
		return []string{"open", url}
	case "windows":
		return []string{"rundll32", "url.dll,FileProtocolHandler", url}
	default:
		return []string{"xdg-open", url}
	}
}

func openBrowser(url string) error {
	argv := browserCommand(runtime.GOOS, url, func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	})
	cmd := exec.Command(argv[0], argv[1:]...)
	if err := cmd.Start(); err != nil {
		return err
	}
	// Reap the launcher without blocking startup; it exits once the browser has the URL.
	go cmd.Wait()
	return nil
}
