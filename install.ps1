$ErrorActionPreference = 'Stop'

$Repo = 'Nyakooo/dingkb'
$InstallDir = if ($env:DINGKB_INSTALL_DIR) { $env:DINGKB_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'DingKB\bin' }

$Arch = switch ($env:PROCESSOR_ARCHITECTURE) {
  'ARM64' { 'arm64' }
  'AMD64' { 'amd64' }
  default {
    if ([Environment]::Is64BitOperatingSystem) { 'amd64' } else { throw "不支持的架构: $($env:PROCESSOR_ARCHITECTURE)" }
  }
}

$Asset = "dingkb-windows-$Arch.zip"
$BaseUrl = "https://github.com/$Repo/releases/latest/download"
$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("dingkb-install-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $TmpDir -Force | Out-Null

try {
  $ZipPath = Join-Path $TmpDir $Asset
  Write-Host "正在下载 $Asset..."
  Invoke-WebRequest -Uri "$BaseUrl/$Asset" -OutFile $ZipPath -UseBasicParsing

  $ChecksumPath = Join-Path $TmpDir 'checksums.txt'
  try {
    Invoke-WebRequest -Uri "$BaseUrl/checksums.txt" -OutFile $ChecksumPath -UseBasicParsing
    $Expected = (Get-Content $ChecksumPath | ForEach-Object {
      $parts = $_ -split '\s+'
      if ($parts.Length -ge 2 -and ($parts[1] -eq $Asset -or $parts[1] -eq "*$Asset")) { $parts[0].ToLower() }
    } | Select-Object -First 1)
    if ($Expected) {
      $Actual = (Get-FileHash -Path $ZipPath -Algorithm SHA256).Hash.ToLower()
      if ($Actual -ne $Expected) {
        throw "SHA-256 校验失败: 预期 $Expected，实际 $Actual"
      }
    }
  } catch [System.Net.WebException] {
    # 无 checksums.txt 时跳过校验
  }

  $ExtractDir = Join-Path $TmpDir 'extract'
  Expand-Archive -Path $ZipPath -DestinationPath $ExtractDir -Force
  New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
  Copy-Item -Path (Join-Path $ExtractDir 'dingkb.exe') -Destination (Join-Path $InstallDir 'dingkb.exe') -Force

  $UserPath = [Environment]::GetEnvironmentVariable('Path', 'User')
  if (-not $UserPath) { $UserPath = '' }
  $Parts = $UserPath -split ';' | Where-Object { $_ -ne '' }
  if ($Parts -notcontains $InstallDir) {
    $NewPath = if ($UserPath) { "$UserPath;$InstallDir" } else { $InstallDir }
    [Environment]::SetEnvironmentVariable('Path', $NewPath, 'User')
    $env:Path = "$env:Path;$InstallDir"
    Write-Host "已将 $InstallDir 添加到用户 PATH（新开终端生效）。"
  }

  Write-Host "✓ DingKB 已安装到 $(Join-Path $InstallDir 'dingkb.exe')"
  Write-Host "运行 dingkb 打开终端界面，或运行 dingkb --version 查看版本。"
} finally {
  Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
}
