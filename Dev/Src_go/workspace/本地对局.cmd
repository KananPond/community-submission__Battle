@echo off
rem Pure ASCII launcher; builds the local engine copy and runs a quick check.
setlocal
chcp 65001 >nul
cd /d "%~dp0"
where go >nul 2>nul || (echo [firefight] Go not found in PATH & exit /b 1)
echo [1/3] Building local arena...
pushd arena
go build -o arena.exe ./cmd/arena || (popd & exit /b 1)
popd
echo [2/3] Building your bot...
go build -o mybot.exe ./bot || exit /b 1
echo [3/3] Running 20-turn local match + replay viewer...
arena\arena.exe run --map-dir arena\Maps --map d01-demerthin --bot-blue "%CD%\mybot.exe" --turns 20 --record replays\local.json
arena\arena.exe replay --in replays\local.json --html replays\local.html --verify
echo Done. Replay viewer: replays\local.html
endlocal
