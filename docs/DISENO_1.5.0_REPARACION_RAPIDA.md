# Reparador de SoftRestaurant 11 — Diseño v1.5.0 «Reparación rápida»

Desarrollado por SoftGala. La versión se muestra en la cabecera junto al botón «Actualizar versión».

## 1. Objetivo
Repetir en dos clics lo que se hizo a mano en DESKTOP-745OMCJ el 11 y 12/12/2026, y reparar **solo**
lo que el diagnóstico demuestre que falla.

## 2. Nueva pantalla principal
1. Un botón grande: **«Revisar el equipo»** (solo lee).
2. Una lista de resultados con icono y texto, para que no dependa solo del color:
   `✔ Correcto`, `⚠ Aviso`, `✖ Problema`. Cada problema muestra una frase simple y su arreglo.
3. Los arreglos seguros vienen marcados. Los delicados vienen sin marcar y piden una confirmación extra.
4. Un botón: **«Reparar lo seleccionado»**. Abre **un solo** diálogo con la lista exacta de cambios
   y la casilla «He leído y confirmo».
5. Al terminar, el programa repite las pruebas y muestra el resultado de **antes y después**.
6. Las pestañas actuales pasan a «Modo avanzado» (un enlace pequeño) sin cambiar su lógica.

Si falta permiso de administrador, arriba de la lista aparece «Para reparar necesito permisos de
administrador» con el botón «Reiniciar como administrador».

## 3. Detectores (en este orden) y su arreglo

| # | Detector (solo lectura) | Prueba de evidencia | Arreglo | ¿Marcado por defecto? |
|---|---|---|---|---|
| 1 | Caché NGEN de .NET dañada (32 y 64 bits) | En un **proceso hijo** se ejecuta `SysWOW64` y `System32\WindowsPowerShell\v1.0\powershell.exe -NoProfile -Command "[Environment]::Version"`, una vez normal y otra con `COMPlus_ZapDisable=1` solo en el entorno del hijo. Falla normal (0xC0000005) y funciona con la variable ⇒ problema. Más los eventos 1000/1023 de `clr.dll` 0xc0000005. | `Framework\v4.0.30319\ngen.exe update` y `Framework64\v4.0.30319\ngen.exe update`, **con un entorno limpio de todas las variables `COMPlus_*`**. Sin `/force`. Luego se repite la prueba. | Sí |
| 2 | Variable temporal `COMPlus_ZapDisable` olvidada (HKCU o HKLM `Environment`) | Lectura del registro | Respaldo `.reg` y después se borra la variable. **Solo si la prueba 1 ya pasa sin la variable.** | Sí, condicionado |
| 3 | Servicio `MSSQL$NATIONALSOFT` detenido | SCM | Iniciar el servicio (tiempo límite de 60 s) | Sí |
| 3b | Inicio del servicio que no es automático | SCM | Cambiar a Automático | No |
| 4 | Base `softrestaurant11` no `ONLINE` | `sys.databases` y `sys.master_files`, y si los `.mdf`/`.ldf` existen en disco | Ver la tabla 3.1 | — |
| 5 | Sin respaldo verificado en las últimas 24 h | `msdb.backupset` y archivos `.bak` | Crear un respaldo `COPY_ONLY, CHECKSUM` en `C:\SoftGalaRespaldos\SoftRestaurant11` (se crea la carpeta con permiso solo para la cuenta del servicio) y `RESTORE VERIFYONLY` | Sí. Se hace **antes** de cualquier cambio en SQL |
| 6 | Programas no oficiales («Activador», «FIX») en Descargas | Nombre de archivo | **Solo un aviso.** No se borra nada | — |
| 7 | Prueba final | Abrir SoftRestaurant y observar 30 s y sus eventos nuevos | — | Siempre |

### 3.1 Base de datos (detector 4)
- `SINGLE_USER` con los archivos presentes ⇒ `ALTER DATABASE ... SET MULTI_USER` (sin marcar, se confirma aparte).
- `RECOVERY_PENDING`/`SUSPECT` con **los archivos presentes** ⇒ **no se repara**. Se genera el ZIP de soporte.
- `RECOVERY_PENDING` con **los `.mdf` y `.ldf` ausentes** (el caso real tras reinstalar) ⇒ se ofrece
  **«Restaurar desde el respaldo verificado más reciente»**:
  - Busca en: `C:\SoftGalaRespaldos\SoftRestaurant11`, `C:\Users\Public\Documents\EnlaceMovil\Respaldos`,
    el directorio de respaldos de la instancia y `msdb.backupset`.
  - Antes de ofrecerlo ejecuta `RESTORE VERIFYONLY` y `RESTORE FILELISTONLY` (para el `MOVE`).
  - Nunca viene marcado. Muestra la fecha del respaldo y el aviso: «Se perderá lo registrado después de
    <fecha>». Para confirmar hay que **escribir el nombre de la base**.
  - Comando: `RESTORE DATABASE ... WITH REPLACE, CHECKSUM, MOVE ...`, después `SET MULTI_USER`,
    `DBCC CHECKDB WITH NO_INFOMSGS` (sin reparar) y un respaldo nuevo verificado.
  - **Salvaguarda:** si en el momento de ejecutar aparece cualquier archivo de destino, se cancela.
    Así `REPLACE` solo reemplaza el registro vacío y nunca sobrescribe datos. Esta es la única excepción
    a la regla «no sobrescribir bases», y se documenta en el README.

## 4. Lo que la Reparación rápida NO hace
- No reinstala SoftRestaurant: una reinstalación fue lo que dejó la base sin archivos.
- No repite DISM en línea si ya falló con 0x800F081F; lo sugiere con medio de instalación en Modo avanzado.
- No toca Windows Installer sin evidencia, ni cuentas, firewall, directivas ni .NET 2.0/3.5.
- No reinicia Windows. Solo lo recomienda al final.
- No usa `REPAIR_ALLOW_DATA_LOSS`.

## 5. Lecciones del caso real que el código debe incluir
- La herramienta no carga .NET. Las pruebas de .NET y las consultas que fallen se hacen siempre en procesos hijos.
- NGEN falla con 0x80131F06 si hereda `COMPlus_ZapDisable` ⇒ hay que limpiar el entorno del hijo.
- NGEN de 32 bits puede mostrar fallos de `mscorwks` (.NET 2.0): es un aviso y no impide dar el paso por bueno si .NET 4 pasa la prueba.
- `softrestaurant.exe` pide elevación: la prueba final requiere que la app ya sea administradora.

## 6. Implementación (sesión normal en la PC del proyecto)
- Nuevo paquete `internal/quick/` con `detect.go`, `fix_ngen.go`, `fix_sql.go`, `plan.go` y pruebas que simulen
  los códigos de salida y los estados de la base.
- `main.go`: nueva pantalla principal y «Modo avanzado» con las pestañas actuales.
- Registrar cada paso en `acciones.log`. Cancelación segura entre pasos.
- Versión 1.5.0 en `main.go`, `winres.json` y README. Capturas en modo claro y oscuro, y aprobación del usuario antes de publicar.
- Probarlo primero en DESKTOP-745OMCJ: allí todos los detectores deben salir en `✔`.