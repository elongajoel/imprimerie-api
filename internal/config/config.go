package config

import (
	"errors"
	"os"
	"strconv"
	"time"
	_ "time/tzdata" // Embarque la base de fuseaux IANA (indispensable sous Windows)
)

type Config struct {
	Port        string
	DatabaseURL string
	CORSOrigin  string
	Location    *time.Location

	TokenTTL time.Duration

	// Seed du premier compte ADMIN (utilisé uniquement si aucun ADMIN n'existe).
	AdminFullName string
	AdminUsername string
	AdminEmail    string
	AdminPassword string
}

func Load() (*Config, error) {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		return nil, errors.New("DATABASE_URL est obligatoire")
	}

	corsOrigin := os.Getenv("CORS_ORIGIN")
	if corsOrigin == "" {
		corsOrigin = "http://localhost:5173"
	}

	loc, err := time.LoadLocation("Africa/Lubumbashi")
	if err != nil {
		return nil, err
	}

	tokenTTLHours := 720 // 30 jours
	if raw := os.Getenv("TOKEN_TTL_HOURS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return nil, errors.New("TOKEN_TTL_HOURS doit être un entier positif")
		}
		tokenTTLHours = n
	}

	adminFullName := os.Getenv("ADMIN_FULL_NAME")
	if adminFullName == "" {
		adminFullName = "Administrateur"
	}

	return &Config{
		Port:          port,
		DatabaseURL:   dbURL,
		CORSOrigin:    corsOrigin,
		Location:      loc,
		TokenTTL:      time.Duration(tokenTTLHours) * time.Hour,
		AdminFullName: adminFullName,
		AdminUsername: os.Getenv("ADMIN_USERNAME"),
		AdminEmail:    os.Getenv("ADMIN_EMAIL"),
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),
	}, nil
}
