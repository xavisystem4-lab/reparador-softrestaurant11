// Package theme define las paletas claro/oscuro de la herramienta (azul, blanco,
// negro y contornos naranjas) y utilidades nativas para aplicarlas en Windows 10 1809+.
// No usa .NET ni PowerShell: solo registro, dwmapi.dll y uxtheme.dll.
package theme

import (
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Mode es la preferencia guardada en config.json.
const (
	ModeSystem = ""       // seguir el tema de Windows
	ModeLight  = "claro"  // forzar modo claro
	ModeDark   = "oscuro" // forzar modo oscuro
)

// RGB en formato COLORREF de Windows (0x00BBGGRR), compatible con walk.Color.
type RGB uint32

func Hex(r, g, b byte) RGB { return RGB(uint32(r) | uint32(g)<<8 | uint32(b)<<16) }

// Palette contiene colores semánticos; la interfaz nunca usa colores sueltos.
type Palette struct {
	Dark bool

	Bg      RGB // fondo de la ventana
	Surface RGB // tarjetas, cuadros de texto y listas
	Text    RGB // texto principal
	Muted   RGB // texto secundario
	Border  RGB // bordes neutros de botones secundarios

	Primary     RGB // azul: botones principales y cabecera
	PrimaryDown RGB // azul al presionar
	OnPrimary   RGB // texto sobre azul
	Header      RGB // banda superior
	OnHeader    RGB // texto de la banda superior

	Accent RGB // naranja: contornos de tarjetas, foco y pestaña activa

	Selection   RGB // fila seleccionada de la lista
	OnSelection RGB

	DisabledBg   RGB
	DisabledText RGB
}

// Contraste comprobado (WCAG 2.1): texto ≥ 4,5:1 y contornos ≥ 3:1.
//
//	Claro:  #1A1A1A/#FFFFFF 17,4:1 · #FFFFFF/#0B4F8A 8,4:1 · naranja #E65100/#FFFFFF 3,8:1
//	Oscuro: #F5F5F5/#121212 17,4:1 · #FFFFFF/#1565C0 5,7:1 · naranja #FF7A00/#121212 7,2:1
//	        #000000/#1E88E5 (fila seleccionada) 5,7:1
var Light = Palette{
	Bg: Hex(0xFF, 0xFF, 0xFF), Surface: Hex(0xF4, 0xF6, 0xF9), Text: Hex(0x1A, 0x1A, 0x1A),
	Muted: Hex(0x4A, 0x55, 0x63), Border: Hex(0x8A, 0x94, 0xA3),
	Primary: Hex(0x0B, 0x4F, 0x8A), PrimaryDown: Hex(0x08, 0x3B, 0x68), OnPrimary: Hex(0xFF, 0xFF, 0xFF),
	Header: Hex(0x0B, 0x4F, 0x8A), OnHeader: Hex(0xFF, 0xFF, 0xFF),
	Accent:    Hex(0xE6, 0x51, 0x00),
	Selection: Hex(0x0B, 0x4F, 0x8A), OnSelection: Hex(0xFF, 0xFF, 0xFF),
	DisabledBg: Hex(0xE6, 0xE9, 0xEE), DisabledText: Hex(0x6B, 0x72, 0x80),
}

var Dark = Palette{
	Dark: true,
	Bg:   Hex(0x12, 0x12, 0x12), Surface: Hex(0x1E, 0x1E, 0x1E), Text: Hex(0xF5, 0xF5, 0xF5),
	Muted: Hex(0xB0, 0xB8, 0xC4), Border: Hex(0x5A, 0x63, 0x70),
	Primary: Hex(0x15, 0x65, 0xC0), PrimaryDown: Hex(0x0D, 0x47, 0xA1), OnPrimary: Hex(0xFF, 0xFF, 0xFF),
	Header: Hex(0x0A, 0x1F, 0x3A), OnHeader: Hex(0xFF, 0xFF, 0xFF),
	Accent:    Hex(0xFF, 0x7A, 0x00),
	Selection: Hex(0x1E, 0x88, 0xE5), OnSelection: Hex(0x00, 0x00, 0x00),
	DisabledBg: Hex(0x2A, 0x2A, 0x2A), DisabledText: Hex(0x8C, 0x8C, 0x8C),
}

// SystemPrefersDark lee AppsUseLightTheme (existe desde Windows 10 1607).
func SystemPrefersDark() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && v == 0
}

// For devuelve la paleta según la preferencia guardada.
func For(mode string) Palette {
	switch mode {
	case ModeDark:
		return Dark
	case ModeLight:
		return Light
	}
	if SystemPrefersDark() {
		return Dark
	}
	return Light
}

var (
	dwmapi                    = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")
	uxtheme                   = windows.NewLazySystemDLL("uxtheme.dll")
	procSetWindowTheme        = uxtheme.NewProc("SetWindowTheme")
	user32                    = windows.NewLazySystemDLL("user32.dll")
	procSetWindowPos          = user32.NewProc("SetWindowPos")
	procGetActiveWindow       = user32.NewProc("GetActiveWindow")
	procSendMessage           = user32.NewProc("SendMessageW")
	gdi32                     = windows.NewLazySystemDLL("gdi32.dll")
	procCreateSolidBrush      = gdi32.NewProc("CreateSolidBrush")
	brushes                   = map[RGB]uintptr{}
)

// SolidBrush devuelve un HBRUSH GDI (en caché, vive lo que dure el proceso).
func SolidBrush(c RGB) uintptr {
	if h, ok := brushes[c]; ok {
		return h
	}
	h, _, _ := procCreateSolidBrush.Call(uintptr(c))
	brushes[c] = h
	return h
}

// SetTitleBarDark pide a Windows la barra de título oscura. Atributo 20 en
// Windows 10 20H1+ y 19 en 1809–1909. Si ninguno funciona, la barra queda
// clara y la herramienta sigue funcionando.
func SetTitleBarDark(hwnd uintptr, dark bool) (hr uintptr) {
	if procDwmSetWindowAttribute.Find() != nil {
		return 1
	}
	var v int32
	if dark {
		v = 1
	}
	for _, attr := range []uintptr{20, 19} {
		hr, _, _ = procDwmSetWindowAttribute.Call(hwnd, attr, uintptr(unsafe.Pointer(&v)), 4)
		if hr == 0 {
			break
		}
	}
	// Forzar el repintado del marco (SWP_NOMOVE|NOSIZE|NOZORDER|NOACTIVATE|FRAMECHANGED).
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, 0x0002|0x0001|0x0004|0x0010|0x0020)
	// Si la ventana ya está visible, Windows solo redibuja la barra al cambiar la
	// activación: se simula (WM_NCACTIVATE) sin mover el foco.
	if a, _, _ := procGetActiveWindow.Call(); a == hwnd {
		procSendMessage.Call(hwnd, 0x0086, 0, 0)
		procSendMessage.Call(hwnd, 0x0086, 1, 0)
	}
	return hr
}

// SetControlTheme aplica un tema visual de uxtheme a un control (por ejemplo
// "DarkMode_Explorer" para barras de desplazamiento oscuras). sub="" y app=""
// con classic=true desactiva el estilo visual para poder colorear el control.
func SetControlTheme(hwnd uintptr, app string, classic bool) {
	if procSetWindowTheme.Find() != nil {
		return
	}
	if classic {
		empty, _ := windows.UTF16PtrFromString("")
		procSetWindowTheme.Call(hwnd, uintptr(unsafe.Pointer(empty)), uintptr(unsafe.Pointer(empty)))
		return
	}
	p, _ := windows.UTF16PtrFromString(app)
	procSetWindowTheme.Call(hwnd, uintptr(unsafe.Pointer(p)), 0)
}
