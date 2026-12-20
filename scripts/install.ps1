# Installs Theseus on Windows from the GitHub releases of fqix/theseus.
#
#   irm https://raw.githubusercontent.com/fqix/theseus/main/scripts/install.ps1 | iex
#
# The script downloads the installer for this architecture (amd64 or arm64), checks it against
# the SHA256SUMS file of the release and runs it silently. The installer installs for the current
# user into %LOCALAPPDATA%\Programs\theseus and needs no administrator rights.
#
# Environment variables:
#   THESEUS_INSTALL_VERSION   release to install, e.g. v1.0.0 (default: the latest release)
#   THESEUS_INSTALL_BASE_URL  what to download from in place of https://github.com, e.g. a mirror

# Everything runs inside a script block, so that nothing leaks into the session that the script
# was piped into, and a failure does not close that session.
& {
    $ErrorActionPreference = 'Stop'
    # Without this, Windows PowerShell 5.1 redraws a progress bar for every chunk and downloads
    # take many times longer.
    $ProgressPreference = 'SilentlyContinue'
    # Windows PowerShell 5.1 does not enable TLS 1.2 by default, and GitHub requires it.
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $repo = 'fqix/theseus'
    $github = if ($env:THESEUS_INSTALL_BASE_URL) { $env:THESEUS_INSTALL_BASE_URL.TrimEnd('/') } else { 'https://github.com' }

    # The architecture of Windows, not of this process: an x64 PowerShell runs emulated on ARM64.
    $osArch = $null
    try { $osArch = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString() } catch { }
    if (-not $osArch) {
        $osArch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    }
    switch ($osArch) {
        { $_ -in 'X64', 'AMD64' } { $arch = 'amd64' }
        'ARM64' { $arch = 'arm64' }
        default { throw "Unsupported architecture: $osArch" }
    }

    # The installer cannot replace theseus.exe while it runs, and in silent mode it gives up.
    if (Get-Process -Name theseus -ErrorAction SilentlyContinue) {
        throw 'Theseus is running. Quit it (from its tray icon too) and run this script again.'
    }

    $tag = $env:THESEUS_INSTALL_VERSION
    if ($tag) {
        if (-not $tag.StartsWith('v')) { $tag = "v$tag" }
    }
    else {
        # /releases/latest redirects to /releases/tag/<tag>. Reading the redirect needs no API
        # token and is not subject to the API rate limit.
        $request = [Net.WebRequest]::Create("$github/$repo/releases/latest")
        $request.AllowAutoRedirect = $false
        $response = $request.GetResponse()
        $location = $response.Headers['Location']
        $response.Close()
        if ($location -notmatch '/releases/tag/(v[0-9][^/]*)$') {
            throw "Could not determine the latest release (got '$location'); set THESEUS_INSTALL_VERSION."
        }
        $tag = $Matches[1]
    }
    $version = $tag.Substring(1)
    $baseUrl = "$github/$repo/releases/download/$tag"
    $package = "theseus-$version-windows-$arch-setup.exe"

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("theseus-install-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "Installing Theseus $version (Windows, $arch)"
        $sums = Join-Path $tmp 'SHA256SUMS'
        $installer = Join-Path $tmp $package

        Write-Host 'Downloading SHA256SUMS'
        Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/SHA256SUMS" -OutFile $sums
        Write-Host "Downloading $package"
        Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/$package" -OutFile $installer

        $want = $null
        foreach ($line in Get-Content $sums) {
            $fields = $line -split '\s+'
            if ($fields.Count -ge 2 -and $fields[1].TrimStart('*') -eq $package) { $want = $fields[0] }
        }
        if (-not $want) { throw "SHA256SUMS of $tag does not list $package." }
        $got = (Get-FileHash -Algorithm SHA256 -Path $installer).Hash.ToLowerInvariant()
        if ($got -ne $want.ToLowerInvariant()) {
            throw "Checksum mismatch for ${package}: got $got, want $want."
        }
        Write-Host 'Checksum verified'

        # /S makes the NSIS installer run without its wizard.
        Write-Host 'Running the installer'
        $process = Start-Process -FilePath $installer -ArgumentList '/S' -Wait -PassThru
        if ($process.ExitCode -ne 0) {
            throw "The installer exited with code $($process.ExitCode)."
        }

        Write-Host ''
        Write-Host "Theseus $version is installed in $env:LOCALAPPDATA\Programs\theseus. Start it from the Start menu."
    }
    finally {
        Remove-Item -Recurse -Force -Path $tmp -ErrorAction SilentlyContinue
    }
}
