package repair

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"softgala/reparador-sr11/internal/winutil"
)

// Config se guarda en %LOCALAPPDATA%\SoftGala\ReparadorSR11\config.json.
type Config struct {
	SQLInstance       string `json:"sqlInstance"`
	DBName            string `json:"dbName"`
	SRExeOverride     string `json:"srExe"`
	BackupFolder      string `json:"backupFolder"`
	UpdateManifestURL string `json:"updateManifestUrl"`
	DownloadPageURL   string `json:"downloadPageUrl"`
	// Tema: "" sigue a Windows, "claro" u "oscuro" (botón de la cabecera).
	Theme string `json:"tema,omitempty"`

	// Estado de la sesión (no se guarda): respaldo verificado en esta sesión.
	VerifiedBackup     string    `json:"-"`
	VerifiedBackupTime time.Time `json:"-"`
}

// Repositorio oficial de publicación (GitHub Releases).
const releasesBase = "https://github.com/xavisystem4-lab/reparador-softrestaurant11/releases"

func configPath() string { return filepath.Join(winutil.LocalAppDataDir(), "config.json") }

// OutputsDir guarda las salidas de DISM, SFC, instaladores y msiexec.
func OutputsDir() string {
	d := filepath.Join(winutil.LocalAppDataDir(), "salidas")
	os.MkdirAll(d, 0o755)
	return d
}

func LoadConfig() *Config {
	c := &Config{SQLInstance: "NATIONALSOFT", DBName: "softrestaurant11"}
	if b, err := os.ReadFile(configPath()); err == nil {
		json.Unmarshal(b, c)
	}
	if c.SQLInstance == "" {
		c.SQLInstance = "NATIONALSOFT"
	}
	if c.UpdateManifestURL == "" {
		arch := "x64"
		if runtime.GOARCH == "386" {
			arch = "x86"
		}
		c.UpdateManifestURL = releasesBase + "/latest/download/version_" + arch + ".json"
	}
	if c.DownloadPageURL == "" {
		c.DownloadPageURL = releasesBase + "/latest"
	}
	if c.DBName == "" {
		c.DBName = "softrestaurant11"
	}
	return c
}

func (c *Config) Save() error {
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(configPath(), b, 0o644)
}
