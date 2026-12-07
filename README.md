# ROS Optimizer (RROptimizer)

A launcher-style PC optimizer made only for **Rules of Survival** - ROS Reborn, ROS Origin, ROS Apex and the Steam version.

**[Download v2.7.2](https://github.com/JhnPUL/RROptimizer/raw/main/releases/ROS-Optimizer-2.7.2.zip)** (3.3 MB) - unzip it and run the Setup. It installs per user, no admin needed.
Windows may say "Windows protected your PC" because the app is not code-signed yet: click **More info > Run anyway**. You can check the file first, see [Is it safe?](#is-it-safe).

![ROS Optimizer demo](docs/demo.gif)

## What it does

| | |
|---|---|
| **Boost** | Forces the game onto your fast graphics card, best power plan, Game Mode on, Game Bar recording off, keeps ROS on the fast CPU cores, Wi-Fi at full power, pauses downloaders, closes apps you pick. Everything can be undone. |
| **Launcher** | Reads the ROS Reborn launcher settings and picks the best ones for your PC (DXVK, FPS cap, Smooth mode, other players' skins). |
| **Network** | Live ping and jitter to the game server, Wi-Fi band and signal check, one-click Fix Jitter. |
| **Clean** | Frees space safely (temp files, shader caches, crash dumps, old logs) and shows what else is filling your drive. |
| **Reports** | Your last matches (placement, kills, ping, jitter, spikes), before/after comparison of changes, suggestions, and a crash guard that explains crashes. |
| **Overlay** | Small click-through box on top of the game: ping, jitter, loss, FPS and 1% low (from the game's own log), CPU, GPU, RAM (time optional), in Small, Medium or Large. `Ctrl+Shift+H`. |
| **Simple mode** | Default view: only Home with Smart Setup, Need help (copies a report for Discord) and PLAY. PRO MODE in the top bar shows every tab. |
| **Smart Setup** | Checks the PC (high-end / mid-range / low-end / potato, laptop, on battery) and sets boosts, Auto mode, launcher, DXVK and in-game graphics to match, with a plan shown first. Offered on first start. |
| **CPU full power** | While ROS runs: min processor state 100%, no core parking, aggressive turbo (AC side of the active plan). Restored when ROS closes, on Undo, and on next start after a crash. |
| **DXVK tuning** | Writes `dxvk.conf` next to ros64.exe with the launcher-keep header: shaders on all cores, VSync off, the launcher's FPS cap, optional live FPS/frame-time HUD. Keeps the player's other DXVK options; backup + restore. |
| **Max FPS preset** | In-game graphics (`graphics_settings.txt` + `rl_graphics_preferences.json`): lowest quality, shadows/MSAA/HD lighting off, highest frame rate. Keeps AOI (player view distance) and resolution. Backed up; Undo restores. |
| **No power throttling** | Opts ros64.exe out of Windows power throttling / EcoQoS (SetProcessInformation, ProcessPowerThrottling) so it is not slowed or moved to E-cores. Game process only. |
| **Smooth FPS cap** | Reads the player's own matches (local-perf FPS), caps at the step under ~90% of the median. Exact cap via DXVK when tuned, else the nearest launcher cap. |
| **NVIDIA profile** | NVAPI DRS: Prefer maximum performance + Threaded optimization for ros64.exe only (existing profile or a new one). Runs in a separate time-limited helper process (`--nvtool`), so a hung driver can't freeze the app. Restore puts the old values back. Only shown when an NVIDIA GPU answers. |
| **Pause background jobs** | During matches stops Windows Search, Delivery Optimization and BITS if they were running (via an admin task set up once), restarts exactly those after, also after a crash. |
| **Timer boost** | Windows timer at 0.5 ms while ROS runs for smoother frame pacing; released when ROS closes. |
| **RAM cleaner** | Mid-match, if free RAM drops under 1 GB, empties the Windows standby cache (like ISLC). Max once per 5 min, cached files only. One-time admin OK sets up a background task; Undo removes it. |
| **Boost benchmark** | Reports marks each match BOOST ON/OFF and compares FPS, 1% low, stutters, ping and jitter. |
| **Auto update** | New versions install inside the app: it downloads, checks and restarts by itself. Never during a match. |
| **Auto mode** | Waits in the tray, boosts when ROS starts and relaxes when it closes. `Ctrl+Shift+O` shows the app anytime. |
| **Self-check** | Tests every part on your PC and exports a report you can send when something goes wrong. Clanmates: see [docs/TESTING.md](docs/TESTING.md). |

| Home | Launcher |
|---|---|
| ![Home](docs/home.png) | ![Launcher](docs/launcher.png) |
| **Network** | **Reports** |
| ![Network](docs/network.png) | ![Reports](docs/reports.png) |
| **Clean** | **Self-check** |
| ![Clean](docs/clean.png) | ![Self-check](docs/selfcheck.png) |

## Is it safe?

- **It never touches the game program or its memory.** It changes Windows settings, the game's own settings files and the ROS Reborn launcher's settings file - things you could change yourself. The overlay is a separate window drawn on top of the screen.
- **Everything is undoable**: Settings > Undo all tweaks, or uninstall it (Windows Settings > Apps), which undoes the tweaks first. Settings files are backed up before they are changed.
- **Check the download**: the SHA-256 fingerprints are in [`releases/SHA256SUMS.txt`](releases/SHA256SUMS.txt). In PowerShell: `Get-FileHash .\ROS-Optimizer-2.7.2.zip`. You can also upload the zip to [VirusTotal](https://www.virustotal.com) - new unsigned apps that run PowerShell are sometimes flagged by one or two engines; the source is all here to read.

## How it works

- **Go host** (`main.go`, `engine.go`, `report.go`, `overlay.go`, `install.go`): a native Windows window using the built-in **WebView2** browser engine, plus the tray icon, hotkeys, Auto mode watcher, ping, overlay and self-installer. ~8 MB, no Electron.
- **PowerShell engine** (`engine/engine.ps1`): the Windows work - game detection, system info, boosts and undo, launcher settings, network checks, cleaner, profiles. Two engines stay running in the background so actions answer in milliseconds instead of starting PowerShell every time.
- **UI** (`ui/`): HTML/CSS/JS - `app.js` logic, `styles.css` look, `bridge.js` connects to the Go host.
- **Data the app reads**: the game's own log for match reports, the ROS Reborn launcher's log for crashes and DXVK history.

## Build it (Windows)

1. Install **Go 1.24+** from https://go.dev/dl/
2. Double-click `build.bat`, or run:

```
go build -mod=vendor -trimpath -ldflags "-s -w -H windowsgui" -o "ROS Optimizer.exe" .
```

Everything it needs is in `vendor/` (no internet needed).

### Code signing (optional)

Signing removes the "Windows protected your PC" warning and most antivirus flags. You need a code-signing certificate. Options: **Certum Open Source Code Signing** (cheap, for open-source projects), **SignPath.io** (free for open-source projects), or **Azure Trusted Signing** (monthly fee). With a `.pfx` certificate, set two variables before running `build.bat` and it signs the exe automatically:

```
set SIGN_PFX=C:\path\to\cert.pfx
set SIGN_PASS=your-password
build.bat
```

(`signtool.exe` comes with the Windows SDK.)

## Publish a new version

1. Change `AppVersion` in `main.go` and build.
2. Zip the exe as `releases/ROS-Optimizer-X.Y.Z.zip` and add its SHA-256 to `releases/SHA256SUMS.txt`.
3. Update `latest.json` (`version`, `url`, `sha256`, `setupSha256`, `notes`) and push. Installed copies (2.3.0+) download, check and install it by themselves within 6 hours, or right away with Settings > Update now. They never restart during a match, and a file that doesn't match its SHA-256 is never installed.

## Project layout

| Path | What it is |
|---|---|
| `main.go` | Window, tray, hotkeys, Auto mode, bindings for the UI |
| `engine.go` | Pool of always-running PowerShell engines |
| `engine/engine.ps1` | The Windows work (called as `-Action <name>`, or `-Action serve` for the pool) |
| `report.go` | Match reports, crash guard, DXVK history |
| `overlay.go` | In-game overlay window |
| `install.go` | Self-installer, uninstaller |
| `nvprofile.go` | NVIDIA driver profile helper (NVAPI DRS, separate process with time limit) |
| `perf.go` | Timer boost, RAM cleaner trigger, live FPS, boost history |
| `update.go` | In-app updater: download, SHA-256 check, swap the exe, restart |
| `log.go` | Error log: `%LOCALAPPDATA%\ROS-Optimizer\logs\rosopt.log` |
| `ui/` | The interface |
| `vendor/` | Libraries: `jchv/go-webview2` (patched: background calls + message hook), `fyne.io/systray`, `golang.org/x/sys` |

Made by GARU (DMN | #R Garu). Not affiliated with NetEase or any ROS server.
