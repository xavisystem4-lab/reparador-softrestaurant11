package diag

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"softgala/reparador-sr11/internal/winutil"
)

// AnalyzePE lee la cabecera PE de un ejecutable o DLL: arquitectura, si es .NET
// (y qué CLR pide) y qué DLL importa. Solo lectura.
func AnalyzePE(path string) *PEInfo {
	info := &PEInfo{Path: path}
	f, err := pe.Open(path)
	if err != nil {
		info.Err = err.Error()
		return info
	}
	defer f.Close()
	var clrDir pe.DataDirectory
	switch oh := f.OptionalHeader.(type) {
	case *pe.OptionalHeader32:
		info.Machine, info.Is32 = "x86 (32 bits)", true
		if len(oh.DataDirectory) > 14 {
			clrDir = oh.DataDirectory[14]
		}
	case *pe.OptionalHeader64:
		info.Machine = "x64 (64 bits)"
		if len(oh.DataDirectory) > 14 {
			clrDir = oh.DataDirectory[14]
		}
	}
	if clrDir.VirtualAddress != 0 && clrDir.Size >= 16 {
		info.Managed = true
		if hdr := readRVA(f, clrDir.VirtualAddress, 72); len(hdr) >= 20 {
			mdRVA := binary.LittleEndian.Uint32(hdr[8:])
			flags := binary.LittleEndian.Uint32(hdr[16:])
			info.Requires32 = flags&0x2 != 0
			if md := readRVA(f, mdRVA, 64); len(md) >= 16 && binary.LittleEndian.Uint32(md) == 0x424A5342 {
				l := binary.LittleEndian.Uint32(md[12:])
				if l > 0 && int(16+l) <= len(md) {
					info.CLRVersion = string(bytes.TrimRight(md[16:16+l], "\x00"))
				}
			}
		}
	}
	libs, _ := f.ImportedLibraries()
	if len(libs) == 0 {
		// Ejecutables empaquetados/protegidos: debug/pe no siempre encuentra la tabla,
		// así que se lee directamente el directorio de importaciones (índice 1).
		libs = rawImports(f)
	}
	seen := map[string]bool{}
	for _, l := range libs {
		l = strings.ToLower(l)
		if !seen[l] {
			seen[l] = true
			info.Imports = append(info.Imports, l)
		}
	}
	sort.Strings(info.Imports)
	dir := filepath.Dir(path)
	for _, l := range info.Imports {
		if !dllResolvable(l, dir, info.Is32) {
			info.Missing = append(info.Missing, l)
		}
	}
	return info
}

func rawImports(f *pe.File) []string {
	var dir pe.DataDirectory
	switch oh := f.OptionalHeader.(type) {
	case *pe.OptionalHeader32:
		if len(oh.DataDirectory) > 1 {
			dir = oh.DataDirectory[1]
		}
	case *pe.OptionalHeader64:
		if len(oh.DataDirectory) > 1 {
			dir = oh.DataDirectory[1]
		}
	}
	if dir.VirtualAddress == 0 {
		return nil
	}
	var out []string
	for i := uint32(0); i < 512; i++ {
		d := readRVA(f, dir.VirtualAddress+i*20, 20)
		if len(d) < 20 {
			break
		}
		nameRVA := binary.LittleEndian.Uint32(d[12:])
		if nameRVA == 0 {
			break
		}
		n := readRVA(f, nameRVA, 260)
		if j := bytes.IndexByte(n, 0); j > 0 {
			out = append(out, string(n[:j]))
		}
	}
	return out
}

func readRVA(f *pe.File, rva uint32, n int) []byte {
	for _, s := range f.Sections {
		size := s.VirtualSize
		if size == 0 {
			size = s.Size
		}
		if rva >= s.VirtualAddress && rva < s.VirtualAddress+size {
			data, err := s.Data()
			if err != nil {
				return nil
			}
			off := int(rva - s.VirtualAddress)
			if off >= len(data) {
				return nil
			}
			end := off + n
			if end > len(data) {
				end = len(data)
			}
			return data[off:end]
		}
	}
	return nil
}

// dllResolvable busca la DLL como lo haría el cargador de Windows (simplificado):
// carpeta de la aplicación, carpeta de sistema de la arquitectura correcta,
// carpeta de Windows y PATH. Las API sets (api-ms-*, ext-ms-*) las resuelve el sistema.
func dllResolvable(dll, appDir string, image32 bool) bool {
	if strings.HasPrefix(dll, "api-ms-") || strings.HasPrefix(dll, "ext-ms-") {
		return true
	}
	sysDir := winutil.System32Dir()
	if image32 && winutil.Is64BitOS() {
		sysDir = winutil.SysWOW64Dir()
	}
	dirs := []string{appDir, sysDir, os.Getenv("SystemRoot")}
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		if p != "" {
			dirs = append(dirs, p)
		}
	}
	for _, d := range dirs {
		if st, err := os.Stat(filepath.Join(d, dll)); err == nil && !st.IsDir() {
			return true
		}
	}
	// Bibliotecas de Visual C++ 2005/2008 viven en WinSxS (side-by-side).
	if strings.HasPrefix(dll, "msvcr80") || strings.HasPrefix(dll, "msvcp80") ||
		strings.HasPrefix(dll, "msvcr90") || strings.HasPrefix(dll, "msvcp90") ||
		strings.HasPrefix(dll, "mfc80") || strings.HasPrefix(dll, "mfc90") || strings.HasPrefix(dll, "atl90") || strings.HasPrefix(dll, "atl80") {
		return sxsHas(dll, image32)
	}
	return false
}

func sxsHas(dll string, image32 bool) bool {
	arch := "amd64_"
	if image32 {
		arch = "x86_"
	}
	pattern := filepath.Join(os.Getenv("SystemRoot"), "WinSxS", arch+"microsoft.vc*", dll)
	m, _ := filepath.Glob(pattern)
	return len(m) > 0
}
