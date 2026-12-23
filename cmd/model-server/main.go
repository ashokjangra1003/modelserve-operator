// Command model-server loads a trained model and serves predictions over
// HTTP. The operator runs it as the container in each ModelServer Deployment.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ashokjangra1003/modelserve-operator/internal/model"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	path := strings.TrimPrefix(env("MODEL_URI", "file:///models/sentiment.json"), "file://")
	m, err := model.Load(path)
	if err != nil {
		log.Error("load model", "path", path, "err", err)
		os.Exit(1)
	}
	if n := os.Getenv("MODEL_NAME"); n != "" {
		m.Name = n
	}
	srv := &http.Server{
		Addr:              ":" + env("PORT", "8080"),
		Handler:           model.NewServer(m).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shut) // finish in-flight requests on pod termination
	}()
	log.Info("serving model", "name", m.Name, "vocabulary", len(m.Weights), "addr", srv.Addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server", "err", err)
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
