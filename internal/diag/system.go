package diag

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"softgala/reparador-sr11/internal/winutil"
)

func collectSystem(r *Result) {
	s := &r.System
	v := windows.RtlGetVersion()
	s.Build = fmt.Sprintf("%d", v.BuildNumber)
	if k, err := winutil.RegOpen(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, true); err == nil {
		s.ProductName = winutil.RegString(k, "ProductName")
		s.EditionID = winutil.RegString(k, "EditionID")
		s.DisplayVer = winutil.RegString(k, "DisplayVersion")
		if s.DisplayVer == "" {
			s.DisplayVer = winutil.RegString(k, "ReleaseId")
		}
		if v.BuildNumber >= 22000 {
			s.ProductName = strings.Replace(s.ProductName, "Windows 10", "Windows 11", 1) // el registro sigue diciendo «Windows 10»
		}
		if ubr, ok := winutil.RegInt(k, "UBR"); ok {
			s.Build = fmt.Sprintf("%d.%d", v.BuildNumber, ubr)
		}
		k.Close()
	}
	s.Arch = winutil.NativeMachine()
	s.Is64 = winutil.Is64BitOS()
	s.ToolArch = runtime.GOARCH
	s.ComputerName, _ = os.Hostname()
	s.IsAdmin = winutil.IsAdmin()

	// Variables que alteran el CLR de .NET (perfiles, depuradores). Solo se leen.
	check := func(root registry.Key, path, where string) {
		k, err := winutil.RegOpen(root, path, true)
		if err != nil {
			return
		}
		defer k.Close()
		names, _ := k.ReadValueNames(0)
		for _, n := range names {
			u := strings.ToUpper(n)
			if strings.HasPrefix(u, "COR_") || strings.HasPrefix(u, "COMPLUS_") || strings.HasPrefix(u, "CORECLR_") || strings.HasPrefix(u, "DOTNET_") {
				s.ProfilerVars = append(s.ProfilerVars, fmt.Sprintf("%s (%s) = %s", n, where, winutil.RegString(k, n)))
			}
		}
	}
	check(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, "sistema")
	check(registry.CURRENT_USER, `Environment`, "usuario")

	if v.BuildNumber != 17763 {
		r.add(SevInfo, "Windows", fmt.Sprintf("Compilación %d (el caso reportado era 17763 / 1809)", v.BuildNumber),
			"Se diagnostica el equipo actual; los resultados aplican a esta compilación.", "")
	}
}
