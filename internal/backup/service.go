package backup

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrBackupNotFound = errors.New("sauvegarde introuvable")

type Log struct {
	ID             string     `json:"id"`
	FileName       string     `json:"file_name"`
	FileSizeBytes  int64      `json:"file_size_bytes"`
	Status         string     `json:"status"`
	ErrorMessage   *string    `json:"error_message"`
	CreatedBy      string     `json:"created_by"`
	CreatedByName  string     `json:"created_by_name"`
	CreatedAt      time.Time  `json:"created_at"`
	CompletedAt    *time.Time `json:"completed_at"`
}

type Service struct {
	Pool        *pgxpool.Pool
	DatabaseURL string
	BackupDir   string
	PgDumpPath  string
	Location    *time.Location
}

func New(pool *pgxpool.Pool, databaseURL string, location *time.Location) *Service {
	dir := os.Getenv("BACKUP_DIR")
	if dir == "" {
		dir = "backups"
	}
	pgDump := os.Getenv("PG_DUMP_PATH")
	if pgDump == "" {
		pgDump = "pg_dump"
	}
	return &Service{
		Pool:        pool,
		DatabaseURL: databaseURL,
		BackupDir:   dir,
		PgDumpPath:  pgDump,
		Location:    location,
	}
}

func (s *Service) Create(ctx context.Context, userID string) (*Log, error) {
	if err := os.MkdirAll(s.BackupDir, 0o755); err != nil {
		return nil, fmt.Errorf("créer le dossier de sauvegarde: %w", err)
	}

	fileName := "imprimerie_" + time.Now().In(s.Location).Format("20060102_150405") + ".dump"
	fullPath, err := filepath.Abs(filepath.Join(s.BackupDir, fileName))
	if err != nil {
		return nil, fmt.Errorf("calculer le chemin de sauvegarde: %w", err)
	}

	var id string
	err = s.Pool.QueryRow(ctx, `
		INSERT INTO backup_logs (file_name, file_path, status, created_by)
		VALUES ($1, $2, 'PENDING', $3::uuid)
		RETURNING id::text`, fileName, fullPath, userID,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("enregistrer la sauvegarde: %w", err)
	}

	runErr := s.dump(ctx, fullPath)
	if runErr != nil {
		_ = os.Remove(fullPath)
		if _, err := s.Pool.Exec(ctx, `
			UPDATE backup_logs
			SET status = 'FAILED', error_message = $2, completed_at = NOW()
			WHERE id = $1::uuid`, id, runErr.Error(),
		); err != nil {
			return nil, fmt.Errorf("enregistrer l'échec de sauvegarde: %w", err)
		}
	} else {
		var size int64
		if info, err := os.Stat(fullPath); err == nil {
			size = info.Size()
		}
		if _, err := s.Pool.Exec(ctx, `
			UPDATE backup_logs
			SET status = 'COMPLETED', file_size_bytes = $2, completed_at = NOW()
			WHERE id = $1::uuid`, id, size,
		); err != nil {
			return nil, fmt.Errorf("enregistrer la sauvegarde: %w", err)
		}
	}

	return s.Get(ctx, id)
}

func (s *Service) dump(ctx context.Context, destPath string) error {
	u, err := url.Parse(s.DatabaseURL)
	if err != nil {
		return fmt.Errorf("URL de base de données invalide: %w", err)
	}
	host := u.Hostname()
	port := u.Port()
	dbName := strings.TrimPrefix(u.Path, "/")
	if u.User == nil || host == "" || dbName == "" {
		return errors.New("URL de base de données incomplète")
	}
	username := u.User.Username()
	password, _ := u.User.Password()

	args := []string{"-Fc", "-f", destPath, "-h", host, "-U", username, "-d", dbName}
	if port != "" {
		args = append(args, "-p", port)
	}

	runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(runCtx, s.PgDumpPath, args...)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+password)
	if sslmode := u.Query().Get("sslmode"); sslmode != "" {
		cmd.Env = append(cmd.Env, "PGSSLMODE="+sslmode)
	}

	out, err := cmd.CombinedOutput()
	if runCtx.Err() == context.DeadlineExceeded {
		return errors.New("délai dépassé pendant la sauvegarde pg_dump")
	}
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("pg_dump a échoué: %s", msg)
	}
	return nil
}

const logSelect = `
	SELECT b.id::text, b.file_name, b.file_size_bytes, b.status, b.error_message,
	       b.created_by::text, u.username, b.created_at, b.completed_at
	FROM backup_logs b
	JOIN users u ON u.id = b.created_by`

func scanLog(row pgx.Row) (*Log, error) {
	var (
		l         Log
		errorMsg  *string
		completed *time.Time
	)
	err := row.Scan(&l.ID, &l.FileName, &l.FileSizeBytes, &l.Status, &errorMsg,
		&l.CreatedBy, &l.CreatedByName, &l.CreatedAt, &completed)
	if err != nil {
		return nil, err
	}
	l.ErrorMessage = errorMsg
	l.CompletedAt = completed
	return &l, nil
}

func (s *Service) Get(ctx context.Context, id string) (*Log, error) {
	l, err := scanLog(s.Pool.QueryRow(ctx, logSelect+` WHERE b.id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrBackupNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("charger la sauvegarde: %w", err)
	}
	return l, nil
}

func (s *Service) List(ctx context.Context, limit int) ([]Log, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.Pool.Query(ctx, logSelect+` ORDER BY b.created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("lister les sauvegardes: %w", err)
	}
	defer rows.Close()

	list := make([]Log, 0)
	for rows.Next() {
		l, err := scanLog(rows)
		if err != nil {
			return nil, fmt.Errorf("lire une sauvegarde: %w", err)
		}
		list = append(list, *l)
	}
	return list, rows.Err()
}

func (s *Service) FilePath(ctx context.Context, id string) (string, string, error) {
	l, err := s.Get(ctx, id)
	if err != nil {
		return "", "", err
	}
	if l.Status != "COMPLETED" {
		return "", "", errors.New("cette sauvegarde n'est pas disponible au téléchargement")
	}

	dir, err := filepath.Abs(s.BackupDir)
	if err != nil {
		return "", "", fmt.Errorf("résoudre le dossier de sauvegarde: %w", err)
	}
	full := filepath.Join(dir, filepath.Base(l.FileName))
	if !strings.HasPrefix(full, dir+string(os.PathSeparator)) {
		return "", "", errors.New("chemin de sauvegarde invalide")
	}
	if _, err := os.Stat(full); err != nil {
		return "", "", fmt.Errorf("fichier de sauvegarde introuvable: %w", err)
	}
	return full, l.FileName, nil
}
