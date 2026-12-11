# Reparador de SoftRestaurant 11

Versión 1.3.0 · **Desarrollado por SoftGala**

Herramienta de Windows que **diagnostica** (solo lectura) y, por separado, **repara paso a paso** (con confirmación) un equipo donde SoftRestaurant 11 no abre.

> La herramienta nunca afirma que la causa esté resuelta. Muestra evidencia y pide probar la apertura de SoftRestaurant y repetir el diagnóstico después de cada reparación.

---

## 1. Diseño y dependencias elegidas

| Decisión | Motivo |
|---|---|
| **Go + Win32 nativo (`lxn/walk`)**, un solo `.exe` | No usa .NET Framework, así que no depende de `clr.dll`, que es lo que falla en el equipo (0xc0000005 / .NET Runtime 1023, 80131506). |
| **No usa PowerShell ni WMI** | PowerShell 5.1 se ejecuta sobre .NET y cargaría el mismo `clr.dll`. |
| **No usa runtimes de Visual C++** (`CGO_ENABLED=0`) | El `.exe` no importa estáticamente ninguna DLL. Las del sistema (kernel32, advapi32, comctl32, wevtapi…) se cargan en tiempo de ejecución y vienen con Windows 10 1809. |
| Manifiesto `asInvoker` + Common Controls v6 + DPI | El diagnóstico funciona sin permisos de administrador. Las reparaciones usan el botón «Reiniciar como administrador» (UAC). |
| Dos binarios: **x64** y **x86** | El x86 funciona también en un Windows 10 1809 de 32 bits. La herramienta corrige la redirección WOW64 (Sysnative y vistas de registro de 32 y 64 bits). |

**No se instala ningún runtime en el equipo del cliente.** Se copia el `.exe` y se ejecuta.

### APIs nativas por área (diagnóstico de solo lectura)
- Windows: `RtlGetVersion`, `IsWow64Process2` y el registro `HKLM\...\Windows NT\CurrentVersion`.
- SoftRestaurant: claves Uninstall (32 y 64 bits), `GetFileVersionInfo`, `WinVerifyTrust` (firma) y análisis PE propio. El análisis lee la arquitectura, si es .NET y qué CLR pide, y qué DLL importa (también en ejecutables empaquetados). Comprueba qué DLL no se encuentran y revisa hasta 400 DLL/EXE de la carpeta del programa.
- SQL Server: Administrador de servicios con acceso mínimo (`SERVICE_QUERY_*`) y registro de la instancia (`Instance Names\SQL`, `Setup`, `Parameters` → ERRORLOG). Se conecta en solo lectura con `go-mssqldb` (autenticación de Windows, memoria compartida o canalizaciones con nombre) a `sys.databases`, `sys.master_files` y `msdb.backupset`.
- Dependencias: Visual C++ 2005–2022 x86/x64 (Programas instalados + versiones de DLL en System32/SysWOW64) y .NET 2.0/3.5/4.x (`Release`, versión de `clr.dll` de 32 y 64 bits). Se informan **sin asumir que todas sean necesarias**.
- Eventos: `wevtapi.dll` (`EvtQuery`/`EvtFormatMessage`) en Application (Application Error, Application Hang, .NET Runtime, MsiInstaller, SideBySide, WER, MSSQL$NATIONALSOFT) y System (Service Control Manager), últimos 30 días.
- Permisos: `GetNamedSecurityInfo` en las carpetas de datos, del registro de transacciones, de respaldo, de las rutas de respaldo que fallaron y de SoftRestaurant. Estima si el servicio SQL puede escribir en ellas.

### Reparaciones (cada una en su propio paso)
| Paso | Disponible solo si | Qué cambia |
|---|---|---|
| Iniciar servicio SQL | el servicio está detenido | Solo su estado (StartService). |
| Inicio Automático | el inicio no es Automático | Tipo de inicio → Automático (nada más). |
| Carpeta de respaldo | siempre | Crea la carpeta y da «Modificar» **solo** a `NT SERVICE\MSSQL$NATIONALSOFT` en esa carpeta. Rechaza Documentos, perfiles, raíz de unidad, Windows y Archivos de programa. |
| Verificar respaldo existente | hay conexión y un .bak existente | Nada (`RESTORE VERIFYONLY`). |
| Respaldo nuevo verificado | hay conexión, la base existe y hay carpeta configurada | Archivo **nuevo** `COPY_ONLY, CHECKSUM` + `RESTORE VERIFYONLY`. |
| Instalar o reparar Visual C++ | el análisis PE encontró una DLL faltante de ese paquete | Descarga oficial de Microsoft. Se ejecuta **solo si la firma Authenticode es válida y de Microsoft**. |
| .NET Framework | SoftRestaurant usa .NET **y** hay eventos de fallo de .NET | Solo abre las páginas oficiales de Microsoft. No instala nada por su cuenta. |
| DISM / SFC | opcional | `Dism /Online /Cleanup-Image /RestoreHealth` y `sfc /scannow`. La salida y el extracto `[SR]` de CBS.log se guardan. |
| Reparar SoftRestaurant (MSI) | es MSI **y** hay evidencia (ejecutable o DLL propia faltante, o errores de MsiInstaller) | Copia antes los `.config/.ini/.xml/.json` y después ejecuta `msiexec /fomus {ProductCode}`. **Exige un respaldo verificado.** |

### Protección de datos (reglas fijas del código)
- Nunca borra, recrea, adjunta, separa, restaura ni sobrescribe bases de datos. Nunca ejecuta `REPAIR_ALLOW_DATA_LOSS`.
- No cambia cuentas de servicio, firewall, directivas ni el registro.
- Los informes, los ZIP y los respaldos se crean con `O_EXCL`: nunca sobrescriben un archivo.
- Las contraseñas, tokens, `Bearer`, JWT y `-P` de sqlcmd se reemplazan por `[OCULTO]` en el informe y en el ZIP. El ZIP no incluye bases de datos ni archivos de configuración de SoftRestaurant.
- Cada acción queda en `%LOCALAPPDATA%\SoftGala\ReparadorSR11\acciones.log`.
- Cancelación: diagnóstico y pasos con un `context` cancelable. Si se cierra la ventana con una tarea en curso, primero se pide confirmación.

### Diseño visual (modo claro / modo oscuro)
- Colores: azul (`#0B4F8A` claro, `#1565C0` oscuro), blanco `#FFFFFF`, negro `#121212`; contornos naranjas (`#E65100` claro, `#FF7A00` oscuro) en tarjetas, foco y pestaña activa.
- Contraste comprobado según WCAG AA: texto ≥ 4,5:1 y contornos ≥ 3:1 (valores en `internal/theme/theme.go`).
- Por omisión sigue el tema de Windows (`AppsUseLightTheme`). El botón «Modo claro / Modo oscuro» de la cabecera lo cambia al momento y lo guarda en `config.json` (`"tema"`).
- Botones, pestañas y casilla se dibujan con la propia herramienta porque los controles nativos no aceptan colores. Los mensajes emergentes de Windows (MessageBox) conservan el estilo del sistema.
- Barra de título oscura con `DwmSetWindowAttribute` (atributo 19 en 1809, 20 en versiones posteriores). Si Windows no lo admite, la barra queda clara y la herramienta funciona igual.

---

## 2. Estructura

```
main.go                      Interfaz (pestañas Diagnosticar / Reparar / Registro)
ui.go                        Capa visual: botones, pestañas, casilla y tarjetas dibujadas
internal/theme/              Paletas claro/oscuro, barra de título (dwmapi) y uxtheme
internal/diag/               Diagnóstico SOLO LECTURA + informe + ZIP
  system.go softrestaurant.go pe.go sqlserver.go deps.go catalog.go
  events.go sqllog.go perms.go run.go report.go report_test.go
internal/repair/             Acciones que modifican (con vista previa)
  actions.go act_sql.go act_system.go runproc.go config.go update.go
internal/winutil/            Llamadas nativas (admin, registro, firma, versión)
internal/applog/             Registro de acciones
winres/winres.json           Manifiesto y versión del .exe
build.ps1                    Compilación reproducible
```

## 3. Compilar

1. Instalar Go 1.27.5 o posterior desde https://go.dev/dl/ (es la versión que pide `go.mod`; con una versión anterior, Go descarga sola la correcta). Solo se necesita en el equipo de desarrollo; el `.exe` resultante funciona en Windows 10 1809.
2. `powershell -ExecutionPolicy Bypass -File .\build.ps1`
3. Resultado: `dist\ReparadorSR11_x64.exe`, `dist\ReparadorSR11_x86.exe` y `dist\SHA256SUMS.txt`.

Publicación: `build.ps1` genera en `dist\` los dos `.exe`, `SHA256SUMS.txt`, `version_x64.json` y `version_x86.json` (versión, URL y SHA-256). Se suben como Release de GitHub con `gh release create vX.Y.Z dist\* --title ...` en https://github.com/xavisystem4-lab/reparador-softrestaurant11/releases. «Actualizar versión» consulta `releases/latest/download/version_<arch>.json`, descarga la versión nueva con otro nombre, comprueba el SHA-256 y no reemplaza nada automáticamente. Opcional: firmar los `.exe` con el certificado de SoftGala (`signtool sign /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 ...`) antes de calcular los SHA-256.

Modo sin ventana para soporte: `ReparadorSR11_x64.exe --exportar C:\Temp\informe.txt`.

## 4. Probar en Windows 10 1809 (compilación 17763)

1. Copiar `ReparadorSR11_x64.exe` (o `_x86` si Windows es de 32 bits) a `C:\SoftGala\`. No hace falta instalar nada.
2. Abrirlo **sin** administrador → «Iniciar diagnóstico». Comprobar:
   - Windows 1809 / 17763 y su arquitectura.
   - Ruta, versión y firma de SoftRestaurant, y si hay DLL faltantes.
   - El servicio `MSSQL$NATIONALSOFT` con su estado, tipo de inicio, ejecutable y códigos 1053/2186 si los hay.
   - Eventos con fecha, origen, Id y mensaje (Application Error con clr.dll, .NET Runtime 1023).
   - La sección «Permisos», con la ruta de Documentos que falló como «No».
3. «Reiniciar como administrador» → el diagnóstico se repite solo y ahora incluye el ERRORLOG de SQL.
4. «Probar apertura de SoftRestaurant» → registra si el proceso se cerró, su código (p. ej. 0xC0000005) y los eventos nuevos. Es la evidencia de antes.
5. Reparar, en orden y solo lo que se ofrezca:
   1. Iniciar el servicio SQL, si está detenido.
   2. Configurar la carpeta de respaldo (p. ej. `C:\SoftGalaRespaldos\SoftRestaurant11`).
   3. Crear un respaldo nuevo y verificado.
   4. Solo si se ofrece por evidencia: Visual C++, DISM, SFC y la reparación MSI.
6. Después de cada paso: «Probar apertura» y repetir el diagnóstico. Solo se considera resuelto si se **observa** que SoftRestaurant abre.
7. Si no se determina la causa: «Crear paquete para soporte (ZIP)» y enviarlo.

Pruebas negativas recomendadas:
- Cancelar el diagnóstico a la mitad.
- Intentar elegir Documentos como carpeta de respaldo: debe rechazarse.
- Guardar el informe con el nombre de un archivo existente: no debe sobrescribirlo.
- Desconectar Internet durante la instalación de Visual C++: debe fallar sin ejecutar nada.
