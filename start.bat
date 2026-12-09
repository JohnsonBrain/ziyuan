@echo off
setlocal
title Ziyuan CMS Aggregator (Running - DO NOT CLOSE)
cd /d "%~dp0backend"
set GOTOOLCHAIN=local
set FORCE_BUILD=0
if /i "%1"=="--build" set FORCE_BUILD=1
if /i "%1"=="-b" set FORCE_BUILD=1

echo ==================================================
echo   Ziyuan CMS Video Aggregator ^& Downloader
echo ==================================================
echo.

rem ---------------------------------------------------------
rem 1. Build the frontend when dist is missing or --build
rem ---------------------------------------------------------
if "%FORCE_BUILD%"=="1" goto build_frontend
if exist "..\frontend\dist\index.html" (
    echo [INFO] Using existing frontend build in frontend\dist\index.html.
    echo        To recompile after editing frontend code, run: start.bat --build
    echo.
    goto frontend_ready
)

:build_frontend
where node >nul 2>nul
if errorlevel 1 goto frontend_missing_tool
where npm >nul 2>nul
if errorlevel 1 goto frontend_missing_tool

pushd "..\frontend"
if not exist "node_modules" (
    echo [BUILD] Installing frontend dependencies...
    call npm ci --no-audit --no-fund
    if errorlevel 1 (
        echo [ERROR] npm ci failed. Please run "cd frontend ^&^& npm ci" manually.
        popd
        pause
        exit /b 1
    )
)
echo [BUILD] Building frontend bundle...
call npm run build
if errorlevel 1 (
    echo [ERROR] Frontend build failed.
    popd
    pause
    exit /b 1
)
popd
goto frontend_ready

:frontend_missing_tool
echo [WARN] Node.js/npm not found or frontend is not built.
echo        The web UI will not be available until you install Node.js and run:
echo             cd frontend
echo             npm ci
echo             npm run build
echo        Or run: start.bat --build
echo.

:frontend_ready

rem ---------------------------------------------------------
rem 2. Always rebuild the backend from source when Go exists.
rem    (No prebuilt binary is committed; always build from source
rem    so the running server matches the current code.)
rem ---------------------------------------------------------
where go >nul 2>nul
if errorlevel 1 goto no_go

echo [BUILD] Building backend server with Go...
go build -ldflags="-s -w" -o server.exe ./cmd/server
if errorlevel 1 (
    echo [ERROR] Go build failed. Is another server.exe instance still running?
    pause
    exit /b 1
)
goto run_server

:no_go
if exist "server.exe" (
    echo [WARN] Go compiler not found. Running the existing server.exe,
    echo        which may not include the latest source changes.
    goto run_server
)
echo [ERROR] backend\server.exe is missing and Go is not installed in PATH!
pause
exit /b 1

:run_server

echo.
echo [INFO] Backend server starting at: http://localhost:8080
echo [INFO] NOTE: Please KEEP THIS WINDOW OPEN while using the web app.
echo.

rem Launch default browser after short 1.2s delay to guarantee server is listening
start /min "" cmd /c "timeout /t 1 /nobreak >nul & start http://localhost:8080"

server.exe
if errorlevel 1 (
    echo.
    echo [ERROR] Server exited with code %errorlevel%.
    pause
)
