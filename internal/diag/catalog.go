package diag

import (
	"fmt"
	"strings"
)

// Redist describe una familia de redistribuibles que puede instalarse desde
// Microsoft cuando el análisis encuentra una DLL que corresponde al paquete.
type Redist struct {
	ID, Name, NameMatch, URLx86, URLx64 string
	InstallArgs, RepairArgs             string
	AutoInstall                         bool
}

// VCPage es la página oficial de Microsoft con los redistribuibles de Visual C++.
const VCPage = "https://learn.microsoft.com/cpp/windows/latest-supported-vc-redist"

var Redists = []Redist{
	{ID: "vc2010", Name: "Visual C++ 2010 SP1", NameMatch: "2010", URLx86: "https://download.microsoft.com/download/1/6/5/165255E7-1014-4D0A-A094-B6A40A7EBCE4/vcredist_x86.exe", URLx64: "https://download.microsoft.com/download/1/6/5/165255E7-1014-4D0A-A094-B6A40A7EBCE4/vcredist_x64.exe", InstallArgs: "/q /norestart", RepairArgs: "/q /norestart", AutoInstall: true},
	{ID: "vc2012", Name: "Visual C++ 2012 Update 4", NameMatch: "2012", URLx86: "https://download.microsoft.com/download/1/6/B/16B06F60-3B20-4FF2-B699-5E9B7962F9AE/VSU_4/vcredist_x86.exe", URLx64: "https://download.microsoft.com/download/1/6/B/16B06F60-3B20-4FF2-B699-5E9B7962F9AE/VSU_4/vcredist_x64.exe", InstallArgs: "/install /quiet /norestart", RepairArgs: "/repair /quiet /norestart", AutoInstall: true},
	{ID: "vc2013", Name: "Visual C++ 2013", NameMatch: "2013", URLx86: "https://download.microsoft.com/download/2/E/6/2E61CFA4-993B-4DD4-91DA-3737CD5CD6E3/vcredist_x86.exe", URLx64: "https://download.microsoft.com/download/2/E/6/2E61CFA4-993B-4DD4-91DA-3737CD5CD6E3/vcredist_x64.exe", InstallArgs: "/install /quiet /norestart", RepairArgs: "/repair /quiet /norestart", AutoInstall: true},
	{ID: "vc2015_2022", Name: "Visual C++ 2015–2022", NameMatch: "2015", URLx86: "https://aka.ms/vs/17/release/vc_redist.x86.exe", URLx64: "https://aka.ms/vs/17/release/vc_redist.x64.exe", InstallArgs: "/install /quiet /norestart", RepairArgs: "/repair /quiet /norestart", AutoInstall: true},
}

var watchedDLLs = []string{"msvcr100.dll", "msvcp100.dll", "mfc100.dll", "msvcr110.dll", "msvcp110.dll", "msvcr120.dll", "msvcp120.dll", "vcruntime140.dll", "msvcp140.dll"}

func dotNetName(release uint64) string {
	switch {
	case release >= 528040:
		return ".NET Framework 4.8 o posterior"
	case release >= 461808:
		return ".NET Framework 4.7.2"
	case release >= 461308:
		return ".NET Framework 4.7.1"
	case release >= 460798:
		return ".NET Framework 4.7"
	case release >= 394802:
		return ".NET Framework 4.6.2"
	case release >= 394254:
		return ".NET Framework 4.6.1"
	case release >= 393295:
		return ".NET Framework 4.6"
	case release > 0:
		return fmt.Sprintf(".NET Framework (Release %d)", release)
	default:
		return "No detectado"
	}
}

// ReleaseForSKU devuelve el mínimo que solicita el elemento supportedRuntime.
func ReleaseForSKU(s string) (uint64, string) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case strings.HasPrefix(s, "v4.8"):
		return 528040, "4.8"
	case strings.HasPrefix(s, "v4.7.2"):
		return 461808, "4.7.2"
	case strings.HasPrefix(s, "v4.7.1"):
		return 461308, "4.7.1"
	case strings.HasPrefix(s, "v4.7"):
		return 460798, "4.7"
	case strings.HasPrefix(s, "v4.6"):
		return 393295, "4.6"
	default:
		return 0, ""
	}
}

// RedistForDLL mapea solo bibliotecas conocidas; VC 7.1 (71) se excluye porque
// Microsoft no ofrece un redistribuible independiente verificable para ellas.
func RedistForDLL(dll string) *Redist {
	dll = strings.ToLower(dll)
	isRuntime := false
	for _, pre := range []string{"msvcr", "msvcp", "mfc", "vcruntime", "vcomp", "vcamp", "concrt"} {
		if strings.HasPrefix(dll, pre) {
			isRuntime = true
		}
	}
	if !isRuntime {
		return nil
	}
	for _, p := range Redists {
		for _, prefix := range map[string]string{"vc2010": "100", "vc2012": "110", "vc2013": "120", "vc2015_2022": "140"} {
			if p.ID == prefix && strings.Contains(dll, prefix) {
				q := p
				return &q
			}
		}
	}
	return nil
}

// CatalogVC contiene la información oficial de los redistribuibles de Visual C++
// verificables mediante firmas digitales de Microsoft.
type VCPackageInfo struct {
	ID          string   // Identificador interno (ej. "vc2010_x86")
	Name        string   // Nombre descriptivo para el usuario
	Arch        string   // "x86" o "x64"
	URL         string   // Enlace oficial de descarga directa de Microsoft (HTTPS)
	SilentArgs  []string // Parámetros para instalación desatendida y segura
	DLLs        []string // Nombres de DLL asociadas que provee este paquete
	RegistryKey string   // Clave en Uninstall o Installed para verificación
}

// KnownVCPackages lista los redistribuibles oficiales soportados por Microsoft.
// NOTA: Visual C++ 2003 (7.1, msvcr71.dll / mfc71.dll) no posee instalador redistribuible
// independiente oficial de Microsoft; debe proveerse dentro de la carpeta de la app o repararse con el instalador de SoftRestaurant.
var KnownVCPackages = []VCPackageInfo{
	{
		ID:          "vc2010_x86",
		Name:        "Microsoft Visual C++ 2010 SP1 Redistributable (x86)",
		Arch:        "x86",
		URL:         "https://download.microsoft.com/download/1/6/5/165255E7-1014-4D0A-A094-B6A40A7EBCE4/vcredist_x86.exe",
		SilentArgs:  []string{"/q", "/norestart"},
		DLLs:        []string{"msvcr100.dll", "msvcp100.dll", "mfc100.dll", "mfc100u.dll"},
		RegistryKey: `Microsoft Visual C++ 2010 x86 Redistributable`,
	},
	{
		ID:          "vc2010_x64",
		Name:        "Microsoft Visual C++ 2010 SP1 Redistributable (x64)",
		Arch:        "x64",
		URL:         "https://download.microsoft.com/download/1/6/5/165255E7-1014-4D0A-A094-B6A40A7EBCE4/vcredist_x64.exe",
		SilentArgs:  []string{"/q", "/norestart"},
		DLLs:        []string{"msvcr100.dll", "msvcp100.dll", "mfc100.dll", "mfc100u.dll"},
		RegistryKey: `Microsoft Visual C++ 2010 x64 Redistributable`,
	},
	{
		ID:          "vc2012_x86",
		Name:        "Microsoft Visual C++ 2012 Update 4 Redistributable (x86)",
		Arch:        "x86",
		URL:         "https://download.microsoft.com/download/1/6/B/16B06F60-3B20-4FF2-B699-5E9B7962F9AE/VSU_4/vcredist_x86.exe",
		SilentArgs:  []string{"/install", "/quiet", "/norestart"},
		DLLs:        []string{"msvcr110.dll", "msvcp110.dll", "vcamp110.dll", "vcomp110.dll"},
		RegistryKey: `Microsoft Visual C++ 2012 Redistributable (x86)`,
	},
	{
		ID:          "vc2012_x64",
		Name:        "Microsoft Visual C++ 2012 Update 4 Redistributable (x64)",
		Arch:        "x64",
		URL:         "https://download.microsoft.com/download/1/6/B/16B06F60-3B20-4FF2-B699-5E9B7962F9AE/VSU_4/vcredist_x64.exe",
		SilentArgs:  []string{"/install", "/quiet", "/norestart"},
		DLLs:        []string{"msvcr110.dll", "msvcp110.dll", "vcamp110.dll", "vcomp110.dll"},
		RegistryKey: `Microsoft Visual C++ 2012 Redistributable (x64)`,
	},
	{
		ID:          "vc2013_x86",
		Name:        "Microsoft Visual C++ 2013 Redistributable (x86)",
		Arch:        "x86",
		URL:         "https://download.microsoft.com/download/2/E/6/2E61CFA4-993B-4DD4-91DA-3737CD5CD6E3/vcredist_x86.exe",
		SilentArgs:  []string{"/install", "/quiet", "/norestart"},
		DLLs:        []string{"msvcr120.dll", "msvcp120.dll", "vcamp120.dll", "vcomp120.dll"},
		RegistryKey: `Microsoft Visual C++ 2013 Redistributable (x86)`,
	},
	{
		ID:          "vc2013_x64",
		Name:        "Microsoft Visual C++ 2013 Redistributable (x64)",
		Arch:        "x64",
		URL:         "https://download.microsoft.com/download/2/E/6/2E61CFA4-993B-4DD4-91DA-3737CD5CD6E3/vcredist_x64.exe",
		SilentArgs:  []string{"/install", "/quiet", "/norestart"},
		DLLs:        []string{"msvcr120.dll", "msvcp120.dll", "vcamp120.dll", "vcomp120.dll"},
		RegistryKey: `Microsoft Visual C++ 2013 Redistributable (x64)`,
	},
	{
		ID:          "vc2015_2022_x86",
		Name:        "Microsoft Visual C++ 2015-2022 Redistributable (x86)",
		Arch:        "x86",
		URL:         "https://aka.ms/vs/17/release/vc_redist.x86.exe",
		SilentArgs:  []string{"/install", "/quiet", "/norestart"},
		DLLs:        []string{"vcruntime140.dll", "msvcp140.dll", "vcruntime140_1.dll", "vcomp140.dll"},
		RegistryKey: `Microsoft Visual C++ 2015-2022 Redistributable (x86)`,
	},
	{
		ID:          "vc2015_2022_x64",
		Name:        "Microsoft Visual C++ 2015-2022 Redistributable (x64)",
		Arch:        "x64",
		URL:         "https://aka.ms/vs/17/release/vc_redist.x64.exe",
		SilentArgs:  []string{"/install", "/quiet", "/norestart"},
		DLLs:        []string{"vcruntime140.dll", "msvcp140.dll", "vcruntime140_1.dll", "vcomp140.dll"},
		RegistryKey: `Microsoft Visual C++ 2015-2022 Redistributable (x64)`,
	},
}

// FindVCPackageForDLL localiza el paquete oficial de Microsoft correspondiente a una biblioteca faltante.
func FindVCPackageForDLL(dllName string, arch string) *VCPackageInfo {
	d := normalizeDLL(dllName)
	for i := range KnownVCPackages {
		pkg := &KnownVCPackages[i]
		if arch != "" && pkg.Arch != arch {
			continue
		}
		for _, requiredDLL := range pkg.DLLs {
			if d == requiredDLL {
				return pkg
			}
		}
	}
	return nil
}

// IsLegacyVC71DLL indica si la DLL corresponde al entorno de tiempo de ejecución de Visual C++ .NET 2003.
func IsLegacyVC71DLL(dllName string) bool {
	d := normalizeDLL(dllName)
	return d == "msvcr71.dll" || d == "msvcp71.dll" || d == "mfc71.dll" || d == "mfc71u.dll"
}

func normalizeDLL(s string) string {
	res := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		res[i] = c
	}
	return string(res)
}
