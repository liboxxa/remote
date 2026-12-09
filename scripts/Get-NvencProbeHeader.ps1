$ErrorActionPreference = 'Stop'
$location = New-Item -Path (Join-Path $PSScriptRoot '../out/nvenc-headers') -ItemType Directory -Force
$header = Join-Path $location.FullName 'nvEncodeAPI.h'
$expected = '4677A397E3EC5300A6B38BF49CBA42BB63A922AB26F24BC63A05ED08857CBA16'

if (!(Test-Path -LiteralPath $header) -or (Get-FileHash -LiteralPath $header).Hash -ne $expected) {
    $url = 'https://raw.githubusercontent.com/FFmpeg/nv-codec-headers/n12.2.72.0/include/ffnvcodec/nvEncodeAPI.h'
    $temporary = $header + '.' + [Guid]::NewGuid().ToString('N')
    try {
        curl.exe -fsSL --connect-timeout 8 --max-time 30 -o $temporary $url
        if ($LASTEXITCODE -ne 0) { throw 'Could not download the pinned NVENC header.' }
        if ((Get-FileHash -LiteralPath $temporary).Hash -ne $expected) {
            throw 'NVENC header does not match the recorded SHA-256 digest.'
        }
        [IO.File]::Move($temporary, $header, $true)
    } finally {
        if (Test-Path -LiteralPath $temporary) { Remove-Item -LiteralPath $temporary }
    }
}
Write-Output $location.FullName
