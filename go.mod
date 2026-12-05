module rosoptimizer

go 1.24

require (
	fyne.io/systray v1.11.0
	github.com/jchv/go-webview2 v0.0.0
	golang.org/x/sys v0.30.0
)

require (
	github.com/godbus/dbus/v5 v5.1.0 // indirect
	github.com/jchv/go-winloader v0.0.0-20250406163304-c1995be93bd1 // indirect
)

replace (
	fyne.io/systray => ../gomods/systray
	github.com/godbus/dbus/v5 => ../gomods/dbus
	github.com/jchv/go-webview2 => ../gomods/go-webview2
	github.com/jchv/go-winloader => ../gomods/go-winloader
	golang.org/x/sys => ../gomods/sys
)
