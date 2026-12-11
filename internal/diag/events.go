package diag

import (
	"context"
	"encoding/xml"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Lectura del Visor de eventos con wevtapi.dll (API nativa, sin PowerShell ni .NET).
var (
	modWevtapi                   = windows.NewLazySystemDLL("wevtapi.dll")
	procEvtQuery                 = modWevtapi.NewProc("EvtQuery")
	procEvtNext                  = modWevtapi.NewProc("EvtNext")
	procEvtRender                = modWevtapi.NewProc("EvtRender")
	procEvtClose                 = modWevtapi.NewProc("EvtClose")
	procEvtOpenPublisherMetadata = modWevtapi.NewProc("EvtOpenPublisherMetadata")
	procEvtFormatMessage         = modWevtapi.NewProc("EvtFormatMessage")
)

const (
	evtQueryChannelPath      = 0x1
	evtQueryReverseDirection = 0x200
	evtRenderEventXml        = 1
	evtFormatMessageEvent    = 1
	errNoMoreItems           = 259
	errInsufficientBuffer    = 122
)

type evtXML struct {
	System struct {
		Provider struct {
			Name string `xml:"Name,attr"`
		} `xml:"Provider"`
		EventID     uint32 `xml:"EventID"`
		Level       int    `xml:"Level"`
		TimeCreated struct {
			SystemTime string `xml:"SystemTime,attr"`
		} `xml:"TimeCreated"`
		Channel string `xml:"Channel"`
	} `xml:"System"`
	EventData struct {
		Data []string `xml:"Data"`
	} `xml:"EventData"`
}

// QueryEvents consulta un canal con una expresión XPath y devuelve hasta max eventos (más recientes primero).
func QueryEvents(ctx context.Context, channel, xpath string, max int) ([]EventRecord, error) {
	if err := procEvtQuery.Find(); err != nil {
		return nil, err
	}
	ch, _ := windows.UTF16PtrFromString(channel)
	q, _ := windows.UTF16PtrFromString(xpath)
	h, _, e := procEvtQuery.Call(0, uintptr(unsafe.Pointer(ch)), uintptr(unsafe.Pointer(q)), evtQueryChannelPath|evtQueryReverseDirection)
	if h == 0 {
		return nil, fmt.Errorf("EvtQuery(%s): %v", channel, e)
	}
	defer procEvtClose.Call(h)
	pubs := map[string]uintptr{}
	defer func() {
		for _, p := range pubs {
			if p != 0 {
				procEvtClose.Call(p)
			}
		}
	}()
	var out []EventRecord
	events := make([]uintptr, 32)
	for len(out) < max {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		var returned uint32
		r, _, e := procEvtNext.Call(h, uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])), 5000, 0, uintptr(unsafe.Pointer(&returned)))
		if r == 0 {
			if en, ok := e.(syscall.Errno); ok && en == errNoMoreItems {
				break
			}
			return out, fmt.Errorf("EvtNext: %v", e)
		}
		for i := 0; i < int(returned); i++ {
			ev := events[i]
			if len(out) < max {
				if rec, ok := renderEvent(ev, pubs); ok {
					out = append(out, rec)
				}
			}
			procEvtClose.Call(ev)
		}
	}
	return out, nil
}

func renderEvent(ev uintptr, pubs map[string]uintptr) (EventRecord, bool) {
	var used, props uint32
	procEvtRender.Call(0, ev, evtRenderEventXml, 0, 0, uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&props)))
	if used == 0 {
		return EventRecord{}, false
	}
	buf := make([]uint16, used/2+1)
	r, _, _ := procEvtRender.Call(0, ev, evtRenderEventXml, uintptr(len(buf)*2), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&props)))
	if r == 0 {
		return EventRecord{}, false
	}
	var x evtXML
	if err := xml.Unmarshal([]byte(windows.UTF16ToString(buf)), &x); err != nil {
		return EventRecord{}, false
	}
	rec := EventRecord{Provider: x.System.Provider.Name, ID: x.System.EventID & 0xFFFF, Channel: x.System.Channel, Level: levelName(x.System.Level)}
	rec.Time, _ = time.Parse(time.RFC3339Nano, x.System.TimeCreated.SystemTime)
	rec.Time = rec.Time.Local()

	pub, ok := pubs[rec.Provider]
	if !ok {
		p, _ := windows.UTF16PtrFromString(rec.Provider)
		pub, _, _ = procEvtOpenPublisherMetadata.Call(0, uintptr(unsafe.Pointer(p)), 0, 0, 0)
		pubs[rec.Provider] = pub
	}
	if pub != 0 {
		var n uint32
		procEvtFormatMessage.Call(pub, ev, 0, 0, 0, evtFormatMessageEvent, 0, 0, uintptr(unsafe.Pointer(&n)))
		if n > 0 && n < 1<<20 {
			mb := make([]uint16, n)
			if r, _, _ := procEvtFormatMessage.Call(pub, ev, 0, 0, 0, evtFormatMessageEvent, uintptr(n), uintptr(unsafe.Pointer(&mb[0])), uintptr(unsafe.Pointer(&n))); r != 0 {
				rec.Message = windows.UTF16ToString(mb)
			}
		}
	}
	if rec.Message == "" {
		rec.Message = strings.Join(x.EventData.Data, " | ")
	}
	rec.Message = compactSpaces(rec.Message)
	return rec, true
}

var spaceRe = regexp.MustCompile(`[ \t]*\r?\n[\s]*`)

func compactSpaces(s string) string {
	s = spaceRe.ReplaceAllString(strings.TrimSpace(s), " ⏎ ")
	if len(s) > 1500 {
		s = s[:1500] + "…"
	}
	return s
}

func levelName(l int) string {
	switch l {
	case 1:
		return "Crítico"
	case 2:
		return "Error"
	case 3:
		return "Advertencia"
	case 4, 0:
		return "Información"
	}
	return fmt.Sprint(l)
}

func timeFilter(days int) string {
	return fmt.Sprintf("TimeCreated[timediff(@SystemTime) <= %d]", int64(days)*24*3600*1000)
}

func collectEvents(ctx context.Context, r *Result) {
	sqlProv := ServiceName(r.Options.SQLInstance)
	appQuery := fmt.Sprintf(`*[System[Provider[@Name='Application Error' or @Name='Application Hang' or @Name='.NET Runtime' or @Name='MsiInstaller' or @Name='SideBySide' or @Name='Windows Error Reporting' or @Name='%s'] and %s]]`, sqlProv, timeFilter(r.Options.EventDays))
	app, err := QueryEvents(ctx, "Application", appQuery, 400)
	r.checkErr("Eventos de Aplicación", err)
	sysQuery := fmt.Sprintf(`*[System[Provider[@Name='Service Control Manager'] and (Level=1 or Level=2 or Level=3) and %s]]`, timeFilter(r.Options.EventDays))
	sys, err := QueryEvents(ctx, "System", sysQuery, 200)
	r.checkErr("Eventos de Sistema", err)

	exe := ""
	if r.SR.ExePath != "" {
		exe = strings.ToLower(baseName(r.SR.ExePath))
	}
	all := append(app, sys...)
	for i := range all {
		e := &all[i]
		m := strings.ToLower(e.Message)
		switch {
		case e.Provider == sqlProv:
			e.Relevant = e.Level == "Error" || e.Level == "Crítico" || e.Level == "Advertencia"
		case e.Provider == ".NET Runtime" && e.ID != 1023 && !(exe != "" && strings.Contains(m, exe)) && !strings.Contains(m, "softrestaurant"):
			e.Relevant = false // otras aplicaciones .NET del equipo
		case exe != "" && strings.Contains(m, exe):
			e.Relevant = true
		case strings.Contains(m, "softrestaurant") || strings.Contains(m, "soft restaurant") || strings.Contains(m, "national soft") || strings.Contains(m, "nationalsoft"):
			e.Relevant = true
		case e.Provider == ".NET Runtime" || e.Provider == "Application Error" && strings.Contains(m, "clr.dll"):
			e.Relevant = true
		case e.Provider == "Service Control Manager" && strings.Contains(m, "sql"):
			e.Relevant = true
		case e.Provider == "SideBySide":
			e.Relevant = true
		}
	}
	// Guardamos solo lo relevante más un contexto acotado de errores de MsiInstaller.
	for _, e := range all {
		if e.Relevant || e.Provider == "MsiInstaller" && e.Level != "Información" {
			r.Events = append(r.Events, e)
		}
	}
	sort.Slice(r.Events, func(i, j int) bool { return r.Events[i].Time.After(r.Events[j].Time) })
	if len(r.Events) > 300 {
		r.Events = r.Events[:300]
	}

	// Resumen de evidencia (sin presentar causas como confirmadas).
	var crashes, clr, net1023, scm int
	modules := map[string]int{}
	modRe := regexp.MustCompile(`(?i)(?:nombre del módulo con errores|faulting module name)\s*:\s*([^,⏎]+)`)
	for _, e := range r.Events {
		m := strings.ToLower(e.Message)
		if e.Provider == "Application Error" && e.ID == 1000 && (exe != "" && strings.Contains(m, exe) || strings.Contains(m, "softrestaurant")) {
			crashes++
			if mm := modRe.FindStringSubmatch(e.Message); mm != nil {
				modules[strings.TrimSpace(mm[1])]++
			}
			if strings.Contains(m, "clr.dll") {
				clr++
			}
		}
		if e.Provider == ".NET Runtime" && e.ID == 1023 {
			net1023++
		}
		if e.Provider == "Service Control Manager" && strings.Contains(m, strings.ToLower(r.Options.SQLInstance)) {
			scm++
		}
	}
	if crashes > 0 {
		var mods []string
		for k, v := range modules {
			mods = append(mods, fmt.Sprintf("%s (%d)", k, v))
		}
		sort.Strings(mods)
		adv := "Muestra que el programa se inicia y se cierra por un error; por sí solo no identifica la causa."
		if clr > 0 {
			adv = "El fallo ocurre dentro de clr.dll (motor de .NET). Eso indica que .NET se cargó; NO prueba que .NET esté dañado. " +
				"Causas posibles a comprobar: archivos de .NET o del sistema dañados (DISM/SFC), software que se inyecta en procesos .NET (antivirus, perfiladores), " +
				"o un archivo propio de SoftRestaurant dañado."
		}
		r.add(SevProblem, "Eventos", fmt.Sprintf("SoftRestaurant se cerró con error %d vez/veces en %d días", crashes, r.Options.EventDays),
			"Módulos con error: "+strings.Join(mods, ", "), adv)
	}
	if net1023 > 0 {
		r.add(SevWarn, "Eventos", fmt.Sprintf(".NET Runtime registró %d error(es) 1023", net1023),
			"El código 80131506 corresponde a un error interno del motor de ejecución de .NET (COR_E_EXECUTIONENGINE).",
			"Es evidencia de un fallo dentro de .NET, no de su causa. Vea los mensajes completos en la sección de eventos.")
	}
	if scm > 0 {
		r.add(SevWarn, "Eventos", fmt.Sprintf("El Administrador de servicios registró %d error(es)/aviso(s) del servicio SQL", scm), "Vea fecha y mensaje en la sección de eventos.", "")
	}
}

func baseName(p string) string {
	i := strings.LastIndexAny(p, `\/`)
	return p[i+1:]
}
