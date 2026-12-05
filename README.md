# ROS Optimizer (RROptimizer)

**[Download the latest version](https://github.com/JhnPUL/RROptimizer/raw/main/releases/ROS-Optimizer-2.1.1.zip)** - unzip it and run the Setup. Windows may say "Windows protected your PC": click More info > Run anyway.

## What it does

- **Boost**: fast GPU for the game, best power plan, Game Mode, no Game Bar recording, fast CPU cores only, closes apps you pick - all undoable.
- **Launcher**: reads the ROS Reborn launcher settings and applies the best ones for your PC (DXVK, FPS cap, Smooth mode, skins).
- **Network**: live ping and jitter to the game server, Wi-Fi check, Fix Jitter.
- **Clean**: frees space safely (temp, shader cache, crash dumps) and shows what else is big.
- **Reports**: your last matches (placement, kills, ping, jitter, spikes) and a crash guard.
- **Share**: save your sensitivities and settings as a `.rosprofile` for your clan.
- **Auto mode**: waits in the tray, boosts when ROS starts and relaxes when it closes.

A launcher-style PC optimizer made only for **Rules of Survival** (ROS Reborn, ROS Origin, ROS Apex, Steam).
Native Windows app: a Go host + the Windows WebView2 browser engine, ~8 MB, no installer needed (it installs itself).

## Build it (on Windows)

1. Install **Go 1.24+** from https://go.dev/dl/
2. Double-click `build.bat`, or run in this folder:

```
go build -mod=vendor -trimpath -ldflags "-s -w -H windowsgui" -o "ROS Optimizer.exe" .
```

Everything it needs is in `vendor/` (no internet needed to build).

## Project layout

| Path | What it is |
|---|---|
| `main.go` | Native host: window, tray icon, Ctrl+Shift+O hotkey, Auto mode watcher, ping, file dialogs, start-with-Windows, update check. Exposes `go_*` / `ui_*` functions to the UI. |
| `install.go` | Self-installer / updater / uninstaller (per-user, `%LOCALAPPDATA%\Programs\ROS Optimizer`, Start menu + desktop shortcuts, Windows "Installed apps" entry). |
| `report.go` | Match reports (reads the game's `local_update\logs\new_ros_logon.jsonl`) and crash guard (reads the launcher's `launcher.log`). |
| `engine/engine.ps1` | PowerShell engine that does the Windows work: game detection, system info, boosts + undo, launcher settings, network, space cleaner, settings profiles. Called as `engine.ps1 -Action <name> -Data <base64 json>`. |
| `ui/` | The whole interface (HTML/CSS/JS). `app.js` = logic, `bridge.js` = connects the UI to the native host, `bg.js` = animated background, `styles.css` = look. |
| `assets/` | Icon (`icon.ico`, `icon.png`). |
| `app.manifest`, `rsrc_windows_amd64.syso` | Windows manifest (DPI awareness, no admin) + icon compiled into the exe. |
| `vendor/` | Libraries: `jchv/go-webview2` (patched, see below), `fyne.io/systray`, `golang.org/x/sys`. |

## Common changes

- **Version**: `AppVersion` in `main.go` (the installer compares it).
- **Update check**: `UpdateURL` in `main.go` points to `latest.json` in this repo. To publish a version: bump `AppVersion`, build, put the zip in `releases/`, and update `latest.json`. Format: `{"version":"2.2.0","url":"https://...","notes":"..."}`, or at build time: `-ldflags "-X main.UpdateURL=https://..."`.
- **Colors / look**: CSS variables at the top of `ui/styles.css` (`--y` yellow, `--o` orange).
- **New Windows tweak**: add it to the `optimize` and `undo` actions in `engine/engine.ps1` (use `Set-Tracked` so Undo can restore it), then add a toggle to `TOGGLES` in `ui/app.js`.
- **New icon**: replace `assets/icon.ico`, then rebuild the `.syso` with [rsrc](https://github.com/akavel/rsrc):
  `rsrc -manifest app.manifest -ico assets/icon.ico -arch amd64 -o rsrc_windows_amd64.syso`

## Library patch

`vendor/github.com/jchv/go-webview2/webview.go` has two small changes:
1. UI calls whose name does not start with `ui_` run in the background, so slow PowerShell work never freezes the window.
2. `MessageHook` lets the app handle window messages first (hotkey, close-to-tray).

## Where it keeps data

- `%LOCALAPPDATA%\ROS-Optimizer\` — `config.json`, `undo.json` (original Windows values), `backups\` (settings before a profile import), `webview\`.
- Windows changes it can make (all undoable): GPU preference for the game, power plan, Game Bar capture, Game Mode, fullscreen optimizations, Wi-Fi power saving. Plus the game's own settings files and the ROS Reborn launcher's `launcher.json` (backed up first).

Made by GARU (DMN | #R Garu). Not affiliated with NetEase or any ROS server.
