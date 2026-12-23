#Requires -Version 7.0
param(
    [string]$Version = 'dev',
    [string]$SigningKey
)
$ErrorActionPreference = 'Stop'

if ($Version -cne 'dev') {
    if ($Version -cnotmatch '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\z') {
        throw 'Use a stable version such as v0.2.1.'
    }
    if (!$SigningKey -or !(Test-Path -LiteralPath $SigningKey -PathType Leaf)) {
        throw 'A release needs -SigningKey with the path to the private GSpot .p8 file.'
    }
    $SigningKey = (Resolve-Path -LiteralPath $SigningKey).Path
} elseif ($SigningKey) {
    throw 'Specify -Version vX.Y.Z for a signed release.'
}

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
    if ($Version -ceq 'dev') { $dist = Join-Path $dist 'dev' }
    $reader = Join-Path $dist 'capture'
    dotnet publish capture/Reader/GSpot.Capture.csproj -c Release -r win-x64 --self-contained false -p:PublishSingleFile=true -p:DebugType=None -o $reader
    if ($LASTEXITCODE) { throw 'Packet reader build failed' }

    $app = Join-Path $dist 'GSpot.exe'
    go build -trimpath -ldflags="-H=windowsgui -X main.version=$Version" -o $app ./cmd/gspot
    if ($LASTEXITCODE) { throw 'Tray app build failed' }
    $builtVersion = (& $app --version | Out-String).Trim()
    if ($LASTEXITCODE -or $builtVersion -cne $Version) { throw 'GSpot.exe version check failed' }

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
        'GSpot.exe'                 = $app
        'capture/GSpot.Capture.exe' = Join-Path $reader 'GSpot.Capture.exe'
        'capture/Source.zip'         = Join-Path $reader 'Source.zip'
        'README.md'                  = Join-Path $PSScriptRoot 'README.md'
        'THIRD_PARTY_NOTICES.txt'    = Join-Path $PSScriptRoot 'THIRD_PARTY_NOTICES.txt'
    }
    Write-GSpotArchive (Join-Path $dist 'GSpot-Albion-EU-Windows-x64.zip') $bundle
    $start = Join-Path $dist 'START HERE.txt'
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'START HERE.txt') -Destination $start -Force
    $bundle['START HERE.txt'] = $start
    $quickStart = Join-Path $dist 'GSpot-Albion-EU-Quick-Start.zip'
    if ($Version -ceq 'dev') {
        Write-GSpotArchive $quickStart $bundle
        Write-Host 'Development build. Automatic updates are disabled.'
    } else {
        $unsigned = Join-Path $dist ([IO.Path]::GetRandomFileName())
        try {
            Write-GSpotArchive $unsigned $bundle
            go run ./cmd/signrelease $Version $SigningKey $unsigned $quickStart
            if ($LASTEXITCODE) { throw 'Release signing failed. Do not publish.' }
        } finally {
            if (Test-Path -LiteralPath $unsigned) { Remove-Item -LiteralPath $unsigned }
        }
        Write-Host "Signed and verified. Attach $quickStart to GitHub release $Version."
    }
} finally { Pop-Location }
