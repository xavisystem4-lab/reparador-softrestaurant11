# Compila Reparador de SoftRestaurant 11 (x64 y x86) — Desarrollado por SoftGala
# Uso:  powershell -ExecutionPolicy Bypass -File .\build.ps1
# Requiere Go (https://go.dev/dl/). La versión se toma de main.go (const Version).
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot

$go = (Get-Command go -ErrorAction SilentlyContinue).Source
if (-not $go) {
    $local = Join-Path $env:USERPROFILE 'sdk\go\bin\go.exe'
    if (Test-Path $local) { $go = $local } else { throw 'No se encontró Go. Instálelo desde https://go.dev/dl/' }
}
& $go version

# Recursos de Windows (manifiesto con Common Controls v6, asInvoker, DPI; información de versión)
& $go run github.com/tc-hib/go-winres@v0.3.3 make --arch amd64,386
if ($LASTEXITCODE -ne 0) { throw 'go-winres falló' }

& $go vet ./...
if ($LASTEXITCODE -ne 0) { throw 'go vet encontró problemas' }
& $go test ./internal/...
if ($LASTEXITCODE -ne 0) { throw 'Las pruebas fallaron' }

New-Item -ItemType Directory -Force dist | Out-Null
$env:GOOS = 'windows'
$env:CGO_ENABLED = '0'
foreach ($a in @(@{arch='amd64'; name='ReparadorSR11_x64.exe'}, @{arch='386'; name='ReparadorSR11_x86.exe'})) {
    $env:GOARCH = $a.arch
    & $go build -trimpath -ldflags '-s -w -H windowsgui' -o (Join-Path 'dist' $a.name) .
    if ($LASTEXITCODE -ne 0) { throw "Falló la compilación $($a.arch)" }
}
Remove-Item Env:GOARCH, Env:GOOS, Env:CGO_ENABLED -ErrorAction SilentlyContinue

Get-ChildItem dist\*.exe | ForEach-Object {
    $h = (Get-FileHash $_.FullName -Algorithm SHA256).Hash
    '{0}  {1}  {2:N1} MB' -f $h, $_.Name, ($_.Length / 1MB)
} | Tee-Object -FilePath dist\SHA256SUMS.txt

# Manifiestos para «Actualizar versión» (uno por arquitectura)
$ver = ([regex]::Match((Get-Content main.go -Raw), 'const Version = "([^"]+)"')).Groups[1].Value
$base = "https://github.com/xavisystem4-lab/reparador-softrestaurant11/releases/download/v$ver"
foreach ($m in @(@{a='x64'; f='ReparadorSR11_x64.exe'}, @{a='x86'; f='ReparadorSR11_x86.exe'})) {
    $h = (Get-FileHash (Join-Path 'dist' $m.f) -Algorithm SHA256).Hash.ToLower()
    $j = [ordered]@{ version = $ver; url = "$base/$($m.f)"; sha256 = $h; notas = "Reparador de SoftRestaurant 11 v$ver - Desarrollado por SoftGala" } | ConvertTo-Json
    [IO.File]::WriteAllText((Join-Path $PWD "dist\version_$($m.a).json"), $j, (New-Object Text.UTF8Encoding $false))
}
"Versión $ver lista en dist\"