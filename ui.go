// Capa visual: tema claro/oscuro (azul, blanco, negro y contornos naranjas).
//
// walk no colorea los controles nativos de Windows (botones, pestañas, casillas),
// así que los botones y las pestañas se dibujan aquí con CustomWidget, y las
// tarjetas con contorno naranja son dos Composite anidados (sin parpadeo en 1809).
package main

import (
	"sync"
	"syscall"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"

	"softgala/reparador-sr11/internal/applog"

	"softgala/reparador-sr11/internal/theme"
)

// pal es la paleta activa; todo el dibujo la consulta al pintar.
var pal = theme.Light

func col(c theme.RGB) walk.Color { return walk.Color(c) }

var brushCache = map[theme.RGB]*walk.SolidColorBrush{}

func brush(c theme.RGB) *walk.SolidColorBrush {
	if b, ok := brushCache[c]; ok {
		return b
	}
	b, _ := walk.NewSolidColorBrush(col(c))
	brushCache[c] = b
	return b
}

// headerMuted: texto secundario sobre la banda azul (contraste ≥ 5:1 en ambos modos).
var headerMuted = theme.Hex(0xC9, 0xDD, 0xF2)

// ---------- Roles visuales ----------

type role int

const (
	roleInherit role = iota
	roleBg           // fondo de ventana
	roleSurface      // interior de tarjeta
	roleHeader       // banda superior azul
	roleAccent       // naranja (contorno de tarjeta / línea)
	roleLine         // separador neutro
	roleMuted        // texto secundario
	roleBrand        // texto destacado en azul («Desarrollado por SoftGala»)
)

var (
	roles   = map[walk.Window]role{}
	pending []func() // se resuelven después de Create(), cuando ya existen los punteros
)

func resolvePending() {
	for _, f := range pending {
		f()
	}
	pending = nil
}

func tagComposite(pp **walk.Composite, r role) {
	pending = append(pending, func() {
		if *pp != nil {
			roles[*pp] = r
		}
	})
}

// box crea un Composite con rol visual.
func box(r role, layout Layout, children ...Widget) Composite {
	p := new(*walk.Composite)
	tagComposite(p, r)
	return Composite{AssignTo: p, Layout: layout, Children: children}
}

// card: tarjeta con contorno naranja de 2 px y relleno «Surface».
func card(stretch int, children ...Widget) Widget {
	inner := box(roleSurface, VBox{Margins: Margins{Left: 12, Top: 10, Right: 12, Bottom: 10}, Spacing: 6}, children...)
	outer := box(roleAccent, VBox{Margins: Margins{Left: 2, Top: 2, Right: 2, Bottom: 2}}, inner)
	outer.StretchFactor = stretch
	return outer
}

// frame: contorno naranja directo alrededor de un control que llena el espacio
// (cuadros de texto, lista y divisor).
func frame(stretch int, w Widget) Widget {
	outer := box(roleAccent, VBox{Margins: Margins{Left: 2, Top: 2, Right: 2, Bottom: 2}}, w)
	outer.StretchFactor = stretch
	return outer
}

// hline: línea horizontal (naranja o neutra) de alto fijo.
func hline(r role, h int) Widget {
	c := box(r, HBox{MarginsZero: true})
	c.MinSize, c.MaxSize = Size{Height: h}, Size{Width: 100000, Height: h}
	return c
}

func label(text string, r role, assign **walk.Label, font *Font) Widget {
	p := assign
	if p == nil {
		p = new(*walk.Label)
	}
	pending = append(pending, func() {
		if *p != nil && r != roleInherit {
			roles[*p] = r
		}
	})
	l := Label{AssignTo: p, Text: text}
	if font != nil {
		l.Font = *font
	}
	return l
}

// ---------- Botón dibujado ----------

type btnKind int

const (
	btnPrimary   btnKind = iota // azul relleno: acción principal
	btnSecondary                // superficie con borde neutro
	btnHeader                   // contorno blanco sobre la banda azul
	btnTab                      // pestaña: subrayado naranja si está activa
	btnCheck                    // casilla de verificación con texto
)

type fbtn struct {
	cw       *flatWidget
	text     string
	kind     btnKind
	pressed  bool
	checked  bool
	onCheck  func(bool)
	selected bool
	onClick  func()
}

var createdTabs []*fbtn

var boldFont, _ = walk.NewFont("Segoe UI", 10, walk.FontBold)

func button(text string, kind btnKind, enabled bool, assign **fbtn, onClick func()) Widget {
	b := &fbtn{text: text, kind: kind, onClick: onClick}
	if assign != nil {
		*assign = b
	}
	if kind == btnTab {
		createdTabs = append(createdTabs, b)
	}
	return flatDecl{b: b, enabled: enabled}
}

// flatDecl es el equivalente declarativo del botón dibujado.
type flatDecl struct {
	b       *fbtn
	enabled bool
}

func (d flatDecl) Create(builder *Builder) error {
	w, err := newFlatWidget(builder.Parent(), d.b)
	if err != nil {
		return err
	}
	d.b.cw = w
	w.SetEnabled(d.enabled)
	w.MouseDown().Attach(d.b.mouseDown)
	w.MouseUp().Attach(d.b.mouseUp)
	w.KeyDown().Attach(d.b.keyDown)
	w.SetCursor(walk.CursorHand())
	w.FocusedChanged().Attach(func() { w.Invalidate() })
	d.b.resize()
	return nil
}

// flatWidget: control propio con tamaño fijo. El CustomWidget de walk siempre
// ocupa todo el espacio disponible; este informa su tamaño ideal al diseño.
type flatWidget struct {
	walk.WidgetBase
	b *fbtn
}

const flatClass = "SoftGala_FlatButton"

var flatOnce sync.Once

func newFlatWidget(parent walk.Container, b *fbtn) (*flatWidget, error) {
	flatOnce.Do(func() { walk.MustRegisterWindowClass(flatClass) })
	w := &flatWidget{b: b}
	if err := walk.InitWidget(w, parent, flatClass, win.WS_VISIBLE|win.WS_TABSTOP, 0); err != nil {
		return nil, err
	}
	return w, nil
}

type fixedItem struct {
	walk.LayoutItemBase
	size walk.Size // píxeles reales
}

func (*fixedItem) LayoutFlags() walk.LayoutFlags { return 0 }
func (f *fixedItem) IdealSize() walk.Size        { return f.size }
func (f *fixedItem) MinSize() walk.Size          { return f.size }

func (w *flatWidget) CreateLayoutItem(ctx *walk.LayoutContext) walk.LayoutItem {
	return &fixedItem{size: walk.SizeFrom96DPI(w.b.size96(), ctx.DPI())}
}

func (w *flatWidget) WndProc(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_PAINT:
		var ps win.PAINTSTRUCT
		hdc := win.BeginPaint(hwnd, &ps)
		r := w.ClientBoundsPixels()
		if r.Width > 0 && r.Height > 0 {
			// Doble búfer: se dibuja en un mapa de bits y se copia (sin parpadeo).
			if bmp, err := walk.NewBitmapForDPI(walk.Size{Width: r.Width, Height: r.Height}, w.DPI()); err == nil {
				if c, err := walk.NewCanvasFromImage(bmp); err == nil {
					w.b.paint(c, r)
					win.BitBlt(hdc, 0, 0, int32(r.Width), int32(r.Height), c.HDC(), 0, 0, win.SRCCOPY)
					c.Dispose()
				}
				bmp.Dispose()
			}
		}
		win.EndPaint(hwnd, &ps)
		return 0
	}
	return w.WidgetBase.WndProc(hwnd, msg, wp, lp)
}
func (b *fbtn) font() *walk.Font {
	if b.kind == btnTab && b.selected || b.kind == btnPrimary {
		return boldFont
	}
	if f := b.cw.Font(); f != nil {
		return f
	}
	return boldFont
}

func (b *fbtn) size96() walk.Size {
	h := 34
	if b.kind == btnTab {
		h = 40
	}
	if b.kind == btnCheck {
		return walk.Size{Width: textWidth96(b.text) + 56, Height: h}
	}
	return walk.Size{Width: textWidth96(b.text) + 36, Height: h}
}

// resize pide recalcular el diseño cuando cambia el texto.
func (b *fbtn) resize() {
	b.cw.RequestLayout()
}

func (b *fbtn) SetEnabled(v bool) { b.cw.SetEnabled(v); b.cw.Invalidate() }
func (b *fbtn) SetVisible(v bool) { b.cw.SetVisible(v) }
func (b *fbtn) SetText(t string)  { b.text = t; b.resize(); b.cw.Invalidate() }

func (b *fbtn) click() {
	if b.kind == btnCheck && b.cw.Enabled() {
		b.checked = !b.checked
		b.cw.Invalidate()
		if b.onCheck != nil {
			b.onCheck(b.checked)
		}
		return
	}
	if b.cw.Enabled() && b.onClick != nil {
		b.onClick()
	}
}

func (b *fbtn) mouseDown(x, y int, btn walk.MouseButton) {
	if btn != walk.LeftButton || !b.cw.Enabled() {
		return
	}
	b.pressed = true
	win.SetCapture(b.cw.Handle())
	b.cw.SetFocus()
	b.cw.Invalidate()
}

func (b *fbtn) mouseUp(x, y int, btn walk.MouseButton) {
	if !b.pressed {
		return
	}
	b.pressed = false
	win.ReleaseCapture()
	b.cw.Invalidate()
	r := b.cw.ClientBoundsPixels()
	if x >= 0 && y >= 0 && x < r.Width && y < r.Height {
		b.click()
	}
}

func (b *fbtn) keyDown(key walk.Key) {
	if key == walk.KeySpace || key == walk.KeyReturn {
		b.click()
	}
}

func parentBg(w walk.Widget) theme.RGB {
	if p := w.Parent(); p != nil {
		if sb, ok := p.AsWindowBase().Background().(*walk.SolidColorBrush); ok {
			return theme.RGB(sb.Color())
		}
	}
	return pal.Bg
}

func strokeRound(c *walk.Canvas, color theme.RGB, width int, r walk.Rectangle, round walk.Size) {
	p, err := walk.NewGeometricPen(walk.PenSolid|walk.PenInsideFrame, width, brush(color))
	if err != nil {
		return
	}
	defer p.Dispose()
	c.DrawRoundedRectanglePixels(p, r, round)
}

func (b *fbtn) paint(c *walk.Canvas, _ walk.Rectangle) error {
	r := b.cw.ClientBoundsPixels()
	dpi := b.cw.DPI()
	px := func(v int) int { return v * dpi / 96 }
	bg := parentBg(b.cw)
	c.FillRectanglePixels(brush(bg), r)
	en, focus := b.cw.Enabled(), b.cw.Focused()
	textFmt := walk.TextCenter | walk.TextVCenter | walk.TextSingleLine

	if b.kind == btnTab {
		fg := pal.Muted
		if b.selected {
			fg = pal.Text
			c.FillRectanglePixels(brush(pal.Accent), walk.Rectangle{X: px(6), Y: r.Height - px(4), Width: r.Width - px(12), Height: px(4)})
		}
		c.DrawTextPixels(b.text, b.font(), col(fg), walk.Rectangle{Width: r.Width, Height: r.Height - px(4)}, textFmt)
		if focus {
			strokeRound(c, pal.Accent, px(1), walk.Rectangle{X: px(2), Y: px(2), Width: r.Width - px(4), Height: r.Height - px(8)}, walk.Size{Width: px(6), Height: px(6)})
		}
		return nil
	}

	if b.kind == btnCheck {
		box := walk.Rectangle{X: px(4), Y: (r.Height - px(20)) / 2, Width: px(20), Height: px(20)}
		rr := walk.Size{Width: px(4), Height: px(4)}
		if b.checked {
			c.FillRoundedRectanglePixels(brush(pal.Primary), box, rr)
			strokeRound(c, pal.Primary, px(1), box, rr)
			c.DrawTextPixels("✓", boldFont, col(pal.OnPrimary), box, textFmt)
		} else {
			c.FillRoundedRectanglePixels(brush(pal.Surface), box, rr)
			strokeRound(c, pal.Text, px(2), box, rr)
		}
		c.DrawTextPixels(b.text, boldFont, col(pal.Text), walk.Rectangle{X: px(34), Width: r.Width - px(34), Height: r.Height}, walk.TextLeft|walk.TextVCenter|walk.TextSingleLine)
		if focus {
			strokeRound(c, pal.Accent, px(2), walk.Rectangle{Width: r.Width, Height: r.Height}, walk.Size{Width: px(6), Height: px(6)})
		}
		return nil
	}

	in := walk.Rectangle{X: px(1), Y: px(1), Width: r.Width - px(2), Height: r.Height - px(2)}
	round := walk.Size{Width: px(8), Height: px(8)}
	var fill, fg, border theme.RGB
	switch b.kind {
	case btnPrimary:
		fill, fg, border = pal.Primary, pal.OnPrimary, pal.Primary
		if b.pressed {
			fill = pal.PrimaryDown
		}
	case btnSecondary:
		fill, fg, border = pal.Surface, pal.Text, pal.Border
		if b.pressed {
			fill = pal.DisabledBg
		}
	case btnHeader:
		fill, fg, border = bg, pal.OnHeader, headerMuted
		if b.pressed {
			fill = pal.PrimaryDown
		}
	}
	if !en {
		fill, fg, border = pal.DisabledBg, pal.DisabledText, pal.DisabledBg
		if b.kind == btnHeader {
			fill, border = bg, pal.DisabledText
		}
	}
	c.FillRoundedRectanglePixels(brush(fill), in, round)
	strokeRound(c, border, px(1), in, round)
	if focus {
		// Foco con contorno naranja (visible con teclado y ratón).
		strokeRound(c, pal.Accent, px(2), in, round)
	}
	c.DrawTextPixels(b.text, b.font(), col(fg), r, textFmt)
	return nil
}

// ---------- Pestañas propias ----------

type tabBar struct {
	btns  []*fbtn
	pages []*walk.Composite
	cur   int
}

func (t *tabBar) sel(i int) {
	t.cur = i
	for j := range t.pages {
		t.pages[j].SetVisible(j == i)
		t.btns[j].selected = j == i
		t.btns[j].resize()
		t.btns[j].cw.Invalidate()
	}
}

// ---------- Lista de pasos (dibujada por la herramienta) ----------

type actStyler struct{ a *app }

func (s *actStyler) ItemHeightDependsOnWidth() bool { return false }
func (s *actStyler) DefaultItemHeight() int         { return s.h() }
func (s *actStyler) ItemHeight(int, int) int        { return s.h() }
func (s *actStyler) h() int {
	dpi := 96
	if s.a.actionsLB != nil {
		dpi = s.a.actionsLB.DPI()
	}
	return 30 * dpi / 96
}

func (s *actStyler) StyleItem(st *walk.ListItemStyle) {
	a, i := s.a, st.Index()
	if i < 0 || i >= len(a.actionItems) {
		return
	}
	px := func(v int) int { return v * a.actionsLB.DPI() / 96 }
	b, c := st.BoundsPixels(), st.Canvas()
	bg, fg := pal.Surface, pal.Text
	if i < len(a.actions) && !a.actions[i].Available {
		fg = pal.Muted
	}
	if i == a.actionsLB.CurrentIndex() {
		bg, fg = pal.Selection, pal.OnSelection
		c.FillRectanglePixels(brush(bg), b)
		c.FillRectanglePixels(brush(pal.Accent), walk.Rectangle{X: b.X, Y: b.Y, Width: px(5), Height: b.Height})
	} else {
		c.FillRectanglePixels(brush(bg), b)
	}
	tr := walk.Rectangle{X: b.X + px(12), Y: b.Y, Width: b.Width - px(16), Height: b.Height}
	c.DrawTextPixels(a.actionItems[i], a.actionsLB.Font(), col(fg), tr,
		walk.TextLeft|walk.TextVCenter|walk.TextSingleLine|walk.TextEndEllipsis)
}

// El área vacía de la lista se pinta con WM_CTLCOLORLISTBOX, que llega al
// contenedor padre; walk no lo atiende, así que se intercepta aquí.
var (
	origProcs  = map[win.HWND]uintptr{}
	ctlColorCB = syscall.NewCallback(func(hwnd win.HWND, msg uint32, wp, lp uintptr) uintptr {
		if msg == win.WM_CTLCOLORLISTBOX {
			win.SetTextColor(win.HDC(wp), win.COLORREF(pal.Text))
			win.SetBkColor(win.HDC(wp), win.COLORREF(pal.Surface))
			return theme.SolidBrush(pal.Surface)
		}
		return win.CallWindowProc(origProcs[hwnd], hwnd, msg, wp, lp)
	})
)

func hookListColors(parent win.HWND) {
	if _, ok := origProcs[parent]; ok || parent == 0 {
		return
	}
	origProcs[parent] = win.SetWindowLongPtr(parent, win.GWLP_WNDPROC, ctlColorCB)
}

// ---------- Aplicar el tema ----------

var prepared = map[win.HWND]bool{}

// flatten quita el borde 3D clásico (el contorno lo da la tarjeta naranja) y
// agrega margen interior al texto.
func flatten(w walk.Widget, edit bool) {
	h := w.Handle()
	if prepared[h] {
		return
	}
	prepared[h] = true
	ex := win.GetWindowLong(h, win.GWL_EXSTYLE)
	win.SetWindowLong(h, win.GWL_EXSTYLE, ex&^win.WS_EX_CLIENTEDGE)
	st := win.GetWindowLong(h, win.GWL_STYLE)
	win.SetWindowLong(h, win.GWL_STYLE, st&^win.WS_BORDER)
	win.SetWindowPos(h, 0, 0, 0, 0, 0, win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_NOZORDER|win.SWP_NOACTIVATE|win.SWP_FRAMECHANGED)
	if edit {
		win.SendMessage(h, win.EM_SETMARGINS, 3, uintptr(8|8<<16)) // EC_LEFTMARGIN|EC_RIGHTMARGIN
	}
}

func scrollTheme(w walk.Widget) {
	if pal.Dark {
		theme.SetControlTheme(uintptr(w.Handle()), "DarkMode_Explorer", false)
	} else {
		theme.SetControlTheme(uintptr(w.Handle()), "Explorer", false)
	}
}

func applyChildren(l *walk.WidgetList, bg, fg theme.RGB) {
	for i := 0; i < l.Len(); i++ {
		applyTree(l.At(i), bg, fg)
	}
}

func applyTree(w walk.Widget, bg, fg theme.RGB) {
	r := roles[w]
	switch x := w.(type) {
	case *walk.Composite:
		switch r {
		case roleBg:
			bg = pal.Bg
		case roleSurface:
			bg = pal.Surface
		case roleHeader:
			bg, fg = pal.Header, pal.OnHeader
		case roleAccent:
			bg = pal.Accent
		case roleLine:
			bg = pal.Border
		}
		x.SetBackground(brush(bg))
		applyChildren(x.Children(), bg, fg)
	case *walk.Splitter:
		x.SetBackground(brush(pal.Surface))
		hookListColors(x.Handle())
		applyChildren(x.Children(), pal.Surface, fg)
	case *walk.Label:
		c := fg
		switch r {
		case roleMuted:
			c = pal.Muted
			if fg == pal.OnHeader {
				c = headerMuted
			}
		case roleBrand:
			c = pal.Primary
			if pal.Dark {
				c = theme.Hex(0x64, 0xB5, 0xF6) // azul claro legible sobre negro (8,9:1)
			}
		}
		x.SetTextColor(col(c))
	case *walk.TextEdit:
		flatten(x, true)
		x.SetBackground(brush(pal.Surface))
		x.SetTextColor(col(pal.Text))
		scrollTheme(x)
	case *walk.ListBox:
		flatten(x, false)
		x.SetBackground(brush(pal.Surface))
		scrollTheme(x)
	case *walk.ProgressBar:
		h := x.Handle()
		theme.SetControlTheme(uintptr(h), "", true) // estilo clásico para poder colorearla
		bar := pal.Primary
		if pal.Dark {
			bar = pal.Selection
		}
		win.SendMessage(h, win.WM_USER+9, 0, uintptr(bar))  // PBM_SETBARCOLOR
		win.SendMessage(h, 0x2001, 0, uintptr(pal.Surface)) // PBM_SETBKCOLOR
	default:
		if sb, ok := w.(interface{ SetBackground(walk.Brush) }); ok {
			sb.SetBackground(brush(bg))
		}
	}
	w.Invalidate()
}

// applyForm aplica la paleta activa a una ventana o diálogo completo.
func applyForm(f walk.Form) {
	f.SetBackground(brush(pal.Bg))
	applyChildren(f.Children(), pal.Bg, pal.Text)
	if hr := theme.SetTitleBarDark(uintptr(f.Handle()), pal.Dark); hr != 0 {
		applog.Logf("Aviso: Windows no aplicó la barra de título del tema (HRESULT 0x%X)", uint32(hr))
	}
	win.RedrawWindow(f.Handle(), nil, 0, win.RDW_INVALIDATE|win.RDW_ERASE|win.RDW_ALLCHILDREN|win.RDW_FRAME)
}

var measureFont win.HFONT

// textWidth96 mide el texto con Segoe UI 10 pt negrita a 96 ppp (walk escala
// después según los ppp del monitor).
func textWidth96(s string) int {
	if measureFont == 0 {
		var lf win.LOGFONT
		lf.LfHeight = -13
		lf.LfWeight = 700
		lf.LfCharSet = win.DEFAULT_CHARSET
		copy(lf.LfFaceName[:], syscall.StringToUTF16("Segoe UI"))
		measureFont = win.CreateFontIndirect(&lf)
	}
	dc := win.GetDC(0)
	defer win.ReleaseDC(0, dc)
	old := win.SelectObject(dc, win.HGDIOBJ(measureFont))
	defer win.SelectObject(dc, old)
	u := syscall.StringToUTF16(s)
	var sz win.SIZE
	if !win.GetTextExtentPoint32(dc, &u[0], int32(len(u)-1), &sz) {
		return len([]rune(s)) * 8
	}
	return int(sz.CX)
}

// checkbox crea una casilla dibujada (la nativa ignora el color de texto en modo oscuro).
func checkbox(text string, assign **fbtn, onCheck func(bool)) Widget {
	b := &fbtn{text: text, kind: btnCheck, onCheck: onCheck}
	*assign = b
	return flatDecl{b: b, enabled: true}
}
