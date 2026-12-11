package repair

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"softgala/reparador-sr11/internal/diag"
	"softgala/reparador-sr11/internal/winutil"
)

// ---------- Visual C++ (solo si el diagnóstico identificó una DLL faltante) ----------

func actsRedist(res *diag.Result, cfg *Config) []*Action {
	m := res.SR.Main
	if m == nil {
		return nil
	}
	missing := map[string][]string{} // redist ID -> DLL faltantes
	for _, d := range m.Missing {
		if r := diag.RedistForDLL(d); r != nil {
			missing[r.ID] = append(missing[r.ID], d+" (ejecutable principal)")
		}
	}
	for d, who := range res.SR.FolderMissing {
		if r := diag.RedistForDLL(d); r != nil {
			missing[r.ID] = append(missing[r.ID], d+" (pedida por "+strings.Join(who, ", ")+")")
		}
	}
	arch := "x64"
	if m.Is32 {
		arch = "x86"
	}
	var ids []string
	for id := range missing {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []*Action
	for _, id := range ids {
		var r diag.Redist
		for _, x := range diag.Redists {
			if x.ID == id {
				r = x
			}
		}
		installed := false
		for _, v := range res.Deps.VCRedist {
			if strings.Contains(v.Name, r.NameMatch) && (v.Arch == arch || v.Arch == "?") {
				installed = true
			}
		}
		url := r.URLx64
		if arch == "x86" {
			url = r.URLx86
		}
		args := r.InstallArgs
		verb := "Instalar"
		if installed {
			args, verb = r.RepairArgs, "Reparar"
		}
		a := &Action{
			ID: "redist-" + id, Title: fmt.Sprintf("%s %s Redistributable %s", verb, r.Name, arch),
			Why:        "DLL que no se encuentran y que normalmente aporta este paquete:\n" + strings.Join(missing[id], "\n") + "\n(Es la explicación más probable de esas DLL, no una causa confirmada de que SoftRestaurant no abra.)",
			NeedsAdmin: true, ModifiesPC: true, Gate: GateWarn, Duration: "1 a 3 minutos",
			NotChanged: []string{"Otros paquetes de Visual C++, .NET, SQL Server y SoftRestaurant."},
			Cancelable: "se interrumpe la descarga; si el instalador ya empezó, Windows Installer revierte la instalación parcial.",
		}
		if !r.AutoInstall || url == "" {
			a.Available, a.ModifiesPC = true, false
			a.Changes = []string{"Abrir la página oficial de Microsoft con los paquetes de Visual C++ para descargarlo manualmente."}
			a.Commands = []string{diag.VCPage}
			a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
				return "Página abierta en el navegador.", winutil.OpenURL(diag.VCPage)
			}
		} else {
			a.Available, a.Recommended = true, true
			a.Changes = []string{
				"Descargar el instalador oficial desde " + url,
				"Comprobar que la firma digital sea válida y de Microsoft (si no lo es, se borra la descarga y NO se ejecuta).",
				verb + " " + r.Name + " " + arch + " (agrega o repara DLL en la carpeta de sistema).",
			}
			a.Commands = []string{"<instalador> " + args}
			u, ar := url, args
			a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
				return runOfficialInstaller(ctx, u, "vcredist_"+id+"_"+arch+".exe", ar, out)
			}
		}
		out = append(out, a)
	}
	return out
}

func runOfficialInstaller(ctx context.Context, url, name, args string, out func(string)) (string, error) {
	dir := filepath.Join(winutil.LocalAppDataDir(), "descargas", stamp())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, name)
	out("Descargando " + url + " …\r\n")
	if err := download(ctx, url, dst); err != nil {
		return "", fmt.Errorf("descarga fallida: %v", err)
	}
	sig := winutil.VerifySignature(dst)
	out(fmt.Sprintf("Firma: válida=%v, firmante=%q\r\n", sig.Valid, sig.Subject))
	if !sig.Valid || !strings.HasPrefix(sig.Subject, "Microsoft") {
		os.Remove(dst)
		return "", fmt.Errorf("la firma del archivo descargado no es válida o no es de Microsoft (%s %s); no se ejecutó", sig.Subject, sig.Err)
	}
	code, err := RunLogged(ctx, outFile("instalador_"+strings.TrimSuffix(name, ".exe")), out, dst, strings.Fields(args)...)
	if err != nil {
		return "", err
	}
	switch code {
	case 0:
		return "Observado: el instalador terminó correctamente (código 0).", nil
	case 3010, 1641:
		return "Observado: instalado; Windows pide REINICIAR para completar (código " + fmt.Sprint(code) + "). La herramienta no reinicia sola.", nil
	case 1638:
		return "Observado: ya hay una versión igual o más nueva instalada (código 1638). No se cambió nada.", nil
	}
	return "", fmt.Errorf("el instalador terminó con código %d (vea la salida guardada)", code)
}

func download(ctx context.Context, url, dst string) error {
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	cl := &http.Client{Timeout: 15 * time.Minute}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(resp.Body, 512<<20))
	f.Close()
	if err != nil {
		os.Remove(dst)
	}
	return err
}

// ---------- .NET Framework (guiado, sin cambios automáticos) ----------

func actDotNet(res *diag.Result) *Action {
	const repairTool = "https://www.microsoft.com/download/details.aspx?id=30135"
	const net48 = "https://dotnet.microsoft.com/download/dotnet-framework/net48"
	a := &Action{
		ID: "dotnet", Title: "Revisar .NET Framework con las herramientas oficiales de Microsoft",
		Changes: []string{"Abrir en el navegador la página oficial de Microsoft .NET Framework Repair Tool.",
			"La herramienta de Microsoft muestra sus propios pasos y pide su propia confirmación."},
		Commands:   []string{repairTool},
		NotChanged: []string{"Esta herramienta no instala ni desinstala .NET por su cuenta."},
	}
	m := res.SR.Main
	clrEvidence := false
	for _, f := range res.Findings {
		if f.Area == ".NET Framework" || strings.Contains(f.Advice, "clr.dll") || strings.Contains(f.Title, ".NET Runtime") {
			clrEvidence = true
		}
	}
	switch {
	case m == nil || !res.SR.UsesDotNet:
		a.Reason = "el ejecutable de SoftRestaurant no se identificó como aplicación .NET."
	case !clrEvidence:
		a.Reason = "no hay evidencia de fallos de .NET en el diagnóstico."
	default:
		a.Available = true
		a.Why = "Hay eventos de fallo en clr.dll / .NET Runtime para este equipo. En Windows 10 1809, .NET 4.7.2 es parte del sistema: " +
			"primero se recomiendan DISM y SFC; la herramienta oficial de Microsoft es el siguiente paso."
		if need, v := diag.ReleaseForSKU(res.SR.ConfigSKU); need > 0 && res.Deps.DotNet.V4Release < need {
			a.Changes = append(a.Changes, "Además, abrir la página oficial de .NET Framework "+v+" (SoftRestaurant lo pide en su .config).")
			a.Commands = append(a.Commands, net48)
		}
	}
	a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
		for _, u := range a.Commands {
			if err := winutil.OpenURL(u); err != nil {
				return "", err
			}
		}
		return "Páginas oficiales abiertas en el navegador.", nil
	}
	return a
}

// ---------- DISM y SFC (opcionales) ----------

func actDISM() *Action {
	exe := filepath.Join(winutil.SystemDir(), "Dism.exe")
	a := &Action{
		ID: "dism", Title: "Reparar la imagen de Windows con DISM (opcional)", Available: true,
		Why:        "Comprueba y repara el almacén de componentes de Windows (incluye archivos de .NET 4.x que forman parte de Windows 10). Útil cuando hay fallos en clr.dll sin otra explicación.",
		Changes:    []string{"Windows reemplaza componentes del sistema dañados usando Windows Update.", "La salida completa se guarda en " + OutputsDir()},
		Commands:   []string{exe + " /Online /Cleanup-Image /RestoreHealth"},
		NotChanged: []string{"Programas instalados, SoftRestaurant, SQL Server y bases de datos."},
		Duration:   "10 a 40 minutos (puede parecer detenido en 20% o 62%; es normal)",
		NeedsAdmin: true, ModifiesPC: true, Gate: GateWarn,
		Cancelable: "se detiene DISM; no daña Windows, pero la reparación queda incompleta y conviene repetirla.",
	}
	a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
		f := outFile("dism")
		code, err := RunLogged(ctx, f, out, exe, "/Online", "/Cleanup-Image", "/RestoreHealth")
		if err != nil {
			return "", err
		}
		if code != 0 {
			return "", fmt.Errorf("DISM terminó con código %d. Salida guardada en %s (también C:\\Windows\\Logs\\DISM\\dism.log)", code, f)
		}
		return "Observado: DISM terminó con código 0. Salida en " + f, nil
	}
	return a
}

func actSFC() *Action {
	exe := filepath.Join(winutil.SystemDir(), "sfc.exe")
	a := &Action{
		ID: "sfc", Title: "Comprobar archivos de sistema con SFC (opcional)", Available: true,
		Why:        "Revisa y restaura archivos protegidos de Windows. Se recomienda ejecutarlo DESPUÉS de DISM.",
		Changes:    []string{"Windows restaura archivos de sistema dañados desde su copia interna.", "La salida y el extracto [SR] de CBS.log se guardan en " + OutputsDir()},
		Commands:   []string{exe + " /scannow"},
		NotChanged: []string{"Programas instalados, SoftRestaurant, SQL Server y bases de datos."},
		Duration:   "10 a 30 minutos", NeedsAdmin: true, ModifiesPC: true, Gate: GateWarn,
		Cancelable: "se detiene SFC; no daña Windows, pero la revisión queda incompleta.",
	}
	a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
		f := outFile("sfc")
		code, err := RunLogged(ctx, f, out, exe, "/scannow")
		if err != nil {
			return "", err
		}
		// Guardar extracto [SR] de CBS.log
		if b, err := os.ReadFile(filepath.Join(os.Getenv("SystemRoot"), `Logs\CBS\CBS.log`)); err == nil {
			var sr []string
			for _, l := range strings.Split(string(b), "\n") {
				if strings.Contains(l, "[SR]") {
					sr = append(sr, strings.TrimRight(l, "\r"))
				}
			}
			if len(sr) > 2000 {
				sr = sr[len(sr)-2000:]
			}
			os.WriteFile(outFile("sfc_cbs_SR"), []byte(strings.Join(sr, "\r\n")), 0o644)
		}
		msg := map[int]string{0: "no encontró infracciones de integridad o las reparó", 1: "encontró archivos dañados y los reparó", 2: "encontró archivos dañados que no pudo reparar"}[code]
		if msg == "" {
			msg = fmt.Sprintf("terminó con código %d", code)
		}
		return "Observado: SFC " + msg + ". Lea la salida guardada en " + f + " para el detalle.", nil
	}
	return a
}

// ---------- Reparar SoftRestaurant (MSI) ----------

func actRepairSR(res *diag.Result, cfg *Config) *Action {
	var prod *diag.InstalledProduct
	for i := range res.SR.Products {
		if res.SR.Products[i].IsMSI {
			prod = &res.SR.Products[i]
			break
		}
	}
	a := &Action{
		ID: "sr-repair", Title: "Reparar la instalación de SoftRestaurant (Windows Installer)",
		NeedsAdmin: true, ModifiesPC: true, Gate: GateRequire, Duration: "2 a 10 minutos",
		NotChanged: []string{"La base de datos de SQL Server (no se toca).",
			"Archivos de configuración modificados por el usuario (la reparación estándar «omus» no reemplaza archivos sin versión que fueron modificados).",
			"Antes de reparar se copia (no se mueve) la configuración de la carpeta del programa a una carpeta de respaldo de la herramienta."},
		Cancelable: "Windows Installer revierte la reparación si se interrumpe.",
	}
	// Justificación: solo con evidencia de archivos faltantes o errores de MsiInstaller del producto.
	var why []string
	if res.SR.ExePath == "" && len(res.SR.Products) > 0 {
		why = append(why, "El programa figura como instalado pero no se encontró su ejecutable.")
	}
	if m := res.SR.Main; m != nil {
		for _, d := range m.Missing {
			if fileIsOwnDLL(d) {
				why = append(why, "Falta "+d+", que no es un componente de Windows ni de Visual C++.")
			}
		}
	}
	for d := range res.SR.FolderMissing {
		if diag.RedistForDLL(d) == nil && fileIsOwnDLL(d) {
			why = append(why, "Falta "+d+" (pedida por archivos de la carpeta del programa).")
		}
	}
	for _, e := range res.Events {
		if e.Provider == "MsiInstaller" && e.Level == "Error" && isSRMention(e.Message) {
			why = append(why, fmt.Sprintf("MsiInstaller %d (%s): %.200s", e.ID, e.Time.Format("2006-01-02"), e.Message))
		}
	}
	switch {
	case prod == nil:
		a.Reason = "no se encontró SoftRestaurant registrado como paquete MSI. Use el instalador oficial de National Soft o contacte a su distribuidor."
	case len(why) == 0:
		a.Reason = "el diagnóstico no encontró archivos faltantes ni errores de instalación que justifiquen reparar SoftRestaurant."
	default:
		a.Available = true
		a.Why = strings.Join(why, "\n")
		log := outFile("msiexec_reparacion")
		a.Changes = []string{
			"Copiar archivos *.config, *.ini, *.xml y *.json de " + filepath.Dir(res.SR.ExePath) + " a una carpeta de respaldo de la herramienta.",
			"Windows Installer reinstala los archivos de " + prod.Name + " que falten o sean más antiguos y repara sus accesos directos y registro.",
		}
		a.Commands = []string{fmt.Sprintf(`msiexec.exe /fomus %s /qb /norestart /l*v "%s"`, prod.ProductCode, log)}
		code := prod.ProductCode
		a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
			if cfg.VerifiedBackup == "" {
				return "", errors.New("falta un respaldo verificado en esta sesión")
			}
			if res.SR.ExePath != "" {
				dst := filepath.Join(winutil.LocalAppDataDir(), "config_softrestaurant_"+stamp())
				n, err := copyConfigs(filepath.Dir(res.SR.ExePath), dst)
				if err != nil {
					return "", fmt.Errorf("no se pudo copiar la configuración antes de reparar: %v", err)
				}
				out(fmt.Sprintf("Configuración copiada: %d archivo(s) en %s\r\n", n, dst))
			}
			c, err := RunLogged(ctx, outFile("msiexec_salida"), out, filepath.Join(winutil.SystemDir(), "msiexec.exe"), "/fomus", code, "/qb", "/norestart", "/l*v", log)
			if err != nil {
				return "", err
			}
			switch c {
			case 0:
				return "Observado: Windows Installer terminó la reparación (código 0). Registro: " + log, nil
			case 3010, 1641:
				return "Observado: reparado; Windows pide reiniciar (código " + fmt.Sprint(c) + "). Registro: " + log, nil
			case 1612:
				return "", errors.New("Windows Installer no encuentra el origen de instalación (código 1612). Hace falta el instalador original de SoftRestaurant")
			}
			return "", fmt.Errorf("msiexec terminó con código %d. Revise %s", c, log)
		}
	}
	return a
}

// fileIsOwnDLL descarta DLL de Windows o de runtimes de Microsoft (incluidas versiones
// antiguas como mfc71/msvcr71), que una reparación de SoftRestaurant no aporta.
func fileIsOwnDLL(d string) bool {
	if diag.RedistForDLL(d) != nil {
		return false
	}
	for _, p := range []string{"api-ms-", "ext-ms-", "mfc", "msvc", "atl", "vcomp", "vcruntime", "ucrtbase", "concrt", "mscor", "clr"} {
		if strings.HasPrefix(d, p) {
			return false
		}
	}
	return true
}

func isSRMention(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "softrestaurant") || strings.Contains(l, "soft restaurant") || strings.Contains(l, "national soft")
}

func copyConfigs(src, dst string) (int, error) {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return 0, err
	}
	n := 0
	entries, err := os.ReadDir(src)
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if e.IsDir() || (ext != ".config" && ext != ".ini" && ext != ".xml" && ext != ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			return n, err
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), b, 0o600); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
