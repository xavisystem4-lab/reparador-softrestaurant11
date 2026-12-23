package quick

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	_ "github.com/microsoft/go-mssqldb"
	_ "github.com/microsoft/go-mssqldb/namedpipe"
	_ "github.com/microsoft/go-mssqldb/sharedmemory"
)

// DBFile es un archivo registrado de la base (sys.master_files).
type DBFile struct {
	Logical  string
	Physical string
	Type     string // ROWS, LOG...
}

// BackupSet es un conjunto dentro de un .bak (RESTORE HEADERONLY).
type BackupSet struct {
	Path     string
	Position int
	Database string
	Finished time.Time // hora del reloj del servidor, sin zona
	Type     int       // 1 = completo
}

// BackupFile es un archivo dentro de un respaldo (RESTORE FILELISTONLY).
type BackupFile struct {
	Logical string
	Type    string // D = datos, L = registro
}

// SQLConn son las únicas operaciones SQL que usa la Reparación rápida.
type SQLConn interface {
	DBState(ctx context.Context, db string) (state, access string, found bool, err error)
	DBFiles(ctx context.Context, db string) ([]DBFile, error)
	BackupFiles(ctx context.Context, db string, hours int) ([]string, error)
	Header(ctx context.Context, path string) ([]BackupSet, error)
	FileList(ctx context.Context, path string, pos int) ([]BackupFile, error)
	Verify(ctx context.Context, path string, pos int) error
	Exec(ctx context.Context, stmt string, args ...any) error
	Close() error
}

type realSQL struct{ db *sql.DB }

// openSQL prueba memoria compartida, canalización con nombre y TCP, con autenticación de Windows.
func openSQL(ctx context.Context, instance string) (SQLConn, error) {
	dsns := []string{
		fmt.Sprintf(`server=lpc:.\%s;database=master;encrypt=disable;app name=ReparadorSR11`, instance),
		fmt.Sprintf(`server=np:\\.\pipe\MSSQL$%s\sql\query;database=master;encrypt=disable;app name=ReparadorSR11`, instance),
		fmt.Sprintf(`server=localhost\%s;database=master;encrypt=disable;app name=ReparadorSR11`, instance),
	}
	var errs []string
	for _, dsn := range dsns {
		db, err := sql.Open("sqlserver", dsn)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = db.PingContext(pctx)
		cancel()
		if err == nil {
			db.SetMaxOpenConns(1)
			return &realSQL{db: db}, nil
		}
		db.Close()
		errs = append(errs, err.Error())
	}
	return nil, fmt.Errorf(`no se pudo conectar a .\%s: %s`, instance, strings.Join(errs, " | "))
}

func (r *realSQL) Close() error { return r.db.Close() }

func (r *realSQL) Exec(ctx context.Context, stmt string, args ...any) error {
	_, err := r.db.ExecContext(ctx, stmt, args...)
	return err
}

func (r *realSQL) query(ctx context.Context, q string, args ...any) ([]map[string]any, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		m := make(map[string]any, len(cols))
		for i, c := range cols {
			m[strings.ToLower(c)] = vals[i]
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (r *realSQL) DBState(ctx context.Context, db string) (string, string, bool, error) {
	rows, err := r.query(ctx, `SELECT state_desc, user_access_desc FROM sys.databases WHERE name = @db`, sql.Named("db", db))
	if err != nil {
		return "", "", false, err
	}
	if len(rows) == 0 {
		return "", "", false, nil
	}
	return str(rows[0]["state_desc"]), str(rows[0]["user_access_desc"]), true, nil
}

func (r *realSQL) DBFiles(ctx context.Context, db string) ([]DBFile, error) {
	rows, err := r.query(ctx, `SELECT name, physical_name, type_desc FROM sys.master_files WHERE database_id = DB_ID(@db)`, sql.Named("db", db))
	if err != nil {
		return nil, err
	}
	out := make([]DBFile, 0, len(rows))
	for _, m := range rows {
		out = append(out, DBFile{Logical: str(m["name"]), Physical: str(m["physical_name"]), Type: str(m["type_desc"])})
	}
	return out, nil
}

// BackupFiles lista respaldos completos del historial de msdb. hours <= 0 significa todos.
// El filtro de tiempo se hace con GETDATE() en el servidor para no mezclar zonas horarias.
func (r *realSQL) BackupFiles(ctx context.Context, db string, hours int) ([]string, error) {
	q := `SELECT m.physical_device_name FROM msdb.dbo.backupset s
JOIN msdb.dbo.backupmediafamily m ON m.media_set_id = s.media_set_id
WHERE s.database_name = @db AND s.type = 'D'`
	args := []any{sql.Named("db", db)}
	if hours > 0 {
		q += ` AND s.backup_finish_date >= DATEADD(hour, -@h, GETDATE())`
		args = append(args, sql.Named("h", int32(hours)))
	}
	q += ` ORDER BY s.backup_finish_date DESC`
	rows, err := r.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, m := range rows {
		out = append(out, str(m["physical_device_name"]))
	}
	return out, nil
}

func (r *realSQL) Header(ctx context.Context, path string) ([]BackupSet, error) {
	rows, err := r.query(ctx, `RESTORE HEADERONLY FROM DISK = @p`, sql.Named("p", path))
	if err != nil {
		return nil, err
	}
	out := make([]BackupSet, 0, len(rows))
	for _, m := range rows {
		fin, _ := m["backupfinishdate"].(time.Time)
		out = append(out, BackupSet{
			Path:     path,
			Position: toInt(m["position"]),
			Database: str(m["databasename"]),
			Finished: fin,
			Type:     toInt(m["backuptype"]),
		})
	}
	return out, nil
}

func (r *realSQL) FileList(ctx context.Context, path string, pos int) ([]BackupFile, error) {
	rows, err := r.query(ctx, `RESTORE FILELISTONLY FROM DISK = @p WITH FILE = @pos`, sql.Named("p", path), sql.Named("pos", int32(pos)))
	if err != nil {
		return nil, err
	}
	out := make([]BackupFile, 0, len(rows))
	for _, m := range rows {
		out = append(out, BackupFile{Logical: str(m["logicalname"]), Type: strings.TrimSpace(str(m["type"]))})
	}
	return out, nil
}

// Verify exige CHECKSUM: solo se usan respaldos que SQL pueda comprobar de verdad.
func (r *realSQL) Verify(ctx context.Context, path string, pos int) error {
	return r.Exec(ctx, `RESTORE VERIFYONLY FROM DISK = @p WITH FILE = @pos, CHECKSUM`, sql.Named("p", path), sql.Named("pos", int32(pos)))
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return fmt.Sprint(x)
	}
}

func toInt(v any) int {
	switch x := v.(type) {
	case int64:
		return int(x)
	case int32:
		return int(x)
	case int16:
		return int(x)
	case int:
		return x
	case uint8:
		return int(x)
	case []byte:
		n, _ := strconv.Atoi(string(x))
		return n
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	return 0
}