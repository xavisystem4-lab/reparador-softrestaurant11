package quick

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func quoteName(n string) string { return "[" + strings.ReplaceAll(n, "]", "]]") + "]" }

func checkDBStatement(db string) string {
	return "DBCC CHECKDB (N'" + strings.ReplaceAll(db, "'", "''") + "') WITH NO_INFOMSGS"
}

// ---------- Servicio ----------

func (s *Scanner) startFix() *Fix {
	name := s.serviceName()
	return &Fix{ID: "sql-iniciar", Order: orderSvcStart, Title: "Iniciar el servicio " + name, Default: true, NeedsAdmin: true,
		Changes: []string{
			"Inicia el servicio " + name + " y espera hasta 60 segundos a que quede «En ejecución».",
			"No cambia la cuenta del servicio, su tipo de inicio ni la base de datos.",
		},
		Run: func(ctx context.Context, log Logger) error {
			log("Iniciando %s…", name)
			if err := s.D.Service.Start(ctx, name, 60*time.Second); err != nil {
				return fmt.Errorf("no se pudo iniciar %s: %w", name, err)
			}
			s.Close()
			log("%s está en ejecución.", name)
			return nil
		}}
}

func (s *Scanner) autoFix() *Fix {
	name := s.serviceName()
	return &Fix{ID: "sql-automatico", Order: orderSvcAuto, Title: "Poner el inicio de " + name + " en Automático",
		Delicate: true, NeedsAdmin: true,
		Changes: []string{
			"Cambia SOLO el tipo de inicio de " + name + " a Automático.",
			"No cambia la cuenta del servicio ni ninguna otra opción.",
		},
		Run: func(ctx context.Context, log Logger) error {
			if err := s.D.Service.SetAuto(name); err != nil {
				return fmt.Errorf("no se pudo cambiar el inicio: %w", err)
			}
			log("%s quedó con inicio Automático.", name)
			return nil
		}}
}

// ---------- Respaldo ----------

func (s *Scanner) backupFix() *Fix {
	acct := `NT SERVICE\` + s.serviceName()
	return &Fix{ID: "respaldo", Order: orderBackup, Title: "Crear un respaldo comprobado de " + s.O.Database,
		Default: true, MakesBackup: true,
		Changes: []string{
			"Crea " + s.O.BackupDir + " si no existe y da permiso de Modificar solo a " + acct + ".",
			"Crea un archivo NUEVO " + s.O.Database + "_<fecha>.bak con BACKUP DATABASE … WITH COPY_ONLY, CHECKSUM. No sobrescribe ningún respaldo.",
			"Comprueba el archivo con RESTORE VERIFYONLY.",
		},
		Run: func(ctx context.Context, log Logger) error {
			_, err := s.makeBackup(ctx, log)
			return err
		}}
}

func (s *Scanner) makeBackup(ctx context.Context, log Logger) (string, error) {
	conn, err := s.sqlConn(ctx)
	if err != nil {
		return "", err
	}
	dir := s.O.BackupDir
	acct := `NT SERVICE\` + s.serviceName()
	created, err := s.D.PrepareDir(ctx, dir, acct)
	if err != nil {
		return "", fmt.Errorf("carpeta de respaldo %s: %w", dir, err)
	}
	if created {
		log("Creé %s con permiso de Modificar para %s.", dir, acct)
	}
	p := filepath.Join(dir, fmt.Sprintf("%s_%s.bak", s.O.Database, s.O.Now().Format("20060102_150405")))
	if s.D.FileExists(p) {
		return "", fmt.Errorf("ya existe %s; no se sobrescribe", p)
	}
	log("Creando respaldo %s…", p)
	if err := conn.Exec(ctx, "BACKUP DATABASE "+quoteName(s.O.Database)+" TO DISK = @path WITH COPY_ONLY, CHECKSUM", sql.Named("path", p)); err != nil {
		return "", fmt.Errorf("BACKUP falló: %w", err)
	}
	if err := conn.Verify(ctx, p, 1); err != nil {
		return "", fmt.Errorf("el respaldo se escribió pero no pasó RESTORE VERIFYONLY: %w", err)
	}
	s.verifiedBackup = p
	log("Respaldo comprobado: %s", p)
	return p, nil
}

// ---------- SINGLE_USER ----------

func (s *Scanner) multiUserFix() *Fix {
	db := s.O.Database
	return &Fix{ID: "multiusuario", Order: orderMultiUser, Title: "Volver a modo multiusuario la base " + db,
		Delicate: true, NeedsBackup: true,
		Changes: []string{
			"Exige antes un respaldo comprobado.",
			"Ejecuta ALTER DATABASE " + quoteName(db) + " SET MULTI_USER. No cambia datos.",
		},
		Run: func(ctx context.Context, log Logger) error {
			conn, err := s.sqlConn(ctx)
			if err != nil {
				return err
			}
			state, access, found, err := conn.DBState(ctx, db)
			if err != nil {
				return err
			}
			if !found || state != "ONLINE" || access != "SINGLE_USER" {
				return fmt.Errorf("cancelado: el estado cambió (%s / %s)", state, access)
			}
			if err := conn.Exec(ctx, "ALTER DATABASE "+quoteName(db)+" SET MULTI_USER"); err != nil {
				return fmt.Errorf("no se pudo cambiar a MULTI_USER (¿otro programa la está usando?): %w", err)
			}
			log("%s quedó en MULTI_USER.", db)
			return nil
		}}
}

// ---------- Restauración (solo si faltan TODOS los archivos) ----------

type move struct {
	Logical string
	Dest    string
}

type restorePlan struct {
	Path     string
	Position int
	Finished time.Time
	Moves    []move
}

func (s *Scanner) backupSearchDirs() []string {
	dirs := append([]string{s.O.BackupDir}, s.O.ExtraBackupDirs...)
	if s.D.InstanceBackupDir != nil {
		if d := s.D.InstanceBackupDir(s.O.Instance); d != "" {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

// findRestore busca el respaldo completo más reciente que pase VERIFYONLY con checksum y cuyos
// archivos se puedan llevar exactamente a las rutas que SQL tiene registradas.
func (s *Scanner) findRestore(ctx context.Context, conn SQLConn, current []DBFile, log Logger) (*restorePlan, error) {
	seen := map[string]bool{}
	var files []string
	add := func(p string) {
		k := strings.ToLower(filepath.Clean(p))
		if p == "" || seen[k] {
			return
		}
		seen[k] = true
		files = append(files, p)
	}
	for _, d := range s.backupSearchDirs() {
		list, err := s.D.ListDir(d)
		if err != nil {
			continue
		}
		for _, p := range list {
			if strings.EqualFold(filepath.Ext(p), ".bak") {
				add(p)
			}
		}
	}
	if hist, err := conn.BackupFiles(ctx, s.O.Database, 0); err == nil {
		for _, p := range hist {
			if s.D.FileExists(p) {
				add(p)
			}
		}
	}
	var cands []BackupSet
	for _, p := range files {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		sets, err := conn.Header(ctx, p)
		if err != nil {
			log("No se pudo leer %s como respaldo: %v", p, err)
			continue
		}
		for _, st := range sets {
			if st.Type == 1 && strings.EqualFold(st.Database, s.O.Database) {
				st.Path = p
				cands = append(cands, st)
			}
		}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].Finished.After(cands[j].Finished) })
	for _, c := range cands {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := conn.Verify(ctx, c.Path, c.Position); err != nil {
			log("%s (del %s) no pasó RESTORE VERIFYONLY: %v", c.Path, c.Finished.Format(dateFmt), err)
			continue
		}
		list, err := conn.FileList(ctx, c.Path, c.Position)
		if err != nil {
			continue
		}
		moves, err := mapMoves(list, current)
		if err != nil {
			log("%s: %v", c.Path, err)
			continue
		}
		return &restorePlan{Path: c.Path, Position: c.Position, Finished: c.Finished, Moves: moves}, nil
	}
	return nil, nil
}

func mapMoves(backup []BackupFile, current []DBFile) ([]move, error) {
	if len(backup) == 0 {
		return nil, errors.New("el respaldo no lista archivos")
	}
	count := map[string]int{}
	for _, bf := range backup {
		count[strings.ToUpper(bf.Type)]++
	}
	used := map[int]bool{}
	var out []move
	for _, bf := range backup {
		var want string
		switch strings.ToUpper(bf.Type) {
		case "D":
			want = "ROWS"
		case "L":
			want = "LOG"
		default:
			return nil, fmt.Errorf("el respaldo tiene un archivo de tipo %s que no se restaura automáticamente", bf.Type)
		}
		idx := -1
		for i, cf := range current {
			if !used[i] && cf.Type == want && strings.EqualFold(cf.Logical, bf.Logical) {
				idx = i
				break
			}
		}
		if idx < 0 && count[strings.ToUpper(bf.Type)] == 1 {
			var cand []int
			for i, cf := range current {
				if !used[i] && cf.Type == want {
					cand = append(cand, i)
				}
			}
			if len(cand) == 1 {
				idx = cand[0]
			}
		}
		if idx < 0 {
			return nil, fmt.Errorf("no se sabe a qué ruta restaurar %s", bf.Logical)
		}
		used[idx] = true
		out = append(out, move{Logical: bf.Logical, Dest: current[idx].Physical})
	}
	return out, nil
}

func (s *Scanner) restoreFix(p *restorePlan) *Fix {
	db := s.O.Database
	when := p.Finished.Format(dateFmt)
	ch := []string{
		fmt.Sprintf("Respaldo: %s (del %s), ya comprobado con RESTORE VERIFYONLY.", p.Path, when),
		fmt.Sprintf("SE PERDERÁ lo registrado después del %s.", when),
		fmt.Sprintf("RESTORE DATABASE %s … WITH REPLACE, CHECKSUM y MOVE a:", quoteName(db)),
	}
	for _, m := range p.Moves {
		ch = append(ch, "   "+m.Logical+" → "+m.Dest)
	}
	ch = append(ch,
		"Salvaguarda: si en ese momento existe cualquiera de esos archivos, se cancela y no se sobrescribe nada.",
		"Después: SET MULTI_USER, DBCC CHECKDB (solo revisa, no repara) y un respaldo nuevo comprobado.")
	return &Fix{ID: "restaurar", Order: orderRestore, Title: "Restaurar " + db + " desde el respaldo del " + when,
		Changes: ch, Delicate: true, TypeToConfirm: db,
		Run: func(ctx context.Context, log Logger) error { return s.restore(ctx, p, log) }}
}

func restoreStatement(db string, p *restorePlan) (string, []any) {
	var b strings.Builder
	fmt.Fprintf(&b, "RESTORE DATABASE %s FROM DISK = @path WITH FILE = @pos, REPLACE, CHECKSUM", quoteName(db))
	args := []any{sql.Named("path", p.Path), sql.Named("pos", int32(p.Position))}
	for i, m := range p.Moves {
		fmt.Fprintf(&b, ", MOVE @l%d TO @d%d", i, i)
		args = append(args, sql.Named(fmt.Sprintf("l%d", i), m.Logical), sql.Named(fmt.Sprintf("d%d", i), m.Dest))
	}
	return b.String(), args
}

func (s *Scanner) restore(ctx context.Context, p *restorePlan, log Logger) error {
	db := s.O.Database
	conn, err := s.sqlConn(ctx)
	if err != nil {
		return err
	}
	state, _, found, err := conn.DBState(ctx, db)
	if err != nil {
		return err
	}
	if !found || state == "ONLINE" {
		return fmt.Errorf("cancelado: el estado de %s cambió (%q); no se restaura", db, state)
	}
	for _, m := range p.Moves {
		if s.D.FileExists(m.Dest) {
			return fmt.Errorf("cancelado: ya existe %s; no se sobrescriben datos", m.Dest)
		}
	}
	log("Comprobando otra vez el respaldo…")
	if err := conn.Verify(ctx, p.Path, p.Position); err != nil {
		return fmt.Errorf("el respaldo ya no pasa RESTORE VERIFYONLY: %w", err)
	}
	stmt, args := restoreStatement(db, p)
	log("Restaurando %s desde %s…", db, p.Path)
	if err := conn.Exec(ctx, stmt, args...); err != nil {
		return fmt.Errorf("RESTORE falló: %w", err)
	}
	if err := conn.Exec(ctx, "ALTER DATABASE "+quoteName(db)+" SET MULTI_USER"); err != nil {
		return fmt.Errorf("la base se restauró, pero no pasó a MULTI_USER: %w", err)
	}
	log("Revisando la base con DBCC CHECKDB (sin reparar)…")
	if err := conn.Exec(ctx, checkDBStatement(db)); err != nil {
		return fmt.Errorf("DBCC CHECKDB encontró problemas; no se reparó nada: %w", err)
	}
	if _, err := s.makeBackup(ctx, log); err != nil {
		return fmt.Errorf("la base se restauró, pero no se pudo crear el respaldo nuevo: %w", err)
	}
	log("%s restaurada, en línea y con un respaldo nuevo comprobado.", db)
	return nil
}