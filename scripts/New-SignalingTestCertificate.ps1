param(
    [Parameter(Mandatory)][System.Net.IPAddress]$Address,
    [string]$Directory = 'out/signaling-test'
)
$ErrorActionPreference = 'Stop'
$folder = New-Item -Path $Directory -ItemType Directory -Force
$certificatePath = Join-Path $folder.FullName 'server.pem'
$keyPath = Join-Path $folder.FullName 'server-key.pem'
if ((Test-Path -LiteralPath $certificatePath) -or (Test-Path -LiteralPath $keyPath)) {
    throw 'Use a fresh directory for the test certificate.'
}
$key = [System.Security.Cryptography.ECDsa]::Create(
    [System.Security.Cryptography.ECCurve+NamedCurves]::nistP256)
try {
    $request = [System.Security.Cryptography.X509Certificates.CertificateRequest]::new(
        "CN=$Address", $key, [System.Security.Cryptography.HashAlgorithmName]::SHA256)
    $names = [System.Security.Cryptography.X509Certificates.SubjectAlternativeNameBuilder]::new()
    $names.AddIpAddress($Address)
    [void]$request.CertificateExtensions.Add($names.Build())
    $start = [DateTimeOffset]::UtcNow.AddMinutes(-5)
    $cert = $request.CreateSelfSigned($start, $start.AddDays(1))
    try {
        [IO.File]::WriteAllText($certificatePath, $cert.ExportCertificatePem())
        [IO.File]::WriteAllText($keyPath, $key.ExportPkcs8PrivateKeyPem())
    } finally {
        $cert.Dispose()
    }
} finally {
    $key.Dispose()
}
Write-Output $certificatePath
