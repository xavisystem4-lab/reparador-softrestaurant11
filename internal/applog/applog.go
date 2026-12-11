// Package applog registra cada acción de la herramienta y su resultado en
// %LOCALAPPDATA%\SoftGala\ReparadorSR11\acciones.log (y en memoria para la interfaz).
package applog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"softgala/reparador-sr11/internal/winutil"
)

var (
	mu       sync.Mutex
	lines    []string
	listener func(line string)
)

// Path es la ruta del archivo de registro de acciones.
func Path() string { return filepath.Join(winutil.LocalAppDataDir(), "acciones.log") }

// OnLine registra una función que recibe cada línea nueva (para la interfaz).
func OnLine(f func(string)) {
	mu.Lock()
	listener = f
	mu.Unlock()
}

// Logf agrega una línea con fecha y hora.
func Logf(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	line := time.Now().Format("2006-01-02 15:04:05") + "  " + strings.TrimRight(msg, "\r\n")
	mu.Lock()
	lines = append(lines, line)
	l := listener
	mu.Unlock()
	if f, err := os.OpenFile(Path(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		f.WriteString(line + "\r\n")
		f.Close()
	}
	if l != nil {
		l(line)
	}
}

// Action registra el inicio de una acción y devuelve una función para registrar su resultado.
func Action(name string) func(err error, detail string) {
	Logf("INICIO  %s", name)
	return func(err error, detail string) {
		if err != nil {
			Logf("ERROR   %s: %v %s", name, err, detail)
		} else {
			Logf("OK      %s %s", name, detail)
		}
	}
}

// All devuelve las líneas de esta sesión.
func All() []string {
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), lines...)
}
