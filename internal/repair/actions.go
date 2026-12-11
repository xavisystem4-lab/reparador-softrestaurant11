// Package repair contiene las acciones que SÍ modifican el equipo. Cada una
// describe exactamente qué cambia, exige administrador cuando corresponde,
// se ejecuta solo tras confirmación explícita en la interfaz y se registra.
//
// Reglas fijas de protección de datos:
//   - Nunca se borra, recrea, adjunta, separa, restaura ni sobrescribe una base de datos.
//   - Nunca se ejecuta DBCC ... REPAIR_ALLOW_DATA_LOSS ni REPAIR_REBUILD.
//   - No se cambian cuentas de servicio, firewall, directivas ni el registro.
//   - Los respaldos se escriben siempre en un archivo NUEVO (COPY_ONLY, CHECKSUM).
package repair

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"softgala/reparador-sr11/internal/diag"
)

// BackupGate indica qué exige una acción respecto del respaldo.
type BackupGate int

const (
	GateNone    BackupGate = iota
	GateWarn               // recomienda respaldo; si no existe, pide una confirmación adicional
	GateRequire            // exige respaldo verificado en esta sesión
)

// Action es un paso de reparación independiente.
type Action struct {
	ID          string
	Title       string
	Why         string   // evidencia del diagnóstico que lo justifica
	Changes     []string // exactamente qué se modificará
	Commands    []string // comando o llamada exacta
	NotChanged  []string // qué NO se toca
	Duration    string
	NeedsAdmin  bool
	Gate        BackupGate
	ModifiesPC  bool   // false = solo abre una página o lee
	NeedsFolder bool   // pide elegir carpeta antes de confirmar
	FolderTitle string // título del diálogo de carpeta (vacío = carpeta de respaldo)
	Available   bool
	Reason      string // por qué no está disponible
	Recommended bool
	Cancelable  string // texto sobre qué pasa si se cancela

	Folder string // carpeta elegida (si NeedsFolder)

	Refresh func(a *Action)                                                        // recalcula Changes/Commands tras elegir carpeta
	Run     func(ctx context.Context, a *Action, out func(string)) (string, error) // devuelve resumen
}

// Preview devuelve el texto completo que se muestra antes de confirmar.
func (a *Action) Preview() string {
	var b strings.Builder
	w := func(f string, x ...any) { fmt.Fprintf(&b, f+"\r\n", x...) }
	w("%s", a.Title)
	w("")
	if !a.Available {
		w("NO DISPONIBLE: %s", a.Reason)
		w("")
	}
	if a.Why != "" {
		w("Por qué se ofrece:")
		w("  %s", strings.ReplaceAll(a.Why, "\n", "\r\n  "))
		w("")
	}
	if a.ModifiesPC {
		w("Qué se va a cambiar EXACTAMENTE:")
	} else {
		w("Qué hace (no modifica Windows):")
	}
	for _, c := range a.Changes {
		w("  • %s", c)
	}
	if len(a.Commands) > 0 {
		w("")
		w("Comando / operación que se ejecutará:")
		for _, c := range a.Commands {
			w("  %s", c)
		}
	}
	if len(a.NotChanged) > 0 {
		w("")
		w("Qué NO se toca:")
		for _, c := range a.NotChanged {
			w("  • %s", c)
		}
	}
	w("")
	if a.Duration != "" {
		w("Duración aproximada: %s", a.Duration)
	}
	if a.NeedsAdmin {
		w("Requiere permisos de administrador.")
	}
	switch a.Gate {
	case GateRequire:
		w("Requiere un respaldo verificado de la base de datos en esta sesión.")
	case GateWarn:
		w("Se recomienda tener un respaldo verificado antes de este paso.")
	}
	if a.Cancelable != "" {
		w("Si cancela: %s", a.Cancelable)
	}
	w("")
	w("Después de este paso, pruebe abrir SoftRestaurant y repita el diagnóstico: solo así se comprueba si tuvo efecto.")
	return b.String()
}

// Build arma la lista de acciones según el diagnóstico.
func Build(res *diag.Result, cfg *Config) []*Action {
	var list []*Action
	list = append(list, actStartSQL(res, cfg), actAutoStart(res, cfg))
	list = append(list, actBackupFolder(res, cfg), actVerifyExistingBackup(res, cfg), actNewBackup(res, cfg))
	list = append(list, actsRedist(res, cfg)...)
	list = append(list, actDotNet(res), actNetFxRepairTool(res), actMsiManual(res), actMsiReregister(res), actMsiRestart(res), actRebootRetry(res))
	list = append(list, actDISM(), actDISMSource(res), actSFC(), actRepairSR(res, cfg))
	return list
}

func now() string { return time.Now().Format("2006-01-02 15:04:05") }

func outFile(prefix string) string { return filepath.Join(OutputsDir(), prefix+"_"+stamp()+".txt") }
