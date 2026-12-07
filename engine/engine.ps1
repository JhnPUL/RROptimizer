# ROS Optimizer engine - does the real work for the app.
# Usage: engine.ps1 -Action <name> [-Data <base64 json>] [-Out <file>]
param(
    [Parameter(Mandatory = $true)][string]$Action,
    [string]$Data = '',
    [string]$Out = ''
)

$ErrorActionPreference = 'Continue'
try { [Console]::OutputEncoding = [Text.Encoding]::UTF8 } catch { }

$DataDir   = Join-Path $env:LOCALAPPDATA 'ROS-Optimizer'
$StateFile = Join-Path $DataDir 'undo.json'
if (-not (Test-Path $DataDir)) { New-Item -ItemType Directory -Path $DataDir -Force | Out-Null }

$FovMin = 60
$FovMax = 100
$NameRx = '(?i)(\bros\b|ros ?reborn|rules ?of ?survival)'
$GameExeNames = @('x64\ros64.exe', 'ros64.exe', 'ros.exe', 'x64\ros.exe')
$LauncherNames = @('RosReborn.exe', 'ROS Reborn.exe', 'Launcher.exe')

$P = $null
if ($Data) {
    try { $P = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($Data)) | ConvertFrom-Json } catch { $P = $null }
}

function Emit($obj) {
    $json = ConvertTo-Json -InputObject $obj -Depth 8 -Compress
    if ($Out) { [IO.File]::WriteAllText($Out, $json, (New-Object Text.UTF8Encoding($false))) }
    else { Write-Output ('@@JSON@@' + $json) }
}

# ---------------- registry + undo state ----------------
function Get-RegValue($path, $name) {
    try { return (Get-Item -LiteralPath $path -ErrorAction Stop).GetValue($name) } catch { return $null }
}
function Set-RegValue($path, $name, $value, $type) {
    if (-not (Test-Path -LiteralPath $path)) { New-Item -Path $path -Force | Out-Null }
    New-ItemProperty -LiteralPath $path -Name $name -Value $value -PropertyType $type -Force | Out-Null
}
function Load-State {
    $s = @{ Reg = @(); PowerScheme = $null; WifiPower = $null; CpuTweaks = @() }
    if (Test-Path $StateFile) {
        try {
            $j = Get-Content $StateFile -Raw | ConvertFrom-Json
            if ($j.Reg) { $s.Reg = @($j.Reg) }
            $s.PowerScheme = $j.PowerScheme
            $s.WifiPower = $j.WifiPower
            if ($j.CpuTweaks) { $s.CpuTweaks = @($j.CpuTweaks) }
        } catch { }
    }
    return $s
}
function Save-State($s) {
    $o = [ordered]@{ Reg = @($s.Reg); PowerScheme = $s.PowerScheme; WifiPower = $s.WifiPower; CpuTweaks = @($s.CpuTweaks) }
    [IO.File]::WriteAllText($StateFile, (ConvertTo-Json -InputObject $o -Depth 5), (New-Object Text.UTF8Encoding($false)))
}
# Change a registry value, remembering the original the first time we touch it
function Set-Tracked($state, $path, $name, $value, $type) {
    $known = $state.Reg | Where-Object { $_.Path -eq $path -and $_.Name -eq $name }
    if (-not $known) {
        $state.Reg += [pscustomobject]@{ Path = $path; Name = $name; Old = (Get-RegValue $path $name); Type = $type }
    }
    Set-RegValue $path $name $value $type
}

# ---------------- power ----------------
$GuidRx = '([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})'
function Get-ActiveScheme {
    $o = (powercfg /getactivescheme 2>$null) | Out-String
    if ($o -match $GuidRx) {
        $g = $Matches[1]; $n = ''
        if ($o -match '\(([^)]+)\)') { $n = $Matches[1] }
        return @{ Guid = $g; Name = $n }
    }
    return $null
}
function Set-BestPowerPlan {
    $list = (powercfg /list 2>$null) | Out-String
    $target = $null
    foreach ($line in ($list -split "`n")) {
        if ($line -match "$GuidRx\s+\((Ultimate Performance|High performance)\)") { $target = $Matches[1]; if ($Matches[2] -like 'Ultimate*') { break } }
    }
    if (-not $target) {
        foreach ($base in @('e9a42b02-d5df-448d-aa00-03f14749eb61', '8c5e7fda-e8bf-4a96-9a85-cf48e3d6c7a0')) {
            $dup = (powercfg /duplicatescheme $base 2>&1) | Out-String
            if ($dup -match $GuidRx) { $target = $Matches[1]; break }
        }
    }
    if ($target) {
        powercfg /setactive $target 2>&1 | Out-Null
        $now = Get-ActiveScheme
        if ($now -and $now.Guid -eq $target) { return $now.Name }
    }
    return $null
}

# ---------------- game detection ----------------
function Resolve-GameRoot([string]$exePath) {
    $d = Split-Path $exePath -Parent
    if ((Split-Path $d -Leaf) -match '^(?i)(x64|x86|bin|win64|win32)$') { $d = Split-Path $d -Parent }
    return $d
}

function Find-Games {
    $script:DetectWarn = @()   # a failing step is noted and skipped - it never stops detection
    $games = @{}; $launchers = @{}
    $checked = @{}

    function Check-Root([string]$root, [string]$src) {
        if (-not $root) { return }
        try { $root = (Resolve-Path -LiteralPath $root -ErrorAction Stop).Path.TrimEnd('\') } catch { return }
        if ($checked.ContainsKey($root.ToLower())) { return }
        $checked[$root.ToLower()] = $true
        $found = $null
        foreach ($n in $GameExeNames) {
            $f = Join-Path $root $n
            if (Test-Path -LiteralPath $f) { $found = $f; break }
        }
        if (-not $found) {
            foreach ($d in @($root, (Join-Path $root 'x64'), (Join-Path $root 'bin'))) {
                if (-not (Test-Path -LiteralPath $d)) { continue }
                $hit = Get-ChildItem -LiteralPath $d -Filter *.exe -File -ErrorAction SilentlyContinue |
                       Where-Object { $_.Name -match '^(?i)(ros\d*|ros_?64|rules.?of.?survival[^\\]*)\.exe$' } | Select-Object -First 1
                if ($hit) { $found = $hit.FullName; break }
            }
        }
        if ($found -and -not $games.ContainsKey($found.ToLower())) { $games[$found.ToLower()] = [pscustomobject]@{ Exe = $found; Root = $root; Source = $src } }
        Get-ChildItem -LiteralPath $root -Filter *.exe -File -ErrorAction SilentlyContinue |
            Where-Object { $_.Name -match '^(?i)(ros.?reborn|ros.?origin|ros.?apex|.*launcher)\.exe$' -and $_.Name -notmatch '(?i)uninst|update|crash' } |
            ForEach-Object {
                if (-not $launchers.ContainsKey($_.FullName.ToLower())) { $launchers[$_.FullName.ToLower()] = [pscustomobject]@{ Exe = $_.FullName; Root = $root; Source = $src } }
            }
    }

    # 1) game or launcher running right now
    try {
        foreach ($proc in (Get-Process -ErrorAction SilentlyContinue | Where-Object { $_.ProcessName -match '^(?i)(ros\d*|ros_?64|ros.?reborn|ros.?origin|ros.?apex)$' })) {
            try { if ($proc.Path) { Check-Root (Resolve-GameRoot $proc.Path) 'Running now' } } catch { }
        }
    } catch { $script:DetectWarn += "1: " + $_.Exception.Message }

    # 2) installed programs list
    try {
        $keys = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
                'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*',
                'HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*'
        # read every program entry on its own: Get-ItemProperty on "Uninstall\*" throws "Specified cast is not valid"
        # for the whole list when ANY program wrote a broken value, which used to stop detection on some PCs
        foreach ($k in $keys) {
            $subs = @(); try { $subs = @(Get-ChildItem -LiteralPath ($k.TrimEnd('*').TrimEnd('\')) -ErrorAction Stop) } catch { continue }
            foreach ($sk in $subs) {
                try {
                    $dn = "$($sk.GetValue('DisplayName'))"
                    if ($dn -notmatch $NameRx) { continue }
                    $il = "$($sk.GetValue('InstallLocation'))"
                    if ($il) { Check-Root $il.Trim('"') 'Installed programs' }
                    $di = "$($sk.GetValue('DisplayIcon'))"
                    if ($di) {
                        $ic = ($di -split ',')[0].Trim('"')
                        if ($ic -and (Test-Path -LiteralPath $ic)) { Check-Root (Resolve-GameRoot $ic) 'Installed programs' }
                    }
                } catch { }
            }
        }
    } catch { $script:DetectWarn += "2: " + $_.Exception.Message }

    # 3) Start menu and desktop shortcuts
    try {
        $shell = $null; try { $shell = New-Object -ComObject WScript.Shell } catch { }
        if ($shell) {
            $lnkDirs = @([Environment]::GetFolderPath('StartMenu'), [Environment]::GetFolderPath('CommonStartMenu'),
                         [Environment]::GetFolderPath('Desktop'), [Environment]::GetFolderPath('CommonDesktopDirectory'))
            foreach ($ld in $lnkDirs) {
                if (-not $ld -or -not (Test-Path $ld)) { continue }
                Get-ChildItem -Path $ld -Filter *.lnk -Recurse -ErrorAction SilentlyContinue | Where-Object { $_.BaseName -match $NameRx } | ForEach-Object {
                    try {
                        $t = $shell.CreateShortcut($_.FullName).TargetPath
                        if ($t -and (Test-Path -LiteralPath $t)) { Check-Root (Resolve-GameRoot $t) 'Shortcut' }
                    } catch { }
                }
            }
        }
    } catch { $script:DetectWarn += "3: " + $_.Exception.Message }

    # 4) common install folders on every local drive
    try {
        $drives = @(Get-CimInstance Win32_LogicalDisk -Filter 'DriveType=3' -ErrorAction SilentlyContinue | ForEach-Object { $_.DeviceID + '\' })
        foreach ($dr in $drives) {
            foreach ($base in @($dr, (Join-Path $dr 'Program Files'), (Join-Path $dr 'Program Files (x86)'), (Join-Path $dr 'Games'), (Join-Path $dr 'Program Files\NetEase'), (Join-Path $dr 'Program Files (x86)\NetEase'))) {
                if (-not (Test-Path -LiteralPath $base)) { continue }
                Get-ChildItem -LiteralPath $base -Directory -ErrorAction SilentlyContinue | Where-Object { $_.Name -match $NameRx } | ForEach-Object {
                    Check-Root $_.FullName 'Folder scan'
                }
            }
            # ObsidianGames publishes ROS Origin - check everything in it
            $obs = Join-Path $dr 'ObsidianGames'
            if (Test-Path -LiteralPath $obs) {
                Check-Root $obs 'Folder scan'
                Get-ChildItem -LiteralPath $obs -Directory -ErrorAction SilentlyContinue | ForEach-Object { Check-Root $_.FullName 'Folder scan' }
            }
        }
        $progs = Join-Path $env:LOCALAPPDATA 'Programs'
        if (Test-Path -LiteralPath $progs) {
            Get-ChildItem -LiteralPath $progs -Directory -ErrorAction SilentlyContinue | Where-Object { $_.Name -match $NameRx } | ForEach-Object { Check-Root $_.FullName 'Folder scan' }
        }
    } catch { $script:DetectWarn += "4: " + $_.Exception.Message }

    # 5) Steam libraries
    try {
        $steam = Get-RegValue 'HKCU:\Software\Valve\Steam' 'SteamPath'
        if ($steam) {
            $libs = @($steam.Replace('/', '\'))
            $vdf = Join-Path $steam 'steamapps\libraryfolders.vdf'
            if (Test-Path -LiteralPath $vdf) {
                foreach ($m in [regex]::Matches((Get-Content -LiteralPath $vdf -Raw), '"path"\s+"([^"]+)"')) { $libs += $m.Groups[1].Value.Replace('\\', '\') }
            }
            foreach ($lib in ($libs | Select-Object -Unique)) {
                $common = Join-Path $lib 'steamapps\common'
                if (Test-Path -LiteralPath $common) {
                    Get-ChildItem -LiteralPath $common -Directory -ErrorAction SilentlyContinue | Where-Object { $_.Name -match $NameRx } | ForEach-Object { Check-Root $_.FullName 'Steam' }
                }
            }
        }
    } catch { $script:DetectWarn += "5: " + $_.Exception.Message }

    # 6) launchers next to the game: e.g. D:\Games\RosReborn(2.0)\ (game) + D:\Games\RosReborn\ (launcher)
    try {
        foreach ($gx in @($games.Values)) {
            $parent = Split-Path $gx.Root -Parent
            if (-not $parent -or -not (Test-Path -LiteralPath $parent)) { continue }
            Get-ChildItem -LiteralPath $parent -Directory -ErrorAction SilentlyContinue | Where-Object { $_.Name -match $NameRx } | ForEach-Object { Check-Root $_.FullName 'Next to the game' }
        }
    } catch { $script:DetectWarn += "6: " + $_.Exception.Message }

    # prefer the 64-bit client
    $g = @($games.Values | Sort-Object @{ Expression = { if ($_.Exe -match '(?i)ros_?64\.exe$') { 0 } else { 1 } } }, @{ Expression = { if ($_.Source -eq 'Running now') { 0 } else { 1 } } })
    $l = @($launchers.Values | Sort-Object @{ Expression = { if ($_.Source -eq 'Running now') { 0 } else { 1 } } }, @{ Expression = { if ($_.Exe -match '(?i)\(x86\)') { 1 } else { 0 } } })
    foreach ($x in @($g + $l)) { $x | Add-Member -NotePropertyName Edition -NotePropertyValue (Get-Edition $x.Exe) -Force }

    # one entry per ROS version: its game program + its launcher
    $editions = @()
    foreach ($name in @($g + $l | ForEach-Object { $_.Edition } | Select-Object -Unique)) {
        $eg = $g | Where-Object { $_.Edition -eq $name } | Select-Object -First 1
        $el = $l | Where-Object { $_.Edition -eq $name } | Select-Object -First 1
        $editions += [pscustomobject]@{
            Name     = $name
            Exe      = $(if ($eg) { $eg.Exe } else { '' })
            Launcher = $(if ($el) { $el.Exe } else { '' })
            Source   = $(if ($eg) { $eg.Source } else { $el.Source })
            Running  = [bool](($eg -and $eg.Source -eq 'Running now') -or ($el -and $el.Source -eq 'Running now'))
        }
    }
    $editions = @($editions | Sort-Object @{ Expression = { if ($_.Running) { 0 } else { 1 } } }, @{ Expression = { if ($_.Exe) { 0 } else { 1 } } }, Name)
    return @{ ok = $true; editions = $editions; games = $g; launchers = $l; warn = @($script:DetectWarn) }
}

function Get-Edition([string]$path) {
    if ($path -match '(?i)reborn') { return 'ROS REBORN' }
    if ($path -match '(?i)apex') { return 'ROS APEX' }
    if ($path -match '(?i)origin|obsidian') { return 'ROS ORIGIN' }
    if ($path -match '(?i)steamapps') { return 'ROS STEAM' }
    return 'RULES OF SURVIVAL'
}


# ---------------- P-cores (Intel 12th gen+ hybrid CPUs) ----------------
$CpuSetSrc = @"
using System;
using System.Runtime.InteropServices;
public static class RosCpuSets {
    [DllImport("kernel32.dll", SetLastError = true)]
    static extern bool GetSystemCpuSetInformation(IntPtr info, uint len, out uint ret, IntPtr proc, uint flags);
    // returns mask of the fastest cores (group 0); 0 when all cores are the same
    public static long FastMask(out int fast, out int total) {
        fast = 0; total = 0;
        uint len;
        GetSystemCpuSetInformation(IntPtr.Zero, 0, out len, IntPtr.Zero, 0);
        if (len == 0) return 0;
        IntPtr buf = Marshal.AllocHGlobal((int)len);
        try {
            if (!GetSystemCpuSetInformation(buf, len, out len, IntPtr.Zero, 0)) return 0;
            byte maxEff = 0, minEff = 255;
            for (int off = 0; off < len; ) {
                int size = Marshal.ReadInt32(buf, off);
                if (size <= 0) break;
                if (Marshal.ReadInt16(buf, off + 12) == 0) {
                    byte eff = Marshal.ReadByte(buf, off + 18);
                    if (eff > maxEff) maxEff = eff;
                    if (eff < minEff) minEff = eff;
                }
                off += size;
            }
            if (maxEff == minEff) return 0;
            long mask = 0;
            for (int off = 0; off < len; ) {
                int size = Marshal.ReadInt32(buf, off);
                if (size <= 0) break;
                if (Marshal.ReadInt16(buf, off + 12) == 0) {
                    int lp = Marshal.ReadByte(buf, off + 14);
                    total++;
                    if (Marshal.ReadByte(buf, off + 18) == maxEff && lp < 63) { mask |= (1L << lp); fast++; }
                }
                off += size;
            }
            return mask;
        } finally { Marshal.FreeHGlobal(buf); }
    }
}
"@
function Get-FastCores {
    try {
        if (-not ('RosCpuSets' -as [type])) { Add-Type -TypeDefinition $CpuSetSrc -ErrorAction Stop }
        $f = 0; $t = 0
        $m = [RosCpuSets]::FastMask([ref]$f, [ref]$t)
        return @{ Mask = [long]$m; Fast = $f; Total = $t }
    } catch { return @{ Mask = [long]0; Fast = 0; Total = 0 } }
}
function Set-FastCores([string]$exe) {
    $fc = Get-FastCores
    if ($fc.Mask -eq 0) { return 'not-hybrid' }
    $n = [IO.Path]::GetFileNameWithoutExtension($exe)
    $done = $false
    foreach ($proc in @(Get-Process -Name $n -ErrorAction SilentlyContinue)) {
        try { $proc.ProcessorAffinity = [IntPtr]$fc.Mask; $done = $true } catch { }
    }
    if ($done) { return "ok:$($fc.Fast)" } else { return 'failed' }
}

# ---------------- system info ----------------
function Get-SysInfo {
    $cpu = (Get-CimInstance Win32_Processor -ErrorAction SilentlyContinue | Select-Object -First 1)
    $cs  = Get-CimInstance Win32_ComputerSystem -ErrorAction SilentlyContinue
    $os  = Get-CimInstance Win32_OperatingSystem -ErrorAction SilentlyContinue
    $gpus = @(Get-CimInstance Win32_VideoController -ErrorAction SilentlyContinue | Where-Object { $_.Name -notmatch '(?i)basic display|remote|virtual|parsec|meta|idd' } | ForEach-Object {
        $n = "$($_.Name)".Trim()
        [pscustomobject]@{
            Name     = $n
            Discrete = [bool]($n -match '(?i)nvidia|geforce|quadro|radeon rx|radeon pro|arc\(tm\) a\d|arc a\d')
            Refresh  = $_.CurrentRefreshRate
            Driver   = $_.DriverVersion
        }
    })
    $chassis = @()
    try { $chassis = @((Get-CimInstance Win32_SystemEnclosure -ErrorAction Stop).ChassisTypes) } catch { }
    $hasBattery = [bool](Get-CimInstance Win32_Battery -ErrorAction SilentlyContinue)
    $laptop = $hasBattery -or [bool]($chassis | Where-Object { $_ -in 8, 9, 10, 11, 12, 14, 18, 21, 30, 31, 32 })
    $onBattery = $false
    try { Add-Type -AssemblyName System.Windows.Forms; $onBattery = ([System.Windows.Forms.SystemInformation]::PowerStatus.PowerLineStatus -eq 'Offline') } catch { }
    $fcInfo = Get-FastCores
    $scheme = Get-ActiveScheme
    $totalGB = [math]::Round($cs.TotalPhysicalMemory / 1GB, 1)
    $freeGB = [math]::Round($os.FreePhysicalMemory / 1MB, 1)
    $dvr = Get-RegValue 'HKCU:\System\GameConfigStore' 'GameDVR_Enabled'
    $gm = Get-RegValue 'HKCU:\Software\Microsoft\GameBar' 'AutoGameModeEnabled'
    return [pscustomobject]@{
        Cpu        = ("$($cpu.Name)" -replace '\s+', ' ').Trim()
        Cores      = $cpu.NumberOfCores
        Threads    = $cpu.NumberOfLogicalProcessors
        Gpus       = $gpus
        Hybrid     = [bool](($gpus | Where-Object { $_.Discrete }).Count -ge 1 -and ($gpus | Where-Object { -not $_.Discrete }).Count -ge 1)
        RamGB      = $totalGB
        RamFreeGB  = $freeGB
        Laptop     = $laptop
        OnBattery  = $onBattery
        Os         = "$($os.Caption)".Replace('Microsoft ', '')
        Build      = $os.BuildNumber
        PowerPlan  = $(if ($scheme) { $scheme.Name } else { '' })
        GameDvrOn  = ($dvr -ne 0)
        GameModeOn = ($gm -ne 0)
        Tweaked    = (Test-Path $StateFile)
        HybridCpu  = [bool]($fcInfo.Mask -ne 0)
        FastThreads = $fcInfo.Fast
        GpuPrefSet = [bool]($P -and $P.gameExe -and ((Get-RegValue 'HKCU:\Software\Microsoft\DirectX\UserGpuPreferences' "$($P.gameExe)") -like '*GpuPreference=2*'))
    }
}

# ---------------- background apps ----------------
$Protected = '^(?i)(explorer|ros optimizer|ros64|ros|rosreborn|applicationframehost|textinputhost|systemsettings|shellexperiencehost|startmenuexperiencehost|searchhost|searchapp|lockapp|dwm|csrss|winlogon|taskmgr|electron|nvidia.*|omen.*|claude)$'
function Get-BgApps {
    $procs = Get-Process -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowHandle -ne 0 -and $_.ProcessName -notmatch $Protected }
    $names = $procs | Select-Object -ExpandProperty ProcessName -Unique
    $res = foreach ($n in $names) {
        $all = @(Get-Process -Name $n -ErrorAction SilentlyContinue)
        $first = $procs | Where-Object { $_.ProcessName -eq $n } | Select-Object -First 1
        $desc = $null; try { $desc = $first.MainModule.FileVersionInfo.FileDescription } catch { }
        [pscustomobject]@{
            Name  = $n
            Label = $(if ($desc) { $desc } else { $n })
            MemMB = [int](($all | Measure-Object WorkingSet64 -Sum).Sum / 1MB)
        }
    }
    return @($res | Sort-Object MemMB -Descending)
}

# ---------------- FOV ----------------
$FovRegexes = @(
    '(?i)(?<key>"?[\w\.]*(fov|fieldofview|field_of_view|viewangle)[\w\.]*"?)\s*[:=]\s*"?(?<val>\d+(\.\d+)?)',
    '(?i)<(?<key>[\w\.]*(fov|fieldofview)[\w\.]*)>\s*(?<val>\d+(\.\d+)?)\s*<'
)
$TextExt = '.ini', '.cfg', '.json', '.txt', '.xml', '.conf', '.config', '.setting', '.settings', '.dat', '.lua', '.yaml', '.yml', '.prefs'

function Read-TextFile($path) {
    $bytes = [IO.File]::ReadAllBytes($path)
    if ($bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF) { $enc = New-Object Text.UTF8Encoding($true); $skip = 3 }
    elseif ($bytes.Length -ge 2 -and $bytes[0] -eq 0xFF -and $bytes[1] -eq 0xFE) { $enc = [Text.Encoding]::Unicode; $skip = 2 }
    elseif ($bytes.Length -ge 2 -and $bytes[0] -eq 0xFE -and $bytes[1] -eq 0xFF) { $enc = [Text.Encoding]::BigEndianUnicode; $skip = 2 }
    else { $enc = New-Object Text.UTF8Encoding($false); $skip = 0 }
    return @{ Text = $enc.GetString($bytes, $skip, $bytes.Length - $skip); Encoding = $enc }
}

function Find-Fov($roots) {
    $all = New-Object System.Collections.Generic.List[string]
    foreach ($r in $roots) { if ($r -and (Test-Path -LiteralPath $r)) { $all.Add($r) } }
    foreach ($u in @($env:LOCALAPPDATA, $env:APPDATA, (Join-Path $env:USERPROFILE 'AppData\LocalLow'), [Environment]::GetFolderPath('MyDocuments'))) {
        if ($u -and (Test-Path -LiteralPath $u)) {
            Get-ChildItem -LiteralPath $u -Directory -ErrorAction SilentlyContinue |
                Where-Object { $_.Name -match '(?i)ros|rules|survival|netease' -and $_.Name -notmatch '(?i)microsoft|ros-optimizer' } |
                ForEach-Object { $all.Add($_.FullName) }
        }
    }
    $found = New-Object System.Collections.Generic.List[object]
    foreach ($root in ($all | Select-Object -Unique)) {
        $files = Get-ChildItem -LiteralPath $root -Recurse -File -ErrorAction SilentlyContinue |
                 Where-Object { ($TextExt -contains $_.Extension.ToLower()) -and $_.Length -lt 1MB -and $_.FullName -notmatch '(?i)\\map-profiles\\|optimizer-backup' }
        foreach ($f in $files) {
            try { $r = Read-TextFile $f.FullName } catch { continue }
            if ($r.Text.Contains([string][char]0)) { continue }
            $lines = $r.Text -split "`n"
            for ($i = 0; $i -lt $lines.Count; $i++) {
                for ($x = 0; $x -lt $FovRegexes.Count; $x++) {
                    $m = [regex]::Match($lines[$i], $FovRegexes[$x])
                    if ($m.Success) {
                        $v = [double]$m.Groups['val'].Value
                        $found.Add([pscustomobject]@{
                            File = $f.FullName; Line = $i; Key = $m.Groups['key'].Value.Trim('"'); Value = $v; Rx = $x
                            Degrees = ($v -ge 30 -and $v -le 150)
                        })
                        break
                    }
                }
            }
        }
    }
    return @($found | Sort-Object @{ Expression = { if ($_.Degrees) { 0 } else { 1 } } })
}

function Test-Writable($file) {
    try { $s = [IO.File]::Open($file, 'Open', 'ReadWrite', 'ReadWrite'); $s.Close(); return $true } catch { return $false }
}

function Set-Fov($file, $line, $rx, $value) {
    $value = [int]$value
    if ($value -lt $FovMin -or $value -gt $FovMax) { throw "FOV must be between $FovMin and $FovMax." }
    $bak = $file + '.optimizer-backup'
    if (-not (Test-Path -LiteralPath $bak)) { Copy-Item -LiteralPath $file -Destination $bak }
    $r = Read-TextFile $file
    $lines = $r.Text -split "`n"
    $m = [regex]::Match($lines[$line], $FovRegexes[$rx])
    if (-not $m.Success) { throw 'The settings file changed. Scan again.' }
    $g = $m.Groups['val']
    $lines[$line] = $lines[$line].Substring(0, $g.Index) + $value + $lines[$line].Substring($g.Index + $g.Length)
    [IO.File]::WriteAllBytes($file, [byte[]]($r.Encoding.GetPreamble() + $r.Encoding.GetBytes(($lines -join "`n"))))
}

# Run this same action again as administrator (for files inside Program Files)
function Invoke-Elevated($action) {
    $tmp = Join-Path $env:TEMP ("rosopt-" + [guid]::NewGuid().ToString('N') + '.json')
    $argList = "-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$PSCommandPath`" -Action $action -Out `"$tmp`""
    if ($Data) { $argList += " -Data $Data" }
    try { Start-Process -FilePath 'powershell.exe' -ArgumentList $argList -Verb RunAs -WindowStyle Hidden -Wait -ErrorAction Stop }
    catch { return @{ ok = $false; msg = 'Administrator permission was not given.' } }
    if (Test-Path $tmp) { $r = Get-Content $tmp -Raw | ConvertFrom-Json; Remove-Item $tmp -Force; return $r }
    return @{ ok = $false; msg = 'Could not change the file.' }
}

function Game-Running($exe) {
    if (-not $exe) { return $false }
    $n = [IO.Path]::GetFileNameWithoutExtension($exe)
    return [bool](Get-Process -Name $n -ErrorAction SilentlyContinue)
}


# ---------------- in-game FOV (the game's own Custom FOV setting) ----------------
function Get-GameDocs([string]$exe) {
    if (-not $exe) { return $null }
    $d = Join-Path (Resolve-GameRoot $exe) 'Documents'
    if (Test-Path -LiteralPath $d) { return $d } else { return $null }
}
function Read-Json($file) {
    if (-not (Test-Path -LiteralPath $file)) { return $null }
    try { return (Get-Content -LiteralPath $file -Raw -Encoding UTF8 | ConvertFrom-Json) } catch { return $null }
}
function Write-Json($file, $obj) {
    [IO.File]::WriteAllText($file, (ConvertTo-Json -InputObject $obj -Depth 10), (New-Object Text.UTF8Encoding($false)))
}
function Get-GameFov([string]$exe) {
    $docs = Get-GameDocs $exe
    if (-not $docs) { return @{ supported = $false } }
    $view = Read-Json (Join-Path $docs 'ros_view.json')
    $ctl  = Read-Json (Join-Path $docs 'ros_controls.json')
    $on = $false
    if ($ctl -and $ctl.modes -and ($ctl.modes.PSObject.Properties.Name -contains '930')) { $on = [bool]$ctl.modes.'930' }
    $hasView = Test-Path -LiteralPath (Join-Path $docs 'ros_view.json')
    return @{
        supported = [bool]($hasView -or ($ctl -and $ctl.modes -and ($ctl.modes.PSObject.Properties.Name -contains '930')))
        fov = $(if ($view -and $view.fov) { [int]$view.fov } else { $null })
        enabled = $on
        docs = $docs
    }
}
function Set-GameFov([string]$exe, $value, $enable) {
    $v = [int]$value
    if ($v -lt $FovMin) { $v = $FovMin }
    if ($v -gt $FovMax) { $v = $FovMax }
    $docs = Get-GameDocs $exe
    if (-not $docs) { throw 'This ROS version has no settings folder.' }
    $viewFile = Join-Path $docs 'ros_view.json'
    foreach ($f in @($viewFile, (Join-Path $docs 'ros_controls.json'))) { if ((Test-Path -LiteralPath $f) -and -not (Test-Path -LiteralPath "$f.optimizer-backup")) { Copy-Item -LiteralPath $f -Destination "$f.optimizer-backup" } }
    $view = Read-Json $viewFile
    if (-not $view) { $view = [pscustomobject]@{} }
    $view | Add-Member -NotePropertyName fov -NotePropertyValue $v -Force
    Write-Json $viewFile $view
    $ctlFile = Join-Path $docs 'ros_controls.json'
    $ctl = Read-Json $ctlFile
    if (-not $ctl) { $ctl = [pscustomobject]@{ bindings = [pscustomobject]@{}; modes = [pscustomobject]@{}; version = 1 } }
    if (-not $ctl.modes) { $ctl | Add-Member -NotePropertyName modes -NotePropertyValue ([pscustomobject]@{}) -Force }
    $ctl.modes | Add-Member -NotePropertyName '930' -NotePropertyValue ([bool]$enable) -Force
    Write-Json $ctlFile $ctl
    return $v
}


# ---------------- ROS Reborn launcher settings (%LOCALAPPDATA%\RosRebornHook\launcher.json) ----------------
$LauncherFile = Join-Path $env:LOCALAPPDATA 'RosRebornHook\launcher.json'
$LauncherKeys = @('gpuBoost', 'fpsCap', 'smoothTimer', 'smoothPriority', 'fpsBoost', 'showOtherSkins')
function Get-LauncherSettings {
    if (-not (Test-Path -LiteralPath $LauncherFile)) { return @{ found = $false } }
    $j = Read-Json $LauncherFile
    if (-not $j) { return @{ found = $false; msg = 'Could not read the launcher settings.' } }
    $names = $j.PSObject.Properties.Name
    $o = [ordered]@{ found = $true }
    foreach ($k in $LauncherKeys + @('gpuBoostFailures', 'gpuBoostOff')) { $o[$k] = $(if ($names -contains $k) { $j.$k } else { $null }) }
    $o['launcherRunning'] = [bool](Get-Process -Name 'RosReborn' -ErrorAction SilentlyContinue)
    return $o
}
function Set-LauncherSettings($values) {
    if (-not (Test-Path -LiteralPath $LauncherFile)) { throw 'ROS Reborn launcher settings not found. Open the launcher once first.' }
    $j = Read-Json $LauncherFile
    if (-not $j) { throw 'Could not read the launcher settings.' }
    $bak = "$LauncherFile.optimizer-backup"
    if (-not (Test-Path -LiteralPath $bak)) { Copy-Item -LiteralPath $LauncherFile -Destination $bak }
    $caps = @('0', '60', '90', '120', '144', '240', '360', 'monitor', 'unlimited')
    $changed = @()
    foreach ($k in $LauncherKeys) {
        if (-not ($values.PSObject.Properties.Name -contains $k)) { continue }
        $v = $values.$k
        if ($null -eq $v) { continue }
        if ($k -eq 'fpsCap') {
            if ($caps -notcontains "$v") { continue }
            if ("$v" -match '^\d+$') { $v = [int]$v } else { $v = "$v" }
        } else { $v = [bool]$v }
        $j | Add-Member -NotePropertyName $k -NotePropertyValue $v -Force
        $changed += $k
    }
    Write-Json $LauncherFile $j
    return $changed
}


# ---------------- network (jitter) ----------------
$WifiSub = '19cbb8fa-5279-450e-9fac-8a3d5fedd0c1'
$WifiSet = '12bbebe6-58d6-4636-95bb-3217ef867c1a'
$Downloaders = @('OneDrive', 'steam', 'steamwebhelper', 'EpicGamesLauncher', 'EADesktop', 'Origin', 'qbittorrent', 'utorrent', 'BitTorrent', 'Dropbox', 'GoogleDriveFS', 'RiotClientServices', 'Battle.net', 'MicrosoftEdgeUpdate', 'GoogleUpdate')
function Get-WifiPower {
    $o = (powercfg /q SCHEME_CURRENT $WifiSub $WifiSet 2>$null) | Out-String
    $ac = $null; $dc = $null
    if ($o -match 'AC Power Setting Index:\s*0x([0-9a-fA-F]+)') { $ac = [Convert]::ToInt32($Matches[1], 16) }
    if ($o -match 'DC Power Setting Index:\s*0x([0-9a-fA-F]+)') { $dc = [Convert]::ToInt32($Matches[1], 16) }
    return @{ ac = $ac; dc = $dc }
}
function Set-WifiPower($ac, $dc) {
    if ($null -ne $ac) { powercfg /setacvalueindex SCHEME_CURRENT $WifiSub $WifiSet $ac 2>&1 | Out-Null }
    if ($null -ne $dc) { powercfg /setdcvalueindex SCHEME_CURRENT $WifiSub $WifiSet $dc 2>&1 | Out-Null }
    powercfg /setactive SCHEME_CURRENT 2>&1 | Out-Null
}
function Get-NetInfo {
    $up = @()
    try {
        $up = @(Get-NetAdapter -Physical -ErrorAction Stop | Where-Object { $_.Status -eq 'Up' } | ForEach-Object {
            [pscustomobject]@{
                Name  = $_.Name
                Desc  = $_.InterfaceDescription
                Speed = $_.LinkSpeed
                Wifi  = [bool]($_.InterfaceDescription -match '(?i)wi-?fi|wireless|802\.11|wlan' -or $_.Name -match '(?i)wi-?fi|wlan' -or $_.PhysicalMediaType -match '802\.11')
            }
        })
    } catch { }
    $wifi = $null
    $w = (netsh wlan show interfaces 2>$null) | Out-String
    if ($w -match '(?m)^\s*State\s*:\s*connected') {
        $get = { param($k) if ($w -match "(?m)^\s*$k\s*:\s*(.+)$") { $Matches[1].Trim() } else { '' } }
        $sig = & $get 'Signal'
        $wifi = [pscustomobject]@{
            Ssid    = & $get 'SSID'
            Signal  = $(if ($sig -match '(\d+)') { [int]$Matches[1] } else { $null })
            Radio   = & $get 'Radio type'
            Band    = & $get 'Band'
            Channel = & $get 'Channel'
            Rx      = & $get 'Receive rate \(Mbps\)'
        }
        if (-not $wifi.Band -and $wifi.Channel -match '^\d+$') { $wifi.Band = $(if ([int]$wifi.Channel -le 14) { '2.4 GHz' } else { '5 GHz' }) }
    }
    $server = $null
    $rs = Read-Json (Join-Path $env:LOCALAPPDATA 'RosRebornHook\remote-servers.json')
    if ($rs -and $rs.servers) { $sv = @($rs.servers)[0]; $server = [pscustomobject]@{ Name = $sv.name; Host = $sv.host; Port = $sv.port } }
    $running = @(Get-Process -ErrorAction SilentlyContinue | Where-Object { $Downloaders -contains $_.ProcessName } | Select-Object -ExpandProperty ProcessName -Unique)
    $wp = Get-WifiPower
    return [pscustomobject]@{
        Adapters = $up
        OnWifi   = [bool]($wifi -or ($up | Where-Object { $_.Wifi }))
        OnCable  = [bool]($up | Where-Object { -not $_.Wifi })
        Wifi     = $wifi
        Server   = $server
        Downloaders = $running
        WifiPowerAc = $wp.ac
        WifiPowerDc = $wp.dc
    }
}


# ---------------- space cleaner ----------------
function Get-DirMB([string]$path, [int]$olderDays = 0) {
    if (-not $path -or -not (Test-Path -LiteralPath $path)) { return 0 }
    $f = Get-ChildItem -LiteralPath $path -Recurse -Force -File -ErrorAction SilentlyContinue
    if ($olderDays -gt 0) { $cut = (Get-Date).AddDays(-$olderDays); $f = $f | Where-Object { $_.LastWriteTime -lt $cut } }
    $sum = ($f | Measure-Object Length -Sum).Sum
    if (-not $sum) { return 0 }
    return [math]::Round($sum / 1MB, 1)
}
$TempKeep = '(?i)^(rosopt-|\.net$|ros|netease|obsidian|webview|edge|msedge|nvidia|nv_|amd|intel|dxvk|vulkan)'
function Clear-Dir([string]$path, [int]$olderDays = 0, [string]$filter = '*', [string]$skipRx = '') {
    if (-not $path -or -not (Test-Path -LiteralPath $path)) { return 0 }
    $before = Get-DirMB $path $olderDays
    $cut = (Get-Date).AddDays(-$olderDays)
    $base = (Get-Item -LiteralPath $path).FullName.TrimEnd('\').Length
    Get-ChildItem -LiteralPath $path -Recurse -Force -File -Filter $filter -ErrorAction SilentlyContinue |
        Where-Object { $olderDays -le 0 -or $_.LastWriteTime -lt $cut } |
        Where-Object { -not $skipRx -or (($_.FullName.Substring($base).TrimStart('\') -split '\\')[0] -notmatch $skipRx) } |
        ForEach-Object { try { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction Stop } catch { } }
    if ($olderDays -le 0 -and -not $skipRx) {
        Get-ChildItem -LiteralPath $path -Recurse -Force -Directory -ErrorAction SilentlyContinue | Sort-Object { $_.FullName.Length } -Descending |
            ForEach-Object { try { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction Stop } catch { } }
    }
    $after = Get-DirMB $path $olderDays
    return [math]::Max(0, [math]::Round($before - $after, 1))
}
function Get-CleanTargets([string]$exe) {
    $la = $env:LOCALAPPDATA
    $root = $null; if ($exe) { $root = Resolve-GameRoot $exe }
    $t = @(
        @{ id = 'temp';   name = 'Temporary files';         desc = 'Leftovers from apps and installers, older than 2 days. Program caches are kept.'; paths = @($env:TEMP); older = 2; skip = $TempKeep },
        @{ id = 'shader'; name = 'Graphics shader cache';   desc = 'NVIDIA / AMD / DirectX caches. They rebuild by themselves; the first game start after may stutter a little.'; paths = @((Join-Path $la 'NVIDIA\DXCache'), (Join-Path $la 'NVIDIA\GLCache'), (Join-Path $la 'D3DSCache'), (Join-Path $la 'AMD\DxCache'), (Join-Path $la 'AMD\DxcCache'), (Join-Path $la 'AMD\GLCache')); game = $true },
        @{ id = 'dumps';  name = 'Crash dumps and error reports'; desc = 'Memory dumps and reports Windows saved after app crashes.'; paths = @((Join-Path $la 'CrashDumps'), (Join-Path $la 'Microsoft\Windows\WER\ReportArchive'), (Join-Path $la 'Microsoft\Windows\WER\ReportQueue')) }
    )
    if ($root) { $t += @{ id = 'roslogs'; name = 'Old ROS log files'; desc = 'Game logs older than 3 days. Recent logs are kept for the match report.'; paths = @((Join-Path $root 'ccmini\logs')); older = 3 } }
    return $t
}
function Get-RecycleMB {
    try {
        $sh = New-Object -ComObject Shell.Application
        $sum = 0; foreach ($i in $sh.Namespace(10).Items()) { $sum += $i.Size }
        return [math]::Round($sum / 1MB, 1)
    } catch { return 0 }
}
function Get-CleanScan([string]$exe) {
    $items = @()
    foreach ($t in Get-CleanTargets $exe) {
        $mb = 0; foreach ($dirPath in $t.paths) { $mb += Get-DirMB $dirPath ([int]$t.older) }
        $items += [pscustomobject]@{ id = $t.id; name = $t.name; desc = $t.desc; mb = [math]::Round($mb, 1) }
    }
    $items += [pscustomobject]@{ id = 'recycle'; name = 'Recycle Bin'; desc = 'Files you already deleted. Emptying it removes them for good.'; mb = (Get-RecycleMB) }
    $big = @()
    foreach ($v in @((Join-Path $env:LOCALAPPDATA 'Docker\wsl\disk\docker_data.vhdx'), (Join-Path $env:LOCALAPPDATA 'Docker\wsl\data\ext4.vhdx'))) {
        if (Test-Path -LiteralPath $v) { $big += [pscustomobject]@{ kind = 'docker'; name = 'Docker virtual disk'; path = $v; mb = [math]::Round((Get-Item -LiteralPath $v).Length / 1MB) } }
    }
    if ($exe) {
        $mp = Join-Path (Resolve-GameRoot $exe) 'map-profiles'
        if (Test-Path -LiteralPath $mp) { $big += [pscustomobject]@{ kind = 'mapprofiles'; name = 'ROS map profiles (extra game copy)'; path = $mp; mb = (Get-DirMB $mp) } }
    }
    try { $h = Get-Item -LiteralPath 'C:\hiberfil.sys' -Force -ErrorAction Stop; $big += [pscustomobject]@{ kind = 'hiber'; name = 'Hibernation file'; path = 'C:\hiberfil.sys'; mb = [math]::Round($h.Length / 1MB) } } catch { }
    $sdk = Join-Path $env:LOCALAPPDATA 'Android\Sdk\system-images'
    if (Test-Path -LiteralPath $sdk) { $big += [pscustomobject]@{ kind = 'android'; name = 'Android emulator images'; path = $sdk; mb = (Get-DirMB $sdk) } }
    $dl = Join-Path $env:USERPROFILE 'Downloads'
    if (Test-Path -LiteralPath $dl) { $big += [pscustomobject]@{ kind = 'downloads'; name = 'Downloads folder'; path = $dl; mb = (Get-DirMB $dl) } }
    $d = Get-CimInstance Win32_LogicalDisk -Filter "DeviceID='C:'" -ErrorAction SilentlyContinue
    return [pscustomobject]@{
        freeGB  = $(if ($d) { [math]::Round($d.FreeSpace / 1GB, 1) } else { $null })
        totalGB = $(if ($d) { [math]::Round($d.Size / 1GB, 1) } else { $null })
        items   = $items
        big     = @($big | Sort-Object mb -Descending)
    }
}
function Invoke-Clean($ids, [string]$exe) {
    $log = @(); $total = 0
    $gameOn = Game-Running $exe
    foreach ($t in Get-CleanTargets $exe) {
        if (@($ids) -notcontains $t.id) { continue }
        if ($t.game -and $gameOn) { $log += "$($t.name): skipped while the game is running."; continue }
        $freed = 0; foreach ($dirPath in $t.paths) { $freed += Clear-Dir $dirPath ([int]$t.older) '*' "$($t.skip)" }
        $total += $freed; $log += "$($t.name): freed $([math]::Round($freed)) MB."
    }
    if (@($ids) -contains 'recycle') {
        $mb = Get-RecycleMB
        try { Clear-RecycleBin -Force -ErrorAction Stop; $total += $mb; $log += "Recycle Bin: freed $([math]::Round($mb)) MB." } catch { $log += 'Recycle Bin: could not be emptied.' }
    }
    return @{ ok = $true; freedMB = [math]::Round($total); log = $log }
}

# ---------------- settings profiles (share your ROS setup) ----------------
$ProfileFiles = @('basic_settings.txt', 'graphics_settings.txt', 'ros_controls.json', 'ros_view.json')
function Export-RosProfile([string]$exe, [string]$path, [string]$name, [string]$author) {
    $docs = Get-GameDocs $exe
    if (-not $docs) { throw 'Game settings folder not found.' }
    $filesOut = [ordered]@{}
    foreach ($f in $ProfileFiles) {
        $fp = Join-Path $docs $f
        if (Test-Path -LiteralPath $fp) { $filesOut[$f] = (Read-TextFile $fp).Text }
    }
    $launcher = $null
    $ls = Get-LauncherSettings
    if ($ls.found) { $launcher = [ordered]@{}; foreach ($k in $LauncherKeys) { if ($null -ne $ls[$k]) { $launcher[$k] = $ls[$k] } } }
    $o = [ordered]@{ format = 'ros-optimizer-profile'; version = 1; name = $name; author = $author; created = (Get-Date).ToString('yyyy-MM-dd HH:mm'); files = $filesOut; launcher = $launcher }
    [IO.File]::WriteAllText($path, (ConvertTo-Json -InputObject $o -Depth 6), (New-Object Text.UTF8Encoding($false)))
    return $filesOut.Keys.Count
}
function Read-RosProfile([string]$path) {
    $j = Get-Content -LiteralPath $path -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($j.format -ne 'ros-optimizer-profile') { throw 'This is not a ROS Optimizer profile.' }
    $sum = [ordered]@{}
    try {
        $b = $j.files.'basic_settings.txt' | ConvertFrom-Json
        foreach ($k in @('avatarSensibilityH', 'avatarSensibilityV', 'avatarFPPSensibilityH', 'avatarEyeSensibilityH', 'isAutoAimOn', 'isSwitchScopeOn')) { if ($b.PSObject.Properties.Name -contains $k) { $sum[$k] = $b.$k } }
    } catch { }
    try { $v = $j.files.'ros_view.json' | ConvertFrom-Json; if ($v.fov) { $sum['fov'] = $v.fov } } catch { }
    try { $g = $j.files.'graphics_settings.txt' | ConvertFrom-Json; $sum['GRAPHIC_LEVEL'] = $g.GRAPHIC_LEVEL; $sum['FRAME_RATE_LEVEL'] = $g.FRAME_RATE_LEVEL; $sum['CSM_LEVEL'] = $g.CSM_LEVEL } catch { }
    return [pscustomobject]@{ ok = $true; name = $j.name; author = $j.author; created = $j.created; files = @($j.files.PSObject.Properties.Name); launcher = $j.launcher; summary = $sum }
}
function Import-RosProfile([string]$exe, [string]$path, [bool]$withLauncher) {
    $j = Get-Content -LiteralPath $path -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($j.format -ne 'ros-optimizer-profile') { throw 'This is not a ROS Optimizer profile.' }
    $docs = Get-GameDocs $exe
    if (-not $docs) { throw 'Game settings folder not found.' }
    $bk = Join-Path $DataDir ('backups\' + (Get-Date).ToString('yyyyMMdd-HHmmss'))
    New-Item -ItemType Directory -Path $bk -Force | Out-Null
    $n = 0
    foreach ($f in $ProfileFiles) {
        if (-not ($j.files.PSObject.Properties.Name -contains $f)) { continue }
        $fp = Join-Path $docs $f
        if (Test-Path -LiteralPath $fp) { Copy-Item -LiteralPath $fp -Destination (Join-Path $bk $f) }
        [IO.File]::WriteAllText($fp, [string]$j.files.$f, (New-Object Text.UTF8Encoding($false)))
        $n++
    }
    if ($withLauncher -and $j.launcher -and (Test-Path -LiteralPath $LauncherFile)) {
        Copy-Item -LiteralPath $LauncherFile -Destination (Join-Path $bk 'launcher.json')
        [void](Set-LauncherSettings $j.launcher)
    }
    return @{ ok = $true; files = $n; backup = $bk; msg = "Profile '$($j.name)' applied ($n settings files). Your old settings were backed up." }
}
function Restore-RosBackup([string]$exe) {
    $root = Join-Path $DataDir 'backups'
    $last = Get-ChildItem -LiteralPath $root -Directory -ErrorAction SilentlyContinue | Sort-Object Name -Descending | Select-Object -First 1
    if (-not $last) { throw 'No backup yet - you have not imported a profile.' }
    $docs = Get-GameDocs $exe
    foreach ($f in Get-ChildItem -LiteralPath $last.FullName -File) {
        if ($f.Name -eq 'launcher.json') { Copy-Item -LiteralPath $f.FullName -Destination $LauncherFile -Force }
        elseif ($docs) { Copy-Item -LiteralPath $f.FullName -Destination (Join-Path $docs $f.Name) -Force }
    }
    Remove-Item -LiteralPath $last.FullName -Recurse -Force
    return @{ ok = $true; msg = 'Your settings from before the last import are back.' }
}

# ---------------- CPU full power (only while ROS runs) ----------------
# min processor state 100%, no core parking, aggressive turbo - on the plugged-in (AC) side of the active plan
$CpuSettings = @(@{ a = 'PROCTHROTTLEMIN'; v = 100 }, @{ a = 'CPMINCORES'; v = 100 }, @{ a = 'PERFBOOSTMODE'; v = 2 })
function Get-PowerIndex([string]$scheme, [string]$alias) {
    $o = (powercfg /query $scheme SUB_PROCESSOR $alias 2>$null) | Out-String
    $m = [regex]::Matches($o, '0x[0-9a-fA-F]{8}')
    if ($m.Count -ge 2) { return [Convert]::ToInt32($m[$m.Count - 2].Value, 16) }   # last two: AC, DC
    return $null
}
function Set-CpuMax($state) {
    $cur = Get-ActiveScheme
    if (-not $cur) { return @() }
    $done = @()
    foreach ($c in $CpuSettings) {
        $known = @($state.CpuTweaks | Where-Object { $_.Scheme -eq $cur.Guid -and $_.Alias -eq $c.a }).Count -gt 0
        if (-not $known) {
            $old = Get-PowerIndex $cur.Guid $c.a
            if ($null -eq $old) { continue }          # setting not on this PC: leave it alone
            $state.CpuTweaks = @($state.CpuTweaks) + [pscustomobject]@{ Scheme = $cur.Guid; Alias = $c.a; Old = $old }
        }
        powercfg /setacvalueindex $cur.Guid SUB_PROCESSOR $c.a $c.v 2>&1 | Out-Null
        if ($LASTEXITCODE -eq 0) { $done += $c.a }
    }
    powercfg /setactive $cur.Guid 2>&1 | Out-Null
    return $done
}
function Restore-CpuMax($state) {
    $n = 0
    $act = Get-ActiveScheme
    foreach ($t in @($state.CpuTweaks)) {
        powercfg /setacvalueindex $t.Scheme SUB_PROCESSOR $t.Alias ([int]$t.Old) 2>&1 | Out-Null
        $n++
    }
    if ($n -and $act) { powercfg /setactive $act.Guid 2>&1 | Out-Null }
    $state.CpuTweaks = @()
    return $n
}

# ---------------- DXVK config (ROS Reborn GPU Boost) ----------------
$DxvkHeader = '# ROS Optimizer DXVK config - custom header line: the ROS Reborn launcher keeps this file at Play.'
$DxvkOwn = @('d3d9.maxFrameRate', 'd3d9.presentInterval', 'dxvk.numCompilerThreads', 'dxvk.enableGraphicsPipelineLibrary', 'dxvk.hud')
function Get-DxvkInfo([string]$exe) {
    $r = @{ found = $false }
    if (-not $exe -or -not (Test-Path -LiteralPath $exe)) { return $r }
    $dir = Split-Path $exe -Parent; $conf = Join-Path $dir 'dxvk.conf'
    $r.found = $true; $r.dir = $dir
    $r.dll = Test-Path -LiteralPath (Join-Path $dir 'd3d9.dll')
    $r.exists = Test-Path -LiteralPath $conf
    $r.ours = $false; $r.hud = $false; $r.cap = $null; $r.by = ''
    if ($r.exists) {
        $t = [IO.File]::ReadAllText($conf)
        $first = ($t -split "`n")[0].Trim()
        $r.ours = $first -eq $DxvkHeader
        if (-not $r.ours -and $first.StartsWith('#')) { $r.by = $first.TrimStart('#', ' ') }
        $r.hud = $t -match '(?m)^\s*dxvk\.hud\s*=\s*\S'
        if ($t -match '(?m)^\s*d3d9\.maxFrameRate\s*=\s*(\d+)') { $r.cap = [int]$Matches[1] }
    }
    $r.backup = Test-Path -LiteralPath "$conf.optimizer-backup"
    return $r
}
function Set-Dxvk([string]$exe, [int]$cap, [bool]$hud) {
    $dir = Split-Path $exe -Parent; $conf = Join-Path $dir 'dxvk.conf'; $bak = "$conf.optimizer-backup"
    $keep = @()
    if (Test-Path -LiteralPath $conf) {
        $t = [IO.File]::ReadAllText($conf)
        if (($t -split "`n")[0].Trim() -ne $DxvkHeader -and -not (Test-Path -LiteralPath $bak)) { Copy-Item -LiteralPath $conf -Destination $bak }
        # keep the player's other DXVK options (e.g. frame latency), replace only ours
        foreach ($l in ($t -split "`r?`n")) {
            $x = $l.Trim()
            if (-not $x -or $x.StartsWith('#')) { continue }
            $k = ($x -split '=')[0].Trim()
            if ($DxvkOwn -notcontains $k) { $keep += $x }
        }
    }
    $L = @($DxvkHeader, '# Made by ROS Optimizer. Undo (LAUNCHER > DXVK > Restore) puts the old file back.')
    $L += "d3d9.maxFrameRate = $cap"
    $L += 'd3d9.presentInterval = 0'
    $L += 'dxvk.numCompilerThreads = 0'
    $L += 'dxvk.enableGraphicsPipelineLibrary = Auto'
    if ($hud) { $L += 'dxvk.hud = fps,frametimes' }
    $L += $keep
    [IO.File]::WriteAllText($conf, (($L -join "`r`n") + "`r`n"), (New-Object Text.UTF8Encoding($false)))
    return @{ ok = $true; msg = "DXVK tuned: shader building on all cores, VSync off, cap $(if ($cap) { "$cap FPS" } else { 'off' })$(if ($hud) { ', live FPS counter on' }). Active next time ROS starts with GPU Boost." }
}
function Restore-Dxvk([string]$exe) {
    $dir = Split-Path $exe -Parent; $conf = Join-Path $dir 'dxvk.conf'; $bak = "$conf.optimizer-backup"
    if (Test-Path -LiteralPath $bak) { Copy-Item -LiteralPath $bak -Destination $conf -Force; Remove-Item -LiteralPath $bak -Force; return @{ ok = $true; msg = 'Your old DXVK config is back.' } }
    if ((Test-Path -LiteralPath $conf) -and (([IO.File]::ReadAllText($conf) -split "`n")[0].Trim() -eq $DxvkHeader)) {
        Remove-Item -LiteralPath $conf -Force
        return @{ ok = $true; msg = 'Optimizer DXVK config removed - the launcher makes its own again at Play.' }
    }
    return @{ ok = $false; msg = 'Nothing to restore - the optimizer never changed the DXVK config.' }
}

# ---------------- ROS Reborn launcher: repair a self-update that broke halfway ----------------
# The launcher downloads its new version into RosRebornHook\updates\launcher-<id> and copies it over
# its install folder. If a file is in use, the copy stops halfway: mixed old/new files and a launcher
# that no longer opens. This copies only the files that differ from the launcher's own downloaded copy.
function Get-LauncherRepair([string]$launcherExe) {
    $r = @{ needed = $false }
    $hook = Join-Path $env:LOCALAPPDATA 'RosRebornHook'
    $st = Read-Json (Join-Path $hook 'update-state.json')
    if (-not $st -or -not $st.launcherStaged -or -not $st.launcherFailure) { return $r }
    if (-not $launcherExe -or -not (Test-Path -LiteralPath $launcherExe)) { return $r }
    $src = Join-Path $hook ('updates\launcher-' + $st.launcherStaged)
    $dst = Split-Path $launcherExe -Parent
    if (-not (Test-Path -LiteralPath (Join-Path $src 'RosReborn.exe'))) { return $r }
    $diff = @()
    foreach ($f in (Get-ChildItem -LiteralPath $src -Recurse -File -ErrorAction SilentlyContinue)) {
        $rel = $f.FullName.Substring($src.Length).TrimStart('\')
        $d = Join-Path $dst $rel
        if (-not (Test-Path -LiteralPath $d)) { $diff += $rel; continue }
        $di = Get-Item -LiteralPath $d
        if ($di.Length -ne $f.Length -or (Get-FileHash -LiteralPath $d -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath $f.FullName -Algorithm SHA256).Hash) { $diff += $rel }
    }
    $r.needed = $diff.Count -gt 0
    $r.files = @($diff); $r.src = $src; $r.dst = $dst
    $r.error = "$($st.launcherFailure.error)"
    return $r
}
function Invoke-LauncherRepair([string]$launcherExe) {
    $c = Get-LauncherRepair $launcherExe
    if (-not $c.needed) { return @{ ok = $true; msg = 'The launcher is complete - nothing to repair.' } }
    if (Get-Process -Name 'RosReborn' -ErrorAction SilentlyContinue) { return @{ ok = $false; msg = 'Close the ROS Reborn launcher first (also from the tray), then try again.' } }
    $bk = Join-Path $DataDir ('launcher-backup\' + (Get-Date).ToString('yyyyMMdd-HHmmss'))
    foreach ($rel in $c.files) {
        $s = Join-Path $c.src $rel; $d = Join-Path $c.dst $rel
        if (Test-Path -LiteralPath $d) { $b = Join-Path $bk $rel; New-Item -ItemType Directory -Force -Path (Split-Path $b -Parent) | Out-Null; Copy-Item -LiteralPath $d -Destination $b -Force }
        New-Item -ItemType Directory -Force -Path (Split-Path $d -Parent) | Out-Null
        Copy-Item -LiteralPath $s -Destination $d -Force -ErrorAction Stop
    }
    $after = Get-LauncherRepair $launcherExe
    if ($after.needed) { return @{ ok = $false; msg = "Still $(@($after.files).Count) file(s) different - a file may be in use. Restart the PC and try again." } }
    return @{ ok = $true; msg = "Launcher repaired: $(@($c.files).Count) file(s) updated from its own download. Open it normally now." }
}

# ---------------- Max FPS in-game preset ----------------
# Lowers what costs the most CPU/GPU, keeps AOI (how far players are drawn) and resolution.
$GraphicsFiles = @('graphics_settings.txt', 'rl_graphics_preferences.json')
function Get-GameGraphics([string]$exe) {
    $docs = Get-GameDocs $exe
    if (-not $docs) { return @{ found = $false } }
    $g = Read-Json (Join-Path $docs 'graphics_settings.txt')
    if (-not $g) { return @{ found = $false } }
    $o = @{ found = $true }; foreach ($prop in $g.PSObject.Properties) { $o[$prop.Name] = $prop.Value }
    $o.maxed = ($g.GRAPHIC_LEVEL -eq 0 -and $g.CSM_LEVEL -eq 0 -and -not $g.IS_MSAA_ON -and -not $g.USE_NEXT_GEN_BAKE)
    return $o
}
function Set-MaxFpsPreset([string]$exe) {
    $docs = Get-GameDocs $exe
    if (-not $docs) { throw 'Game settings folder not found - start ROS once first.' }
    $bk = Join-Path $DataDir ('backups\' + (Get-Date).ToString('yyyyMMdd-HHmmss'))
    New-Item -ItemType Directory -Path $bk -Force | Out-Null
    $n = 0
    foreach ($f in $GraphicsFiles) {
        $fp = Join-Path $docs $f
        $j = Read-Json $fp
        if (-not $j) { continue }
        Copy-Item -LiteralPath $fp -Destination (Join-Path $bk $f)
        $j.GRAPHIC_LEVEL = 0          # lowest overall quality
        $j.CSM_LEVEL = 0              # shadows off
        $j.IS_MSAA_ON = $false        # no anti-aliasing
        $j.USE_NEXT_GEN_BAKE = $false # simple lighting
        if ($null -ne $j.FRAME_RATE_LEVEL -and [int]$j.FRAME_RATE_LEVEL -lt 3) { $j.FRAME_RATE_LEVEL = 3 }  # highest frame rate option
        Write-Json $fp $j
        $n++
    }
    if (-not $n) { Remove-Item -LiteralPath $bk -Recurse -Force; throw 'Graphics settings file not found - start ROS once first.' }
    return @{ ok = $true; msg = 'Max FPS preset applied: lowest quality, shadows and anti-aliasing off, highest frame rate. View distance for players (AOI) and resolution were kept. SHARE > Undo last import brings your old graphics back.' }
}

# ---------------- Memory integrity (read only) ----------------
function Get-MemoryIntegrity {
    try {
        $dg = Get-CimInstance -Namespace root\Microsoft\Windows\DeviceGuard -ClassName Win32_DeviceGuard -ErrorAction Stop
        return [bool](@($dg.SecurityServicesRunning) -contains 2)
    } catch {
        $v = Get-RegValue 'HKLM:\SYSTEM\CurrentControlSet\Control\DeviceGuard\Scenarios\HypervisorEnforcedCodeIntegrity' 'Enabled'
        if ($null -eq $v) { return $null }
        return [bool]$v
    }
}

# ---------------- timer boost + RAM cleaner (one-time admin setup) ----------------
$MemTask = 'ROS Optimizer RAM Cleaner'
$BgPauseTask = 'ROS Optimizer Pause Background'
$BgResumeTask = 'ROS Optimizer Resume Background'
$PerfSetupVer = 2
function Register-RosTask([string]$name, [string]$cmd, [string]$desc) {
    $enc = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($cmd))
    $act = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument "-NoProfile -NonInteractive -WindowStyle Hidden -EncodedCommand $enc"
    $set = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Minutes 2) -MultipleInstances IgnoreNew
    $user = "$env:USERDOMAIN\$env:USERNAME"
    try {
        # S4U: runs in the background with no window, so it never pops up over the game
        $pr = New-ScheduledTaskPrincipal -UserId $user -LogonType S4U -RunLevel Highest
        Register-ScheduledTask -TaskName $name -Action $act -Principal $pr -Settings $set -Description $desc -Force -ErrorAction Stop | Out-Null
    } catch {
        $act = New-ScheduledTaskAction -Execute 'conhost.exe' -Argument "--headless powershell.exe -NoProfile -NonInteractive -WindowStyle Hidden -EncodedCommand $enc"
        $pr = New-ScheduledTaskPrincipal -UserId $user -LogonType Interactive -RunLevel Highest
        Register-ScheduledTask -TaskName $name -Action $act -Principal $pr -Settings $set -Description $desc -Force | Out-Null
    }
}
function Test-PerfReady {
    if (-not (Test-Path $PerfMarker)) { return $false }
    try { $m = Get-Content $PerfMarker -Raw | ConvertFrom-Json; return ([int]$m.ver -ge $PerfSetupVer) } catch { return $false }
}
$PerfMarker = Join-Path $DataDir 'perfsetup.json'
$KernelKey = 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\kernel'
function Test-PerfSetup {
    schtasks.exe /query /tn $MemTask 2>&1 | Out-Null
    return ($LASTEXITCODE -eq 0)
}
function Install-PerfSetup {
    $info = @{ timerKeyOld = $null; timerKeySet = $false; ver = 0 }
    if (Test-Path $PerfMarker) { try { $old = Get-Content $PerfMarker -Raw | ConvertFrom-Json; if ($old.timerKeySet) { $info.timerKeySet = $true; $info.timerKeyOld = $old.timerKeyOld } } catch { } }
    $build = [Environment]::OSVersion.Version.Build
    if ($build -ge 22000) {
        # Windows 11: let the game benefit from a finer timer while ROS Optimizer holds one
        if (-not $info.timerKeySet) { $info.timerKeyOld = Get-RegValue $KernelKey 'GlobalTimerResolutionRequests' }
        if (-not (Test-Path $KernelKey)) { New-Item -Path $KernelKey -Force | Out-Null }
        New-ItemProperty -LiteralPath $KernelKey -Name 'GlobalTimerResolutionRequests' -Value 1 -PropertyType DWord -Force | Out-Null
        $info.timerKeySet = $true
    }
    # RAM cleaner + background pause/resume: fixed commands stored inside the tasks (no script file anyone could change)
    $cs = 'using System;using System.Runtime.InteropServices;public static class RosMem{[DllImport("ntdll.dll")]public static extern int RtlAdjustPrivilege(int p,bool e,bool t,out bool w);[DllImport("ntdll.dll")]public static extern int NtSetSystemInformation(int c,ref int i,int l);public static int Purge(){bool w;RtlAdjustPrivilege(13,true,false,out w);int cmd=4;return NtSetSystemInformation(80,ref cmd,4);}}'
    Register-RosTask $MemTask "Add-Type -TypeDefinition '$cs'; [void][RosMem]::Purge()" 'Empties the Windows standby cache during Rules of Survival matches when free RAM is low. Made by ROS Optimizer.'
    $pause = '$d = Join-Path $env:ProgramData ''ROS-Optimizer''; New-Item -ItemType Directory -Force -Path $d | Out-Null; $f = Join-Path $d ''paused-services.txt''; foreach ($n in ''WSearch'',''DoSvc'',''BITS'') { $s = Get-Service -Name $n -ErrorAction SilentlyContinue; if ($s -and $s.Status -eq ''Running'') { try { Stop-Service -Name $n -Force -ErrorAction Stop; Add-Content -Path $f -Value $n } catch { } } }'
    $resume = '$f = Join-Path $env:ProgramData ''ROS-Optimizer\paused-services.txt''; if (Test-Path $f) { foreach ($n in (Get-Content $f | Select-Object -Unique)) { try { Start-Service -Name $n -ErrorAction Stop } catch { } }; Remove-Item $f -Force }'
    Register-RosTask $BgPauseTask $pause 'Pauses Windows Search indexing and update downloads while Rules of Survival runs. Made by ROS Optimizer.'
    Register-RosTask $BgResumeTask $resume 'Resumes what ROS Optimizer paused when the match ends. Made by ROS Optimizer.'
    $info.ver = $PerfSetupVer
    [IO.File]::WriteAllText($PerfMarker, (ConvertTo-Json $info -Compress))
}
function Remove-PerfSetup {
    foreach ($t in @($MemTask, $BgPauseTask, $BgResumeTask)) { Unregister-ScheduledTask -TaskName $t -Confirm:$false -ErrorAction SilentlyContinue }
    if (Test-Path $PerfMarker) {
        $info = Get-Content $PerfMarker -Raw | ConvertFrom-Json
        if ($info.timerKeySet) {
            if ($null -eq $info.timerKeyOld) { Remove-ItemProperty -LiteralPath $KernelKey -Name 'GlobalTimerResolutionRequests' -ErrorAction SilentlyContinue }
            else { New-ItemProperty -LiteralPath $KernelKey -Name 'GlobalTimerResolutionRequests' -Value ([int]$info.timerKeyOld) -PropertyType DWord -Force | Out-Null }
        }
        Remove-Item $PerfMarker -Force
    }
}

# ---------------- actions ----------------
function Invoke-Action([string]$Action) {
# actions that change the undo record run one at a time (two engines saving it together used to lose changes)
$lock = $null
if (@('optimize', 'undo', 'relax', 'cpumax', 'cpurelax') -contains $Action) {
    $lock = New-Object System.Threading.Mutex($false, 'Local\ROSOptimizerUndoState')
    try { [void]$lock.WaitOne(60000) } catch [System.Threading.AbandonedMutexException] { }
}
try {
switch ($Action) {
    'detect'  { Emit (Find-Games) }
    'sysinfo' { Emit (Get-SysInfo) }
    'apps'    { Emit (Get-BgApps) }

    'optimize' {
        $log = New-Object System.Collections.Generic.List[string]
        $state = Load-State
        $exe = "$($P.gameExe)"
        $hasExe = $exe -and (Test-Path -LiteralPath $exe)

        if ($P.gpu) {
            if (-not $hasExe) { $log.Add('Skipped graphics card: game not found.') }
            else {
                Set-Tracked $state 'HKCU:\Software\Microsoft\DirectX\UserGpuPreferences' $exe 'GpuPreference=2;' 'String'
                $log.Add('Game set to use the high-performance graphics card.')
            }
        }
        if ($P.power) {
            if (-not $state.PowerScheme) { $cur = Get-ActiveScheme; if ($cur) { $state.PowerScheme = $cur.Guid } }
            $name = Set-BestPowerPlan
            if ($name) { $log.Add("Power plan: $name.") }
            else { $log.Add('This PC uses Windows power modes. Set Settings > System > Power > Power mode to Best performance.') }
        }
        if ($P.cpumax) {
            $d = @(Set-CpuMax $state)
            if ($d.Count) { $log.Add('CPU full power: no slowing down, no sleeping cores' + $(if ($d -contains 'PERFBOOSTMODE') { ', aggressive turbo' } else { '' }) + '. Back to normal when ROS closes.') }
        }
        if ($P.gamebar) {
            Set-Tracked $state 'HKCU:\System\GameConfigStore' 'GameDVR_Enabled' 0 'DWord'
            Set-Tracked $state 'HKCU:\Software\Microsoft\Windows\CurrentVersion\GameDVR' 'AppCaptureEnabled' 0 'DWord'
            $log.Add('Background recording (Game Bar captures) turned off.')
        }
        if ($P.gamemode) {
            Set-Tracked $state 'HKCU:\Software\Microsoft\GameBar' 'AutoGameModeEnabled' 1 'DWord'
            Set-Tracked $state 'HKCU:\Software\Microsoft\GameBar' 'AllowAutoGameMode' 1 'DWord'
            $log.Add('Windows Game Mode turned on.')
        }
        if ($P.fso) {
            if ($hasExe) {
                Set-Tracked $state 'HKCU:\Software\Microsoft\Windows NT\CurrentVersion\AppCompatFlags\Layers' $exe '~ DISABLEDXMAXIMIZEDWINDOWEDMODE' 'String'
                $log.Add('Fullscreen optimizations turned off for the game.')
            }
        }
        if ($P.temp) {
            $n = 0
            # only old leftovers: programs (launchers too) keep files in TEMP they reuse on every start
            $cut = (Get-Date).AddDays(-2)
            Get-ChildItem -LiteralPath $env:TEMP -Force -ErrorAction SilentlyContinue | Where-Object { $_.Name -notmatch $TempKeep -and $_.LastWriteTime -lt $cut } | ForEach-Object {
                try { Remove-Item -LiteralPath $_.FullName -Recurse -Force -ErrorAction Stop; $n++ } catch { }
            }
            $log.Add("Cleaned $n old temporary items (recent files and program caches were kept).")
        }
        foreach ($app in @($P.close)) {
            if (-not $app -or $app -match $Protected) { continue }
            $ps = Get-Process -Name $app -ErrorAction SilentlyContinue
            if ($ps) { $ps | Stop-Process -Force -ErrorAction SilentlyContinue; $log.Add("Closed $app.") }
        }
        if ($P.wifi) {
            if (-not $state.WifiPower) { $state.WifiPower = Get-WifiPower }
            Set-WifiPower 0 0
            $log.Add('Wi-Fi power saving off (adapter at full power, fewer ping spikes).')
        }
        if ($P.downloaders) {
            $closed = @()
            $skip = @()
            if ("$($P.gameExe)" -match '(?i)steamapps') { $skip = @('steam', 'steamwebhelper') } # Steam copy of ROS needs Steam
            foreach ($n in ($Downloaders | Where-Object { $skip -notcontains $_ })) {
                $ps = Get-Process -Name $n -ErrorAction SilentlyContinue
                if ($ps) { $ps | Stop-Process -Force -ErrorAction SilentlyContinue; $closed += $n }
            }
            if ($closed.Count) { $log.Add('Paused background downloaders: ' + (($closed | Select-Object -Unique) -join ', ') + '.') }
            else { $log.Add('No background downloaders running.') }
        }
        if ($P.pcores -and $hasExe -and (Game-Running $exe)) {
            $fcr = Set-FastCores $exe
            if ($fcr -like 'ok:*') { $log.Add("Game locked to the $($fcr.Substring(3)) fastest CPU threads (P-cores).") }
            elseif ($fcr -eq 'failed') { $log.Add('Could not move the game to the P-cores (the game blocked it).') }
        }
        if ($P.timer -or $P.memclean -or $P.pausebg) {
            $ready = Test-PerfReady
            if (-not $ready -and $P.allowAdmin) {
                $log.Add('Timer boost / RAM cleaner: asking Windows for a one-time admin OK...')
                $er = Invoke-Elevated 'perfsetup'
                $ready = [bool]($er -and $er.ok)
                if (-not $ready) { $log.Add('Timer boost / RAM cleaner were not set up: ' + "$($er.msg)") }
            }
            if ($ready) {
                if ($P.timer) { $log.Add('Timer boost ready: Windows timer goes to 0.5 ms while ROS runs.') }
                if ($P.memclean) { $log.Add('RAM cleaner ready: empties the standby cache mid-match if free RAM gets low.') }
                if ($P.pausebg) { $log.Add('Background pause ready: search indexing and update downloads wait until the match ends.') }
            } elseif (-not $P.allowAdmin) { $log.Add('Timer boost / RAM cleaner / background pause need a one-time OK: press BOOST in the app once.') }
        }
        Save-State $state
        Emit @{ ok = $true; log = @($log) }
    }

    'perfsetup' {
        try { Install-PerfSetup; Emit @{ ok = $true } }
        catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }
    'perfremove' {
        try { Remove-PerfSetup; Emit @{ ok = $true } }
        catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }

    'priority' {
        $n = [IO.Path]::GetFileNameWithoutExtension("$($P.gameExe)")
        $deadline = (Get-Date).AddSeconds(300)
        $done = $false
        while ((Get-Date) -lt $deadline) {
            $ps = Get-Process -Name $n -ErrorAction SilentlyContinue
            if ($ps) {
                Start-Sleep -Seconds 5
                foreach ($proc in @(Get-Process -Name $n -ErrorAction SilentlyContinue)) { try { $proc.PriorityClass = 'AboveNormal'; $done = $true } catch { } }
                if ($P.pcores) { $fcr = Set-FastCores "$($P.gameExe)" }
                break
            }
            Start-Sleep -Seconds 2
        }
        Emit @{ ok = $done; pcores = $fcr }
    }

    'undo' {
        $state = Load-State
        $count = 0
        foreach ($r in $state.Reg) {
            if ($null -eq $r.Old) { Remove-ItemProperty -LiteralPath $r.Path -Name $r.Name -ErrorAction SilentlyContinue }
            else { Set-RegValue $r.Path $r.Name $r.Old $r.Type }
            $count++
        }
        if ($state.PowerScheme) { powercfg /setactive $state.PowerScheme 2>&1 | Out-Null; $count++ }
        if ($state.WifiPower) { Set-WifiPower $state.WifiPower.ac $state.WifiPower.dc; $count++ }
        if (@($state.CpuTweaks).Count) { $count += Restore-CpuMax $state }
        Remove-Item $StateFile -Force -ErrorAction SilentlyContinue
        $perfMsg = $null
        if (Test-Path $PerfMarker) {
            $er = Invoke-Elevated 'perfremove'
            if ($er -and $er.ok) { $count++ } else { $perfMsg = 'Timer boost / RAM cleaner setup was kept (admin OK not given).' }
        }
        Emit @{ ok = $true; count = $count; note = $perfMsg }
    }

    'fovscan' { Emit (Find-Fov @($P.roots)) }

    'fovapply' {
        try {
            if (Game-Running $P.gameExe) { Emit @{ ok = $false; msg = 'Close the game first. It overwrites its settings while running.' }; break }
            if (-not (Test-Writable $P.file)) { Emit (Invoke-Elevated 'fovapply-admin'); break }
            Set-Fov $P.file $P.line $P.rx $P.value
            Emit @{ ok = $true; msg = "FOV set to $([int]$P.value)." }
        } catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }
    'fovapply-admin' {
        try { Set-Fov $P.file $P.line $P.rx $P.value; Emit @{ ok = $true; msg = "FOV set to $([int]$P.value)." } }
        catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }

    'fovrestore' {
        $bak = "$($P.file).optimizer-backup"
        if (-not (Test-Path -LiteralPath $bak)) { Emit @{ ok = $false; msg = 'No backup - this file was never changed.' }; break }
        if (Game-Running $P.gameExe) { Emit @{ ok = $false; msg = 'Close the game first.' }; break }
        if (-not (Test-Writable $P.file)) { Emit (Invoke-Elevated 'fovrestore-admin'); break }
        Copy-Item -LiteralPath $bak -Destination $P.file -Force
        Emit @{ ok = $true; msg = 'Original FOV file restored.' }
    }
    'fovrestore-admin' {
        try { Copy-Item -LiteralPath "$($P.file).optimizer-backup" -Destination $P.file -Force; Emit @{ ok = $true; msg = 'Original FOV file restored.' } }
        catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }


    'fovget' { Emit (Get-GameFov "$($P.gameExe)") }
    'fovset' {
        try {
            $docs = Get-GameDocs "$($P.gameExe)"
            if ($docs -and -not (Test-Writable (Join-Path $docs 'ros_view.json')) -and (Test-Path -LiteralPath (Join-Path $docs 'ros_view.json'))) { Emit (Invoke-Elevated 'fovset-admin'); break }
            $v = Set-GameFov "$($P.gameExe)" $P.value $P.enable
            $running = Game-Running $P.gameExe
            Emit @{ ok = $true; value = $v; running = $running; msg = $(if ($P.enable) { "FOV set to $v." } else { 'Custom FOV turned off.' }) }
        } catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }
    'fovset-admin' {
        try { $v = Set-GameFov "$($P.gameExe)" $P.value $P.enable; Emit @{ ok = $true; value = $v; msg = "FOV set to $v." } }
        catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }


    'launcherget' { Emit (Get-LauncherSettings) }
    'netinfo' { Emit (Get-NetInfo) }
    'relax' {
        # game closed: power plan + Wi-Fi back to how they were; keep undo data so the next boost works
        $state = Load-State
        if ($state.PowerScheme) { powercfg /setactive $state.PowerScheme 2>&1 | Out-Null }
        if ($state.WifiPower) { Set-WifiPower $state.WifiPower.ac $state.WifiPower.dc }
        if (@($state.CpuTweaks).Count) { [void](Restore-CpuMax $state); Save-State $state }
        Emit @{ ok = $true }
    }
    'launcherset' {
        try {
            $c = Set-LauncherSettings $P.values
            $msg = 'Launcher settings saved.'
            if (Get-Process -Name 'RosReborn' -ErrorAction SilentlyContinue) { $msg += ' Restart the ROS Reborn launcher to see them.' }
            Emit @{ ok = $true; changed = @($c); msg = $msg }
        } catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }
    'launcherrestore' {
        $bak = "$LauncherFile.optimizer-backup"
        if (Test-Path -LiteralPath $bak) { Copy-Item -LiteralPath $bak -Destination $LauncherFile -Force; Emit @{ ok = $true; msg = 'Launcher settings restored to how they were before.' } }
        else { Emit @{ ok = $false; msg = 'No backup - the optimizer never changed the launcher settings.' } }
    }


    'cpumax' {
        $state = Load-State
        $d = Set-CpuMax $state
        Save-State $state
        Emit @{ ok = $true; applied = @($d) }
    }
    'cpurelax' {
        $state = Load-State
        $n = 0; if (@($state.CpuTweaks).Count) { $n = Restore-CpuMax $state; Save-State $state }
        Emit @{ ok = $true; restored = $n }
    }
    'dxvkget' { Emit (Get-DxvkInfo "$($P.gameExe)") }
    'dxvkset' {
        try {
            if (Game-Running $P.gameExe) { Emit @{ ok = $false; msg = 'Close ROS first - DXVK reads its config when the game starts.' }; break }
            $dir = Split-Path "$($P.gameExe)" -Parent; $probe = Join-Path $dir 'dxvk.conf'
            $writable = if (Test-Path -LiteralPath $probe) { Test-Writable $probe } else { try { [IO.File]::WriteAllText("$probe.tmp", ''); Remove-Item "$probe.tmp" -Force; $true } catch { $false } }
            if (-not $writable) { Emit (Invoke-Elevated 'dxvkset-admin'); break }
            Emit (Set-Dxvk "$($P.gameExe)" ([int]$P.cap) ([bool]$P.hud))
        } catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }
    'dxvkset-admin' { try { Emit (Set-Dxvk "$($P.gameExe)" ([int]$P.cap) ([bool]$P.hud)) } catch { Emit @{ ok = $false; msg = $_.Exception.Message } } }
    'dxvkrestore' {
        try {
            $conf = Join-Path (Split-Path "$($P.gameExe)" -Parent) 'dxvk.conf'
            if ((Test-Path -LiteralPath $conf) -and -not (Test-Writable $conf)) { Emit (Invoke-Elevated 'dxvkrestore-admin'); break }
            Emit (Restore-Dxvk "$($P.gameExe)")
        } catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }
    'dxvkrestore-admin' { try { Emit (Restore-Dxvk "$($P.gameExe)") } catch { Emit @{ ok = $false; msg = $_.Exception.Message } } }
    'smartadmin' {
        # every admin step of Smart Setup in ONE elevated run, so the player sees a single admin prompt
        $isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
        if (-not $isAdmin) { $er = Invoke-Elevated 'smartadmin'; if ($er) { Emit $er } else { Emit @{ ok = $false; msg = 'admin OK was not given' } }; break }
        $r = [ordered]@{ ok = $true }
        if ($P.perf -and -not (Test-PerfReady)) { try { Install-PerfSetup; $r.perf = @{ ok = $true } } catch { $r.perf = @{ ok = $false; msg = $_.Exception.Message } } }
        if ($P.dxvk) { try { $r.dxvk = Set-Dxvk "$($P.gameExe)" ([int]$P.cap) ([bool]$P.hud) } catch { $r.dxvk = @{ ok = $false; msg = $_.Exception.Message } } }
        if ($P.gfx) { try { $r.gfx = Set-MaxFpsPreset "$($P.gameExe)" } catch { $r.gfx = @{ ok = $false; msg = $_.Exception.Message } } }
        if ($P.nv -and $P.selfExe -and (Test-Path -LiteralPath "$($P.selfExe)")) {
            # the NVIDIA work runs in its own process with a time limit: a stuck driver can't hang the setup
            # (never name a variable $out here: PowerShell names ignore case and $Out is where Emit writes)
            $nvOut = Join-Path $env:TEMP ('rosopt-nv-' + [guid]::NewGuid().ToString('N') + '.json')
            $st = Join-Path $DataDir 'nvprofile.json'
            try {
                $pr = Start-Process -FilePath "$($P.selfExe)" -ArgumentList @('--nvtool', 'apply', "`"$($P.gameExe)`"", "`"$st`"", "`"$nvOut`"") -WindowStyle Hidden -PassThru
                if (-not $pr.WaitForExit(25000)) { try { $pr.Kill() } catch { }; $r.nv = @{ ok = $false; msg = 'the NVIDIA driver is not responding - skipped, nothing was changed' } }
                elseif (Test-Path -LiteralPath $nvOut) { $r.nv = Get-Content -LiteralPath $nvOut -Raw | ConvertFrom-Json; Remove-Item -LiteralPath $nvOut -Force }
                else { $r.nv = @{ ok = $false; msg = 'the NVIDIA helper stopped without an answer - skipped' } }
            } catch { $r.nv = @{ ok = $false; msg = $_.Exception.Message } }
        }
        Emit $r
    }
    'launcherrepaircheck' { try { $c = Get-LauncherRepair "$($P.launcherExe)"; $c.ok = $true; Emit $c } catch { Emit @{ ok = $false; needed = $false; msg = $_.Exception.Message } } }
    'launcherrepair' {
        $isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
        if (-not $isAdmin) { $er = Invoke-Elevated 'launcherrepair'; if ($er) { Emit $er } else { Emit @{ ok = $false; msg = 'admin OK was not given' } }; break }
        try { Emit (Invoke-LauncherRepair "$($P.launcherExe)") } catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }
    'gfxget' { Emit (Get-GameGraphics "$($P.gameExe)") }
    'fpspreset' {
        try {
            if (Game-Running $P.gameExe) { Emit @{ ok = $false; msg = 'Close ROS first - the game overwrites its settings while running.' }; break }
            $docs = Get-GameDocs "$($P.gameExe)"
            if ($docs -and -not (Test-Writable (Join-Path $docs 'graphics_settings.txt'))) { Emit (Invoke-Elevated 'fpspreset-admin'); break }
            Emit (Set-MaxFpsPreset "$($P.gameExe)")
        } catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }
    'fpspreset-admin' { try { Emit (Set-MaxFpsPreset "$($P.gameExe)") } catch { Emit @{ ok = $false; msg = $_.Exception.Message } } }

    'cleanscan' { Emit (Get-CleanScan "$($P.gameExe)") }
    'cleanrun'  { Emit (Invoke-Clean @($P.ids) "$($P.gameExe)") }
    'profileexport' {
        try { $n = Export-RosProfile "$($P.gameExe)" "$($P.path)" "$($P.name)" "$($P.author)"; Emit @{ ok = $true; msg = "Profile saved ($n settings files)." } }
        catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }
    'profileread' { try { Emit (Read-RosProfile "$($P.path)") } catch { Emit @{ ok = $false; msg = $_.Exception.Message } } }
    'profileimport' {
        try {
            if (Game-Running $P.gameExe) { Emit @{ ok = $false; msg = 'Close ROS first - the game overwrites its settings while running.' }; break }
            $docs = Get-GameDocs "$($P.gameExe)"
            if ($docs -and -not (Test-Writable (Join-Path $docs 'basic_settings.txt'))) { Emit (Invoke-Elevated 'profileimport-admin'); break }
            Emit (Import-RosProfile "$($P.gameExe)" "$($P.path)" ([bool]$P.launcher))
        } catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }
    'profileimport-admin' { try { Emit (Import-RosProfile "$($P.gameExe)" "$($P.path)" ([bool]$P.launcher)) } catch { Emit @{ ok = $false; msg = $_.Exception.Message } } }
    'profilerestore' {
        try {
            if (Game-Running $P.gameExe) { Emit @{ ok = $false; msg = 'Close ROS first.' }; break }
            $docs = Get-GameDocs "$($P.gameExe)"
            if ($docs -and -not (Test-Writable (Join-Path $docs 'basic_settings.txt'))) { Emit (Invoke-Elevated 'profilerestore-admin'); break }
            Emit (Restore-RosBackup "$($P.gameExe)")
        } catch { Emit @{ ok = $false; msg = $_.Exception.Message } }
    }
    'profilerestore-admin' { try { Emit (Restore-RosBackup "$($P.gameExe)") } catch { Emit @{ ok = $false; msg = $_.Exception.Message } } }


    'hello' { Emit @{ ok = $true; ps = "$($PSVersionTable.PSVersion)" } }
    'selftest' {
        $r = [ordered]@{ ok = $true }
        $r.ps = "$($PSVersionTable.PSVersion)"
        $r.admin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
        $r.dataWritable = $false; try { $t = Join-Path $DataDir 'selftest.tmp'; Set-Content -LiteralPath $t -Value 'ok'; Remove-Item -LiteralPath $t -Force; $r.dataWritable = $true } catch { }
        $r.wmi = $false; try { $null = Get-CimInstance Win32_OperatingSystem -ErrorAction Stop; $r.wmi = $true } catch { }
        $r.powercfg = [bool](Get-ActiveScheme)
        $r.memIntegrity = Get-MemoryIntegrity
        $r.netsh = $false; try { $null = netsh wlan show interfaces 2>$null; $r.netsh = $true } catch { }
        $exe = "$($P.gameExe)"
        $r.gameFound = [bool]($exe -and (Test-Path -LiteralPath $exe))
        $docs = Get-GameDocs $exe
        $r.gameSettings = [bool]($docs -and (Test-Path -LiteralPath (Join-Path $docs 'basic_settings.txt')))
        $r.gameSettingsWritable = [bool]($r.gameSettings -and (Test-Writable (Join-Path $docs 'basic_settings.txt')))
        $r.launcherFile = Test-Path -LiteralPath $LauncherFile
        $r.undoState = Test-Path -LiteralPath $StateFile
        $d = Get-CimInstance Win32_LogicalDisk -Filter "DeviceID='C:'" -ErrorAction SilentlyContinue
        $r.freeGB = $(if ($d) { [math]::Round($d.FreeSpace / 1GB, 1) } else { $null })
        $os = Get-CimInstance Win32_OperatingSystem -ErrorAction SilentlyContinue
        $r.os = "$($os.Caption) $($os.Version)"
        Emit $r
    }
    default { Emit @{ ok = $false; msg = "Unknown action $Action" } }
}
} finally {
    if ($lock) { try { $lock.ReleaseMutex() } catch { }; $lock.Dispose() }
}
}

# ---------------- run ----------------
# serve: stay running and answer requests on stdin ("<id> <action> <base64 data>"), one JSON line back each
if ($Action -eq 'serve') {
    try { [Console]::InputEncoding = [Text.Encoding]::UTF8 } catch { }
    while ($true) {
        $line = [Console]::In.ReadLine()
        if ($null -eq $line) { break }
        $parts = @($line -split ' ', 3)
        if ($parts.Count -lt 2) { continue }
        $id = $parts[0]
        $script:Data = $(if ($parts.Count -gt 2) { $parts[2].Trim() } else { '' })
        $script:P = $null
        if ($script:Data) { try { $script:P = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($script:Data)) | ConvertFrom-Json } catch { $script:P = $null } }
        $res = $null
        try {
            $outs = @(Invoke-Action $parts[1])
            $j = $outs | Where-Object { "$_".StartsWith('@@JSON@@') } | Select-Object -Last 1
            $res = $(if ($j) { "$j".Substring(8) } else { '{"ok":false,"msg":"No result"}' })
        } catch {
            $res = ConvertTo-Json -InputObject @{ ok = $false; msg = $_.Exception.Message } -Compress
        }
        [Console]::Out.WriteLine("@@R@@$id@@$res")
        [Console]::Out.Flush()
    }
    exit
}
Invoke-Action $Action
