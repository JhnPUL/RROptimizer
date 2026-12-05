@echo off
rem Builds "ROS Optimizer.exe" - needs Go 1.24+ (https://go.dev/dl/)
cd /d "%~dp0"
set GOFLAGS=
go build -mod=vendor -trimpath -ldflags "-s -w -H windowsgui" -o "ROS Optimizer.exe" .
if errorlevel 1 (echo. & echo Build failed. & pause & exit /b 1)
echo. & echo Built: "%~dp0ROS Optimizer.exe"
pause
