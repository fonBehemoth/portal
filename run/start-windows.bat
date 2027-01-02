@echo off
rem Starts the trial: LiveKit (calls) + Portal server. Open http://localhost:8080 afterwards.
cd /d "%~dp0"
if not exist data mkdir data
if not exist data\livekit.secret (
  powershell -NoProfile -Command "$b=New-Object byte[] 32; [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b); [IO.File]::WriteAllText('data\livekit.secret', -join ($b | %% { $_.ToString('x2') }))"
)
set /p LKSECRET=<data\livekit.secret
set LIVEKIT_KEYS=portal: %LKSECRET%
start "LiveKit" bin\livekit-server.exe --config livekit.yaml
if not exist data\speechd.secret (
  powershell -NoProfile -Command "$b=New-Object byte[] 32; [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b); [IO.File]::WriteAllText('data\speechd.secret', -join ($b | %% { $_.ToString('x2') }))"
)
set PORTAL_SPEECH_URL=
if exist speechd.bat (
  start "Speech" speechd.bat
  set PORTAL_SPEECH_URL=http://127.0.0.1:8791
)
set PORTAL_TRANSCRIBER=
if exist transcriber.bat set PORTAL_TRANSCRIBER=transcriber.bat
bin\portal.exe serve -data data -web web -addr 127.0.0.1:8080 -transcriber "%PORTAL_TRANSCRIBER%" -speech "%PORTAL_SPEECH_URL%"
