// Command begbeglatex is the local LaTeX editor: it serves the embedded UI on 127.0.0.1 and
// opens it in the browser.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/begbeglatex/begbeglatex/internal/events"
	"github.com/begbeglatex/begbeglatex/internal/paths"
	"github.com/begbeglatex/begbeglatex/internal/prefs"
	"github.com/begbeglatex/begbeglatex/internal/server"
	"github.com/begbeglatex/begbeglatex/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const (
	idleAfterLastClient = 2 * time.Minute
	idleBeforeFirst     = 10 * time.Minute
	shutdownTimeout     = 10 * time.Second
	logMaxBytes         = 5 << 20
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "begbeglatex:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("begbeglatex", flag.ContinueOnError)
	listen := fs.String("listen", "", "development only: listen on this address instead of 127.0.0.1:<free port>")
	noBrowser := fs.Bool("no-browser", false, "do not open the browser")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println(version)
		return nil
	}

	appData, err := paths.AppDataDir()
	if err != nil {
		return fmt.Errorf("app data dir: %w", err)
	}
	projectsDir, err := paths.DocumentsProjectsDir()
	if err != nil {
		return fmt.Errorf("projects dir: %w", err)
	}
	for _, d := range []string{appData, projectsDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}

	logw, err := openLog(filepath.Join(appData, "begbeglatex.log"), logMaxBytes)
	if err != nil {
		return fmt.Errorf("log file: %w", err)
	}
	defer logw.Close()
	logger := slog.New(slog.NewTextHandler(io.MultiWriter(os.Stderr, logw), nil))

	token, err := newToken()
	if err != nil {
		return err
	}
	addr := "127.0.0.1:0"
	if *listen != "" {
		addr = *listen
	}
	lockPath := filepath.Join(appData, "instance.json")
	// Fast path, before binding a port: a running instance only needs to be focused.
	if inst, ok := liveInstance(lockPath); ok {
		return focusRunning(inst, *noBrowser)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	inst := instance{Port: port, Token: token, PID: os.Getpid()}
	other, ok, err := inst.acquire(lockPath, lockAcquireLimit)
	if err != nil || !ok {
		ln.Close()
		if err != nil {
			return fmt.Errorf("instance lock: %w", err)
		}
		return focusRunning(other, *noBrowser)
	}
	defer inst.remove(lockPath)

	prefsHolder, err := server.LoadPrefs(prefs.Path(appData))
	if err != nil {
		logger.Warn("prefs unreadable, using defaults", "err", err)
	}
	bus := &events.Bus{}
	app, err := wire(projectsDir, appData, bus, prefsHolder.Get, logger)
	if err != nil {
		ln.Close()
		return err
	}
	defer app.Close()

	quit := make(chan struct{}, 1)
	requestQuit := func() {
		select {
		case quit <- struct{}{}:
		default:
		}
	}
	idle := newIdleTimer(idleBeforeFirst, idleAfterLastClient, func() {
		logger.Info("no browser connected, exiting")
		requestQuit()
	})
	defer idle.Stop()

	srv := server.New(server.Deps{
		Version:   version,
		Token:     token,
		Port:      port,
		Projects:  app.Projects,
		Scheduler: app.Scheduler,
		Engine:    app.Engine,
		History:   app.History,
		Comments:  app.Comments,
		Git:       app.Git,
		Prefs:     prefsHolder,
		Bus:       bus,
		UI:        web.Dist,
		Log:       logger,
		OnQuit:    requestQuit,
		OnClients: idle.Clients,
	})
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	httpSrv.RegisterOnShutdown(srv.CloseStreams)

	serveErr := make(chan error, 1)
	go func() { serveErr <- httpSrv.Serve(ln) }()

	logger.Info("started", "version", version, "addr", ln.Addr().String(), "projects", projectsDir)
	nonce, err := srv.NewLaunchNonce()
	if err != nil {
		return err
	}
	if err := launch(server.LaunchURL(port, nonce), *noBrowser); err != nil {
		logger.Warn("could not open the browser; open the URL printed above", "err", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case <-ctx.Done():
		logger.Info("signal received, shutting down")
	case <-quit:
		logger.Info("quit requested, shutting down")
	case err := <-serveErr:
		return err
	}

	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := httpSrv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Warn("shutdown", "err", err)
	}
	return nil
}

// launch prints and opens a launch URL. The printed URL is only useful with -no-browser:
// otherwise the browser has already spent its nonce.
func launch(url string, noBrowser bool) error {
	if noBrowser {
		fmt.Println("BegBegLatex", version, "running; open within a minute:", url)
		return nil
	}
	fmt.Println("BegBegLatex", version, "running")
	return openBrowser(url)
}

func focusRunning(inst instance, noBrowser bool) error {
	nonce, err := inst.launchNonce()
	if err != nil {
		return fmt.Errorf("running instance on port %d: %w", inst.Port, err)
	}
	return launch(server.LaunchURL(inst.Port, nonce), noBrowser)
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
