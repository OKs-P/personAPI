package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "personAPI/docs"
	"personAPI/internal/api"
	"personAPI/internal/config"
	"personAPI/internal/logger"

	_ "github.com/lib/pq"
	"github.com/pressly/goose/v3"
	"github.com/rs/cors"
	httpSwagger "github.com/swaggo/http-swagger"
	"go.uber.org/zap"
)

// @title Person API
// @version 1.0
// @description API для работы с информацией о людях
// @host localhost:8080
// @BasePath /
func main() {
	logger.Init()
	defer logger.Sync()

	cfg, err := config.LoadConfig()
	if err != nil {
		logger.Log.Fatal("Failed to load config", zap.Error(err))
	}

	logger.Log.Info("Configuration loaded",
		zap.String("DB_URL", cfg.DBURL),
		zap.String("Port", cfg.Port))

	if strings.Contains(cfg.DBURL, "localhost") || strings.Contains(cfg.DBURL, "::1") {
		logger.Log.Fatal("Invalid DB_URL - must use 'db' host in Docker environment")
	}

	dbConn, err := waitForDB(cfg.DBURL)
	if err != nil {
		logger.Log.Fatal("Failed to connect to database", zap.Error(err))
	}
	defer dbConn.Close()

	if err := goose.Up(dbConn, "migrations"); err != nil {
		logger.Log.Fatal("Failed to run migrations", zap.Error(err))
	}

	personHandler := api.NewPersonHandler(dbConn, cfg)

	router := http.NewServeMux()
	router.Handle("/persons", personHandler)
	router.Handle("/persons/all", personHandler)
	router.Handle("/health", api.HealthHandler(dbConn))
	router.Handle("/swagger/", httpSwagger.WrapHandler)

	corsMiddleware := cors.New(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Content-Type", "Accept"},
		AllowCredentials: true,
		Debug:            cfg.Env == "development",
	})

	server := &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      corsMiddleware.Handler(router),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  15 * time.Second,
	}

	go func() {
		logger.Log.Info("Starting server", zap.String("port", cfg.Port))
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Log.Fatal("Server failed to start", zap.Error(err))
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	logger.Log.Info("Shutting down server...")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		logger.Log.Fatal("Server forced to shutdown", zap.Error(err))
	}

	logger.Log.Info("Server exited properly")
}

func waitForDB(dbURL string) (*sql.DB, error) {
	var dbConn *sql.DB
	var err error
	maxRetries := 10
	retryInterval := 2 * time.Second

	for i := 0; i < maxRetries; i++ {
		dbConn, err = sql.Open("postgres", dbURL)
		if err == nil {
			err = dbConn.Ping()
			if err == nil {
				logger.Log.Info("Successfully connected to database")
				return dbConn, nil
			}
			dbConn.Close()
		}

		logger.Log.Warn("Failed to connect to database, retrying...",
			zap.Int("attempt", i+1),
			zap.Error(err))

		if i < maxRetries-1 {
			time.Sleep(retryInterval)
		}
	}

	return nil, fmt.Errorf("after %d attempts: %w", maxRetries, err)
}
