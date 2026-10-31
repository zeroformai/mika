@echo off
netstat -ano | findstr /C:":8875" | findstr LISTENING >nul
if %errorlevel%==0 exit /b 0
cd /d C:\code\mika_agent
set MIKA_HOST=127.0.0.1
set MIKA_PORT=8875
set MIKA_PROXY_PORT=8876
rem Run the control plane from a copy outside the workspace root. Windows
rem launches an executable that carries a Low integrity label at Low
rem integrity, and this workspace root can carry that label; a Low integrity
rem server cannot write data\mika.sqlite, which breaks login and registration.
copy /Y "C:\code\mika_agent\mika.exe" "C:\code\mika_agent\build\mika-runtime.exe" >nul
start "" /MIN "C:\code\mika_agent\build\mika-runtime.exe"
