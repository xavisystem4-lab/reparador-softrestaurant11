package repair

import (
	"strings"
	"testing"
)

func TestDismCodeText(t *testing.T) {
	s := dismCodeText(2148468767) // código real de la captura del cliente
	if !strings.Contains(s, "0x800F081F") || !strings.Contains(s, "medio de instalación") {
		t.Fatalf("texto inesperado: %s", s)
	}
	if !strings.Contains(dismCodeText(5), "0x00000005") {
		t.Fatal("código genérico sin hexadecimal")
	}
}

func TestParseWim(t *testing.T) {
	list := "Details for image : E:\\sources\\install.wim\r\n\r\nIndex : 1\r\nName : Windows 10 Home\r\nDescription : x\r\n\r\nIndex : 6\r\nName : Windows 10 Pro\r\n"
	l := parseWimList(list)
	if len(l) != 2 || l[1].Index != 6 || l[1].Name != "Windows 10 Pro" {
		t.Fatalf("lista: %+v", l)
	}
	det := "Index : 6\r\nName : Windows 10 Pro\r\nArchitecture : x64\r\nVersion : 10.0.17763\r\nEdition : Professional\r\n"
	d := parseWimDetail(det)
	if d.Edition != "Professional" || d.Arch != "x64" || d.Version != "10.0.17763" {
		t.Fatalf("detalle: %+v", d)
	}
}
