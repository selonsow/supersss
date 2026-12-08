# SuperSSS Cross-Compilation & Extension Packaging Script (Windows PowerShell 5.1+)
$ErrorActionPreference = "Stop"

$RootDir = Split-Path -Parent $PSScriptRoot
$DistDir = Join-Path $RootDir "dist"

if (-not (Test-Path $DistDir)) {
    New-Item -ItemType Directory -Path $DistDir | Out-Null
}

Push-Location $RootDir
try {
    $targets = @(
        @{ GOOS = "linux";   GOARCH = "amd64"; Out = "supersss-linux-amd64" },
        @{ GOOS = "linux";   GOARCH = "arm64"; Out = "supersss-linux-arm64" },
        @{ GOOS = "windows"; GOARCH = "amd64"; Out = "supersss-windows-amd64.exe" }
    )

    foreach ($t in $targets) {
        $outPath = Join-Path $DistDir $t.Out
        Write-Host "Building $($t.Out) ($($t.GOOS)/$($t.GOARCH))..." -ForegroundColor Cyan
        $env:CGO_ENABLED = "0"
        $env:GOOS = $t.GOOS
        $env:GOARCH = $t.GOARCH
        & go build -trimpath -ldflags="-s -w" -o $outPath ./cmd/supersss
        if ($LASTEXITCODE -ne 0) {
            throw "Build failed for $($t.Out)"
        }
    }

    # Reset Go env
    Remove-Item Env:\GOOS -ErrorAction SilentlyContinue
    Remove-Item Env:\GOARCH -ErrorAction SilentlyContinue
    Remove-Item Env:\CGO_ENABLED -ErrorAction SilentlyContinue

    # Package Browser Grabber Extension (.zip)
    $extZip = Join-Path $DistDir "supersss-grabber-extension.zip"
    if (Test-Path $extZip) { Remove-Item $extZip -Force }

    Write-Host "Packaging supersss-grabber-extension.zip..." -ForegroundColor Cyan
    $stage = Join-Path $env:TEMP ("supersss-ext-pkg-" + [guid]::NewGuid().ToString("N"))
    $stageSub = Join-Path $stage "supersss-grabber"
    New-Item -ItemType Directory -Path $stageSub -Force | Out-Null
    Copy-Item -Path (Join-Path $RootDir "extensions\browser\*") -Destination $stageSub -Recurse -Force
    Compress-Archive -Path $stageSub -DestinationPath $extZip -CompressionLevel Optimal
    Remove-Item $stage -Recurse -Force

    Write-Host "`nArtifacts ready in ${DistDir}:" -ForegroundColor Green
    Get-ChildItem $DistDir | Format-Table Name, @{Label="Size (MB)"; Expression={[math]::Round($_.Length / 1MB, 2)}}, LastWriteTime -AutoSize
}
finally {
    Pop-Location
}
