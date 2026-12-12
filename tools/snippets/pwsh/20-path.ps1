# PATH assembly (PowerShell version) -- KEEP THIS FILE ASCII-ONLY (see 10-proxy.ps1).
$exe = (Get-Command bs -CommandType Application -ErrorAction SilentlyContinue).Source
if ($exe) {
    (& $exe env path --shell pwsh | Out-String) | Invoke-Expression
}
