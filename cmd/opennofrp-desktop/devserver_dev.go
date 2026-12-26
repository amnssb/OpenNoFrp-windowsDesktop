//go:build dev

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"opennofrp-windowsdesktop/frontend"
	"opennofrp-windowsdesktop/internal/app"
)

func runDevServerCommand(args []string) error {
	fs := flag.NewFlagSet("dev-server", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:18492", "HTTP listen address for dev/preview bridge")
	storeDir := fs.String("store-dir", "", "Optional desktop store directory override")
	ipcAddr := fs.String("ipc", "", "Optional local daemon IPC address override")
	if err := fs.Parse(args); err != nil {
		return err
	}

	application, err := app.NewApp(app.AppOptions{
		StoreDir: *storeDir,
		IPCAddr:  *ipcAddr,
	})
	if err != nil {
		return err
	}
	return runDevServer(application, *addr)
}

func runDevServer(application *app.App, addr string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	application.Startup(ctx, nil, nil)
	defer application.Shutdown(context.Background())

	srv := &http.Server{
		Addr:              addr,
		Handler:           app.NewHTTPBridge(application, frontend.Assets()),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		fmt.Printf("[OpenNoFrp Desktop] Preview server listening at http://%s\n", addr)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		fmt.Println("\n[OpenNoFrp Desktop] Shutting down preview server...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
