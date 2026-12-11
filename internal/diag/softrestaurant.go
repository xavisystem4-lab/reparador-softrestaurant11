package diag

import (
	"context"
	"encoding/xml"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/sys/windows/registry"

	"softgala/reparador-sr11/internal/winutil"
)

var guidRe = regexp.MustCompile(`^\{[0-9A-Fa-f\-]{36}\}$`)

// FindUninstallEntries recorre las claves Uninstall (64 y 32 bits) y devuelve las
// entradas cuyo nombre cumple match.
func FindUninstallEntries(match func(name string) bool) []InstalledProduct {
	var out []InstalledProduct
	seen := map[string]bool{}
	for _, view := range []bool{true, false} {
		root, err := winutil.RegOpen(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`, view)
		if err != nil {
			continue
		}
		names, _ := root.ReadSubKeyNames(0)
		root.Close()
		for _, n := range names {
			k, err := winutil.RegOpen(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\`+n, view)
			if err != nil {
				continue
			}
			dn := winutil.RegString(k, "DisplayName")
			if dn != "" && match(dn) {
				p := InstalledProduct{
					Name:            dn,
					Version:         winutil.RegString(k, "DisplayVersion"),
					Publisher:       winutil.RegString(k, "Publisher"),
					InstallLocation: winutil.RegString(k, "InstallLocation"),
					InstallSource:   winutil.RegString(k, "InstallSource"),
					InstallDate:     winutil.RegString(k, "InstallDate"),
					UninstallString: winutil.RegString(k, "UninstallString"),
					View:            map[bool]string{true: "64", false: "32"}[view],
				}
				if wi, ok := winutil.RegInt(k, "WindowsInstaller"); ok && wi == 1 && guidRe.MatchString(n) {
					p.IsMSI, p.ProductCode = true, n
				}
				key := strings.ToLower(dn + "|" + p.Version + "|" + n)
				if !seen[key] {
					seen[key] = true
					out = append(out, p)
				}
			}
			k.Close()
		}
	}
	return out
}

func isSRName(n string) bool {
	l := strings.ToLower(n)
	return strings.Contains(l, "softrestaurant") || strings.Contains(l, "soft restaurant")
}

func collectSoftRestaurant(ctx context.Context, r *Result) {
	sr := &r.SR
	sr.Products = FindUninstallEntries(isSRName)

	// Carpetas candidatas: InstallLocation + rutas habituales de National Soft.
	dirs := map[string]bool{}
	for _, p := range sr.Products {
		if p.InstallLocation != "" {
			dirs[filepath.Clean(p.InstallLocation)] = true
		}
	}
	for _, pf := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramW6432"), os.Getenv("ProgramFiles")} {
		if pf == "" {
			continue
		}
		matches, _ := filepath.Glob(filepath.Join(pf, "National Soft*"))
		for _, m := range matches {
			dirs[m] = true
		}
	}
	for _, d := range []string{`C:\NationalSoft`, `C:\National Soft`} {
		if _, err := os.Stat(d); err == nil {
			dirs[d] = true
		}
	}
	cands := map[string]bool{}
	for d := range dirs {
		if ctx.Err() != nil {
			return
		}
		walkLimited(d, 4, func(path string) {
			base := strings.ToLower(filepath.Base(path))
			if strings.HasSuffix(base, ".exe") && (strings.Contains(base, "softrestaurant") || strings.Contains(base, "soft restaurant")) {
				cands[path] = true
			}
		})
	}
	for c := range cands {
		sr.ExeCandidates = append(sr.ExeCandidates, c)
	}
	sort.Strings(sr.ExeCandidates)

	sr.ExePath = r.Options.SRExeOverride
	if sr.ExePath == "" {
		sr.ExePath = pickMainExe(sr.ExeCandidates)
	}

	if len(sr.Products) == 0 {
		r.add(SevProblem, "SoftRestaurant", "No aparece SoftRestaurant en «Programas instalados»",
			"No se encontró ninguna entrada con «Soft Restaurant» en las claves Uninstall de 32 ni 64 bits.",
			"Si el programa está instalado en otra ruta, use «Elegir ejecutable…» y repita el diagnóstico.")
	}
	if sr.ExePath == "" {
		r.add(SevProblem, "SoftRestaurant", "No se encontró el ejecutable de SoftRestaurant",
			fmt.Sprintf("Carpetas revisadas: %s", strings.Join(keys(dirs), "; ")),
			"Use «Elegir ejecutable…» para indicar el archivo con el que se abre SoftRestaurant.")
		return
	}
	if _, err := os.Stat(sr.ExePath); err != nil {
		r.add(SevProblem, "SoftRestaurant", "El ejecutable indicado no existe", sr.ExePath+": "+err.Error(), "")
		return
	}
	sr.ExeVersion, _ = winutil.FileVersion(sr.ExePath)
	sig := winutil.VerifySignature(sr.ExePath)
	switch {
	case sig.Valid:
		sr.ExeSignature = "Firma válida: " + sig.Subject
	case sig.Subject != "":
		sr.ExeSignature = "Firmado por " + sig.Subject + " pero la firma no se validó (" + sig.Err + ")"
	default:
		sr.ExeSignature = "Sin firma digital o no verificable"
	}
	sr.Main = AnalyzePE(sr.ExePath)
	readExeConfig(sr)

	if len(sr.Main.Missing) > 0 {
		r.add(SevProblem, "Dependencias", "El ejecutable importa DLL que no se encuentran",
			fmt.Sprintf("%s → faltan: %s", filepath.Base(sr.ExePath), strings.Join(sr.Main.Missing, ", ")),
			adviceForDLLs(sr.Main.Missing, sr.Main.Is32))
	}

	// Revisar las DLL nativas de la carpeta del programa (las de C++/CLI o P/Invoke
	// son las que suelen pedir los runtimes de Visual C++).
	sr.FolderMissing = map[string][]string{}
	clrCount := map[string]int{}
	defer func() {
		var ev []string
		if sr.Main.Managed {
			ev = append(ev, "el ejecutable es un ensamblado .NET ("+sr.Main.CLRVersion+")")
			sr.CLRVersion = sr.Main.CLRVersion
		}
		for _, imp := range sr.Main.Imports {
			if imp == "mscoree.dll" {
				ev = append(ev, "el ejecutable importa mscoree.dll (cargador de .NET)")
			}
		}
		if sr.ManagedFiles > 0 {
			ev = append(ev, fmt.Sprintf("%d archivo(s) .NET en la carpeta del programa", sr.ManagedFiles))
			if sr.CLRVersion == "" {
				best := 0
				for v, n := range clrCount {
					if n > best {
						sr.CLRVersion, best = v, n
					}
				}
			}
		}
		sr.UsesDotNet = len(ev) > 0
		sr.DotNetEvidence = strings.Join(ev, "; ")
	}()
	dir := filepath.Dir(sr.ExePath)
	walkLimited(dir, 2, func(path string) {
		if ctx.Err() != nil || sr.FolderDLLs >= 400 {
			return
		}
		l := strings.ToLower(path)
		if !strings.HasSuffix(l, ".dll") && !strings.HasSuffix(l, ".exe") {
			return
		}
		sr.FolderDLLs++
		pi := AnalyzePE(path)
		if pi.Err == "" && pi.Managed {
			sr.ManagedFiles++
			clrCount[pi.CLRVersion]++
		}
		if pi.Err != "" || pi.Is32 != sr.Main.Is32 {
			return // otra arquitectura (por ejemplo, componentes x64 opcionales)
		}
		for _, m := range pi.Missing {
			sr.FolderMissing[m] = append(sr.FolderMissing[m], filepath.Base(path))
		}
	})
	if len(sr.FolderMissing) > 0 {
		var parts, dlls []string
		for dll, who := range sr.FolderMissing {
			dlls = append(dlls, dll)
			if len(who) > 4 {
				who = append(who[:4], fmt.Sprintf("y %d más", len(who)-4))
			}
			parts = append(parts, fmt.Sprintf("%s (la usan: %s)", dll, strings.Join(who, ", ")))
		}
		sort.Strings(parts)
		r.add(SevWarn, "Dependencias", "Archivos de la carpeta de SoftRestaurant piden DLL que no están en el equipo",
			strings.Join(parts, "\n"),
			"Puede ser un componente opcional que no se usa al abrir, o la DLL que impide iniciar. "+adviceForDLLs(dlls, sr.Main.Is32))
	}
}

func adviceForDLLs(dlls []string, is32 bool) string {
	arch := "x64"
	if is32 {
		arch = "x86"
	}
	var pk []string
	seen := map[string]bool{}
	for _, d := range dlls {
		if p := RedistForDLL(d); p != nil && !seen[p.ID] {
			seen[p.ID] = true
			pk = append(pk, p.Name+" "+arch)
		}
	}
	if len(pk) == 0 {
		return "No corresponde a un paquete conocido de Visual C++; envíe el paquete de diagnóstico a soporte."
	}
	return "Paquete oficial que normalmente aporta esa DLL: " + strings.Join(pk, ", ") + ". Se ofrece en la pestaña Reparar."
}

func pickMainExe(c []string) string {
	best, bestScore := "", -1
	for _, p := range c {
		b := strings.ToLower(filepath.Base(p))
		score := 0
		for _, bad := range []string{"unins", "update", "actualiza", "config", "servicio", "service", "setup", "instal", "monitor", "kds", "comandera"} {
			if strings.Contains(b, bad) {
				score -= 10
			}
		}
		if b == "softrestaurant.exe" || strings.HasPrefix(b, "softrestaurant11") {
			score += 5
		}
		if st, err := os.Stat(p); err == nil {
			score += int(st.Size() / (1 << 22)) // los ejecutables principales suelen ser más grandes
		}
		if score > bestScore {
			best, bestScore = p, score
		}
	}
	return best
}

// readExeConfig lee SOLO el elemento <supportedRuntime> del .config; nunca copia
// cadenas de conexión ni contraseñas.
func readExeConfig(sr *SoftRestaurantInfo) {
	data, err := os.ReadFile(sr.ExePath + ".config")
	if err != nil {
		return
	}
	type rt struct {
		Version string `xml:"version,attr"`
		SKU     string `xml:"sku,attr"`
	}
	var cfg struct {
		Startup struct {
			Runtimes []rt `xml:"supportedRuntime"`
		} `xml:"startup"`
	}
	if xml.Unmarshal(data, &cfg) != nil {
		return
	}
	for _, x := range cfg.Startup.Runtimes {
		sr.ConfigRuntime = strings.TrimSpace(sr.ConfigRuntime + " " + x.Version)
		if x.SKU != "" {
			sr.ConfigSKU = x.SKU
		}
	}
}

func walkLimited(root string, maxDepth int, fn func(string)) {
	root = filepath.Clean(root)
	base := strings.Count(root, string(os.PathSeparator))
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if strings.Count(p, string(os.PathSeparator))-base >= maxDepth {
				return fs.SkipDir
			}
			return nil
		}
		fn(p)
		return nil
	})
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
