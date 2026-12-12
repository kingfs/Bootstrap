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

    # proxy on|off|use: after the real binary returns, eval the env vars it printed.
    if ($args.Count -ge 2 -and $args[0] -eq 'proxy' -and @('on', 'off', 'use') -contains $args[1]) {
        $hookWasSet = Test-Path Env:BS_SHELL_HOOK
        $env:BS_SHELL_HOOK = '1'
        & $exe @args
        $code = $LASTEXITCODE
        if (-not $hookWasSet) { Remove-Item Env:BS_SHELL_HOOK -ErrorAction SilentlyContinue }
        if ($code -ne 0) { return }
        & $exe proxy env --apply --shell pwsh | Out-String | Invoke-Expression
        return
    }

    & $exe @args
}

# Two generic wrappers: apply the result of `bs proxy on|off` to the current shell.
# startproxy accepts an optional profile name (default_profile otherwise).
# Company/personal aliases belong in YOUR snippets: <config>/shell/pwsh/10-proxy.ps1
# with the same name fully overrides this file.
function startproxy {
    $exe = (Get-Command bs -CommandType Application -ErrorAction SilentlyContinue).Source
    if (-not $exe) { Write-Error 'bs not found'; return }
    # Set the hook like the bs wrapper does: the real binary then knows its stdout
    # will be consumed and no longer hints "bs shell install" (this function only
    # exists after it was installed).
    $hookWasSet = Test-Path Env:BS_SHELL_HOOK
    $env:BS_SHELL_HOOK = '1'
    & $exe proxy on @args | Out-Null
    $code = $LASTEXITCODE
    if (-not $hookWasSet) { Remove-Item Env:BS_SHELL_HOOK -ErrorAction SilentlyContinue }
    if ($code -ne 0) { return }
    (& $exe proxy env --apply --shell pwsh | Out-String) | Invoke-Expression
}

function stopproxy {
    $exe = (Get-Command bs -CommandType Application -ErrorAction SilentlyContinue).Source
    if (-not $exe) { Write-Error 'bs not found'; return }
    $hookWasSet = Test-Path Env:BS_SHELL_HOOK
    $env:BS_SHELL_HOOK = '1'
    & $exe proxy off | Out-Null
    $code = $LASTEXITCODE
    if (-not $hookWasSet) { Remove-Item Env:BS_SHELL_HOOK -ErrorAction SilentlyContinue }
    if ($code -ne 0) { return }
    (& $exe proxy env --apply --shell pwsh | Out-String) | Invoke-Expression
}

function bsproxy {
    $exe = (Get-Command bs -CommandType Application -ErrorAction SilentlyContinue).Source
    if (-not $exe) { Write-Error 'bs not found'; return }
    (& $exe proxy env @args | Out-String) | Invoke-Expression
}
