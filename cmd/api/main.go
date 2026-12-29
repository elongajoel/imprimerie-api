package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"imprimerie-api/internal/auth"
	"imprimerie-api/internal/backup"
	"imprimerie-api/internal/clients"
	"imprimerie-api/internal/governance"
	"imprimerie-api/internal/config"
	"imprimerie-api/internal/database"
	"imprimerie-api/internal/httpx"
	"imprimerie-api/internal/reports"
	"imprimerie-api/internal/services"
	"imprimerie-api/internal/settings"
	syncsvc "imprimerie-api/internal/sync"
	"imprimerie-api/internal/treasury"

	"github.com/joho/godotenv"
)

func main() {
	// 1. Charge le fichier .env (ignoré si absent en production)
	_ = godotenv.Load()

	// 2. Charge la configuration (port, URL PostgreSQL, fuseau Africa/Lubumbashi)
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("erreur configuration: %v", err)
	}

	// 3. Ouvre le pool de connexions PostgreSQL
	pool, err := database.NewPool(context.Background(), cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("erreur connexion base de données: %v", err)
	}
	defer pool.Close()

	// 4. Sème le premier ADMIN si nécessaire
	authSvc := &auth.Service{
		Pool:          pool,
		TokenTTL:      cfg.TokenTTL,
		AdminFullName: cfg.AdminFullName,
		AdminUsername: cfg.AdminUsername,
		AdminEmail:    cfg.AdminEmail,
		AdminPassword: cfg.AdminPassword,
	}
	seeded, err := authSvc.SeedAdmin(context.Background())
	if err != nil {
		log.Fatalf("initialisation ADMIN: %v", err)
	}
	if seeded {
		log.Printf("Premier ADMIN créé (username: %s)", cfg.AdminUsername)
	}

	settingsSvc := &settings.Service{Pool: pool, Location: cfg.Location}
	clientsSvc := &clients.Service{Pool: pool, Location: cfg.Location}
	servicesSvc := &services.Service{Pool: pool, Location: cfg.Location}
	treasurySvc := &treasury.Service{Pool: pool, Location: cfg.Location}
	governanceSvc := &governance.Service{Pool: pool, Location: cfg.Location}
	reportsSvc := &reports.Service{Pool: pool, Location: cfg.Location}
	syncSvc := &syncsvc.Service{
		Pool:       pool,
		Clients:    clientsSvc,
		Services:   servicesSvc,
		Treasury:   treasurySvc,
		Governance: governanceSvc,
	}

	// 5. Définit les routes HTTP
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", healthHandler(pool, cfg.Location))

	auth.RegisterRoutes(mux, authSvc)
	settings.RegisterRoutes(mux, settingsSvc, authSvc)
	clients.RegisterRoutes(mux, clientsSvc, authSvc)
	services.RegisterRoutes(mux, servicesSvc, authSvc)
	treasury.RegisterRoutes(mux, treasurySvc, authSvc)
	governance.RegisterRoutes(mux, governanceSvc, authSvc)
	reports.RegisterRoutes(mux, reportsSvc, authSvc)
	syncsvc.RegisterRoutes(mux, syncSvc, authSvc)

	backupSvc := backup.New(pool, cfg.DatabaseURL, cfg.Location)
	backup.RegisterRoutes(mux, backupSvc, authSvc)

	// 6. Configure et démarre le serveur HTTP avec des timeouts de sécurité
	handler := httpx.Chain(mux,
		httpx.Recoverer,
		httpx.Logger,
		httpx.CORS(cfg.CORSOrigin),
	)

	srv := &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      handler,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	log.Printf("Serveur démarré sur http://localhost:%s (fuseau: %s)", cfg.Port, cfg.Location)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("erreur serveur: %v", err)
	}
}

func healthHandler(pool interface {
	Ping(ctx context.Context) error
}, loc *time.Location) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		w.Header().Set("Content-Type", "application/json")

		if err := pool.Ping(ctx); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"status": "error",
				"db":     "disconnected",
			})
			return
		}

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status": "ok",
			"db":     "connected",
			"time":   time.Now().In(loc).Format(time.RFC3339),
		})
	}
}
