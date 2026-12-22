#Requires -Version 7.0
$ErrorActionPreference = 'Stop'

function Write-GSpotArchive([string]$Path, [System.Collections.IDictionary]$Files) {
    $stream = [IO.File]::Create($Path)
    try {
        $zip = [IO.Compression.ZipArchive]::new($stream, 'Create')
        try {
            foreach ($entry in $Files.GetEnumerator()) {
                [IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
                    $zip, $entry.Value, $entry.Key, [IO.Compression.CompressionLevel]::Optimal
                ) | Out-Null
            }
        } finally { $zip.Dispose() }
    } finally { $stream.Dispose() }
}

Push-Location -LiteralPath $PSScriptRoot
try {
    $dist = Join-Path $PSScriptRoot 'dist'
    $reader = Join-Path $dist 'capture'
    dotnet publish capture/Reader/GSpot.Capture.csproj -c Release -r win-x64 --self-contained false -p:PublishSingleFile=true -p:DebugType=None -o $reader
    if ($LASTEXITCODE) { throw 'Packet reader build failed' }

    go build -trimpath -ldflags="-H=windowsgui" -o dist/GSpot.exe ./cmd/gspot
    if ($LASTEXITCODE) { throw 'Tray app build failed' }

    $source = Join-Path $PSScriptRoot 'capture'
    $files = [ordered]@{}
    foreach ($file in Get-ChildItem -LiteralPath $source -File -Recurse | Sort-Object FullName) {
        $name = [IO.Path]::GetRelativePath($source, $file.FullName).Replace('\','/')
        if ($name -match '(^|/)(bin|obj)/') { continue }
        if ($name -match '\.(cs|csproj)$|/LICENSE$|^(README.md|Apache-2.0.txt)$') {
            $files[$name] = $file.FullName
        }
    }
    Write-GSpotArchive (Join-Path $reader 'Source.zip') $files
    $bundle = [ordered]@{
        'GSpot.exe'                 = Join-Path $dist 'GSpot.exe'
        'capture/GSpot.Capture.exe' = Join-Path $reader 'GSpot.Capture.exe'
        'capture/Source.zip'         = Join-Path $reader 'Source.zip'
        'README.md'                  = Join-Path $PSScriptRoot 'README.md'
        'THIRD_PARTY_NOTICES.txt'    = Join-Path $PSScriptRoot 'THIRD_PARTY_NOTICES.txt'
    }
    Write-GSpotArchive (Join-Path $dist 'GSpot-Albion-EU-Windows-x64.zip') $bundle
    $start = Join-Path $dist 'START HERE.txt'
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'START HERE.txt') -Destination $start -Force
    $bundle['START HERE.txt'] = $start
    Write-GSpotArchive (Join-Path $dist 'GSpot-Albion-EU-Quick-Start.zip') $bundle
} finally { Pop-Location }
