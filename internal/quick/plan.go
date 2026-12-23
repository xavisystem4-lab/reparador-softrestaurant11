package quick

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Result es el resultado de un arreglo.
type Result struct {
	Fix     *Fix
	Err     error
	Skipped string
	Elapsed time.Duration
}

func (r Result) Line() string {
	switch {
	case r.Skipped != "":
		return "— Omitido: " + r.Fix.Title + " — " + r.Skipped
	case r.Err != nil:
		return "✖ Falló: " + r.Fix.Title + " — " + r.Err.Error()
	default:
		return fmt.Sprintf("✔ Hecho: %s (%s)", r.Fix.Title, r.Elapsed.Round(time.Second))
	}
}

// Execute ejecuta los arreglos elegidos en orden fijo. Entre paso y paso revisa la cancelación,
// los permisos, la confirmación escrita y que exista un respaldo comprobado antes de tocar SQL.
func (s *Scanner) Execute(ctx context.Context, fixes []*Fix, log Logger) []Result {
	if log == nil {
		log = nopLog
	}
	sorted := append([]*Fix(nil), fixes...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Order < sorted[j].Order })
	admin := s.D.IsAdmin()
	backupOK := s.verifiedBackup != ""
	out := make([]Result, 0, len(sorted))
	for _, f := range sorted {
		res := Result{Fix: f}
		switch {
		case ctx.Err() != nil:
			res.Skipped = "cancelado antes de empezar"
		case f.NeedsAdmin && !admin:
			res.Skipped = "necesita permisos de administrador"
		case f.TypeToConfirm != "" && f.Confirmed != f.TypeToConfirm:
			res.Skipped = "no se escribió el nombre de confirmación"
		case f.NeedsBackup && !backupOK:
			res.Skipped = "falta un respaldo comprobado (marque «Crear un respaldo comprobado»)"
		}
		if res.Skipped == "" {
			log("▶ %s", f.Title)
			start := time.Now()
			res.Err = f.Run(ctx, log)
			res.Elapsed = time.Since(start)
			if res.Err == nil && f.MakesBackup {
				backupOK = true
			}
		}
		log("%s", res.Line())
		out = append(out, res)
	}
	return out
}

// Compare muestra el antes y después de cada resultado.
func Compare(before, after *Report) []string {
	var out []string
	if before == nil || after == nil {
		return out
	}
	for _, b := range before.Findings {
		a := after.Find(b.ID)
		if a == nil {
			out = append(out, fmt.Sprintf("%s %s → ya no aparece   %s", b.Status.Icon(), b.Status.Label(), b.Title))
			continue
		}
		out = append(out, fmt.Sprintf("%s %s → %s %s   %s", b.Status.Icon(), b.Status.Label(), a.Status.Icon(), a.Status.Label(), b.Title))
	}
	for _, a := range after.Findings {
		if before.Find(a.ID) == nil {
			out = append(out, fmt.Sprintf("(nuevo) → %s %s   %s", a.Status.Icon(), a.Status.Label(), a.Title))
		}
	}
	return out
}

// FileLogger añade cada línea a acciones.log y, si se indica, la reenvía a otro Logger.
func FileLogger(path string, also Logger) Logger {
	var mu sync.Mutex
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	return func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		mu.Lock()
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintf(f, "%s [Reparación rápida] %s\r\n", time.Now().Format("2006-01-02 15:04:05"), msg)
			f.Close()
		}
		mu.Unlock()
		if also != nil {
			also("%s", msg)
		}
	}
}