// Package winutil agrupa llamadas nativas de Windows (sin PowerShell, sin WMI,
// sin .NET) que usa el resto de la herramienta.
package winutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// IsAdmin indica si el proceso actual corre elevado (token de administrador).
func IsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// RelaunchAsAdmin vuelve a abrir este mismo ejecutable con "runas" (UAC).
func RelaunchAsAdmin(args string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	cwd, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	var a *uint16
	if args != "" {
		a, _ = windows.UTF16PtrFromString(args)
	}
	return windows.ShellExecute(0, verb, file, a, cwd, windows.SW_SHOWNORMAL)
}

// OpenURL abre una URL o carpeta con el programa predeterminado.
func OpenURL(target string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	t, _ := windows.UTF16PtrFromString(target)
	return windows.ShellExecute(0, verb, t, nil, nil, windows.SW_SHOWNORMAL)
}

// Is64BitOS informa si Windows es de 64 bits aunque este proceso sea de 32.
func Is64BitOS() bool {
	var pm, nm uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &pm, &nm); err == nil {
		return nm == 0x8664 || nm == 0xAA64
	}
	return strings.Contains(strings.ToLower(os.Getenv("PROCESSOR_ARCHITEW6432")+os.Getenv("PROCESSOR_ARCHITECTURE")), "64")
}

// NativeMachine devuelve la arquitectura nativa del equipo en texto.
func NativeMachine() string {
	var pm, nm uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &pm, &nm); err != nil {
		return os.Getenv("PROCESSOR_ARCHITECTURE")
	}
	switch nm {
	case 0x8664:
		return "x64 (AMD64)"
	case 0x14c:
		return "x86 (32 bits)"
	case 0xAA64:
		return "ARM64"
	}
	return fmt.Sprintf("desconocida (0x%x)", nm)
}

// IsWow64 indica si este proceso es de 32 bits en un Windows de 64 bits.
func IsWow64() bool {
	var pm, nm uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &pm, &nm); err != nil {
		return false
	}
	return pm != 0 // IMAGE_FILE_MACHINE_UNKNOWN => no es WOW64
}

// SystemDir devuelve la carpeta de sistema nativa (System32 real) incluso desde
// un proceso de 32 bits, usando Sysnative para saltar la redirección.
func SystemDir() string {
	win := os.Getenv("SystemRoot")
	if win == "" {
		win = `C:\Windows`
	}
	if IsWow64() {
		return filepath.Join(win, "Sysnative")
	}
	return filepath.Join(win, "System32")
}

// System32Dir y SysWOW64Dir para resolver DLL de 64 y 32 bits.
func System32Dir() string { return SystemDir() }
func SysWOW64Dir() string {
	win := os.Getenv("SystemRoot")
	if win == "" {
		win = `C:\Windows`
	}
	return filepath.Join(win, "SysWOW64")
}

// RegView abre una clave en la vista de registro indicada (64 o 32 bits).
func RegOpen(root registry.Key, path string, view64 bool) (registry.Key, error) {
	access := uint32(registry.QUERY_VALUE | registry.ENUMERATE_SUB_KEYS)
	if view64 {
		access |= registry.WOW64_64KEY
	} else {
		access |= registry.WOW64_32KEY
	}
	return registry.OpenKey(root, path, access)
}

// RegString lee un valor de texto; devuelve "" si no existe.
func RegString(k registry.Key, name string) string {
	s, _, err := k.GetStringValue(name)
	if err != nil {
		if errors.Is(err, registry.ErrUnexpectedType) {
			if n, _, err2 := k.GetIntegerValue(name); err2 == nil {
				return fmt.Sprint(n)
			}
		}
		return ""
	}
	return s
}

// RegInt lee un DWORD/QWORD; ok=false si no existe.
func RegInt(k registry.Key, name string) (uint64, bool) {
	n, _, err := k.GetIntegerValue(name)
	return n, err == nil
}

// FileVersion obtiene la versión de archivo (FileVersion fija) de un ejecutable o DLL.
func FileVersion(path string) (string, error) {
	var zero windows.Handle
	size, err := windows.GetFileVersionInfoSize(path, &zero)
	if err != nil || size == 0 {
		return "", fmt.Errorf("sin información de versión: %v", err)
	}
	buf := make([]byte, size)
	if err := windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&buf[0])); err != nil {
		return "", err
	}
	var fixed *windows.VS_FIXEDFILEINFO
	var l uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\`, unsafe.Pointer(&fixed), &l); err != nil || fixed == nil {
		return "", fmt.Errorf("sin bloque de versión: %v", err)
	}
	return fmt.Sprintf("%d.%d.%d.%d",
		fixed.FileVersionMS>>16, fixed.FileVersionMS&0xffff,
		fixed.FileVersionLS>>16, fixed.FileVersionLS&0xffff), nil
}

// SignatureInfo es el resultado de verificar la firma Authenticode de un archivo.
type SignatureInfo struct {
	Valid   bool
	Subject string // firmante (CN) si se pudo leer
	Err     string
}

var (
	modWintrust = windows.NewLazySystemDLL("wintrust.dll")
	modCrypt32  = windows.NewLazySystemDLL("crypt32.dll")

	procCryptQueryObject           = modCrypt32.NewProc("CryptQueryObject")
	procCryptMsgGetParam           = modCrypt32.NewProc("CryptMsgGetParam")
	procCertFindCertificateInStore = modCrypt32.NewProc("CertFindCertificateInStore")
	procCertGetNameStringW         = modCrypt32.NewProc("CertGetNameStringW")
	procCertFreeCertificateContext = modCrypt32.NewProc("CertFreeCertificateContext")
	procCertCloseStore             = modCrypt32.NewProc("CertCloseStore")
	procCryptMsgClose              = modCrypt32.NewProc("CryptMsgClose")
	_                              = modWintrust
)

// VerifySignature comprueba con WinVerifyTrust que el archivo tenga una firma
// Authenticode válida y devuelve el nombre del firmante.
func VerifySignature(path string) SignatureInfo {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return SignatureInfo{Err: err.Error()}
	}
	fileInfo := windows.WinTrustFileInfo{
		Size:     uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})),
		FilePath: p,
	}
	data := windows.WinTrustData{
		Size:                            uint32(unsafe.Sizeof(windows.WinTrustData{})),
		UIChoice:                        windows.WTD_UI_NONE,
		RevocationChecks:                windows.WTD_REVOKE_NONE,
		UnionChoice:                     windows.WTD_CHOICE_FILE,
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&fileInfo),
	}
	verr := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	info := SignatureInfo{Valid: verr == nil, Subject: signerName(path)}
	if verr != nil {
		info.Err = verr.Error()
	}
	return info
}

func signerName(path string) string {
	const (
		CERT_QUERY_OBJECT_FILE                     = 1
		CERT_QUERY_CONTENT_FLAG_PKCS7_SIGNED_EMBED = 1 << 10
		CERT_QUERY_FORMAT_FLAG_BINARY              = 1 << 1
		CMSG_SIGNER_INFO_PARAM                     = 6
		X509_ASN_ENCODING                          = 1
		PKCS_7_ASN_ENCODING                        = 0x10000
		CERT_FIND_SUBJECT_CERT                     = 11 << 16
		CERT_NAME_SIMPLE_DISPLAY_TYPE              = 4
	)
	p, _ := windows.UTF16PtrFromString(path)
	var encoding, contentType, formatType uint32
	var store, msg uintptr
	r, _, _ := procCryptQueryObject.Call(CERT_QUERY_OBJECT_FILE, uintptr(unsafe.Pointer(p)),
		CERT_QUERY_CONTENT_FLAG_PKCS7_SIGNED_EMBED, CERT_QUERY_FORMAT_FLAG_BINARY, 0,
		uintptr(unsafe.Pointer(&encoding)), uintptr(unsafe.Pointer(&contentType)), uintptr(unsafe.Pointer(&formatType)),
		uintptr(unsafe.Pointer(&store)), uintptr(unsafe.Pointer(&msg)), 0)
	if r == 0 {
		return ""
	}
	defer procCertCloseStore.Call(store, 0)
	defer procCryptMsgClose.Call(msg)
	var size uint32
	procCryptMsgGetParam.Call(msg, CMSG_SIGNER_INFO_PARAM, 0, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 {
		return ""
	}
	buf := make([]byte, size)
	if r, _, _ := procCryptMsgGetParam.Call(msg, CMSG_SIGNER_INFO_PARAM, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); r == 0 {
		return ""
	}
	// CMSG_SIGNER_INFO: DWORD dwVersion; CRYPT_INTEGER_BLOB Issuer; CRYPT_INTEGER_BLOB SerialNumber; ...
	type blob struct {
		Size uint32
		Data uintptr
	}
	type signerInfo struct {
		Version uint32
		Issuer  blob
		Serial  blob
	}
	si := (*signerInfo)(unsafe.Pointer(&buf[0]))
	type certInfoLookup struct {
		Version uint32
		Serial  blob
		SigAlgo [3]uintptr
		Issuer  blob
	}
	// CERT_INFO es grande; reservamos memoria suficiente y llenamos Issuer y SerialNumber.
	ci := make([]byte, 512)
	ciHdr := (*certInfoLookup)(unsafe.Pointer(&ci[0]))
	ciHdr.Serial = si.Serial
	ciHdr.Issuer = si.Issuer
	cert, _, _ := procCertFindCertificateInStore.Call(store, X509_ASN_ENCODING|PKCS_7_ASN_ENCODING, 0,
		CERT_FIND_SUBJECT_CERT, uintptr(unsafe.Pointer(&ci[0])), 0)
	if cert == 0 {
		return ""
	}
	defer procCertFreeCertificateContext.Call(cert)
	name := make([]uint16, 256)
	n, _, _ := procCertGetNameStringW.Call(cert, CERT_NAME_SIMPLE_DISPLAY_TYPE, 0, 0, uintptr(unsafe.Pointer(&name[0])), 256)
	if n <= 1 {
		return ""
	}
	return syscall.UTF16ToString(name[:n])
}

// LocalAppDataDir devuelve la carpeta de datos de la herramienta (siempre escribible por el usuario).
func LocalAppDataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	d := filepath.Join(base, "SoftGala", "ReparadorSR11")
	os.MkdirAll(d, 0o755)
	return d
}
