# Proxy & repo helpers for PowerShell -- KEEP THIS FILE ASCII-ONLY.
#
# WHY: Windows PowerShell 5.1 decodes a native command's stdout with the OEM code
# page (e.g. 936 on Chinese Windows). `bs shell init pwsh` output is piped through
# that decoder, and non-ASCII bytes can shift the 2-byte/3-byte alignment so that a
# newline is swallowed -- the next code line becomes part of the comment and the
# profile fails to parse ("Unexpected token '}'"). Comments here are therefore in
# English; the Chinese explanation lives in docs/design.md 8.4 and AGENTS.md.

# BS_SHELL is only the fallback when the parent process name is unavailable
# (see pkg/hostinfo.detectWindowsShell). Windows PowerShell 5.x profiles live in
# Documents\WindowsPowerShell, 7+ in Documents\PowerShell -- declare the real one.
if ($PSVersionTable.PSVersion.Major -lt 6) { $env:BS_SHELL = 'powershell' } else { $env:BS_SHELL = 'pwsh' }

# BS_SHELL_HOOK is set only for the intercepted call (restored afterwards):
# it tells the real binary that this call's stdout will be consumed
# (see internal/shellsnip.HookEnv).
function bs {
    $exe = (Get-Command bs -CommandType Application -ErrorAction SilentlyContinue).Source
    if (-not $exe) { Write-Error 'bs not found'; return }

    # repo cd <repo>: Set-Location to the path printed by the real binary.
    $repoPath = if ($args.Count -ge 3) { "$($args[2])" } else { '' }
    if ($args.Count -eq 3 -and $args[0] -eq 'repo' -and $args[1] -eq 'cd' -and -not $repoPath.StartsWith('-')) {
        $hookWasSet = Test-Path Env:BS_SHELL_HOOK
        $env:BS_SHELL_HOOK = '1'
        $dir = (& $exe repo cd $repoPath | Select-Object -Last 1)
        $code = $LASTEXITCODE
        if (-not $hookWasSet) { Remove-Item Env:BS_SHELL_HOOK -ErrorAction SilentlyContinue }
        if ($code -ne 0) { return }
        if ($dir) { Set-Location -LiteralPath "$dir" }
        return
    }

    # repo get ... --cd: the table goes to stderr, stdout carries only the target
    # path (switch only when something was printed).
    if ($args.Count -ge 2 -and $args[0] -eq 'repo' -and $args[1] -eq 'get') {
        $wantCd = $false
        $wantHelp = $false
        foreach ($a in $args) {
            if ($a -eq '--') { break }
            if ($a -eq '--cd' -or $a -eq '--cd=true') { $wantCd = $true }
            if ($a -eq '-h' -or $a -eq '--help') { $wantHelp = $true }
        }
        if ($wantCd -and -not $wantHelp) {
            $hookWasSet = Test-Path Env:BS_SHELL_HOOK
            $env:BS_SHELL_HOOK = '1'
            $out = @(& $exe @args)
            $code = $LASTEXITCODE
            if (-not $hookWasSet) { Remove-Item Env:BS_SHELL_HOOK -ErrorAction SilentlyContinue }
            if ($code -ne 0) {
                if ($out.Count -gt 0) { Write-Output $out }
                return
            }
            if ($out.Count -eq 1 -and "$($out[0])".StartsWith('__bs_cd__:')) {
                $target = "$($out[0])".Substring('__bs_cd__:'.Length)
                Set-Location -LiteralPath $target
            }
            elseif ($out.Count -gt 0) {
                # No marker: this is not a "cd" result (for example the repo name
                # after `--` was mis-detected) -- print it as-is.
                Write-Output $out
            }
            return
        }
    }

    & $exe @args
}

# Proxy helpers for the current shell only.
# startproxy applies proxy.default_profile; with a profile name it uses that
# profile just for this shell (the persistent default is unchanged).
# Company/personal aliases belong in YOUR snippets: <config>/shell/pwsh/10-proxy.ps1
# with the same name fully overrides this file.
function startproxy {
    $exe = (Get-Command bs -CommandType Application -ErrorAction SilentlyContinue).Source
    if (-not $exe) { Write-Error 'bs not found'; return }
    if ($args.Count -gt 1) { Write-Error 'Usage: startproxy [profile]'; return }
    if ($args.Count -eq 1) {
        $out = & $exe proxy env --profile $args[0] --shell pwsh
    } else {
        $out = & $exe proxy env --shell pwsh
    }
    $code = $LASTEXITCODE
    if ($code -ne 0) { return }
    ($out | Out-String) | Invoke-Expression
}

function stopproxy {
    $exe = (Get-Command bs -CommandType Application -ErrorAction SilentlyContinue).Source
    if (-not $exe) { Write-Error 'bs not found'; return }
    $out = & $exe proxy env --off --shell pwsh
    $code = $LASTEXITCODE
    if ($code -ne 0) { return }
    ($out | Out-String) | Invoke-Expression
}
