// Package diag contiene el diagnóstico de SOLO LECTURA. Nada en este paquete
// modifica Windows, el registro, servicios, archivos ni bases de datos.
package diag

import "time"

// Severity clasifica un hallazgo.
type Severity int

const (
	SevInfo Severity = iota
	SevOK
	SevWarn
	SevProblem
)

func (s Severity) String() string {
	switch s {
	case SevOK:
		return "OK"
	case SevWarn:
		return "AVISO"
	case SevProblem:
		return "PROBLEMA"
	}
	return "INFO"
}

// Finding es un hallazgo con su evidencia. Nunca se presenta como causa confirmada.
type Finding struct {
	Sev      Severity
	Area     string
	Title    string
	Evidence string
	Advice   string
}

// Options parametriza el diagnóstico.
type Options struct {
	SQLInstance   string // por defecto NATIONALSOFT
	DBPrefix      string // por defecto softrestaurant
	SRExeOverride string
	BackupFolder  string // carpeta de respaldo configurada en la herramienta
	EventDays     int    // días hacia atrás para eventos
}

func (o *Options) defaults() {
	if o.SQLInstance == "" {
		o.SQLInstance = "NATIONALSOFT"
	}
	if o.DBPrefix == "" {
		o.DBPrefix = "softrestaurant"
	}
	if o.EventDays <= 0 {
		o.EventDays = 30
	}
}

type SystemInfo struct {
	ProductName  string
	DisplayVer   string // p. ej. 1809
	EditionID    string // p. ej. Professional
	Build        string // p. ej. 17763.xxxx
	Arch         string
	ToolArch     string
	Is64         bool
	ComputerName string
	IsAdmin      bool
	ProfilerVars []string // COR_ENABLE_PROFILING, COMPlus_* etc.
}

type InstalledProduct struct {
	Name, Version, Publisher, InstallLocation, InstallSource, InstallDate string
	UninstallString                                                       string
	ProductCode                                                           string // GUID si es MSI
	IsMSI                                                                 bool
	View                                                                  string // "64" o "32"
}

type PEInfo struct {
	Path       string
	Machine    string // x86 / x64
	Is32       bool
	Managed    bool
	CLRVersion string // versión de metadatos (v2.0.50727 / v4.0.30319)
	Requires32 bool
	Imports    []string
	Missing    []string // DLL importadas que no se encontraron
	Err        string
}

type SoftRestaurantInfo struct {
	Products      []InstalledProduct
	ExeCandidates []string
	ExePath       string
	ExeVersion    string
	ExeSignature  string
	Main          *PEInfo
	ConfigRuntime string // supportedRuntime del .config (sin secretos)
	ConfigSKU     string
	FolderDLLs    int
	FolderMissing map[string][]string // DLL faltante -> archivos que la importan

	// Uso de .NET: el ejecutable puede ser un lanzador nativo que carga .NET.
	UsesDotNet     bool
	DotNetEvidence string
	CLRVersion     string // versión de CLR más común entre los ensamblados .NET
	ManagedFiles   int
}

type ServiceInfo struct {
	Name, DisplayName string
	Found             bool
	State             string
	StartType         string
	StartTypeRaw      uint32
	BinaryPath        string
	ExePath           string
	ExeExists         bool
	ExeVersion        string
	Account           string
	Win32ExitCode     uint32
	ServiceExitCode   uint32
	Err               string
}

type DBInfo struct {
	Name, State, Recovery, UserAccess string
	ReadOnly                          bool
	Files                             []DBFile
}

type DBFile struct{ Type, Path, State string }

type BackupInfo struct {
	DB, Device, Type string
	Finished         time.Time
	CopyOnly         bool
	Checksum         bool
	Exists           bool
}

type SQLInfo struct {
	Instance       string
	InstanceID     string // MSSQL12.NATIONALSOFT
	RegView        string
	Version        string
	Edition        string
	PatchLevel     string
	DataRoot       string
	DefaultData    string
	DefaultLog     string
	BackupDir      string
	ErrorLogPath   string
	MasterPath     string
	Service        ServiceInfo
	Agent          ServiceInfo
	Browser        ServiceInfo
	OtherServices  []string
	Connected      bool
	ConnectErr     string
	ServerVersion  string
	Databases      []DBInfo
	Backups        []BackupInfo
	ServiceAcctSQL string
}

type DepItem struct {
	Name, Version, Arch, Source string
}

type DLLCheck struct {
	DLL, Dir, Version string
	Present           bool
}

type DotNetInfo struct {
	V4Release   uint64
	V4Version   string
	V4Name      string
	V35         bool
	V35SP       string
	V2          bool
	CLR32       string // versión de clr.dll 32 bits
	CLR64       string
	CLR32Exists bool
	CLR64Exists bool
}

type DepsInfo struct {
	VCRedist []DepItem
	DLLs     []DLLCheck
	DotNet   DotNetInfo
}

type EventRecord struct {
	Time     time.Time
	Channel  string
	Provider string
	ID       uint32
	Level    string
	Message  string
	Relevant bool
}

type SQLLogInfo struct {
	Files        []string
	Lines        []string // líneas relevantes (ya filtradas)
	BackupPaths  []string // rutas de respaldo que fallaron
	AccessDenied bool
	Err          string
}

type ACE struct {
	Principal string
	SID       string
	Allow     bool
	Rights    string
	Inherited bool
	Write     bool
}

type PathPermission struct {
	Purpose     string
	Path        string
	Exists      bool
	Owner       string
	ACEs        []ACE
	SQLCanWrite string // Sí / No / Indeterminado (estimado por ACL)
	Err         string
}

// LaunchTest es el resultado de "Probar apertura" (evidencia observable).
type LaunchTest struct {
	Exe      string
	Started  time.Time
	Running  bool // seguía abierto al terminar la espera
	ExitCode uint32
	Err      string
	Events   []EventRecord
}

// Result es el diagnóstico completo.
type Result struct {
	Started, Finished time.Time
	Options           Options
	System            SystemInfo
	SR                SoftRestaurantInfo
	SQL               SQLInfo
	Deps              DepsInfo
	Events            []EventRecord
	SQLLog            SQLLogInfo
	Perms             []PathPermission
	Findings          []Finding
	CheckErrors       []string
	Cancelled         bool
	Launch            *LaunchTest
	MSI               MSIInfo
}

func (r *Result) add(sev Severity, area, title, evidence, advice string) {
	r.Findings = append(r.Findings, Finding{sev, area, title, evidence, advice})
}

func (r *Result) checkErr(format string, err error) {
	if err != nil {
		r.CheckErrors = append(r.CheckErrors, format+": "+err.Error())
	}
}
