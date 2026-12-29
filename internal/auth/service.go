package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Role string

const (
	RoleAdmin     Role = "ADMIN"
	RoleAccountant Role = "ACCOUNTANT"
)

var (
	ErrInvalidCredentials = errors.New("nom d'utilisateur ou mot de passe incorrect")
	ErrUserInactive       = errors.New("ce compte utilisateur est désactivé")
	ErrDeviceUnauthorized = errors.New("cet appareil a été révoqué par l'administrateur")
	ErrInvalidToken       = errors.New("session invalide ou expirée")
	ErrSessionExpired     = errors.New("session expirée, veuillez vous reconnecter")
	ErrNotFound           = errors.New("ressource introuvable")
	ErrUsernameTaken      = errors.New("ce nom d'utilisateur est déjà pris")
	ErrEmailTaken         = errors.New("cette adresse e-mail est déjà utilisée")
	ErrLastAdmin          = errors.New("impossible de désactiver ou rétrograder le dernier administrateur actif")
	ErrInvalidRole        = errors.New("rôle invalide (ADMIN ou ACCOUNTANT attendu)")
	ErrInvalidInput       = errors.New("données invalides")
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{3,50}$`)

type User struct {
	ID        string    `json:"id"`
	FullName  string    `json:"full_name"`
	Username  string    `json:"username"`
	Email     *string   `json:"email"`
	Role      Role      `json:"role"`
	IsActive  bool      `json:"is_active"`
	CreatedAt time.Time `json:"created_at"`
}

type Device struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	UserID       string     `json:"user_id"`
	IsAuthorized bool       `json:"is_authorized"`
	LastSyncAt   *time.Time `json:"last_sync_at"`
	CreatedAt    time.Time  `json:"created_at"`

	Username string `json:"username,omitempty"`
	FullName string `json:"full_name,omitempty"`
}

type Principal struct {
	User      User    `json:"user"`
	Device    *Device `json:"device"`
	SessionID string  `json:"session_id"`
}

type LoginResult struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	User      User      `json:"user"`
	Device    Device    `json:"device"`
}

type Service struct {
	Pool     *pgxpool.Pool
	TokenTTL time.Duration

	AdminFullName string
	AdminUsername string
	AdminEmail    string
	AdminPassword string
}

// SeedAdmin crée le premier compte ADMIN si aucun n'existe.
// Renvoie true si un compte a été créé.
func (s *Service) SeedAdmin(ctx context.Context) (bool, error) {
	var adminCount int
	if err := s.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE role = 'ADMIN'`).Scan(&adminCount); err != nil {
		return false, fmt.Errorf("compter les admins: %w", err)
	}
	if adminCount > 0 {
		return false, nil
	}

	if s.AdminUsername == "" || s.AdminPassword == "" || s.AdminEmail == "" {
		return false, errors.New("aucun ADMIN en base : définissez ADMIN_USERNAME, ADMIN_EMAIL et ADMIN_PASSWORD dans .env")
	}

	hash, err := HashPassword(s.AdminPassword)
	if err != nil {
		return false, fmt.Errorf("mot de passe ADMIN: %w", err)
	}

	fullName := strings.TrimSpace(s.AdminFullName)
	if fullName == "" {
		fullName = "Administrateur"
	}

	_, err = s.Pool.Exec(ctx, `
		INSERT INTO users (full_name, username, email, password_hash, role)
		VALUES ($1, $2, $3, $4, 'ADMIN')`,
		fullName, strings.TrimSpace(s.AdminUsername), strings.TrimSpace(s.AdminEmail), hash,
	)
	if err != nil {
		return false, fmt.Errorf("création du premier ADMIN: %w", err)
	}

	return true, nil
}

func (s *Service) Login(ctx context.Context, username, password, deviceName string) (*LoginResult, error) {
	username = strings.TrimSpace(username)
	deviceName = strings.TrimSpace(deviceName)
	if username == "" || password == "" || deviceName == "" {
		return nil, ErrInvalidCredentials
	}

	var (
		u        User
		email    pgtype.Text
		hash     string
		passwordOK bool
	)

	err := s.Pool.QueryRow(ctx, `
		SELECT id::text, full_name, username, email, password_hash, role, is_active, created_at
		FROM users
		WHERE lower(username) = lower($1)`, username,
	).Scan(&u.ID, &u.FullName, &u.Username, &email, &hash, &u.Role, &u.IsActive, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		// Vérification factice pour lisser le temps de réponse (anti-énumération).
		_, _ = VerifyPassword("$argon2id$v=19$m=65536,t=2,p=4$c2FsdHNhbHRzYWx0c2FsdA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", password)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, fmt.Errorf("charger l'utilisateur: %w", err)
	}
	if email.Valid {
		u.Email = &email.String
	}

	passwordOK, err = VerifyPassword(hash, password)
	if err != nil {
		return nil, fmt.Errorf("vérifier le mot de passe: %w", err)
	}
	if !passwordOK {
		return nil, ErrInvalidCredentials
	}
	if !u.IsActive {
		return nil, ErrUserInactive
	}

	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	device, err := findOrCreateDevice(ctx, tx, u.ID, deviceName)
	if err != nil {
		return nil, err
	}
	if !device.IsAuthorized {
		return nil, ErrDeviceUnauthorized
	}

	token, tokenHash, err := newSessionToken()
	if err != nil {
		return nil, err
	}

	expiresAt := time.Now().Add(s.TokenTTL)
	if _, err := tx.Exec(ctx, `
		INSERT INTO auth_sessions (user_id, device_id, token_hash, expires_at)
		VALUES ($1::uuid, $2::uuid, $3, $4)`,
		u.ID, device.ID, tokenHash, expiresAt,
	); err != nil {
		return nil, fmt.Errorf("créer la session: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider la session: %w", err)
	}

	return &LoginResult{Token: token, ExpiresAt: expiresAt, User: u, Device: *device}, nil
}

func findOrCreateDevice(ctx context.Context, tx pgx.Tx, userID, name string) (*Device, error) {
	var (
		d          Device
		lastSyncAt pgtype.Timestamptz
	)

	err := tx.QueryRow(ctx, `
		SELECT id::text, name, user_id::text, is_authorized, last_sync_at, created_at
		FROM devices
		WHERE user_id = $1::uuid AND lower(name) = lower($2)
		LIMIT 1`, userID, name,
	).Scan(&d.ID, &d.Name, &d.UserID, &d.IsAuthorized, &lastSyncAt, &d.CreatedAt)
	if err == nil {
		if lastSyncAt.Valid {
			d.LastSyncAt = &lastSyncAt.Time
		}
		return &d, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("chercher l'appareil: %w", err)
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO devices (name, user_id, is_authorized)
		VALUES ($1, $2::uuid, TRUE)
		RETURNING id::text, name, user_id::text, is_authorized, created_at`,
		name, userID,
	).Scan(&d.ID, &d.Name, &d.UserID, &d.IsAuthorized, &d.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("créer l'appareil: %w", err)
	}

	return &d, nil
}

// Authenticate valide un token Bearer et renvoie le principal associé.
func (s *Service) Authenticate(ctx context.Context, token string) (*Principal, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrInvalidToken
	}

	var (
		p          Principal
		expiresAt  time.Time
		email      pgtype.Text
		deviceID   pgtype.Text
		deviceName pgtype.Text
		deviceUser pgtype.Text
		devAuth    pgtype.Bool
		devLast    pgtype.Timestamptz
		devCreated pgtype.Timestamptz
	)

	err := s.Pool.QueryRow(ctx, `
		SELECT s.id::text, s.expires_at,
		       u.id::text, u.full_name, u.username, u.email, u.role, u.is_active, u.created_at,
		       d.id::text, d.name, d.user_id::text, d.is_authorized, d.last_sync_at, d.created_at
		FROM auth_sessions s
		JOIN users u ON u.id = s.user_id
		LEFT JOIN devices d ON d.id = s.device_id
		WHERE s.token_hash = $1`, hashSessionToken(token),
	).Scan(
		&p.SessionID, &expiresAt,
		&p.User.ID, &p.User.FullName, &p.User.Username, &email, &p.User.Role, &p.User.IsActive, &p.User.CreatedAt,
		&deviceID, &deviceName, &deviceUser, &devAuth, &devLast, &devCreated,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, fmt.Errorf("charger la session: %w", err)
	}

	if time.Now().After(expiresAt) {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM auth_sessions WHERE id = $1::uuid`, p.SessionID)
		return nil, ErrSessionExpired
	}
	if !p.User.IsActive {
		return nil, ErrUserInactive
	}
	if email.Valid {
		p.User.Email = &email.String
	}

	if deviceID.Valid {
		d := &Device{
			ID:           deviceID.String,
			Name:         deviceName.String,
			UserID:       deviceUser.String,
			IsAuthorized: devAuth.Bool,
			CreatedAt:    devCreated.Time,
		}
		if devLast.Valid {
			d.LastSyncAt = &devLast.Time
		}
		if !d.IsAuthorized {
			return nil, ErrDeviceUnauthorized
		}
		p.Device = d
	}

	// Met à jour last_used_at au maximum toutes les 5 minutes pour limiter les écritures.
	_, _ = s.Pool.Exec(ctx, `
		UPDATE auth_sessions
		SET last_used_at = NOW()
		WHERE id = $1::uuid AND last_used_at < NOW() - INTERVAL '5 minutes'`, p.SessionID)

	return &p, nil
}

func (s *Service) Logout(ctx context.Context, token string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM auth_sessions WHERE token_hash = $1`, hashSessionToken(token))
	if err != nil {
		return fmt.Errorf("supprimer la session: %w", err)
	}
	return nil
}

type CreateUserInput struct {
	FullName string `json:"full_name"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Password string `json:"password"`
	Role     Role   `json:"role"`
}

func (s *Service) CreateUser(ctx context.Context, in CreateUserInput) (*User, error) {
	fullName, username, email, role, err := validateUserFields(in.FullName, in.Username, in.Email, in.Role)
	if err != nil {
		return nil, err
	}

	hash, err := HashPassword(in.Password)
	if err != nil {
		return nil, err
	}

	var (
		u       User
		emailTx pgtype.Text
	)
	if email != "" {
		emailTx = pgtype.Text{String: email, Valid: true}
	}

	err = s.Pool.QueryRow(ctx, `
		INSERT INTO users (full_name, username, email, password_hash, role)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id::text, full_name, username, email, role, is_active, created_at`,
		fullName, username, emailTx, hash, role,
	).Scan(&u.ID, &u.FullName, &u.Username, &emailTx, &u.Role, &u.IsActive, &u.CreatedAt)
	if err != nil {
		return nil, mapUserWriteError(err)
	}
	if emailTx.Valid {
		u.Email = &emailTx.String
	}

	return &u, nil
}

func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, full_name, username, email, role, is_active, created_at
		FROM users
		ORDER BY created_at`)
	if err != nil {
		return nil, fmt.Errorf("lister les utilisateurs: %w", err)
	}
	defer rows.Close()

	users := make([]User, 0)
	for rows.Next() {
		var (
			u     User
			email pgtype.Text
		)
		if err := rows.Scan(&u.ID, &u.FullName, &u.Username, &email, &u.Role, &u.IsActive, &u.CreatedAt); err != nil {
			return nil, fmt.Errorf("lire un utilisateur: %w", err)
		}
		if email.Valid {
			u.Email = &email.String
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

type UpdateUserInput struct {
	FullName *string `json:"full_name"`
	Email    *string `json:"email"`
	Password *string `json:"password"`
	Role     *Role   `json:"role"`
	IsActive *bool   `json:"is_active"`
}

func (s *Service) UpdateUser(ctx context.Context, id string, in UpdateUserInput) (*User, error) {
	var (
		u     User
		email pgtype.Text
	)

	err := s.Pool.QueryRow(ctx, `
		SELECT id::text, full_name, username, email, role, is_active, created_at
		FROM users WHERE id = $1::uuid`, id,
	).Scan(&u.ID, &u.FullName, &u.Username, &email, &u.Role, &u.IsActive, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger l'utilisateur: %w", err)
	}
	if email.Valid {
		u.Email = &email.String
	}

	fullName := u.FullName
	username := u.Username
	emailStr := ""
	emailValid := email.Valid
	if email.Valid {
		emailStr = email.String
	}
	role := u.Role
	isActive := u.IsActive
	password := ""
	passwordChanged := false

	if in.FullName != nil {
		fullName = *in.FullName
	}
	if in.Email != nil {
		emailStr = *in.Email
		emailValid = strings.TrimSpace(emailStr) != ""
	}
	if in.Role != nil {
		role = *in.Role
	}
	if in.IsActive != nil {
		isActive = *in.IsActive
	}
	if in.Password != nil && *in.Password != "" {
		password = *in.Password
		passwordChanged = true
	}

	fullName, validatedUsername, validatedEmail, role, err := validateUserFields(fullName, username, emailStr, role)
	if err != nil {
		return nil, err
	}
	if emailValid && validatedEmail == "" {
		validatedEmail = emailStr
	}

	if u.Role == RoleAdmin && (role != RoleAdmin || !isActive) {
		var others int
		if err := s.Pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM users
			WHERE role = 'ADMIN' AND is_active = TRUE AND id <> $1::uuid`, id,
		).Scan(&others); err != nil {
			return nil, fmt.Errorf("compter les admins: %w", err)
		}
		if others == 0 {
			return nil, ErrLastAdmin
		}
	}

	var passwordHash string
	if passwordChanged {
		passwordHash, err = HashPassword(password)
		if err != nil {
			return nil, err
		}
	}

	emailTx := pgtype.Text{}
	if validatedEmail != "" {
		emailTx = pgtype.Text{String: validatedEmail, Valid: true}
	}

	err = s.Pool.QueryRow(ctx, `
		UPDATE users
		SET full_name = $2,
		    email = $3,
		    role = $4,
		    is_active = $5,
		    password_hash = COALESCE($6, password_hash),
		    updated_at = NOW()
		WHERE id = $1::uuid
		RETURNING id::text, full_name, username, email, role, is_active, created_at`,
		id, fullName, emailTx, role, isActive, nullableString(passwordChanged, passwordHash),
	).Scan(&u.ID, &u.FullName, &validatedUsername, &emailTx, &u.Role, &u.IsActive, &u.CreatedAt)
	if err != nil {
		return nil, mapUserWriteError(err)
	}
	u.Username = validatedUsername
	if emailTx.Valid {
		u.Email = &emailTx.String
	}

	// Un utilisateur désactivé perd immédiatement toutes ses sessions.
	if !u.IsActive {
		_, _ = s.Pool.Exec(ctx, `DELETE FROM auth_sessions WHERE user_id = $1::uuid`, u.ID)
	}

	return &u, nil
}

func (s *Service) ListDevices(ctx context.Context) ([]Device, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT d.id::text, d.name, d.user_id::text, d.is_authorized, d.last_sync_at, d.created_at,
		       u.username, u.full_name
		FROM devices d
		JOIN users u ON u.id = d.user_id
		ORDER BY d.created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("lister les appareils: %w", err)
	}
	defer rows.Close()

	devices := make([]Device, 0)
	for rows.Next() {
		var (
			d      Device
			last   pgtype.Timestamptz
		)
		if err := rows.Scan(&d.ID, &d.Name, &d.UserID, &d.IsAuthorized, &last, &d.CreatedAt, &d.Username, &d.FullName); err != nil {
			return nil, fmt.Errorf("lire un appareil: %w", err)
		}
		if last.Valid {
			d.LastSyncAt = &last.Time
		}
		devices = append(devices, d)
	}
	return devices, rows.Err()
}

func (s *Service) SetDeviceAuthorized(ctx context.Context, id string, authorized bool) (*Device, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("démarrer la transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	var (
		d    Device
		last pgtype.Timestamptz
	)
	err = tx.QueryRow(ctx, `
		UPDATE devices SET is_authorized = $2
		WHERE id = $1::uuid
		RETURNING id::text, name, user_id::text, is_authorized, last_sync_at, created_at`,
		id, authorized,
	).Scan(&d.ID, &d.Name, &d.UserID, &d.IsAuthorized, &last, &d.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("mettre à jour l'appareil: %w", err)
	}
	if last.Valid {
		d.LastSyncAt = &last.Time
	}

	if !authorized {
		// Révoquer immédiatement les sessions ouvertes sur cet appareil.
		if _, err := tx.Exec(ctx, `DELETE FROM auth_sessions WHERE device_id = $1::uuid`, d.ID); err != nil {
			return nil, fmt.Errorf("révoquer les sessions de l'appareil: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("valider la révocation: %w", err)
	}

	return &d, nil
}

func validateUserFields(fullName, username, emailStr string, role Role) (string, string, string, Role, error) {
	fullName = strings.TrimSpace(fullName)
	username = strings.TrimSpace(username)
	emailStr = strings.TrimSpace(emailStr)

	if fullName == "" {
		return "", "", "", "", fmt.Errorf("%w: le nom complet est obligatoire", ErrInvalidInput)
	}
	if !usernamePattern.MatchString(username) {
		return "", "", "", "", fmt.Errorf("%w: le nom d'utilisateur doit contenir 3 à 50 caractères (lettres, chiffres, . _ -)", ErrInvalidInput)
	}
	if role != RoleAdmin && role != RoleAccountant {
		return "", "", "", "", ErrInvalidRole
	}
	if emailStr != "" {
		if _, err := mail.ParseAddress(emailStr); err != nil {
			return "", "", "", "", fmt.Errorf("%w: adresse e-mail invalide", ErrInvalidInput)
		}
	}
	if role == RoleAdmin && emailStr == "" {
		return "", "", "", "", fmt.Errorf("%w: un ADMIN doit avoir une adresse e-mail", ErrInvalidInput)
	}

	return fullName, username, emailStr, role, nil
}

func nullableString(valid bool, s string) *string {
	if !valid {
		return nil
	}
	return &s
}

func mapUserWriteError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		switch pgErr.ConstraintName {
		case "users_username_key":
			return ErrUsernameTaken
		case "users_email_key":
			return ErrEmailTaken
		}
		return ErrUsernameTaken
	}
	return fmt.Errorf("écriture utilisateur: %w", err)
}
