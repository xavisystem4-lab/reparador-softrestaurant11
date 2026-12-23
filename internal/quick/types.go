// Package quick implementa la «Reparación rápida» (diseño v1.5.0): revisa el equipo
// solo leyendo y ofrece únicamente el arreglo mínimo para lo que se demuestra que falla.
package quick

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Status es el resultado de un detector. Se muestra con icono y texto para no depender del color.
type Status int

const (
	StatusOK Status = iota
	StatusWarn
	StatusProblem
)

func (s Status) Icon() string {
	switch s {
	case StatusOK:
		return "✔"
	case StatusWarn:
		return "⚠"
	default:
		return "✖"
	}
}

func (s Status) Label() string {
	switch s {
	case StatusOK:
		return "Correcto"
	case StatusWarn:
		return "Aviso"
	default:
		return "Problema"
	}
}

func maxStatus(a, b Status) Status {
	if b > a {
		return b
	}
	return a
}

// Logger recibe cada paso; la interfaz lo envía a pantalla y a acciones.log.
type Logger func(format string, args ...any)

func nopLog(string, ...any) {}

// Finding es una línea de la lista de resultados.
type Finding struct {
	ID     string
	Title  string
	Status Status
	Detail string
	Fix    *Fix // nil si no hay un arreglo seguro
}

// Fix es un arreglo concreto, con la lista exacta de cambios que se muestra antes de ejecutarlo.
type Fix struct {
	ID            string
	Order         int
	Title         string
	Changes       []string
	Default       bool   // viene marcado
	Delicate      bool   // pide una confirmación extra
	TypeToConfirm string // texto que hay que escribir para confirmar (p. ej. el nombre de la base)
	Confirmed     string // lo que escribió el usuario
	NeedsBackup   bool   // exige un respaldo comprobado antes
	MakesBackup   bool   // deja un respaldo comprobado
	NeedsAdmin    bool
	Run           func(ctx context.Context, log Logger) error
}

// Orden fijo de ejecución: primero .NET, luego SQL, y el respaldo antes de cualquier cambio en SQL.
const (
	orderNGEN      = 10
	orderZap       = 20
	orderSvcStart  = 30
	orderSvcAuto   = 35
	orderBackup    = 40
	orderMultiUser = 50
	orderRestore   = 60
)

// Options define qué instancia, base y carpetas se revisan.
type Options struct {
	Instance        string
	Database        string
	BackupDir       string
	ExtraBackupDirs []string
	RegBackupDir    string
	SRExe           string
	Downloads       string
	Now             func() time.Time
}

// DefaultOptions devuelve la configuración del caso SoftRestaurant 11 / NATIONALSOFT.
func DefaultOptions() Options {
	drive := os.Getenv("SystemDrive")
	if drive == "" {
		drive = "C:"
	}
	root := drive + `\`
	public := os.Getenv("PUBLIC")
	if public == "" {
		public = filepath.Join(root, "Users", "Public")
	}
	return Options{
		Instance:        "NATIONALSOFT",
		Database:        "softrestaurant11",
		BackupDir:       filepath.Join(root, "SoftGalaRespaldos", "SoftRestaurant11"),
		ExtraBackupDirs: []string{filepath.Join(public, "Documents", "EnlaceMovil", "Respaldos")},
		RegBackupDir:    filepath.Join(os.Getenv("LOCALAPPDATA"), "SoftGala", "ReparadorSR11", "respaldos_registro"),
		SRExe:           filepath.Join(root, "nationalsoft", "Softrestaurant11.0", "softrestaurant.exe"),
		Downloads:       filepath.Join(os.Getenv("USERPROFILE"), "Downloads"),
		Now:             time.Now,
	}
}

// Report es el resultado de «Revisar el equipo».
type Report struct {
	Findings []Finding
	Admin    bool
	Started  time.Time
	Finished time.Time
}

func (r *Report) Find(id string) *Finding {
	if r == nil {
		return nil
	}
	for i := range r.Findings {
		if r.Findings[i].ID == id {
			return &r.Findings[i]
		}
	}
	return nil
}

// Fixes devuelve los arreglos disponibles en orden de ejecución.
func (r *Report) Fixes() []*Fix {
	var out []*Fix
	for _, f := range r.Findings {
		if f.Fix != nil {
			out = append(out, f.Fix)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}

// Problems cuenta los resultados con estado «Problema».
func (r *Report) Problems() int {
	n := 0
	for _, f := range r.Findings {
		if f.Status == StatusProblem {
			n++
		}
	}
	return n
}

// ErrNeedAdmin se devuelve cuando un arreglo necesita permisos de administrador de Windows.
var ErrNeedAdmin = errors.New("se necesitan permisos de administrador: abra el Reparador con «Ejecutar como administrador»")

func hexCode(c uint32) string { return fmt.Sprintf("0x%08X", c) }

// DefaultLogPath es el mismo acciones.log que usa el resto del Reparador.
func DefaultLogPath() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "SoftGala", "ReparadorSR11", "acciones.log")
}

const dateFmt = "02/01/2006 15:04"