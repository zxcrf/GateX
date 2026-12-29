// Command gatex-logsink exports GateX's request log to hourly JSONL files in
// the site's Higress/MSE access-log shape (package logsink). It reads the
// gateway's own configuration from the environment: GATEX_REQUEST_LOG_ES_*
// for Elasticsearch and DATABASE_* for PostgreSQL, plus GATEX_LOGSINK_* for
// the export.
package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/lib/pq"
	"github.com/spf13/viper"

	"github.com/Wei-Shaw/sub2api/internal/gatex/logsink"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("gatex logsink: stopped", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	v := viper.New()
	v.AutomaticEnv()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	cfg, err := logsink.LoadConfig(v)
	if err != nil {
		return err
	}

	db, err := sql.Open("postgres", cfg.DB.DSN())
	if err != nil {
		return errors.New("database: invalid connection settings")
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(5 * time.Minute)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	x, err := logsink.New(cfg, db, log)
	if err != nil {
		return err
	}
	if cfg.Listen != "" {
		srv := &http.Server{Addr: cfg.Listen, Handler: x.HealthHandler(), ReadHeaderTimeout: 5 * time.Second}
		go func() {
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("gatex logsink: health endpoint failed", "error", err)
			}
		}()
		defer func() {
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = srv.Shutdown(sctx)
		}()
	}
	return x.Run(ctx)
}
