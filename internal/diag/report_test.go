package diag

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRedact(t *testing.T) {
	cases := []string{
		`Server=.\NATIONALSOFT;User Id=sa;Password=Secreto123;`,
		`<add key="pwd" value="x" /> pwd=abc`,
		`contraseña: miClave`,
		`Authorization: Bearer abc.def-123`,
		`token=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abc`,
		`sqlcmd -S . -U sa -P Secreto123`,
	}
	for _, c := range cases {
		out := Redact(c)
		for _, secret := range []string{"Secreto123", "miClave", "abc.def-123", "eyJhbGciOiJIUzI1NiJ9"} {
			if strings.Contains(out, secret) {
				t.Errorf("no se ocultó %q en %q → %q", secret, c, out)
			}
		}
	}
	// No debe romper texto normal.
	keep := `TCP-Port 1433 clave del registro SOFTWARE\Microsoft`
	if Redact(keep) != keep {
		t.Errorf("modificó texto sin secretos: %q", Redact(keep))
	}
}

func TestBundleNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	r := &Result{Started: time.Now(), Finished: time.Now()}
	r.Options.defaults()
	r.SQLLog.Lines = []string{"Login failed; Password=Secreto123"}
	p := filepath.Join(dir, "x.zip")
	if err := r.WriteBundle(p, "0.0.0", filepath.Join(dir, "noexiste.log"), ""); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteBundle(p, "0.0.0", "", ""); err == nil {
		t.Fatal("sobrescribió un ZIP existente")
	}
	zr, err := zip.OpenReader(p)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		rc, _ := f.Open()
		b := make([]byte, 1<<20)
		n, _ := rc.Read(b)
		rc.Close()
		if strings.Contains(string(b[:n]), "Secreto123") {
			t.Errorf("%s contiene un secreto", f.Name)
		}
	}
	_ = os.Remove(p)
}
