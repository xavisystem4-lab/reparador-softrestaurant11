package diag

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/windows/registry"

	"softgala/reparador-sr11/internal/winutil"
)

func collectDeps(r *Result) {
	d := &r.Deps
	for _, p := range FindUninstallEntries(func(n string) bool {
		l := strings.ToLower(n)
		return strings.Contains(l, "visual c++") && (strings.Contains(l, "redistributable") || strings.Contains(l, "runtime"))
	}) {
		arch := "?"
		l := strings.ToLower(p.Name)
		switch {
		case strings.Contains(l, "x64") || strings.Contains(l, "amd64"):
			arch = "x64"
		case strings.Contains(l, "x86"):
			arch = "x86"
		}
		d.VCRedist = append(d.VCRedist, DepItem{Name: p.Name, Version: p.Version, Arch: arch, Source: "Programas instalados (" + p.View + " bits)"})
	}
	sort.Slice(d.VCRedist, func(i, j int) bool { return d.VCRedist[i].Name < d.VCRedist[j].Name })

	dirs := []struct{ dir, label string }{{winutil.System32Dir(), "x64/nativo"}}
	if winutil.Is64BitOS() {
		dirs = append(dirs, struct{ dir, label string }{winutil.SysWOW64Dir(), "x86"})
	} else {
		dirs[0].label = "x86"
	}
	for _, dd := range dirs {
		for _, dll := range watchedDLLs {
			c := DLLCheck{DLL: dll, Dir: dd.label}
			p := filepath.Join(dd.dir, dll)
			if _, err := os.Stat(p); err == nil {
				c.Present = true
				c.Version, _ = winutil.FileVersion(p)
			}
			d.DLLs = append(d.DLLs, c)
		}
	}

	// .NET Framework
	n := &d.DotNet
	if k, err := winutil.RegOpen(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\NET Framework Setup\NDP\v4\Full`, true); err == nil {
		n.V4Release, _ = winutil.RegInt(k, "Release")
		n.V4Version = winutil.RegString(k, "Version")
		n.V4Name = dotNetName(n.V4Release)
		k.Close()
	}
	if k, err := winutil.RegOpen(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\NET Framework Setup\NDP\v3.5`, true); err == nil {
		if v, ok := winutil.RegInt(k, "Install"); ok && v == 1 {
			n.V35 = true
		}
		if sp, ok := winutil.RegInt(k, "SP"); ok {
			n.V35SP = fmt.Sprint(sp)
		}
		k.Close()
	}
	if k, err := winutil.RegOpen(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\NET Framework Setup\NDP\v2.0.50727`, true); err == nil {
		if v, ok := winutil.RegInt(k, "Install"); ok && v == 1 {
			n.V2 = true
		}
		k.Close()
	}
	win := os.Getenv("SystemRoot")
	c32 := filepath.Join(win, `Microsoft.NET\Framework\v4.0.30319\clr.dll`)
	c64 := filepath.Join(win, `Microsoft.NET\Framework64\v4.0.30319\clr.dll`)
	if _, err := os.Stat(c32); err == nil {
		n.CLR32Exists = true
		n.CLR32, _ = winutil.FileVersion(c32)
	}
	if _, err := os.Stat(c64); err == nil {
		n.CLR64Exists = true
		n.CLR64, _ = winutil.FileVersion(c64)
	}

	// Hallazgos (solo si el ejecutable de SoftRestaurant es .NET).
	m := r.SR.Main
	if m == nil || !r.SR.UsesDotNet {
		return
	}
	clrV := r.SR.CLRVersion
	needV4 := strings.HasPrefix(clrV, "v4")
	if needV4 {
		if n.V4Release == 0 {
			r.add(SevProblem, ".NET Framework", "SoftRestaurant es una aplicación .NET 4 y no se detecta .NET Framework 4.x",
				"SoftRestaurant usa CLR "+clrV+" ("+r.SR.DotNetEvidence+"); la clave NDP\\v4\\Full no tiene valor Release.", "")
		}
		if m.Is32 && !n.CLR32Exists || !m.Is32 && !n.CLR64Exists {
			r.add(SevProblem, ".NET Framework", "Falta clr.dll de la arquitectura que usa SoftRestaurant",
				fmt.Sprintf("Ejecutable %s; clr.dll 32 bits: %v, 64 bits: %v", m.Machine, n.CLR32Exists, n.CLR64Exists), "")
		}
		if need, v := ReleaseForSKU(r.SR.ConfigSKU); need > 0 && n.V4Release > 0 && n.V4Release < need {
			r.add(SevProblem, ".NET Framework", "El archivo .config de SoftRestaurant pide una versión de .NET mayor a la instalada",
				fmt.Sprintf("Pide %s (Release ≥ %d); instalado %s (Release %d).", v, need, n.V4Name, n.V4Release),
				"Se ofrece abrir la página oficial de Microsoft en la pestaña Reparar.")
		}
	} else if strings.HasPrefix(clrV, "v2") && !n.V35 {
		r.add(SevProblem, ".NET Framework", "SoftRestaurant pide CLR 2.0 (.NET 3.5) y no está habilitado",
			"Ensamblados con metadatos "+clrV+"; NDP\\v3.5 Install≠1.", "Se habilita desde «Características de Windows»; esta herramienta no lo cambia automáticamente.")
	}
	if len(r.System.ProfilerVars) > 0 {
		r.add(SevWarn, ".NET Framework", "Hay variables de entorno que modifican el CLR de .NET",
			strings.Join(r.System.ProfilerVars, "\n"),
			"Los perfiladores o antivirus que se inyectan en .NET pueden provocar fallos 0xc0000005 en clr.dll. Revíselo con soporte; la herramienta no las borra.")
	}
}
