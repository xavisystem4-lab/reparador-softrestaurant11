package repair

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"softgala/reparador-sr11/internal/winutil"
)

// UpdateInfo es el formato del JSON publicado por SoftGala:
// {"version":"1.0.1","url":"https://.../ReparadorSR11.exe","sha256":"…","notas":"…"}
type UpdateInfo struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Notes   string `json:"notas"`
}

// CheckUpdate consulta el manifiesto. Devuelve nil si no hay versión más nueva.
func CheckUpdate(ctx context.Context, manifestURL, current string) (*UpdateInfo, error) {
	if !strings.HasPrefix(strings.ToLower(manifestURL), "https://") {
		return nil, errors.New("la URL de actualización debe ser https")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", manifestURL, nil)
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var u UpdateInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u); err != nil {
		return nil, fmt.Errorf("manifiesto inválido: %v", err)
	}
	if CompareVersions(u.Version, current) <= 0 {
		return nil, nil
	}
	if len(u.SHA256) != 64 || !strings.HasPrefix(strings.ToLower(u.URL), "https://") {
		return nil, errors.New("el manifiesto no trae SHA-256 válido o URL https; no se descarga")
	}
	return &u, nil
}

// DownloadUpdate descarga la nueva versión junto al ejecutable actual con un
// nombre nuevo y verifica su SHA-256. No reemplaza ni ejecuta nada.
func DownloadUpdate(ctx context.Context, u *UpdateInfo) (string, error) {
	dir := filepath.Join(winutil.LocalAppDataDir(), "actualizaciones")
	os.MkdirAll(dir, 0o755)
	dst := filepath.Join(dir, "ReparadorSR11_v"+sanitize(u.Version)+"_"+stamp()+".exe")
	if err := download(ctx, u.URL, dst); err != nil {
		return "", err
	}
	f, err := os.Open(dst)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	io.Copy(h, f)
	f.Close()
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, u.SHA256) {
		os.Remove(dst)
		return "", fmt.Errorf("el SHA-256 no coincide (esperado %s, obtenido %s); se borró la descarga", u.SHA256, got)
	}
	return dst, nil
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == '.' {
			return r
		}
		return -1
	}, s)
}

// CompareVersions compara "1.2.3" numéricamente.
func CompareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}
