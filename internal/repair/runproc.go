package repair

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
	"golang.org/x/text/encoding/charmap"
)

var procGetOEMCP = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetOEMCP")

type outDecoder struct {
	utf16Mode int // 0 desconocido, 1 sí, -1 no
	pending   []byte
	cm        *charmap.Charmap
}

func newDecoder() *outDecoder {
	d := &outDecoder{}
	cp, _, _ := procGetOEMCP.Call()
	switch cp {
	case 850:
		d.cm = charmap.CodePage850
	case 437:
		d.cm = charmap.CodePage437
	case 1252:
		d.cm = charmap.Windows1252
	}
	return d
}

func (d *outDecoder) decode(b []byte) string {
	b = append(d.pending, b...)
	d.pending = nil
	if d.utf16Mode == 0 && len(b) >= 4 {
		zeros := 0
		for i := 1; i < len(b) && i < 200; i += 2 {
			if b[i] == 0 {
				zeros++
			}
		}
		if zeros*4 > min(len(b), 200) {
			d.utf16Mode = 1
		} else {
			d.utf16Mode = -1
		}
	}
	if d.utf16Mode == 1 {
		if len(b)%2 == 1 {
			d.pending = []byte{b[len(b)-1]}
			b = b[:len(b)-1]
		}
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
		}
		return strings.ReplaceAll(string(utf16.Decode(u)), "\ufeff", "")
	}
	if d.cm != nil {
		if s, err := d.cm.NewDecoder().Bytes(b); err == nil {
			return string(s)
		}
	}
	return string(b)
}

// RunLogged ejecuta un programa oculto, muestra su salida en vivo con out() y la
// guarda (texto decodificado) en logFile. Devuelve el código de salida.
func RunLogged(ctx context.Context, logFile string, out func(string), exe string, args ...string) (int, error) {
	f, err := os.Create(logFile)
	if err != nil {
		return -1, err
	}
	defer f.Close()
	fmt.Fprintf(f, "Comando: %s %s\r\nInicio: %s\r\n\r\n", exe, strings.Join(args, " "), time.Now().Format("2006-01-02 15:04:05"))
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return -1, err
	}
	done := make(chan struct{})
	go func() {
		dec := newDecoder()
		buf := make([]byte, 4096)
		for {
			n, err := pr.Read(buf)
			if n > 0 {
				s := dec.decode(buf[:n])
				f.WriteString(strings.ReplaceAll(s, "\r\r\n", "\r\n"))
				if out != nil {
					out(s)
				}
			}
			if err != nil {
				break
			}
		}
		close(done)
	}()
	werr := cmd.Wait()
	pw.Close()
	<-done
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	fmt.Fprintf(f, "\r\n\r\nFin: %s  Código de salida: %d\r\n", time.Now().Format("2006-01-02 15:04:05"), code)
	if ctx.Err() != nil {
		fmt.Fprintf(f, "CANCELADO por el usuario.\r\n")
		return code, fmt.Errorf("cancelado por el usuario")
	}
	if werr != nil {
		if _, ok := werr.(*exec.ExitError); ok {
			return code, nil // el código se interpreta en cada acción
		}
		return code, werr
	}
	return code, nil
}

func stamp() string { return time.Now().Format("20060102_150405") }
