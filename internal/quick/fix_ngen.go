package quick

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (s *Scanner) ngenPath(bits int) string {
	dir := "Framework"
	if bits == 64 {
		dir = "Framework64"
	}
	return filepath.Join(s.D.WinDir, "Microsoft.NET", dir, "v4.0.30319", "ngen.exe")
}

func (s *Scanner) ngenFix(bits []int) *Fix {
	var ch []string
	for _, b := range bits {
		ch = append(ch, fmt.Sprintf("Ejecuta %s update /nologo (.NET de %d bits), con un entorno sin variables COMPlus_* y sin /force.", s.ngenPath(b), b))
	}
	ch = append(ch,
		"Tarda de 5 a 20 minutos y usa mucha CPU.",
		"Después repite la prueba de .NET: solo se da por bueno si arranca sin desactivar las imágenes nativas.",
		"No toca SQL, la base de datos ni SoftRestaurant.")
	return &Fix{ID: "ngen", Order: orderNGEN, Title: "Regenerar las imágenes nativas de .NET", Changes: ch,
		Default: true, NeedsAdmin: true,
		Run: func(ctx context.Context, log Logger) error { return s.runNGEN(ctx, bits, log) }}
}

func (s *Scanner) runNGEN(ctx context.Context, bits []int, log Logger) error {
	if !s.D.IsAdmin() {
		return ErrNeedAdmin
	}
	env := childEnv(s.D.Environ(), false)
	for _, b := range bits {
		exe := s.ngenPath(b)
		if !s.D.FileExists(exe) {
			return fmt.Errorf("no existe %s", exe)
		}
		log("NGEN de %d bits: %s update /nologo…", b, exe)
		r, err := s.D.Run(ctx, exe, []string{"update", "/nologo"}, env, 45*time.Minute)
		if err != nil {
			return err
		}
		if r.TimedOut {
			return fmt.Errorf("NGEN de %d bits tardó más de 45 minutos y se detuvo", b)
		}
		log("NGEN de %d bits terminó con código %s.", b, hexCode(r.ExitCode))
		low := strings.ToLower(r.Output)
		if strings.Contains(low, "80131f06") {
			log("NGEN informó 0x80131F06 (mscorlib sin imagen nativa); suele pasar si heredó COMPlus_ZapDisable.")
		}
		if strings.Contains(low, "mscorwks") {
			log("Aviso: NGEN mostró fallos del runtime antiguo .NET 2.0 (mscorwks). No afecta a .NET 4 si la prueba siguiente pasa.")
		}
		pr, ok, err := s.runProbe(ctx, b, false)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf(".NET de %d bits sigue fallando después de NGEN (%s); no se da por reparado", b, describe(pr))
		}
		log(".NET de %d bits ya arranca sin desactivar las imágenes nativas.", b)
	}
	return nil
}

func (s *Scanner) zapFix(machine bool) *Fix {
	key := envKeyName(machine)
	return &Fix{
		ID:         "zap-" + scopeID(machine),
		Order:      orderZap,
		Title:      "Quitar la variable temporal " + zapVar + " (" + scopeID(machine) + ")",
		Default:    true,
		NeedsAdmin: machine,
		Changes: []string{
			"Primero prueba que .NET de 32 y 64 bits arranque SIN la variable. Si falla, no se quita nada.",
			"Exporta " + key + " a un archivo .reg nuevo en " + s.O.RegBackupDir + ".",
			"Borra el valor " + zapVar + " de " + key + ".",
		},
		Run: func(ctx context.Context, log Logger) error { return s.removeZap(ctx, machine, log) },
	}
}

func (s *Scanner) removeZap(ctx context.Context, machine bool, log Logger) error {
	if _, found := s.D.EnvVar(machine, zapVar); !found {
		log("La variable %s ya no existe en %s.", zapVar, envKeyName(machine))
		return nil
	}
	for _, b := range s.probeBits() {
		r, ok, err := s.runProbe(ctx, b, false)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no se quita la variable: .NET de %d bits todavía falla sin ella (%s); primero hay que regenerar las imágenes nativas", b, describe(r))
		}
	}
	if err := os.MkdirAll(s.O.RegBackupDir, 0o755); err != nil {
		return err
	}
	dest := filepath.Join(s.O.RegBackupDir, fmt.Sprintf("Environment_%s_%s.reg", scopeID(machine), s.O.Now().Format("20060102_150405")))
	if s.D.FileExists(dest) {
		return fmt.Errorf("ya existe %s; no se sobrescribe", dest)
	}
	if err := s.D.ExportEnvKey(ctx, machine, dest); err != nil {
		return fmt.Errorf("no se pudo respaldar %s: %w", envKeyName(machine), err)
	}
	log("Respaldo del registro: %s", dest)
	if err := s.D.DeleteEnvVar(machine, zapVar); err != nil {
		return fmt.Errorf("no se pudo borrar %s: %w", zapVar, err)
	}
	log("Variable %s borrada de %s. Los programas que ya estaban abiertos la conservan hasta cerrarlos: conviene cerrar sesión o reiniciar.", zapVar, envKeyName(machine))
	return nil
}