// Command operator runs the ModelServer controller.
//
// In a cluster it uses the pod's service account. For local development run
// `kubectl proxy` and start it with -api http://127.0.0.1:8001.
package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/ashokjangra1003/modelserve-operator/internal/controller"
	"github.com/ashokjangra1003/modelserve-operator/internal/kube"
)

func main() {
	apiURL := flag.String("api", "", "API server URL (e.g. kubectl proxy at http://127.0.0.1:8001); empty means in-cluster")
	namespace := flag.String("namespace", "", "namespace to watch; empty means all namespaces")
	workers := flag.Int("workers", 2, "concurrent reconcile workers")
	health := flag.String("health-addr", ":8081", "address for /healthz")
	debug := flag.Bool("debug", false, "debug logging")
	flag.Parse()

	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))

	var client *kube.Client
	if *apiURL != "" {
		client = kube.New(*apiURL)
	} else {
		var err error
		if client, err = kube.InCluster(); err != nil {
			log.Error("kubernetes client", "err", err)
			os.Exit(1)
		}
	}

	go func() {
		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
		_ = http.ListenAndServe(*health, mux)
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("starting modelserve-operator", "namespace", *namespace, "workers", *workers)
	controller.New(client, *namespace, log).Run(ctx, *workers)
	log.Info("stopped")
}
