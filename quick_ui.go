package main

// Pantalla de «Reparación rápida». Por ahora se abre con «ReparadorSR11_x64.exe --rapido».
// Cuando se integre en main.go, qrBuild se llamará desde la ventana principal y las pestañas
// actuales pasarán a «Modo avanzado».

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/lxn/walk"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"

	"softgala/reparador-sr11/internal/quick"
)

func init() {
	for _, a := range os.Args[1:] {
		if strings.EqualFold(a, "--rapido") {
			os.Exit(qrRunStandalone())
		}
	}
}

func qrRunStandalone() int {
	mw, err := walk.NewMainWindow()
	if err != nil {
		return 1
	}
	_ = mw.SetTitle("Reparación rápida — Reparador de SoftRestaurant 11 · Desarrollado por SoftGala")
	_ = mw.SetSize(walk.Size{Width: 980, Height: 720})
	u, err := qrBuild(mw, mw)
	if err != nil {
		walk.MsgBox(mw, "Reparación rápida", "No se pudo crear la ventana: "+err.Error(), walk.MsgBoxIconError)
		return 1
	}
	defer u.sc.Close()
	mw.Run()
	return 0
}

type qrErr struct{ err error }

func (e *qrErr) chk(err error) {
	if e.err == nil && err != nil {
		e.err = err
	}
}

type qrCheck struct {
	cb  *walk.CheckBox
	fix *quick.Fix
}

type qrUI struct {
	mw        *walk.MainWindow
	sc        *quick.Scanner
	log       quick.Logger
	adminLbl  *walk.Label
	scanBtn   *walk.PushButton
	fixBtn    *walk.PushButton
	cancelBtn *walk.PushButton
	adminBtn  *walk.PushButton
	list      *walk.ScrollView
	rows      *walk.Composite
	out       *walk.TextEdit
	before    *quick.Report
	checks    []qrCheck
	cancel    context.CancelFunc
	busy      bool
}

func qrBuild(mw *walk.MainWindow, parent walk.Container) (*qrUI, error) {
	u := &qrUI{mw: mw, sc: quick.NewScanner(quick.RealDeps(), quick.DefaultOptions())}
	u.log = quick.FileLogger(quick.DefaultLogPath(), func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		mw.Synchronize(func() {
			if u.out != nil {
				u.out.AppendText(msg + "\r\n")
			}
		})
	})

	var e qrErr
	e.chk(parent.SetLayout(walk.NewVBoxLayout()))
	u.newLabel(parent, "Reparación rápida", 14, true, &e)
	u.newLabel(parent, "1) «Revisar el equipo» solo lee.   2) Marque lo que quiere arreglar y pulse «Reparar lo seleccionado».", 9, false, &e)
	u.adminLbl = u.newLabel(parent, "", 9, true, &e)

	bar := u.newRow(parent, &e)
	u.scanBtn = u.newButton(bar, "Revisar el equipo", u.startScan, &e)
	u.fixBtn = u.newButton(bar, "Reparar lo seleccionado", u.repairSelected, &e)
	u.cancelBtn = u.newButton(bar, "Cancelar", func() {
		if u.cancel != nil {
			u.cancel()
			u.log("Cancelación pedida: se detiene al terminar el paso en curso.")
		}
	}, &e)
	u.adminBtn = u.newButton(bar, "Reiniciar como administrador", u.relaunchAdmin, &e)
	if e.err == nil {
		_, err := walk.NewHSpacer(bar)
		e.chk(err)
	}

	if e.err == nil {
		sv, err := walk.NewScrollView(parent)
		e.chk(err)
		if err == nil {
			e.chk(sv.SetLayout(walk.NewVBoxLayout()))
			u.list = sv
		}
	}
	if e.err == nil {
		out, err := walk.NewTextEditWithStyle(parent, win.WS_VSCROLL)
		e.chk(err)
		if err == nil {
			e.chk(out.SetReadOnly(true))
			u.out = out
		}
	}
	u.newLabel(parent, "Desarrollado por SoftGala", 9, true, &e)
	if e.err != nil {
		return nil, e.err
	}

	u.refreshAdmin()
	u.setBusy(false)
	mw.Closing().Attach(func(canceled *bool, reason walk.CloseReason) {
		if u.cancel != nil {
			u.cancel()
		}
	})
	return u, nil
}

func (u *qrUI) newLabel(p walk.Container, text string, size int, bold bool, e *qrErr) *walk.Label {
	if e.err != nil {
		return nil
	}
	l, err := walk.NewLabel(p)
	if err != nil {
		e.chk(err)
		return nil
	}
	e.chk(l.SetText(text))
	var style walk.FontStyle
	if bold {
		style = walk.FontBold
	}
	if f, err := walk.NewFont("Segoe UI", size, style); err == nil {
		l.SetFont(f)
	}
	return l
}

func (u *qrUI) newText(p walk.Container, text string, e *qrErr) {
	if e.err != nil {
		return
	}
	l, err := walk.NewTextLabel(p)
	if err != nil {
		e.chk(err)
		return
	}
	e.chk(l.SetText(text))
}

func (u *qrUI) newRow(p walk.Container, e *qrErr) *walk.Composite {
	if e.err != nil {
		return nil
	}
	c, err := walk.NewComposite(p)
	if err != nil {
		e.chk(err)
		return nil
	}
	lay := walk.NewHBoxLayout()
	e.chk(lay.SetMargins(walk.Margins{}))
	e.chk(c.SetLayout(lay))
	return c
}

func (u *qrUI) newButton(p walk.Container, text string, onClick func(), e *qrErr) *walk.PushButton {
	if e.err != nil {
		return nil
	}
	b, err := walk.NewPushButton(p)
	if err != nil {
		e.chk(err)
		return nil
	}
	e.chk(b.SetText(text))
	b.Clicked().Attach(onClick)
	return b
}

func (u *qrUI) refreshAdmin() {
	if u.sc.D.IsAdmin() {
		_ = u.adminLbl.SetText("✔ Con permisos de administrador.")
		u.adminBtn.SetVisible(false)
		return
	}
	_ = u.adminLbl.SetText("⚠ Sin permisos de administrador: puedo revisar, pero algunos arreglos necesitan «Reiniciar como administrador».")
}

func (u *qrUI) setBusy(b bool) {
	u.busy = b
	u.scanBtn.SetEnabled(!b)
	u.fixBtn.SetEnabled(!b && len(u.checks) > 0)
	u.cancelBtn.SetEnabled(b)
}

func (u *qrUI) begin() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	u.setBusy(true)
	return ctx
}

func (u *qrUI) end() {
	if u.cancel != nil {
		u.cancel()
	}
	u.cancel = nil
	u.setBusy(false)
}

func (u *qrUI) startScan() {
	if u.busy {
		return
	}
	ctx := u.begin()
	u.log("Revisión del equipo (solo lectura).")
	go func() {
		rep := u.sc.Scan(ctx, u.log)
		u.mw.Synchronize(func() {
			u.before = rep
			u.showReport(rep)
			u.end()
			u.log("Revisión terminada: %d problema(s).", rep.Problems())
		})
	}()
}

func (u *qrUI) showReport(rep *quick.Report) {
	if u.rows != nil {
		u.rows.SetVisible(false)
	}
	u.checks = nil
	rows, err := walk.NewComposite(u.list)
	if err != nil {
		u.log("No se pudo mostrar la lista: %v", err)
		return
	}
	_ = rows.SetLayout(walk.NewVBoxLayout())
	u.rows = rows

	var e qrErr
	needAdmin := false
	for _, f := range rep.Findings {
		if f.Fix != nil && f.Fix.NeedsAdmin && !rep.Admin {
			needAdmin = true
		}
	}
	if needAdmin {
		u.newLabel(rows, "⚠ Para reparar necesito permisos de administrador. Pulse «Reiniciar como administrador».", 9, true, &e)
	}
	for _, f := range rep.Findings {
		u.newText(rows, fmt.Sprintf("%s %s — %s\r\n%s", f.Status.Icon(), f.Status.Label(), f.Title, f.Detail), &e)
		if f.Fix == nil || e.err != nil {
			continue
		}
		cb, err := walk.NewCheckBox(rows)
		if err != nil {
			e.chk(err)
			continue
		}
		label := "Arreglar: " + f.Fix.Title
		if f.Fix.Delicate {
			label += "   (delicado: se confirma aparte)"
		}
		e.chk(cb.SetText(label))
		cb.SetChecked(f.Fix.Default)
		u.checks = append(u.checks, qrCheck{cb: cb, fix: f.Fix})
	}
	if e.err != nil {
		u.log("Aviso de pantalla: %v", e.err)
	}
}

func (u *qrUI) repairSelected() {
	if u.busy {
		return
	}
	var sel []*quick.Fix
	for _, c := range u.checks {
		if c.cb.Checked() {
			sel = append(sel, c.fix)
		}
	}
	if len(sel) == 0 {
		walk.MsgBox(u.mw, "Reparación rápida", "No hay ningún arreglo marcado.", walk.MsgBoxIconInformation)
		return
	}
	sort.SliceStable(sel, func(i, j int) bool { return sel[i].Order < sel[j].Order })
	if !u.confirm(sel) {
		u.log("Cancelado por el usuario antes de ejecutar.")
		return
	}
	before := u.before
	ctx := u.begin()
	go func() {
		results := u.sc.Execute(ctx, sel, u.log)
		u.log("Repitiendo la revisión para comparar antes y después…")
		after := u.sc.Scan(ctx, u.log)
		final := u.sc.FinalTest(ctx, u.log)
		u.mw.Synchronize(func() {
			u.log("===== Resultado =====")
			for _, r := range results {
				u.log("%s", r.Line())
			}
			u.log("===== Antes → Después =====")
			for _, l := range quick.Compare(before, after) {
				u.log("%s", l)
			}
			u.log("%s %s — %s: %s", final.Status.Icon(), final.Status.Label(), final.Title, final.Detail)
			u.log("No se reinició Windows. Si se quitó la variable temporal, cierre sesión o reinicie para que todos los programas dejen de usarla.")
			u.before = after
			u.showReport(after)
			u.end()
		})
	}()
}

// confirm abre UN solo diálogo con la lista exacta de cambios y la casilla «He leído y confirmo».
func (u *qrUI) confirm(fixes []*quick.Fix) bool {
	dlg, err := walk.NewDialog(u.mw)
	if err != nil {
		return false
	}
	defer dlg.Dispose()
	var e qrErr
	e.chk(dlg.SetTitle("Confirmar los cambios"))
	e.chk(dlg.SetLayout(walk.NewVBoxLayout()))
	e.chk(dlg.SetSize(walk.Size{Width: 760, Height: 600}))

	var b strings.Builder
	b.WriteString("Se hará exactamente esto, en este orden:\r\n\r\n")
	for i, f := range fixes {
		fmt.Fprintf(&b, "%d. %s\r\n", i+1, f.Title)
		for _, c := range f.Changes {
			fmt.Fprintf(&b, "    • %s\r\n", c)
		}
		b.WriteString("\r\n")
	}
	b.WriteString("No se reinstala SoftRestaurant, no se reinicia Windows y no se usa REPAIR_ALLOW_DATA_LOSS.")
	te, err := walk.NewTextEditWithStyle(dlg, win.WS_VSCROLL)
	e.chk(err)
	if err == nil {
		e.chk(te.SetReadOnly(true))
		e.chk(te.SetText(b.String()))
	}

	type extra struct {
		fix *quick.Fix
		le  *walk.LineEdit
		cb  *walk.CheckBox
	}
	var extras []extra
	for _, f := range fixes {
		if !f.Delicate || e.err != nil {
			continue
		}
		if f.TypeToConfirm != "" {
			u.newLabel(dlg, fmt.Sprintf("Para «%s» escriba el nombre de la base: %s", f.Title, f.TypeToConfirm), 9, true, &e)
			le, err := walk.NewLineEdit(dlg)
			e.chk(err)
			extras = append(extras, extra{fix: f, le: le})
			continue
		}
		cb, err := walk.NewCheckBox(dlg)
		e.chk(err)
		if err == nil {
			e.chk(cb.SetText("Confirmo además: " + f.Title))
		}
		extras = append(extras, extra{fix: f, cb: cb})
	}
	var chk *walk.CheckBox
	if e.err == nil {
		chk, err = walk.NewCheckBox(dlg)
		e.chk(err)
		if err == nil {
			e.chk(chk.SetText("He leído y confirmo"))
		}
	}
	row := u.newRow(dlg, &e)
	if e.err == nil {
		_, err := walk.NewHSpacer(row)
		e.chk(err)
	}
	accepted := false
	values := map[*quick.Fix]string{}
	okBtn := u.newButton(row, "Ejecutar", func() {
		for _, x := range extras {
			if x.le != nil {
				values[x.fix] = x.le.Text()
			}
		}
		accepted = true
		dlg.Accept()
	}, &e)
	u.newButton(row, "Cancelar", func() { dlg.Cancel() }, &e)
	if e.err != nil {
		return false
	}

	update := func() {
		ok := chk.Checked()
		for _, x := range extras {
			if x.le != nil && x.le.Text() != x.fix.TypeToConfirm {
				ok = false
			}
			if x.cb != nil && !x.cb.Checked() {
				ok = false
			}
		}
		okBtn.SetEnabled(ok)
	}
	chk.CheckedChanged().Attach(update)
	for _, x := range extras {
		if x.le != nil {
			x.le.TextChanged().Attach(update)
		}
		if x.cb != nil {
			x.cb.CheckedChanged().Attach(update)
		}
	}
	update()
	dlg.Run()
	if !accepted {
		return false
	}
	for f, v := range values {
		f.Confirmed = v
	}
	return true
}

func (u *qrUI) relaunchAdmin() {
	exe, err := os.Executable()
	if err != nil {
		walk.MsgBox(u.mw, "Reparación rápida", "No se encontró el ejecutable: "+err.Error(), walk.MsgBoxIconWarning)
		return
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	args, _ := windows.UTF16PtrFromString("--rapido")
	if err := windows.ShellExecute(0, verb, file, args, nil, windows.SW_SHOWNORMAL); err != nil {
		walk.MsgBox(u.mw, "Reparación rápida", "No se pudo reiniciar como administrador: "+err.Error(), walk.MsgBoxIconWarning)
		return
	}
	_ = u.mw.Close()
}