package repair

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"softgala/reparador-sr11/internal/diag"
	"softgala/reparador-sr11/internal/winutil"
)

// ---------- Servicio SQL Server ----------

func actStartSQL(res *diag.Result, cfg *Config) *Action {
	s := res.SQL.Service
	name := diag.ServiceName(cfg.SQLInstance)
	a := &Action{
		ID: "sql-start", Title: "Iniciar el servicio SQL Server (" + name + ")",
		Changes:    []string{"Pedir a Windows que inicie el servicio " + name + " (equivale a «Iniciar» en services.msc)."},
		Commands:   []string{"Administrador de servicios: StartService(" + name + ")"},
		NotChanged: []string{"Tipo de inicio, cuenta del servicio, bases de datos y configuración de SQL Server."},
		Duration:   "hasta 1 minuto", NeedsAdmin: true, ModifiesPC: true,
		Cancelable: "se deja de esperar; Windows puede terminar de iniciar el servicio por su cuenta.",
	}
	switch {
	case !s.Found:
		a.Reason = "el servicio " + name + " no existe en este equipo."
	case s.State == "En ejecución":
		a.Reason = "el servicio ya está en ejecución."
	default:
		a.Available, a.Recommended = true, true
		a.Why = fmt.Sprintf("El diagnóstico muestra el servicio en estado «%s» (código Win32 %d, del servicio %d). Sin él, SoftRestaurant no puede conectarse a su base de datos.",
			s.State, s.Win32ExitCode, s.ServiceExitCode)
	}
	a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
		m, err := mgr.Connect()
		if err != nil {
			return "", err
		}
		defer m.Disconnect()
		sv, err := m.OpenService(name)
		if err != nil {
			return "", err
		}
		defer sv.Close()
		if st, err := sv.Query(); err == nil && st.State == svc.Running {
			return "Observado: el servicio ya estaba en ejecución. No se cambió nada.", nil
		}
		out("Iniciando " + name + " …\r\n")
		if err := sv.Start(); err != nil {
			return "", fmt.Errorf("Windows no pudo iniciar el servicio: %v. Revise los eventos de Service Control Manager y el ERRORLOG en el diagnóstico", err)
		}
		deadline := time.Now().Add(60 * time.Second)
		for time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(2 * time.Second):
			}
			st, err := sv.Query()
			if err != nil {
				return "", err
			}
			switch st.State {
			case svc.Running:
				return "Observado: el servicio " + name + " está en ejecución.", nil
			case svc.Stopped:
				return "", fmt.Errorf("el servicio se detuvo de nuevo (código Win32 %d, del servicio %d). Revise el ERRORLOG de SQL", st.Win32ExitCode, st.ServiceSpecificExitCode)
			}
			out("  esperando… (estado " + fmt.Sprint(st.State) + ")\r\n")
		}
		return "", errors.New("el servicio no llegó a «En ejecución» en 60 segundos")
	}
	return a
}

func actAutoStart(res *diag.Result, cfg *Config) *Action {
	s := res.SQL.Service
	name := diag.ServiceName(cfg.SQLInstance)
	a := &Action{
		ID: "sql-auto", Title: "Cambiar el inicio del servicio SQL a «Automático»",
		Changes:    []string{"Tipo de inicio de " + name + ": «" + s.StartType + "» → «Automático» (arranca al encender Windows)."},
		Commands:   []string{"Administrador de servicios: ChangeServiceConfig(" + name + ", SERVICE_AUTO_START)"},
		NotChanged: []string{"Cuenta del servicio, estado actual, bases de datos y configuración de SQL Server."},
		Duration:   "unos segundos", NeedsAdmin: true, ModifiesPC: true,
		Cancelable: "no se aplica el cambio.",
	}
	switch {
	case !s.Found:
		a.Reason = "el servicio " + name + " no existe en este equipo."
	case s.StartTypeRaw == windows.SERVICE_AUTO_START:
		a.Reason = "el servicio ya tiene inicio automático."
	default:
		a.Available = true
		a.Why = "El servicio tiene inicio «" + s.StartType + "»: tras reiniciar Windows podría quedar detenido y SoftRestaurant no se conectaría."
	}
	a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
		m, err := mgr.Connect()
		if err != nil {
			return "", err
		}
		defer m.Disconnect()
		sv, err := m.OpenService(name)
		if err != nil {
			return "", err
		}
		defer sv.Close()
		c, err := sv.Config()
		if err != nil {
			return "", err
		}
		before := c.StartType
		c.StartType = mgr.StartAutomatic
		c.DelayedAutoStart = false
		// Solo se cambia el tipo de inicio: la cuenta y la contraseña no se envían.
		c.ServiceStartName, c.Password = "", ""
		if err := sv.UpdateConfig(c); err != nil {
			return "", err
		}
		c2, err := sv.Config()
		if err != nil || c2.StartType != mgr.StartAutomatic {
			return "", fmt.Errorf("no se pudo comprobar el cambio (%v)", err)
		}
		return fmt.Sprintf("Observado: tipo de inicio cambiado de %d a Automático.", before), nil
	}
	return a
}

// ---------- Carpeta de respaldo ----------

func defaultBackupFolder() string {
	d := os.Getenv("SystemDrive")
	if d == "" {
		d = "C:"
	}
	return d + `\SoftGalaRespaldos\SoftRestaurant11`
}

// validateBackupFolder rechaza rutas donde la cuenta del servicio SQL no debe escribir.
func validateBackupFolder(p string) error {
	if p == "" {
		return errors.New("no se eligió carpeta")
	}
	c := strings.ToLower(filepath.Clean(p))
	vol := strings.ToLower(filepath.VolumeName(c))
	if vol == "" || strings.HasPrefix(vol, `\\`) {
		return errors.New("use una carpeta en un disco local (no de red)")
	}
	if c == vol || c == vol+`\` {
		return errors.New("no use la raíz del disco; elija una subcarpeta")
	}
	for _, env := range []string{"USERPROFILE", "PUBLIC", "SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
		v := strings.ToLower(filepath.Clean(os.Getenv(env)))
		if v != "." && v != "" && (c == v || strings.HasPrefix(c, v+`\`)) {
			return fmt.Errorf("no use carpetas dentro de %s (perfiles, Windows o Archivos de programa): el servicio SQL no tiene acceso ahí o no conviene darle acceso", os.Getenv(env))
		}
	}
	if strings.Contains(c, `\users\`) {
		return errors.New("no use carpetas de perfiles de usuario (Documentos, Escritorio)")
	}
	return nil
}

func actBackupFolder(res *diag.Result, cfg *Config) *Action {
	name := diag.ServiceName(cfg.SQLInstance)
	a := &Action{
		ID: "backup-folder", Title: "Configurar una carpeta de respaldo con permisos para SQL Server",
		Available: res.SQL.Service.Found, NeedsAdmin: true, ModifiesPC: true, NeedsFolder: true,
		Duration: "unos segundos",
		NotChanged: []string{"Respaldos existentes (no se mueven, borran ni sobrescriben).",
			"Permisos de otras carpetas, cuentas de servicio, firewall y registro.",
			"Solo se agrega permiso a la cuenta propia del servicio SQL; no se da acceso a «Todos» ni a «Usuarios»."},
		Cancelable: "no se crea la carpeta ni se cambian permisos.",
	}
	if !a.Available {
		a.Reason = "no existe el servicio " + name + "."
	}
	denied := res.SQLLog.AccessDenied
	a.Why = "SQL Server necesita una carpeta donde su propia cuenta pueda escribir."
	if denied {
		a.Why = "El ERRORLOG de SQL muestra «acceso denegado» al guardar respaldos en: " + strings.Join(res.SQLLog.BackupPaths, "; ") +
			".\nLas carpetas de perfil (Documentos) no son accesibles para la cuenta del servicio SQL."
		a.Recommended = true
	}
	a.Folder = cfg.BackupFolder
	if a.Folder == "" {
		a.Folder = defaultBackupFolder()
	}
	sidLabel := `NT SERVICE\` + name
	a.Refresh = func(a *Action) {
		a.Changes = []string{
			"Crear la carpeta " + a.Folder + " si no existe (si existe, su contenido no se toca).",
			"Agregar permiso «Modificar» (heredable) SOLO para " + sidLabel + ".",
			"Guardar esta carpeta como carpeta de respaldo de la herramienta.",
		}
		a.Commands = []string{fmt.Sprintf(`icacls.exe "%s" /grant *<SID de %s>:(OI)(CI)M`, a.Folder, sidLabel)}
		if err := validateBackupFolder(a.Folder); err != nil {
			a.Changes = append([]string{"ATENCIÓN: carpeta no válida: " + err.Error()}, a.Changes...)
		}
	}
	a.Refresh(a)
	a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
		if err := validateBackupFolder(a.Folder); err != nil {
			return "", err
		}
		sid, _, _, err := windows.LookupSID("", sidLabel)
		if err != nil {
			return "", fmt.Errorf("no se encontró la cuenta %s (%v); no se cambió ningún permiso", sidLabel, err)
		}
		if err := os.MkdirAll(a.Folder, 0o755); err != nil {
			return "", err
		}
		code, err := RunLogged(ctx, outFile("icacls_respaldo"), out, filepath.Join(winutil.SystemDir(), "icacls.exe"),
			a.Folder, "/grant", "*"+sid.String()+":(OI)(CI)M")
		if err != nil {
			return "", err
		}
		if code != 0 {
			return "", fmt.Errorf("icacls terminó con código %d; la carpeta existe pero el permiso no se aplicó", code)
		}
		cfg.BackupFolder = a.Folder
		if err := cfg.Save(); err != nil {
			out("Aviso: no se pudo guardar la configuración: " + err.Error() + "\r\n")
		}
		pp := diag.CheckPath("Respaldo", a.Folder, diag.ServiceSIDs(name, res.SQL.Service.Account))
		return "Observado: carpeta lista en " + a.Folder + ". Escritura estimada para SQL: " + pp.SQLCanWrite +
			". Se comprobará de verdad al crear un respaldo.", nil
	}
	return a
}

// ---------- Respaldos ----------

func targetDB(res *diag.Result, cfg *Config) string {
	for _, d := range res.SQL.Databases {
		if strings.EqualFold(d.Name, cfg.DBName) {
			return d.Name
		}
	}
	for _, d := range res.SQL.Databases {
		if strings.HasPrefix(strings.ToLower(d.Name), "softrestaurant") {
			return d.Name
		}
	}
	return ""
}

func verifyBackup(ctx context.Context, instance, file string, out func(string)) error {
	db, err := diag.OpenDB(instance)
	if err != nil {
		return err
	}
	defer db.Close()
	out("RESTORE VERIFYONLY (solo lectura del archivo; no restaura nada) …\r\n")
	_, err = db.ExecContext(ctx, "RESTORE VERIFYONLY FROM DISK = @p1 WITH CHECKSUM", file)
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "checksum") {
		// Respaldo antiguo hecho sin CHECKSUM: verificar sin esa opción.
		_, err = db.ExecContext(ctx, "RESTORE VERIFYONLY FROM DISK = @p1", file)
	}
	return err
}

func actVerifyExistingBackup(res *diag.Result, cfg *Config) *Action {
	a := &Action{
		ID: "backup-verify", Title: "Verificar el respaldo más reciente (RESTORE VERIFYONLY)",
		Changes:    []string{"Ninguno: SQL Server solo LEE el archivo de respaldo para comprobar que es legible y completo."},
		NotChanged: []string{"Bases de datos y archivos de respaldo (no se restaura ni se modifica nada)."},
		Duration:   "1 a 10 minutos según el tamaño", Cancelable: "se detiene la verificación; no afecta nada.",
	}
	var cand []diag.BackupInfo
	for _, b := range res.SQL.Backups {
		if b.Exists && strings.EqualFold(b.Type, "Completo") || b.Exists && b.Type == "D" {
			cand = append(cand, b)
		}
	}
	if len(cand) == 0 {
		for _, b := range res.SQL.Backups {
			if b.Exists {
				cand = append(cand, b)
			}
		}
	}
	sort.Slice(cand, func(i, j int) bool { return cand[i].Finished.After(cand[j].Finished) })
	switch {
	case !res.SQL.Connected:
		a.Reason = "no hay conexión con SQL Server (inicie el servicio y repita el diagnóstico)."
	case len(cand) == 0:
		a.Reason = "no se encontró ningún archivo de respaldo existente en el historial de SQL. Use «Crear un respaldo NUEVO y verificado»."
	default:
		b := cand[0]
		a.Available = true
		a.Why = fmt.Sprintf("Respaldo de %s del %s en %s.", b.DB, b.Finished.Format("2006-01-02 15:04"), b.Device)
		a.Commands = []string{"RESTORE VERIFYONLY FROM DISK = N'" + b.Device + "' WITH CHECKSUM"}
		dev := b.Device
		a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
			if err := verifyBackup(ctx, cfg.SQLInstance, dev, out); err != nil {
				return "", fmt.Errorf("el respaldo NO pasó la verificación: %v", err)
			}
			cfg.VerifiedBackup, cfg.VerifiedBackupTime = dev, time.Now()
			return "Observado: SQL Server verificó el respaldo " + dev + " sin errores.", nil
		}
	}
	return a
}

func actNewBackup(res *diag.Result, cfg *Config) *Action {
	dbn := targetDB(res, cfg)
	a := &Action{
		ID: "backup-new", Title: "Crear un respaldo NUEVO y verificado de la base de SoftRestaurant",
		ModifiesPC: true, Duration: "1 a 15 minutos según el tamaño",
		NotChanged: []string{"La base de datos (un respaldo solo la lee).",
			"La cadena de respaldos existente (COPY_ONLY no altera respaldos programados).",
			"Respaldos anteriores: se usa un archivo NUEVO con fecha y hora; nunca se sobrescribe."},
		Cancelable: "SQL Server cancela el respaldo; la base no se afecta y el archivo incompleto no se usa.",
	}
	folder := cfg.BackupFolder
	switch {
	case !res.SQL.Connected:
		a.Reason = "no hay conexión con SQL Server (inicie el servicio y repita el diagnóstico)."
	case dbn == "":
		a.Reason = "no se encontró la base " + cfg.DBName + " en la instancia."
	case folder == "":
		a.Reason = "primero configure la carpeta de respaldo (paso «Configurar una carpeta de respaldo»)."
	default:
		a.Available, a.Recommended = true, cfg.VerifiedBackup == ""
		a.Why = "Antes de reparar SoftRestaurant o el sistema conviene tener un respaldo verificado de " + dbn + "."
		file := filepath.Join(folder, dbn+"_"+stamp()+".bak")
		a.Changes = []string{"Crear el archivo nuevo " + file + " con una copia de la base " + dbn + ".", "Verificarlo con RESTORE VERIFYONLY."}
		a.Commands = []string{
			"BACKUP DATABASE [" + dbn + "] TO DISK = N'" + file + "' WITH COPY_ONLY, CHECKSUM, NOINIT, NOFORMAT, STATS = 10",
			"RESTORE VERIFYONLY FROM DISK = N'" + file + "' WITH CHECKSUM",
		}
		a.Run = func(ctx context.Context, a *Action, out func(string)) (string, error) {
			f := filepath.Join(folder, dbn+"_"+stamp()+".bak")
			if _, err := os.Stat(f); err == nil {
				return "", errors.New("ya existe un archivo con ese nombre; no se sobrescribe. Intente de nuevo en unos segundos")
			}
			db, err := diag.OpenDB(cfg.SQLInstance)
			if err != nil {
				return "", err
			}
			defer db.Close()
			out("Creando respaldo en " + f + " …\r\n")
			q := "BACKUP DATABASE " + quoteName(dbn) + " TO DISK = @p1 WITH COPY_ONLY, CHECKSUM, NOINIT, NOFORMAT, STATS = 10"
			if _, err := db.ExecContext(ctx, q, f); err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "denied") || strings.Contains(err.Error(), "5(") {
					return "", fmt.Errorf("SQL Server no tiene permiso para escribir en %s: %v. Use «Configurar una carpeta de respaldo»", folder, err)
				}
				return "", err
			}
			if err := verifyBackup(ctx, cfg.SQLInstance, f, out); err != nil {
				return "", fmt.Errorf("el respaldo se creó pero NO pasó la verificación: %v", err)
			}
			cfg.VerifiedBackup, cfg.VerifiedBackupTime = f, time.Now()
			return "Observado: respaldo creado y verificado en " + f, nil
		}
	}
	return a
}

func quoteName(s string) string { return "[" + strings.ReplaceAll(s, "]", "]]") + "]" }
