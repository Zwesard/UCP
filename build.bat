@echo off
chcp 65001 >nul
cd /d "%~dp0"
where go >nul 2>nul || (echo Go не найден. Установите с https://go.dev/dl/ & pause & exit /b 1)
rem Версия берётся из самой программы (app.go): "Update Checker 1.5.0"
for /f "tokens=3" %%v in ('go run . --version') do set VER=%%v
if "%VER%"=="" (echo Не удалось определить версию & pause & exit /b 1)
echo Сборка Update Checker v%VER% ...
go build -trimpath -ldflags "-s -w -H=windowsgui -X main.Version=%VER%" -o UpdateChecker-Portable-v%VER%.exe . || (pause & exit /b 1)
echo Готово: UpdateChecker-Portable-v%VER%.exe
pause
