// Reparador de SoftRestaurant 11 — Desarrollado por SoftGala.
//
// Binario nativo Go + Win32 (lxn/walk). No usa .NET Framework, PowerShell ni WMI,
// para que la herramienta no dependa de clr.dll (el componente que falla en el equipo).
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"

	"softgala/reparador-sr11/internal/applog"
	"softgala/reparador-sr11/internal/diag"
	"softgala/reparador-sr11/internal/repair"
	"softgala/reparador-sr11/internal/winutil"
)

// Version de la herramienta (no cambiar sin aprobación del usuario).
const Version = "1.1.0"

type app struct {
	mw  *walk.MainWindow
	cfg *repair.Config

	adminLbl  *walk.Label
	adminBtn  *walk.PushButton
	statusLbl *walk.Label

	diagBtn, diagCancelBtn, launchBtn, pickExeBtn, saveBtn, zipBtn *walk.PushButton
	progress                                                       *walk.ProgressBar
	diagStep                                                       *walk.Label
	reportTE                                                       *walk.TextEdit

	actionsLB            *walk.ListBox
	actionTE, runOutTE   *walk.TextEdit
	runBtn, runCancelBtn *walk.PushButton
	repairHint           *walk.Label

	logTE *walk.TextEdit

	mu      sync.Mutex
	result  *diag.Result
	actions []*repair.Action
	cancel  context.CancelFunc
	busy    bool
}

func main() {
	a := &app{cfg: repair.LoadConfig()}
	// Modo sin ventana para soporte: ReparadorSR11.exe --exportar C:\ruta\informe.txt
	if len(os.Args) > 2 && os.Args[1] == "--exportar" {
		res := diag.Run(context.Background(), a.diagOptions(), nil)
		err := writeNew(os.Args[2], []byte("\ufeff"+res.Text(Version)))
		applog.Logf("Exportar informe sin ventana a %s: %v", os.Args[2], err)
		if err != nil {
			os.Exit(1)
		}
		return
	}
	applog.Logf("Inicio de Reparador de SoftRestaurant 11 v%s (administrador: %v)", Version, winutil.IsAdmin())
	mono := Font{Family: "Consolas", PointSize: 9}
	big := Font{Family: "Segoe UI", PointSize: 14, Bold: true}

	err := MainWindow{
		AssignTo: &a.mw,
		Title:    "Reparador de SoftRestaurant 11 — v" + Version,
		MinSize:  Size{Width: 900, Height: 620},
		Size:     Size{Width: 1060, Height: 680},
		Font:     Font{Family: "Segoe UI", PointSize: 10},
		Layout:   VBox{},
		Children: []Widget{
			Composite{Layout: HBox{MarginsZero: true}, Children: []Widget{
				Label{Text: "Reparador de SoftRestaurant 11", Font: big},
				Label{Text: "  Versión " + Version},
				HSpacer{},
				Label{AssignTo: &a.adminLbl},
				PushButton{AssignTo: &a.adminBtn, Text: "Reiniciar como administrador", OnClicked: a.relaunchAdmin},
				PushButton{Text: "Actualizar versión", OnClicked: a.checkUpdate},
			}},
			TabWidget{Pages: []TabPage{
				{Title: "  1. Diagnosticar (no cambia nada)  ", Layout: VBox{}, Children: []Widget{
					Label{Text: "El diagnóstico solo LEE información del equipo: Windows, SoftRestaurant, SQL Server NATIONALSOFT, dependencias, eventos y permisos. No modifica nada."},
					Composite{Layout: HBox{MarginsZero: true}, Children: []Widget{
						PushButton{AssignTo: &a.diagBtn, Text: "▶ Iniciar diagnóstico", OnClicked: a.runDiag},
						PushButton{AssignTo: &a.diagCancelBtn, Text: "Cancelar", Enabled: false, OnClicked: a.cancelWork},
						PushButton{AssignTo: &a.launchBtn, Text: "Probar apertura de SoftRestaurant", OnClicked: a.testLaunch},
						PushButton{AssignTo: &a.pickExeBtn, Text: "Elegir ejecutable…", OnClicked: a.pickExe},
						HSpacer{},
					}},
					ProgressBar{AssignTo: &a.progress, MaxValue: 7},
					Label{AssignTo: &a.diagStep, Text: "Pulse «Iniciar diagnóstico»."},
					TextEdit{AssignTo: &a.reportTE, ReadOnly: true, VScroll: true, HScroll: true, Font: mono},
					Composite{Layout: HBox{MarginsZero: true}, Children: []Widget{
						PushButton{AssignTo: &a.saveBtn, Text: "Guardar informe…", Enabled: false, OnClicked: a.saveReport},
						PushButton{AssignTo: &a.zipBtn, Text: "Crear paquete para soporte (ZIP)…", Enabled: false, OnClicked: a.saveZip},
						PushButton{Text: "Abrir carpeta de la herramienta", OnClicked: func() { winutil.OpenURL(winutil.LocalAppDataDir()) }},
						HSpacer{},
					}},
				}},
				{Title: "  2. Reparar (pide confirmación)  ", Layout: VBox{}, Children: []Widget{
					Label{AssignTo: &a.repairHint, Text: "Primero ejecute el diagnóstico: los pasos se ofrecen según lo que encuentre."},
					HSplitter{StretchFactor: 3, Children: []Widget{
						ListBox{AssignTo: &a.actionsLB, OnCurrentIndexChanged: a.showAction, StretchFactor: 2},
						TextEdit{AssignTo: &a.actionTE, ReadOnly: true, VScroll: true, StretchFactor: 3},
					}},
					Composite{Layout: HBox{MarginsZero: true}, Children: []Widget{
						PushButton{AssignTo: &a.runBtn, Text: "Revisar y ejecutar este paso…", Enabled: false, OnClicked: a.runAction},
						PushButton{AssignTo: &a.runCancelBtn, Text: "Cancelar paso en curso", Enabled: false, OnClicked: a.cancelWork},
						HSpacer{},
					}},
					Label{Text: "Salida del paso:"},
					TextEdit{AssignTo: &a.runOutTE, ReadOnly: true, VScroll: true, Font: mono, MinSize: Size{Height: 120}, StretchFactor: 1},
				}},
				{Title: "  3. Registro de acciones  ", Layout: VBox{}, Children: []Widget{
					Label{Text: "Cada acción y su resultado se guardan en: " + applog.Path()},
					TextEdit{AssignTo: &a.logTE, ReadOnly: true, VScroll: true, Font: mono},
					Composite{Layout: HBox{MarginsZero: true}, Children: []Widget{
						PushButton{Text: "Abrir archivo de registro", OnClicked: func() { winutil.OpenURL(applog.Path()) }},
						HSpacer{},
					}},
				}},
			}},
			Composite{Layout: HBox{MarginsZero: true}, Children: []Widget{
				Label{AssignTo: &a.statusLbl, Text: "Listo."},
				HSpacer{},
				Label{Text: "Desarrollado por SoftGala", Font: Font{Family: "Segoe UI", PointSize: 10, Bold: true}},
			}},
		},
	}.Create()
	if err != nil {
		walk.MsgBox(nil, "Error", "No se pudo crear la ventana: "+err.Error(), walk.MsgBoxIconError)
		return
	}
	a.refreshAdmin()
	for _, l := range applog.All() {
		a.logTE.AppendText(l + "\r\n")
	}
	applog.OnLine(func(l string) {
		a.mw.Synchronize(func() { a.logTE.AppendText(l + "\r\n") })
	})
	a.mw.Closing().Attach(func(canceled *bool, _ walk.CloseReason) {
		a.mu.Lock()
		busy := a.busy
		a.mu.Unlock()
		if busy && walk.MsgBox(a.mw, "Hay una tarea en curso",
			"Hay una tarea en curso. Si cierra ahora se cancelará de forma segura (los cambios ya hechos se conservan).\n\n¿Cerrar de todos modos?",
			walk.MsgBoxYesNo|walk.MsgBoxIconWarning) != walk.DlgCmdYes {
			*canceled = true
			return
		}
		a.cancelWork()
		applog.Logf("Cierre de la herramienta")
	})
	if len(os.Args) > 1 && os.Args[1] == "--diagnosticar" {
		a.runDiag()
	}
	a.mw.Run()
}

func (a *app) refreshAdmin() {
	if winutil.IsAdmin() {
		a.adminLbl.SetText("✔ Administrador")
		a.adminBtn.SetVisible(false)
	} else {
		a.adminLbl.SetText("Sin permisos de administrador (solo diagnóstico parcial) ")
	}
}

func (a *app) relaunchAdmin() {
	if a.isBusy() {
		walk.MsgBox(a.mw, "Espere", "Termine o cancele la tarea en curso primero.", walk.MsgBoxIconInformation)
		return
	}
	if err := winutil.RelaunchAsAdmin("--diagnosticar"); err != nil {
		walk.MsgBox(a.mw, "No se elevó", "Windows no concedió permisos de administrador: "+err.Error(), walk.MsgBoxIconWarning)
		return
	}
	applog.Logf("Reinicio como administrador solicitado")
	a.mw.Close()
}

func (a *app) isBusy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy
}

// startWork marca la herramienta como ocupada y devuelve el contexto cancelable.
func (a *app) startWork() (context.Context, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.busy, a.cancel = true, cancel
	a.setButtons(true)
	return ctx, true
}

func (a *app) endWork() {
	a.mu.Lock()
	a.busy = false
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	a.mu.Unlock()
	a.setButtons(false)
}

func (a *app) setButtons(busy bool) {
	a.diagBtn.SetEnabled(!busy)
	a.launchBtn.SetEnabled(!busy)
	a.pickExeBtn.SetEnabled(!busy)
	a.diagCancelBtn.SetEnabled(busy)
	a.runCancelBtn.SetEnabled(busy)
	a.runBtn.SetEnabled(!busy && a.currentAction() != nil)
	a.saveBtn.SetEnabled(!busy && a.result != nil)
	a.zipBtn.SetEnabled(!busy && a.result != nil)
}

func (a *app) cancelWork() {
	a.mu.Lock()
	c := a.cancel
	a.mu.Unlock()
	if c != nil {
		applog.Logf("Cancelación solicitada por el usuario")
		c()
	}
}

func crlf(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// ---------- Diagnóstico ----------

func (a *app) diagOptions() diag.Options {
	return diag.Options{SQLInstance: a.cfg.SQLInstance, SRExeOverride: a.cfg.SRExeOverride, BackupFolder: a.cfg.BackupFolder}
}

func (a *app) runDiag() {
	ctx, ok := a.startWork()
	if !ok {
		return
	}
	a.reportTE.SetText("")
	a.statusLbl.SetText("Diagnosticando (solo lectura)…")
	done := applog.Action("Diagnóstico (solo lectura)")
	go func() {
		res := diag.Run(ctx, a.diagOptions(), func(i, n int, s string) {
			a.mw.Synchronize(func() {
				a.progress.SetValue(i)
				a.diagStep.SetText(fmt.Sprintf("Paso %d de %d: %s", min(i+1, n), n, s))
			})
		})
		a.mu.Lock()
		if prev := a.result; prev != nil && prev.Launch != nil && res.Launch == nil {
			res.Launch = prev.Launch
		}
		a.result = res
		a.mu.Unlock()
		text := res.Text(Version)
		var probs int
		for _, f := range res.Findings {
			if f.Sev == diag.SevProblem {
				probs++
			}
		}
		done(nil, fmt.Sprintf("— %d hallazgos (%d problemas), cancelado=%v", len(res.Findings), probs, res.Cancelled))
		a.mw.Synchronize(func() {
			a.reportTE.SetText(crlf(text))
			a.endWork()
			a.diagStep.SetText(strings.SplitN(res.Conclusion(), "\n", 2)[0])
			a.statusLbl.SetText("Diagnóstico terminado " + time.Now().Format("15:04:05"))
			a.buildActions()
		})
	}()
}

func (a *app) pickExe() {
	dlg := walk.FileDialog{Title: "Elija el ejecutable de SoftRestaurant", Filter: "Programas (*.exe)|*.exe"}
	if ok, _ := dlg.ShowOpen(a.mw); ok {
		a.cfg.SRExeOverride = dlg.FilePath
		a.cfg.Save()
		applog.Logf("Ejecutable de SoftRestaurant elegido manualmente: %s", dlg.FilePath)
		a.diagStep.SetText("Ejecutable elegido. Repita el diagnóstico.")
	}
}

func (a *app) testLaunch() {
	exe := a.cfg.SRExeOverride
	if a.result != nil && a.result.SR.ExePath != "" {
		exe = a.result.SR.ExePath
	}
	if exe == "" {
		walk.MsgBox(a.mw, "Falta el ejecutable", "Ejecute primero el diagnóstico o use «Elegir ejecutable…».", walk.MsgBoxIconInformation)
		return
	}
	if walk.MsgBox(a.mw, "Probar apertura",
		"Se abrirá SoftRestaurant:\n"+exe+"\n\nLa herramienta observará durante 30 segundos si el programa sigue abierto o se cierra, y qué eventos de error registra Windows.\nNo se modifica nada del equipo.\n\n¿Continuar?",
		walk.MsgBoxYesNo|walk.MsgBoxIconQuestion) != walk.DlgCmdYes {
		return
	}
	ctx, ok := a.startWork()
	if !ok {
		return
	}
	a.statusLbl.SetText("Observando la apertura de SoftRestaurant (30 s)…")
	done := applog.Action("Probar apertura de " + exe)
	go func() {
		lt := diag.TestLaunch(ctx, exe, 30*time.Second)
		summary := lt.Summary()
		done(nil, "— "+strings.SplitN(summary, "\r\n", 4)[2])
		a.mu.Lock()
		if a.result != nil {
			a.result.Launch = lt
		}
		a.mu.Unlock()
		a.mw.Synchronize(func() {
			a.endWork()
			a.statusLbl.SetText("Prueba de apertura terminada.")
			if a.result != nil {
				a.reportTE.SetText(crlf(a.result.Text(Version)))
			}
			walk.MsgBox(a.mw, "Resultado observado", summary, walk.MsgBoxIconInformation)
		})
	}()
}

func (a *app) saveReport() {
	if a.result == nil {
		return
	}
	dlg := walk.FileDialog{Title: "Guardar informe", Filter: "Texto (*.txt)|*.txt",
		FilePath: "Informe_SoftRestaurant_" + time.Now().Format("20060102_150405") + ".txt"}
	if ok, _ := dlg.ShowSave(a.mw); !ok {
		return
	}
	p := dlg.FilePath
	if !strings.HasSuffix(strings.ToLower(p), ".txt") {
		p += ".txt"
	}
	done := applog.Action("Guardar informe en " + p)
	err := writeNew(p, []byte("\ufeff"+a.result.Text(Version)))
	done(err, "")
	a.report(err, "Informe guardado en:\n"+p)
}

func (a *app) saveZip() {
	if a.result == nil {
		return
	}
	dlg := walk.FileDialog{Title: "Guardar paquete para soporte", Filter: "ZIP (*.zip)|*.zip",
		FilePath: "Diagnostico_SoftRestaurant_" + time.Now().Format("20060102_150405") + ".zip"}
	if ok, _ := dlg.ShowSave(a.mw); !ok {
		return
	}
	p := dlg.FilePath
	if !strings.HasSuffix(strings.ToLower(p), ".zip") {
		p += ".zip"
	}
	done := applog.Action("Crear paquete de diagnóstico " + p)
	err := a.result.WriteBundle(p, Version, applog.Path(), repair.OutputsDir())
	done(err, "")
	a.report(err, "Paquete creado (contraseñas y tokens ocultos):\n"+p+"\n\nEnvíelo a soporte técnico.")
	if err == nil {
		winutil.OpenURL(filepath.Dir(p))
	}
}

// writeNew nunca sobrescribe un archivo existente.
func writeNew(p string, data []byte) error {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("ya existe %s; elija otro nombre (no se sobrescriben archivos)", p)
		}
		return err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err
}

func (a *app) report(err error, okMsg string) {
	if err != nil {
		walk.MsgBox(a.mw, "Error", err.Error(), walk.MsgBoxIconError)
		return
	}
	walk.MsgBox(a.mw, "Listo", okMsg, walk.MsgBoxIconInformation)
}

// ---------- Reparación ----------

func (a *app) buildActions() {
	if a.result == nil {
		return
	}
	a.actions = repair.Build(a.result, a.cfg)
	var items []string
	avail := 0
	for _, x := range a.actions {
		prefix := "     "
		switch {
		case x.Available && x.Recommended:
			prefix, avail = "★  ", avail+1
		case x.Available:
			prefix, avail = "•  ", avail+1
		default:
			prefix = "—  "
		}
		items = append(items, prefix+x.Title)
	}
	a.actionsLB.SetModel(items)
	a.repairHint.SetText(fmt.Sprintf("★ recomendado según el diagnóstico   • disponible   — no aplica (vea el motivo).  %d paso(s) disponibles. Cada paso pide confirmación.", avail))
	if len(items) > 0 {
		a.actionsLB.SetCurrentIndex(0)
	}
}

func (a *app) currentAction() *repair.Action {
	if a.actionsLB == nil {
		return nil
	}
	i := a.actionsLB.CurrentIndex()
	if i < 0 || i >= len(a.actions) {
		return nil
	}
	return a.actions[i]
}

func (a *app) showAction() {
	x := a.currentAction()
	if x == nil {
		a.actionTE.SetText("")
		a.runBtn.SetEnabled(false)
		return
	}
	a.actionTE.SetText(crlf(x.Preview()))
	a.runBtn.SetEnabled(x.Available && !a.isBusy())
}

func (a *app) runAction() {
	x := a.currentAction()
	if x == nil || !x.Available {
		return
	}
	if x.NeedsAdmin && !winutil.IsAdmin() {
		if walk.MsgBox(a.mw, "Se necesitan permisos de administrador",
			"Este paso modifica Windows y requiere permisos de administrador.\n\n¿Reiniciar la herramienta como administrador? (se repetirá el diagnóstico automáticamente)",
			walk.MsgBoxYesNo|walk.MsgBoxIconQuestion) == walk.DlgCmdYes {
			a.relaunchAdmin()
		}
		return
	}
	if x.NeedsFolder {
		dlg := walk.FileDialog{Title: "Elija o cree la carpeta de respaldo (no use Documentos ni el Escritorio)", FilePath: x.Folder}
		if ok, _ := dlg.ShowBrowseFolder(a.mw); !ok {
			return
		}
		x.Folder = dlg.FilePath
		if x.Refresh != nil {
			x.Refresh(x)
		}
		a.actionTE.SetText(crlf(x.Preview()))
	}
	// Control de respaldo
	if x.Gate != repair.GateNone && a.cfg.VerifiedBackup == "" {
		msg := "No hay un respaldo VERIFICADO de la base de datos en esta sesión.\n\n" +
			"Recomendación: use primero «Crear un respaldo NUEVO y verificado» (o «Verificar el respaldo más reciente»). " +
			"Si el servicio SQL está detenido, inícielo primero."
		if x.Gate == repair.GateRequire {
			walk.MsgBox(a.mw, "Falta un respaldo verificado", msg+"\n\nEste paso no se ejecutará sin respaldo verificado.", walk.MsgBoxIconWarning)
			applog.Logf("BLOQUEADO %s: falta respaldo verificado", x.Title)
			return
		}
		if walk.MsgBox(a.mw, "Falta un respaldo verificado", msg+"\n\nEste paso no modifica la base de datos. ¿Continuar SIN respaldo verificado?",
			walk.MsgBoxYesNo|walk.MsgBoxIconWarning|walk.MsgBoxDefButton2) != walk.DlgCmdYes {
			return
		}
		applog.Logf("El usuario aceptó continuar sin respaldo verificado: %s", x.Title)
	}
	if !confirmDialog(a.mw, x) {
		applog.Logf("Cancelado por el usuario antes de ejecutar: %s", x.Title)
		return
	}
	ctx, ok := a.startWork()
	if !ok {
		return
	}
	a.runOutTE.SetText("")
	a.statusLbl.SetText("Ejecutando: " + x.Title)
	done := applog.Action(x.Title + " | " + strings.Join(x.Commands, " ; "))
	go func() {
		var summary string
		var err error
		func() {
			defer func() {
				if p := recover(); p != nil {
					err = fmt.Errorf("error interno: %v", p)
				}
			}()
			summary, err = x.Run(ctx, x, func(s string) {
				a.mw.Synchronize(func() { a.runOutTE.AppendText(crlf(s)) })
			})
		}()
		done(err, summary)
		a.mw.Synchronize(func() {
			a.endWork()
			if err != nil {
				a.statusLbl.SetText("El paso terminó con error.")
				a.runOutTE.AppendText(crlf("\nERROR: " + err.Error() + "\n"))
				walk.MsgBox(a.mw, "El paso no se completó", err.Error()+"\n\nQuedó registrado en «Registro de acciones».", walk.MsgBoxIconError)
				return
			}
			a.statusLbl.SetText("Paso terminado.")
			a.runOutTE.AppendText(crlf("\n" + summary + "\n"))
			walk.MsgBox(a.mw, "Paso terminado", summary+
				"\n\nEsto NO confirma que SoftRestaurant ya abra. Use «Probar apertura» y repita el diagnóstico para comprobarlo.",
				walk.MsgBoxIconInformation)
			a.buildActionsKeepSelection()
		})
	}()
}

func (a *app) buildActionsKeepSelection() {
	i := a.actionsLB.CurrentIndex()
	a.buildActions()
	if i >= 0 && i < len(a.actions) {
		a.actionsLB.SetCurrentIndex(i)
	}
}

// confirmDialog muestra exactamente qué se cambiará y exige marcar la casilla.
func confirmDialog(owner walk.Form, x *repair.Action) bool {
	var dlg *walk.Dialog
	var okBtn, cancelBtn *walk.PushButton
	var chk *walk.CheckBox
	var te *walk.TextEdit
	accepted := false
	label := "Entiendo lo que se va a cambiar y quiero continuar"
	if !x.ModifiesPC {
		label = "Entiendo lo que hará este paso"
	}
	if err := (Dialog{
		AssignTo: &dlg, Title: "Confirmar: " + x.Title,
		DefaultButton: &cancelBtn, CancelButton: &cancelBtn,
		MinSize: Size{Width: 640, Height: 480}, Layout: VBox{},
		Children: []Widget{
			TextEdit{AssignTo: &te, Text: crlf(x.Preview()), ReadOnly: true, VScroll: true},
			CheckBox{AssignTo: &chk, Text: label, OnCheckedChanged: func() { okBtn.SetEnabled(chk.Checked()) }},
			Composite{Layout: HBox{MarginsZero: true}, Children: []Widget{
				HSpacer{},
				PushButton{AssignTo: &okBtn, Text: "Ejecutar", Enabled: false, OnClicked: func() { accepted = true; dlg.Accept() }},
				PushButton{AssignTo: &cancelBtn, Text: "Cancelar", OnClicked: func() { dlg.Cancel() }},
			}},
		},
	}).Create(owner); err != nil {
		walk.MsgBox(owner, "Error", "No se pudo mostrar la confirmación: "+err.Error(), walk.MsgBoxIconError)
		return false
	}
	te.SetTextSelection(0, 0)
	chk.SetFocus()
	dlg.Run()
	return accepted
}

// ---------- Actualizar versión ----------

func (a *app) checkUpdate() {
	if a.cfg.UpdateManifestURL == "" {
		msg := "Versión instalada: " + Version + "\n\nEsta copia no tiene configurada una dirección de actualización."
		if a.cfg.DownloadPageURL != "" {
			msg += "\nSe abrirá la página de descargas de SoftGala."
			walk.MsgBox(a.mw, "Actualizar versión", msg, walk.MsgBoxIconInformation)
			winutil.OpenURL(a.cfg.DownloadPageURL)
		} else {
			walk.MsgBox(a.mw, "Actualizar versión", msg+"\nSolicite a SoftGala la versión más reciente.", walk.MsgBoxIconInformation)
		}
		applog.Logf("Actualizar versión: sin URL configurada")
		return
	}
	ctx, ok := a.startWork()
	if !ok {
		return
	}
	a.statusLbl.SetText("Buscando actualizaciones…")
	go func() {
		u, err := repair.CheckUpdate(ctx, a.cfg.UpdateManifestURL, Version)
		a.mw.Synchronize(func() {
			a.endWork()
			a.statusLbl.SetText("Listo.")
			switch {
			case err != nil:
				applog.Logf("ERROR   Buscar actualización: %v", err)
				walk.MsgBox(a.mw, "Actualizar versión", "No se pudo consultar: "+err.Error(), walk.MsgBoxIconWarning)
			case u == nil:
				applog.Logf("OK      Buscar actualización: ya está en la última versión (%s)", Version)
				walk.MsgBox(a.mw, "Actualizar versión", "Ya tiene la versión más reciente ("+Version+").", walk.MsgBoxIconInformation)
			default:
				if walk.MsgBox(a.mw, "Hay una versión nueva", fmt.Sprintf("Versión %s disponible.\n%s\n\nSe descargará y se comprobará su SHA-256. No se reemplaza la versión actual automáticamente. ¿Descargar?", u.Version, u.Notes),
					walk.MsgBoxYesNo|walk.MsgBoxIconQuestion) != walk.DlgCmdYes {
					return
				}
				a.downloadUpdate(u)
			}
		})
	}()
}

func (a *app) downloadUpdate(u *repair.UpdateInfo) {
	ctx, ok := a.startWork()
	if !ok {
		return
	}
	done := applog.Action("Descargar versión " + u.Version)
	go func() {
		p, err := repair.DownloadUpdate(ctx, u)
		done(err, p)
		a.mw.Synchronize(func() {
			a.endWork()
			a.report(err, "Nueva versión descargada y verificada (SHA-256):\n"+p+"\n\nCierre esta herramienta y abra la nueva versión.")
			if err == nil {
				winutil.OpenURL(filepath.Dir(p))
			}
		})
	}()
}
