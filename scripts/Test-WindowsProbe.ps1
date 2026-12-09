param([string]$Probe = (Join-Path $PSScriptRoot '../out/windows/Release/romate-probe.exe'))

$ErrorActionPreference = 'Stop'
$run = [Guid]::NewGuid().ToString('N')
$output = New-Item -Path (Join-Path $PSScriptRoot "../out/fixtures/$run") -ItemType Directory -Force
$clip = Join-Path $output.FullName 'fixture.mp4'

& $Probe fixture $clip
if ($LASTEXITCODE -ne 0) { throw 'H.264 encoding failed.' }

& $Probe verify $clip
if ($LASTEXITCODE -ne 0) { throw 'H.264 decoding or validation failed.' }

$initialHash = (Get-FileHash -LiteralPath $clip -Algorithm SHA256).Hash
& $Probe fixture $clip
if ($LASTEXITCODE -eq 0 -or (Get-FileHash -LiteralPath $clip -Algorithm SHA256).Hash -ne $initialHash) {
    throw 'The existing fixture was overwritten.'
}

& $Probe verify (Join-Path $output.FullName 'missing.mp4')
if ($LASTEXITCODE -eq 0) { throw 'A missing fixture unexpectedly passed validation.' }

Write-Output $clip
exit 0
