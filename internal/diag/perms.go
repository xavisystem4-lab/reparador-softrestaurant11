package diag

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fileWriteData  = 0x2
	fileAppendData = 0x4
	genericWrite   = 0x40000000
	genericAll     = 0x10000000
	fullControl    = 0x1F01FF
	modifyRights   = 0x1301BF
)

// ServiceSIDs devuelve los SID con los que corre el servicio SQL
// (SID de servicio + cuenta configurada + grupos que todo servicio recibe).
func ServiceSIDs(serviceName, account string) map[string]string {
	out := map[string]string{
		"S-1-1-0":      "Todos",
		"S-1-5-11":     "Usuarios autenticados",
		"S-1-5-32-545": "Usuarios",
		"S-1-5-6":      "SERVICIO",
	}
	if sid, _, _, err := windows.LookupSID("", `NT SERVICE\`+serviceName); err == nil {
		out[sid.String()] = `NT SERVICE\` + serviceName
	}
	acct := strings.TrimPrefix(account, `.\`)
	switch strings.ToLower(acct) {
	case "localsystem", "", `nt authority\system`:
		out["S-1-5-18"] = "SYSTEM"
	default:
		if sid, _, _, err := windows.LookupSID("", acct); err == nil {
			out[sid.String()] = account
		}
	}
	return out
}

// CheckPath lee el propietario y la DACL de una ruta y estima si el servicio SQL puede escribir.
func CheckPath(purpose, path string, sqlSIDs map[string]string) PathPermission {
	pp := PathPermission{Purpose: purpose, Path: path}
	st, err := os.Stat(path)
	if err != nil {
		pp.Err = err.Error()
		pp.SQLCanWrite = "Indeterminado"
		return pp
	}
	pp.Exists = true
	_ = st
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		pp.Err = "No se pudieron leer los permisos: " + err.Error()
		pp.SQLCanWrite = "Indeterminado"
		return pp
	}
	if o, _, err := sd.Owner(); err == nil && o != nil {
		pp.Owner = sidName(o)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		pp.SQLCanWrite = "Sí (sin lista de permisos: acceso total)"
		return pp
	}
	allow, deny := false, false
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil {
			continue
		}
		typ := ace.Header.AceType
		if typ != windows.ACCESS_ALLOWED_ACE_TYPE && typ != windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		a := ACE{
			SID:       sid.String(),
			Principal: sidName(sid),
			Allow:     typ == windows.ACCESS_ALLOWED_ACE_TYPE,
			Rights:    rightsName(uint32(ace.Mask)),
			Inherited: ace.Header.AceFlags&windows.INHERITED_ACE != 0,
			Write:     uint32(ace.Mask)&(fileWriteData|fileAppendData|genericWrite|genericAll) != 0,
		}
		pp.ACEs = append(pp.ACEs, a)
		if _, applies := sqlSIDs[a.SID]; applies && a.Write && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 {
			if a.Allow {
				allow = true
			} else {
				deny = true
			}
		}
	}
	switch {
	case deny:
		pp.SQLCanWrite = "No (hay una denegación)"
	case allow:
		pp.SQLCanWrite = "Sí"
	default:
		pp.SQLCanWrite = "No"
	}
	return pp
}

func sidName(s *windows.SID) string {
	acct, dom, _, err := s.LookupAccount("")
	if err != nil {
		return s.String()
	}
	if dom != "" {
		return dom + `\` + acct
	}
	return acct
}

func rightsName(m uint32) string {
	switch {
	case m&genericAll != 0 || m&fullControl == fullControl:
		return "Control total"
	case m&modifyRights == modifyRights:
		return "Modificar"
	case m&(fileWriteData|genericWrite) != 0:
		return "Escritura"
	case m&0x1200A9 == 0x1200A9:
		return "Lectura y ejecución"
	case m&0x1 != 0 || m&0x80000000 != 0:
		return "Lectura"
	}
	return fmt.Sprintf("0x%X", m)
}

func collectPerms(r *Result) {
	sids := ServiceSIDs(r.SQL.Service.Name, r.SQL.Service.Account)
	seen := map[string]bool{}
	add := func(purpose, p string) {
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		if seen[strings.ToLower(p)] {
			return
		}
		seen[strings.ToLower(p)] = true
		r.Perms = append(r.Perms, CheckPath(purpose, p, sids))
	}
	if r.SQL.DataRoot != "" {
		add("Datos de SQL (raíz)", filepath.Join(r.SQL.DataRoot, "DATA"))
	}
	add("Datos de SQL (predeterminada)", r.SQL.DefaultData)
	add("Registro de transacciones (predeterminada)", r.SQL.DefaultLog)
	add("Respaldo predeterminado de SQL", r.SQL.BackupDir)
	for _, d := range r.SQL.Databases {
		for _, f := range d.Files {
			add("Archivos de la base "+d.Name, filepath.Dir(f.Path))
		}
	}
	for _, b := range r.SQLLog.BackupPaths {
		p := b
		if ext := strings.ToLower(filepath.Ext(b)); ext == ".bak" || ext == ".trn" || ext == ".zip" {
			p = filepath.Dir(b)
		}
		add("Ruta de respaldo que falló", p)
	}
	add("Carpeta de respaldo configurada", r.Options.BackupFolder)
	if r.SR.ExePath != "" {
		add("Carpeta de SoftRestaurant", filepath.Dir(r.SR.ExePath))
	}
	for _, p := range r.Perms {
		if strings.HasPrefix(p.Purpose, "Ruta de respaldo que falló") && p.Exists && !strings.HasPrefix(p.SQLCanWrite, "Sí") {
			r.add(SevWarn, "Permisos", "El servicio SQL no tiene permiso de escritura en "+p.Path,
				"Estimado a partir de la lista de permisos (ACL).", "Use una carpeta de respaldo dedicada (Reparar → Configurar carpeta de respaldo).")
		}
	}
}
