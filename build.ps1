param(
    [string]$Version = "0.1.0",
    [string]$Output = "dist\XChat.exe",
    [switch]$RegenerateResources
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location -LiteralPath $root

if ($RegenerateResources -or -not (Test-Path -LiteralPath "rsrc.syso")) {
    $rsrc = Get-Command rsrc -ErrorAction SilentlyContinue
    if (-not $rsrc) {
        $candidate = Join-Path (go env GOPATH) "bin\rsrc.exe"
        if (Test-Path -LiteralPath $candidate) {
            $rsrc = $candidate
        } else {
            Write-Host "rsrc not found, installing github.com/akavel/rsrc@v0.10.2 ..."
            go install github.com/akavel/rsrc@v0.10.2
            $rsrc = Join-Path (go env GOPATH) "bin\rsrc.exe"
        }
    } else {
        $rsrc = $rsrc.Source
    }
    & $rsrc -manifest app.manifest -ico assets\app.ico -o rsrc.syso
    if ($LASTEXITCODE -ne 0) { throw "rsrc failed" }
}

$outDir = Split-Path -Parent $Output
if ($outDir -and -not (Test-Path -LiteralPath $outDir)) {
    New-Item -ItemType Directory -Path $outDir | Out-Null
}

$env:CGO_ENABLED = "0"
$buildTime = (Get-Date).ToString("yyyy-MM-ddTHH:mm:sszzz")
go build -trimpath -ldflags "-s -w -H=windowsgui -X main.version=$Version -X main.buildTime=$buildTime" -o $Output .
if ($LASTEXITCODE -ne 0) { throw "go build failed" }

$item = Get-Item -LiteralPath $Output
Write-Host ("Built {0}  ({1:N1} MB)  version {2}  build {3}  SHA256 {4}" -f $item.FullName, ($item.Length / 1MB), $Version, $buildTime, (Get-FileHash -LiteralPath $Output -Algorithm SHA256).Hash)
