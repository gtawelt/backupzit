@echo off
rem Builds the BackupZit Windows recovery ISO from this kit: double-click it.
rem It asks for administrator rights, installs Microsoft's Windows ADK and
rem its Windows PE add-on when they are missing (after asking), and writes
rem backupzit-recovery.iso into this folder. See README.txt.
setlocal
cd /d "%~dp0"
net session >nul 2>&1
if errorlevel 1 (
    echo Asking for administrator rights...
    set "BZ_SELF=%~f0"
    powershell -NoProfile -Command "Start-Process -Verb RunAs -FilePath $env:ComSpec -ArgumentList ('/c \"\"' + $env:BZ_SELF + '\"\"')"
    exit /b
)
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0make-recovery-iso.ps1" %*
echo.
pause
