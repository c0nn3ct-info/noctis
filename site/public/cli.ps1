# Noctis CLI installer for Windows.
# Usage (PowerShell):  irm https://noctis.c0nn3ct.info/cli.ps1 | iex
#
# Puts noctis.exe, noctis-broker.exe and sing-box.exe into one folder (noctis
# finds the other two beside itself) and that folder on your user PATH. Run it
# again to update. No administrator rights: `noctis service install` asks for
# them later, and only for mode 3. Environment:
#   $env:NOCTIS_VERSION = 'vX.Y.Z'      a release other than the latest
#   $env:NOCTIS_INSTALL_DIR = '<dir>'   instead of %LOCALAPPDATA%\Programs\noctis
#   $env:NOCTIS_NO_MODIFY_PATH = '1'    leave the user PATH alone
#   $env:NOCTIS_DOWNLOAD_BASE = '<url>' where the release files are (for testing)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'   # the progress bar slows Invoke-WebRequest tenfold on 5.1
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$repo = 'c0nn3ct-info/noctis'
$base = if ($env:NOCTIS_DOWNLOAD_BASE) { $env:NOCTIS_DOWNLOAD_BASE } else { "https://github.com/$repo/releases/download" }

function Fail($msg) {
  Write-Host "noctis install: $msg" -ForegroundColor Red
  Write-Host "If this looks like our fault: https://github.com/$repo/issues/new?template=install_failure.yml"
  throw "noctis install failed: $msg"
}

# %LOCALAPPDATA% may carry an 8.3 alias on a profile with a non-ASCII or dotted
# name, and the FileSystem provider then rejects paths under it (PowerShell
# #21070; see windows.ps1). Expand it, and stage beside the install, not in %TEMP%.
function Get-LongPath($path) {
  if ($path -notmatch '~[0-9]') { return $path }
  try { $full = [System.IO.Path]::GetFullPath($path); if ($full -notmatch '~[0-9]') { return $full } } catch { }
  try { $full = (New-Object -ComObject Scripting.FileSystemObject).GetFolder($path).Path; if ($full) { return $full } } catch { }
  return $path
}

# One processor: on a multi-socket machine Win32_Processor returns an array.
$arch = switch ((Get-CimInstance Win32_Processor | Select-Object -First 1).Architecture) {
  12 { 'arm64' }
  default { 'amd64' }
}

$tag = $env:NOCTIS_VERSION
if (-not $tag) {
  try {
    $tag = (Invoke-RestMethod -UseBasicParsing -Uri "https://api.github.com/repos/$repo/releases/latest" `
      -Headers @{ 'User-Agent' = 'noctis-cli-installer' }).tag_name
  } catch { Fail "could not reach GitHub to find the latest release: $($_.Exception.Message)" }
}
if ($tag -notmatch '^v[0-9]+\.[0-9]+\.[0-9]+') { Fail "'$tag' is not a release tag (vX.Y.Z)" }

$local = Get-LongPath $env:LOCALAPPDATA
$dir = if ($env:NOCTIS_INSTALL_DIR) { $env:NOCTIS_INSTALL_DIR } else { Join-Path $local 'Programs\noctis' }
$name = "noctis-$tag-windows-$arch"
$tmp = Join-Path $local "noctis-cli-install-$([guid]::NewGuid().ToString('N').Substring(0, 8))"
New-Item -ItemType Directory -Force -Path $tmp | Out-Null

try {
  Write-Host "noctis $tag for windows-$arch"
  $zip = Join-Path $tmp "$name.zip"
  try { Invoke-WebRequest -UseBasicParsing -Uri "$base/$tag/$name.zip" -OutFile $zip }
  catch { Fail "release $tag has no $name.zip (the CLI ships from the first release that builds it)" }
  try { Invoke-WebRequest -UseBasicParsing -Uri "$base/$tag/SHA256SUMS" -OutFile (Join-Path $tmp 'SHA256SUMS') }
  catch { Fail "release $tag has no SHA256SUMS" }

  $want = $null
  foreach ($l in Get-Content -LiteralPath (Join-Path $tmp 'SHA256SUMS')) {
    $f = $l -split '\s+', 2
    if ($f.Count -eq 2 -and ($f[1] -eq "$name.zip" -or $f[1] -eq "*$name.zip")) { $want = $f[0].ToLower() }
  }
  if (-not $want) { Fail "SHA256SUMS of $tag does not list $name.zip" }
  $got = (Get-FileHash -Algorithm SHA256 -LiteralPath $zip).Hash.ToLower()
  if ($got -ne $want) { Fail "checksum mismatch for $name.zip (got $got, want $want)" }

  Expand-Archive -LiteralPath $zip -DestinationPath $tmp -Force
  New-Item -ItemType Directory -Force -Path $dir | Out-Null
  # libcronet.dll is what NaïveProxy needs beside sing-box.exe; it is installed
  # when the archive has it and its absence is not an error.
  foreach ($f in 'noctis.exe', 'noctis-broker.exe', 'sing-box.exe', 'libcronet.dll') {
    $src = Join-Path (Join-Path $tmp $name) $f
    if (-not (Test-Path -LiteralPath $src)) {
      if ($f -eq 'libcronet.dll') { continue }
      Fail "the archive has no $f"
    }
    $dst = Join-Path $dir $f
    # A running exe (or a DLL it has loaded) cannot be overwritten but can be renamed: move it aside,
    # then remove it at once if nothing holds it, or at the next update if
    # something still does.
    $old = "$dst.old"
    if (Test-Path -LiteralPath $old) { Remove-Item -LiteralPath $old -Force -ErrorAction SilentlyContinue }
    if (Test-Path -LiteralPath $dst) { Move-Item -LiteralPath $dst -Destination $old -Force }
    Copy-Item -LiteralPath $src -Destination $dst -Force
    if (Test-Path -LiteralPath $old) { Remove-Item -LiteralPath $old -Force -ErrorAction SilentlyContinue }
    # Our own download of our own files: no Mark of the Web, so Windows treats
    # them as installed, not as something a browser brought in.
    Unblock-File -LiteralPath $dst
  }
  Write-Host "installed into ${dir}: $(& (Join-Path $dir 'noctis.exe') --version)"
} finally {
  try { Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue } catch { }
}

$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
$parts = @($userPath -split ';' | Where-Object { $_ })
if ($parts -notcontains $dir) {
  if ($env:NOCTIS_NO_MODIFY_PATH -eq '1') {
    Write-Host "add $dir to your PATH to run noctis by name"
  } else {
    [Environment]::SetEnvironmentVariable('Path', (($parts + $dir) -join ';'), 'User')
    Write-Host "added $dir to your user PATH (new terminals see it)"
  }
}
if (($env:Path -split ';') -notcontains $dir) { $env:Path = "$env:Path;$dir" }

Write-Host @'

Next:
  noctis add 'vless://...'    store a server (or: noctis subs add <url>)
  noctis up                   run it as a local proxy; Ctrl+C stops it
  noctis --help               everything else
Mode 3 (the whole machine) needs the privileged component once: noctis service install
'@
