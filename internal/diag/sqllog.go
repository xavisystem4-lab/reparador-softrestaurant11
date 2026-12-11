package diag

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"
)

var (
	sqlRelevant = regexp.MustCompile(`(?i)error|failed|fall[oó]|denied|denegado|cannot|no se puede|dbcc checkdb|backup|copia de seguridad|corrupt|da[ñn]ad|stack dump|terminat|shutdown|starting up database|iniciando la base|recovery|recuperaci[oó]n|login failed|inicio de sesi[oó]n`)
	quotedPath  = regexp.MustCompile(`'([A-Za-z]:\\[^']+)'`)
)

// DecodeText decodifica UTF-16LE (con o sin BOM) o UTF-8.
func DecodeText(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		b = b[2:]
		return decode16(b)
	}
	if len(b) > 4 && bytes.Count(b[:min(len(b), 400)], []byte{0}) > 50 {
		return decode16(b)
	}
	return strings.TrimPrefix(string(b), "\ufeff")
}

func decode16(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	return string(utf16.Decode(u))
}

func collectSQLLog(r *Result) {
	l := &r.SQLLog
	p := r.SQL.ErrorLogPath
	if p == "" {
		l.Err = "No se encontró la ruta del ERRORLOG en el registro de la instancia."
		return
	}
	files := []string{p, p + ".1", p + ".2"}
	seenPath := map[string]bool{}
	var lines []string
	for i := len(files) - 1; i >= 0; i-- {
		f := files[i]
		b, err := os.ReadFile(f)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				l.AccessDenied = true
			}
			if i == 0 {
				l.Err = err.Error()
			}
			continue
		}
		if len(b) > 8<<20 {
			b = b[len(b)-(8<<20):]
		}
		l.Files = append(l.Files, f)
		for _, line := range strings.Split(DecodeText(b), "\n") {
			line = strings.TrimRight(line, "\r")
			if !sqlRelevant.MatchString(line) {
				continue
			}
			lines = append(lines, "["+filepath.Base(f)+"] "+line)
			low := strings.ToLower(line)
			if strings.Contains(low, "backup") || strings.Contains(low, "copia de seguridad") {
				for _, m := range quotedPath.FindAllStringSubmatch(line, -1) {
					if (strings.Contains(low, "operating system error") || strings.Contains(low, "error del sistema operativo") ||
						strings.Contains(low, "cannot open") || strings.Contains(low, "no se puede abrir")) && !seenPath[strings.ToLower(m[1])] {
						seenPath[strings.ToLower(m[1])] = true
						l.BackupPaths = append(l.BackupPaths, m[1])
					}
				}
			}
		}
	}
	if len(lines) > 250 {
		lines = lines[len(lines)-250:]
	}
	l.Lines = lines
	if l.AccessDenied && len(l.Files) == 0 {
		r.add(SevInfo, "SQL Server", "No se pudo leer el registro de SQL (ERRORLOG) sin permisos de administrador",
			p, "Use «Reiniciar como administrador» y repita el diagnóstico para incluirlo.")
	}
	if len(l.BackupPaths) > 0 {
		r.add(SevWarn, "Respaldo", "SQL no pudo escribir respaldos en estas rutas",
			strings.Join(l.BackupPaths, "\n"),
			"El servicio SQL usa su propia cuenta y no tiene acceso a carpetas personales como Documentos. Configure una carpeta de respaldo dedicada en Reparar.")
	}
}
