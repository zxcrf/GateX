package main

//go:generate go run github.com/google/wire/cmd/wire

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/server/lifecycle"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service" // GATEX-HOOK
	"github.com/Wei-Shaw/sub2api/internal/setup"
	"github.com/Wei-Shaw/sub2api/internal/web"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

//go:embed VERSION
var embeddedVersion string

// Build-time variables (can be set by ldflags)
var (
	Version   = ""
	Commit    = "unknown"
	Date      = "unknown"
	BuildType = "source" // "source" for manual builds, "release" for CI builds (set by ldflags)
)

func init() {
	// 如果 Version 已通过 ldflags 注入（例如 -X main.Version=...），则不要覆盖。
	if strings.TrimSpace(Version) != "" {
		return
	}

	// 默认从 embedded VERSION 文件读取版本号（编译期打包进二进制）。
	Version = strings.TrimSpace(embeddedVersion)
	if Version == "" {
		Version = "0.0.0-dev"
	}
}

// initLogger configures the default slog handler based on gin.Mode().
// In non-release mode, Debug level logs are enabled.
func main() {
	service.RequireGatexTokenGuard() // GATEX-HOOK: fail closed until the GateX module installs the guard
	logger.InitBootstrap()
	defer logger.Sync()

	// Parse command line flags
	setupMode := flag.Bool("setup", false, "Run setup wizard in CLI mode")
	showVersion := flag.Bool("version", false, "Show version information")
	flag.Parse()

	if *showVersion {
		log.Printf("Sub2API %s (commit: %s, built: %s)\n", Version, Commit, Date)
		return
	}

	// CLI setup mode
	if *setupMode {
		if err := setup.RunCLI(); err != nil {
			log.Fatalf("Setup failed: %v", err)
		}
		return
	}

	// Check if setup is needed
	if setup.NeedsSetup() {
		// Check if auto-setup is enabled (for Docker deployment)
		if setup.AutoSetupEnabled() {
			log.Println("Auto setup mode enabled...")
			if err := setup.AutoSetupFromEnv(); err != nil {
				log.Fatalf("Auto setup failed: %v", err)
			}
			// Continue to main server after auto-setup
		} else {
			log.Println("First run detected, starting setup wizard...")
			runSetupServer()
			return
		}
	}

	// Normal server mode
	runMainServer()
}

func runSetupServer() {
	r := gin.New()
	r.Use(middleware.Recovery())
	r.Use(middleware.CORS(config.CORSConfig{}))
	r.Use(middleware.SecurityHeaders(config.CSPConfig{Enabled: true, Policy: config.DefaultCSPPolicy}, nil))

	// Register setup routes
	setup.RegisterRoutes(r)

	// Serve embedded frontend if available
	if web.HasEmbeddedFrontend() {
		r.Use(web.ServeGateXSetupFrontend()) // GATEX-HOOK: setup wizard lives under /console/
	}

	// Get server address from config.yaml or environment variables (SERVER_HOST, SERVER_PORT)
	// This allows users to run setup on a different address if needed
	addr := config.GetServerAddress()
	log.Printf("Setup wizard available at http://%s", addr)
	log.Println("Complete the setup wizard to configure Sub2API")

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)

	server := &http.Server{
		Addr:              addr,
		Handler:           r,
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       120 * time.Second,
		Protocols:         protocols,
	}

	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("Failed to start setup server: %v", err)
	}
}

func runMainServer() {
	cfg, err := config.LoadForBootstrap()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}
	if err := logger.Init(logger.OptionsFromConfig(cfg.Log)); err != nil {
		log.Fatalf("Failed to initialize logger: %v", err)
	}
	if cfg.RunMode == config.RunModeSimple {
		log.Println("⚠️  WARNING: Running in SIMPLE mode - billing and quota checks are DISABLED")
	}

	buildInfo := handler.BuildInfo{
		Version:   Version,
		BuildType: BuildType,
	}

	app, err := initializeApplication(buildInfo)
	if err != nil {
		log.Fatalf("Failed to initialize application: %v", err)
	}
	shutdownLog := logger.L().With(zap.String("component", "server.shutdown"))
	defer shutdownLog.Info("shutdown.exit") // deferred first: runs last
	defer app.Cleanup()
	defer app.GateX.Close() // GATEX-HOOK: runs before Cleanup, stops the projection drain loop
	if app.PluginManager != nil {
		if err := app.PluginManager.Start(context.Background()); err != nil {
			log.Printf("Plugin manager started in degraded state: %v", err)
		}
	}
	if app.PromptAudit != nil {
		if err := app.PromptAudit.Start(context.Background()); err != nil {
			// Startup continues so unrelated APIs stay up. Fail-closed (unavailable)
			// applies only when a persisted blocking policy was observed; without
			// blocking intent, Prompt Audit stays ModeOff so the gateway remains
			// usable and administrators can still disable the feature (#4560).
			log.Printf("Prompt Audit started in degraded state: %v", err)
		}
	}

	// 启动服务器
	go func() {
		if err := app.Server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("Failed to start server: %v", err)
		}
	}()

	log.Printf("Server started on %s", app.Server.Addr)

	// 等待中断信号
	quit := make(chan os.Signal, 2)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	sig := <-quit

	// 优雅停机（滚动升级不打断进行中的流式请求）：摘流量 → 等收敛 → 停止接新连接 →
	// 等在途请求结束（到时按协议结束剩余的流）→ 冲刷用量 → GateX.Close / Cleanup（defer）。
	drainDelay := time.Duration(cfg.Server.DrainDelaySeconds) * time.Second
	shutdownTimeout := time.Duration(cfg.Server.ShutdownTimeoutSeconds) * time.Second
	shutdownLog.Info("shutdown.signal_received",
		zap.String("signal", sig.String()),
		zap.Duration("drain_delay", drainDelay),
		zap.Duration("shutdown_timeout", shutdownTimeout),
	)
	// A second signal (Ctrl-C twice) ends the remaining streams at once.
	abort := make(chan struct{})
	go func() {
		s := <-quit
		shutdownLog.Warn("shutdown.second_signal", zap.String("signal", s.String()))
		close(abort)
	}()
	lifecycle.Default().GracefulShutdown(app.Server, lifecycle.ShutdownOptions{
		DrainDelay: drainDelay,
		Timeout:    shutdownTimeout,
		Abort:      abort,
		Logger:     logger.L(),
	})
	flushUsageRecords(app.UsageRecords, shutdownLog)
}

// usageFlushTimeout bounds the wait for the usage records of the requests that
// finished during the shutdown. Each task has its own timeout
// (gateway.usage_record.task_timeout_seconds) and runs on up to
// auto_scale_max_workers workers, so the queue normally drains in seconds.
const usageFlushTimeout = 20 * time.Second

// flushUsageRecords stops the usage record pool and waits for its queue, so the
// usage of every request that finished before the server stopped is written
// before the stores it writes through are closed (app.GateX.Close, app.Cleanup).
func flushUsageRecords(pool *service.UsageRecordWorkerPool, log *zap.Logger) {
	if pool == nil {
		return
	}
	start := time.Now()
	before := pool.Stats()
	done := make(chan struct{})
	go func() {
		pool.Stop()
		close(done)
	}()
	select {
	case <-done:
		after := pool.Stats()
		log.Info("shutdown.usage_flushed",
			zap.Uint64("queued_at_start", before.WaitingTasks),
			zap.Int64("running_at_start", before.RunningWorkers),
			zap.Uint64("completed_tasks", after.CompletedTasks),
			zap.Uint64("failed_tasks", after.FailedTasks),
			zap.Uint64("dropped_pool_stopped", after.DroppedPoolStopped),
			zap.Duration("elapsed", time.Since(start)),
		)
	case <-time.After(usageFlushTimeout):
		now := pool.Stats()
		// Cleanup stops the pool again and waits for it (same Stop); this only
		// stops blocking the log here.
		log.Warn("shutdown.usage_flush_slow",
			zap.Uint64("waiting_tasks", now.WaitingTasks),
			zap.Int64("running_workers", now.RunningWorkers),
			zap.Duration("waited", usageFlushTimeout),
		)
	}
}
