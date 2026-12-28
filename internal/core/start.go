package core

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/disgoorg/disgo"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/Neon-Genesis-Linux/pen-bot/internal/db"
)

var (
	// Version is overridden via flake or Docker build args.
	Version = "dev"
	// Commit is overridden via flake or Docker build args.
	Commit = "dev"
)

// Start is the central entrypoint to the bot.
func Start(ctx context.Context, token string, guildIDs []snowflake.ID) error {
	slog.Info("starting pen bot...", "version", Version, "commit", Commit)
	slog.Info("disgo version", slog.String("version", disgo.Version))

	if len(guildIDs) > 0 {
		slog.Info("syncing commands to guilds", slog.Int("guild_count", len(guildIDs)))
	} else {
		slog.Info("syncing commands globally")
	}
	slog.Info("configured gateway intents", slog.Int64("intents", int64(requiredIntents)))

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Reopen the process-wide group in case Start runs again in this process.
	backgroundWorkers.reset()
	var databaseStartup sync.WaitGroup
	router.DefaultContext(func() context.Context { return runCtx })
	listeners := make([]bot.EventListener, 0, len(eventListeners)+1)
	listeners = append(listeners, router)
	for _, newListener := range eventListeners {
		listeners = append(listeners, newListener(runCtx))
	}

	client, err := disgo.New(token,
		bot.WithGatewayConfigOpts(
			gateway.WithIntents(requiredIntents),
		),
		bot.WithEventListeners(listeners...),
	)
	if err != nil {
		return err
	}
	defer func() {
		// Stop new work, then let listeners that are already running finish
		// before closing the REST client they reply through.
		cancel()
		backgroundWorkers.stopAndWait()

		closeCtx, closeCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer closeCancel()
		client.Close(closeCtx)

		// Wait for the opener before clearing the global handle, so startup
		// cannot publish a handle after CloseDB. The database is closed last.
		databaseStartup.Wait()
		db.CloseDB()
	}()

	if err = handler.SyncCommands(client, commandDefs, guildIDs); err != nil {
		return err
	}

	if err = client.OpenGateway(ctx); err != nil {
		return err
	}

	cleanupInterval := db.ParseCleanupIntervalEnv("DB_CACHE_CLEANUP_INTERVAL", 15)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("cache cleanup panicked", "recover", r)
			}
		}()
		db.StartCleanup(runCtx, cleanupInterval)
	}()

	databaseStartup.Add(1)
	go func() {
		defer databaseStartup.Done()
		defer func() {
			if r := recover(); r != nil {
				slog.Error("db connect panicked", "recover", r)
			}
		}()
		connectDBWithRetry(runCtx)
	}()

	slog.Info("pen bot is now running. Press CTRL-C to exit.")
	s := make(chan os.Signal, 1)
	signal.Notify(s, syscall.SIGINT, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(s)

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s:
		return nil
	}
}

// connectDBWithRetry opens the database and applies the migrations to it.
//
// The database is a local file, so opening it normally succeeds on the first
// attempt. The retry is for the case where the file is not reachable yet,
// such as a volume that has not been mounted when the container starts. The
// bot stays up while this runs, and runs without a database if it never
// succeeds.
func connectDBWithRetry(ctx context.Context) {
	var dbClient *db.DB
	var err error

	for attempt := range 10 {
		dbClient, err = db.NewFromEnvContext(ctx)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, db.ErrInvalidInstanceID) {
			slog.Error("database disabled", "error", err)
			return
		}
		slog.Warn("db connection attempt failed", "attempt", attempt+1, "error", err)
		if attempt == 9 {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(attempt+1) * 2 * time.Second):
		}
	}
	if err != nil {
		slog.Error("db unavailable after retries", "error", err)
		return
	}

	if err := db.ApplyMigrations(ctx, dbClient); err != nil {
		if ctx.Err() == nil {
			slog.Error("db migration failed", "error", err)
		}
		_ = dbClient.Close()
		return
	}

	if ctx.Err() != nil {
		_ = dbClient.Close()
		return
	}
	db.SetGlobalDB(dbClient)
	slog.Info("db connected and ready")
}
