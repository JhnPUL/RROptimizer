@echo off
rem Builds "ROS Optimizer.exe" - needs Go 1.24+ (https://go.dev/dl/)
cd /d "%~dp0"
set GOFLAGS=
go build -mod=vendor -trimpath -ldflags "-s -w -H windowsgui" -o "ROS Optimizer.exe" .
if errorlevel 1 (echo. & echo Build failed. & pause & exit /b 1)
if defined SIGN_PFX (
  echo Signing with %SIGN_PFX% ...
  signtool sign /f "%SIGN_PFX%" /p "%SIGN_PASS%" /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 "ROS Optimizer.exe"
  if errorlevel 1 (echo Signing failed - is signtool from the Windows SDK on PATH? & pause & exit /b 1)
)
echo. & echo Built: "%~dp0ROS Optimizer.exe"
certutil -hashfile "ROS Optimizer.exe" SHA256
pause
