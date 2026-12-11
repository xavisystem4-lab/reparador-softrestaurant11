package diag

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"time"
	"unsafe"

	mssql "github.com/microsoft/go-mssqldb"
	_ "github.com/microsoft/go-mssqldb/namedpipe"
	_ "github.com/microsoft/go-mssqldb/sharedmemory"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"softgala/reparador-sr11/internal/winutil"
)

var _ = mssql.Error{}

// QueryService consulta un servicio con permisos mínimos (no requiere administrador).
func QueryService(name string) ServiceInfo {
	si := ServiceInfo{Name: name}
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		si.Err = err.Error()
		return si
	}
	defer windows.CloseServiceHandle(scm)
	n, _ := windows.UTF16PtrFromString(name)
	h, err := windows.OpenService(scm, n, windows.SERVICE_QUERY_CONFIG|windows.SERVICE_QUERY_STATUS)
	if err != nil {
		if err == windows.ERROR_SERVICE_DOES_NOT_EXIST {
			return si
		}
		si.Err = err.Error()
		return si
	}
	defer windows.CloseServiceHandle(h)
	si.Found = true

	var need uint32
	windows.QueryServiceConfig(h, nil, 0, &need)
	if need > 0 {
		buf := make([]byte, need)
		cfg := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
		if err := windows.QueryServiceConfig(h, cfg, need, &need); err == nil {
			si.DisplayName = windows.UTF16PtrToString(cfg.DisplayName)
			si.BinaryPath = windows.UTF16PtrToString(cfg.BinaryPathName)
			si.Account = windows.UTF16PtrToString(cfg.ServiceStartName)
			si.StartTypeRaw = cfg.StartType
			si.StartType = startTypeName(cfg.StartType)
			if si.StartTypeRaw == windows.SERVICE_AUTO_START && delayedAuto(h) {
				si.StartType = "Automático (inicio retrasado)"
			}
		}
	}
	var st windows.SERVICE_STATUS_PROCESS
	if err := windows.QueryServiceStatusEx(h, windows.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(&st)), uint32(unsafe.Sizeof(st)), &need); err == nil {
		si.State = stateName(st.CurrentState)
		si.Win32ExitCode = st.Win32ExitCode
		si.ServiceExitCode = st.ServiceSpecificExitCode
	}
	si.ExePath = exeFromCommandLine(si.BinaryPath)
	if si.ExePath != "" {
		if _, err := os.Stat(si.ExePath); err == nil {
			si.ExeExists = true
			si.ExeVersion, _ = winutil.FileVersion(si.ExePath)
		}
	}
	return si
}

func delayedAuto(h windows.Handle) bool {
	var info windows.SERVICE_DELAYED_AUTO_START_INFO
	var need uint32
	if windows.QueryServiceConfig2(h, windows.SERVICE_CONFIG_DELAYED_AUTO_START_INFO, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), &need) == nil {
		return info.IsDelayedAutoStartUp != 0
	}
	return false
}

func exeFromCommandLine(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if strings.HasPrefix(cmd, `"`) {
		if i := strings.Index(cmd[1:], `"`); i >= 0 {
			return cmd[1 : i+1]
		}
	}
	if i := strings.Index(strings.ToLower(cmd), ".exe"); i >= 0 {
		return cmd[:i+4]
	}
	return cmd
}

func startTypeName(t uint32) string {
	switch t {
	case windows.SERVICE_AUTO_START:
		return "Automático"
	case windows.SERVICE_DEMAND_START:
		return "Manual"
	case windows.SERVICE_DISABLED:
		return "Deshabilitado"
	case windows.SERVICE_BOOT_START, windows.SERVICE_SYSTEM_START:
		return "Sistema"
	}
	return fmt.Sprint(t)
}

func stateName(s uint32) string {
	switch s {
	case windows.SERVICE_STOPPED:
		return "Detenido"
	case windows.SERVICE_START_PENDING:
		return "Iniciando"
	case windows.SERVICE_STOP_PENDING:
		return "Deteniéndose"
	case windows.SERVICE_RUNNING:
		return "En ejecución"
	case windows.SERVICE_PAUSED:
		return "En pausa"
	}
	return fmt.Sprint(s)
}

// ServiceName devuelve el nombre del servicio de una instancia con nombre.
func ServiceName(instance string) string {
	if strings.EqualFold(instance, "MSSQLSERVER") {
		return "MSSQLSERVER"
	}
	return "MSSQL$" + instance
}

func collectSQL(ctx context.Context, r *Result) {
	q := &r.SQL
	q.Instance = r.Options.SQLInstance

	// Registro de la instancia (64 bits primero; SQL Express de 32 bits vive en WOW6432Node).
	for _, view := range []bool{true, false} {
		k, err := winutil.RegOpen(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Microsoft SQL Server\Instance Names\SQL`, view)
		if err != nil {
			continue
		}
		id := winutil.RegString(k, q.Instance)
		if q.InstanceID == "" {
			names, _ := k.ReadValueNames(0)
			for _, n := range names {
				if !strings.EqualFold(n, q.Instance) {
					q.OtherServices = append(q.OtherServices, n+" → "+winutil.RegString(k, n))
				}
			}
		}
		k.Close()
		if id == "" {
			continue
		}
		q.InstanceID, q.RegView = id, map[bool]string{true: "64", false: "32"}[view]
		base := `SOFTWARE\Microsoft\Microsoft SQL Server\` + id
		if k, err := winutil.RegOpen(registry.LOCAL_MACHINE, base+`\Setup`, view); err == nil {
			q.Version = winutil.RegString(k, "Version")
			q.Edition = winutil.RegString(k, "Edition")
			q.PatchLevel = winutil.RegString(k, "PatchLevel")
			q.DataRoot = winutil.RegString(k, "SQLDataRoot")
			k.Close()
		}
		if k, err := winutil.RegOpen(registry.LOCAL_MACHINE, base+`\MSSQLServer`, view); err == nil {
			q.DefaultData = winutil.RegString(k, "DefaultData")
			q.DefaultLog = winutil.RegString(k, "DefaultLog")
			q.BackupDir = winutil.RegString(k, "BackupDirectory")
			k.Close()
		}
		if k, err := winutil.RegOpen(registry.LOCAL_MACHINE, base+`\MSSQLServer\Parameters`, view); err == nil {
			names, _ := k.ReadValueNames(0)
			for _, n := range names {
				v := winutil.RegString(k, n)
				switch {
				case strings.HasPrefix(strings.ToLower(v), "-e"):
					q.ErrorLogPath = v[2:]
				case strings.HasPrefix(strings.ToLower(v), "-d"):
					q.MasterPath = v[2:]
				}
			}
			k.Close()
		}
		break
	}

	q.Service = QueryService(ServiceName(q.Instance))
	q.Agent = QueryService("SQLAgent$" + q.Instance)
	q.Browser = QueryService("SQLBrowser")

	svc := q.Service
	switch {
	case !svc.Found:
		r.add(SevProblem, "SQL Server", "No existe el servicio "+svc.Name,
			"El Administrador de servicios no lo encuentra. Instancias registradas: "+strings.Join(q.OtherServices, "; "),
			"Sin la instancia NATIONALSOFT, SoftRestaurant no puede conectarse. Consulte a soporte antes de reinstalar SQL.")
	case svc.State != "En ejecución":
		ev := fmt.Sprintf("Estado: %s. Inicio: %s. Último código de salida Win32: %d, del servicio: %d.", svc.State, svc.StartType, svc.Win32ExitCode, svc.ServiceExitCode)
		r.add(SevProblem, "SQL Server", "El servicio "+svc.Name+" no está en ejecución", ev, "En la pestaña Reparar puede iniciarlo (pide confirmación).")
	default:
		r.add(SevOK, "SQL Server", "El servicio "+svc.Name+" está en ejecución", "Inicio: "+svc.StartType+". Cuenta: "+svc.Account, "")
	}
	if svc.Found && svc.StartTypeRaw != windows.SERVICE_AUTO_START {
		r.add(SevWarn, "SQL Server", "El servicio SQL no arranca solo con Windows", "Tipo de inicio actual: "+svc.StartType,
			"Si se queda detenido tras reiniciar, SoftRestaurant no podrá conectarse. Puede cambiarse a Automático en Reparar (con confirmación).")
	}
	if svc.Found && svc.ExePath != "" && !svc.ExeExists {
		r.add(SevProblem, "SQL Server", "No existe el ejecutable del servicio SQL", svc.ExePath, "")
	}

	if svc.State != "En ejecución" || ctx.Err() != nil {
		q.ConnectErr = "No se intentó conectar: el servicio no está en ejecución."
		return
	}
	connectAndQuery(ctx, r)
}

// OpenDB abre una conexión con autenticación de Windows a la instancia local.
func OpenDB(instance string) (*sql.DB, error) {
	dsn := fmt.Sprintf(`server=localhost\%s;database=master;encrypt=disable;dial timeout=8;connection timeout=15;app name=ReparadorSR11-SoftGala`, instance)
	db, err := sql.Open("sqlserver", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func connectAndQuery(ctx context.Context, r *Result) {
	q := &r.SQL
	db, err := OpenDB(q.Instance)
	if err == nil {
		c, cancel := context.WithTimeout(ctx, 20*time.Second)
		err = db.PingContext(c)
		cancel()
	}
	if err != nil {
		q.ConnectErr = err.Error()
		r.add(SevWarn, "SQL Server", "No se pudo consultar SQL con el usuario actual de Windows",
			q.ConnectErr, "Es normal si este usuario no tiene inicio de sesión en SQL. Algunos datos (bases y respaldos) no se mostrarán.")
		if db != nil {
			db.Close()
		}
		return
	}
	defer db.Close()
	q.Connected = true
	c, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	db.QueryRowContext(c, `SELECT CAST(SERVERPROPERTY('ProductVersion') AS nvarchar(64)) + ' ' + CAST(SERVERPROPERTY('ProductLevel') AS nvarchar(64)) + ' ' + CAST(SERVERPROPERTY('Edition') AS nvarchar(128))`).Scan(&q.ServerVersion)
	db.QueryRowContext(c, `SELECT TOP 1 service_account FROM sys.dm_server_services WHERE servicename LIKE 'SQL Server (%'`).Scan(&q.ServiceAcctSQL)

	rows, err := db.QueryContext(c, `SELECT name, state_desc, recovery_model_desc, user_access_desc, is_read_only FROM sys.databases WHERE name LIKE @p1 ORDER BY name`, r.Options.DBPrefix+"%")
	r.checkErr("Consulta de bases de datos", err)
	if err == nil {
		for rows.Next() {
			var d DBInfo
			rows.Scan(&d.Name, &d.State, &d.Recovery, &d.UserAccess, &d.ReadOnly)
			q.Databases = append(q.Databases, d)
		}
		rows.Close()
	}
	for i := range q.Databases {
		rows, err := db.QueryContext(c, `SELECT type_desc, physical_name, state_desc FROM sys.master_files WHERE database_id = DB_ID(@p1)`, q.Databases[i].Name)
		if err != nil {
			continue
		}
		for rows.Next() {
			var f DBFile
			rows.Scan(&f.Type, &f.Path, &f.State)
			q.Databases[i].Files = append(q.Databases[i].Files, f)
		}
		rows.Close()
	}
	rows, err = db.QueryContext(c, `SELECT TOP 15 bs.database_name, bmf.physical_device_name, bs.type, bs.backup_finish_date, bs.is_copy_only, bs.has_backup_checksums
FROM msdb.dbo.backupset bs JOIN msdb.dbo.backupmediafamily bmf ON bs.media_set_id = bmf.media_set_id
WHERE bs.database_name LIKE @p1 ORDER BY bs.backup_finish_date DESC`, r.Options.DBPrefix+"%")
	r.checkErr("Consulta de historial de respaldos", err)
	if err == nil {
		for rows.Next() {
			var b BackupInfo
			rows.Scan(&b.DB, &b.Device, &b.Type, &b.Finished, &b.CopyOnly, &b.Checksum)
			if _, e := os.Stat(b.Device); e == nil {
				b.Exists = true
			}
			q.Backups = append(q.Backups, b)
		}
		rows.Close()
	}

	if len(q.Databases) == 0 {
		r.add(SevWarn, "SQL Server", "No se encontró una base cuyo nombre empiece con «"+r.Options.DBPrefix+"»",
			"Puede deberse a permisos del usuario actual en SQL.", "")
	}
	for _, d := range q.Databases {
		if d.State != "ONLINE" {
			r.add(SevProblem, "SQL Server", "La base "+d.Name+" no está en línea", "Estado: "+d.State,
				"No ejecute reparaciones de base de datos por su cuenta; esta herramienta nunca usa REPAIR_ALLOW_DATA_LOSS. Contacte a soporte.")
		} else {
			r.add(SevOK, "SQL Server", "La base "+d.Name+" está en línea", "Recuperación: "+d.Recovery+", acceso: "+d.UserAccess, "")
		}
	}
	recent := false
	for _, b := range q.Backups {
		if b.Exists && time.Since(b.Finished) < 7*24*time.Hour {
			recent = true
		}
	}
	if !recent {
		r.add(SevWarn, "Respaldo", "No hay un respaldo reciente (7 días) cuyo archivo exista en este equipo",
			fmt.Sprintf("Respaldos registrados en msdb: %d.", len(q.Backups)),
			"Antes de reparar SoftRestaurant, cree un respaldo verificado desde la pestaña Reparar.")
	}
}
