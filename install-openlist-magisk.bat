@echo off
rem OpenList Magisk 模块一键安装脚本 (v4.2.3, 含最新光鸭驱动 Skill 协议版)
rem 适用: 小米11Pro / 一加11 / 小米平板5 / Pico Neo 3 (均为 arm64)
rem root 支持: Magisk / KernelSU-Next / APatch 自动探测
rem 用法: 双击运行安装, 完成后手动重启设备; 传 verify 参数仅检查运行状态

setlocal enabledelayedexpansion

set MODULE_URL=https://github.com/koljs/OpenList/releases/download/beta/openlist-arm64-guangya-magisk-v4.2.3.zip
set MODULE_ID=openlist_arm64_guangya
set MODULE_PORT=5244
set ZIP=%TEMP%\openlist_module.zip

where adb >nul 2>nul || (echo [错误] 未找到 adb, 请先安装 platform-tools 并加入 PATH & pause & exit /b 1)

if "%~1"=="verify" goto VERIFY

echo [1/2] 下载模块...
curl -L --progress-bar -o "%ZIP%" "%MODULE_URL%" || (echo [错误] 下载失败 & pause & exit /b 1)

echo [2/2] 逐台安装...
call :INSTALL_ONE 192.168.1.11 小米11Pro
call :INSTALL_ONE 192.168.1.193 一加11
call :INSTALL_ONE 192.168.1.250 小米平板5
call :INSTALL_ONE 192.168.1.173 PicoNeo3

del "%ZIP%" >nul 2>nul
echo.
echo 全部完成. 重启设备后运行: install-openlist-magisk.bat verify
echo OpenList Web: http://设备IP:%MODULE_PORT%
pause
exit /b 0

:INSTALL_ONE
set IP=%~1
set NAME=%~2
echo.
echo ========== 设备: %NAME% (%IP%) ==========
adb connect %IP%:5555 >nul 2>nul
timeout /t 2 /nobreak >nul
adb -s %IP%:5555 shell echo ok >nul 2>nul || (echo [%NAME%] 连接失败, 请确认设备已开启无线调试 & goto :eof)

echo [%NAME%] 探测 root 管理器...
set ROOT_TYPE=
adb -s %IP%:5555 shell "su -c 'command -v magisk'" 2>nul | findstr magisk >nul && set ROOT_TYPE=magisk
if "!ROOT_TYPE!"=="" adb -s %IP%:5555 shell "su -c 'command -v ksud'" 2>nul | findstr ksud >nul && set ROOT_TYPE=ksud
if "!ROOT_TYPE!"=="" adb -s %IP%:5555 shell "su -c 'command -v ksu'" 2>nul | findstr ksu >nul && set ROOT_TYPE=ksu
if "!ROOT_TYPE!"=="" adb -s %IP%:5555 shell "su -c 'command -v apd'" 2>nul | findstr apd >nul && set ROOT_TYPE=apd

if "!ROOT_TYPE!"=="" (
  echo [%NAME%] 未探测到 root 管理器, 模块已放到设备下载目录, 请在管理器 App 中手动刷入
  adb -s %IP%:5555 push "%ZIP%" /sdcard/Download/openlist_module.zip
  goto :eof
)
echo [%NAME%] root 类型: !ROOT_TYPE!

echo [%NAME%] 推送模块...
adb -s %IP%:5555 push "%ZIP%" /data/local/tmp/openlist_module.zip || (echo [%NAME%] push 失败 & goto :eof)

echo [%NAME%] 安装模块...
set CMD=magisk --install-module /data/local/tmp/openlist_module.zip
if "!ROOT_TYPE!"=="ksud" set CMD=ksud module install /data/local/tmp/openlist_module.zip
if "!ROOT_TYPE!"=="ksu"  set CMD=ksud module install /data/local/tmp/openlist_module.zip
if "!ROOT_TYPE!"=="apd"  set CMD=apd module install /data/local/tmp/openlist_module.zip
adb -s %IP%:5555 shell "su -c '!CMD!'"

echo [%NAME%] 校验...
adb -s %IP%:5555 shell "su -c 'test -f /data/adb/modules/%MODULE_ID%/module.prop && echo MODOK'" 2>nul | findstr MODOK >nul
if !errorlevel! equ 0 (
  echo [%NAME%] ^>^ 模块安装成功, 请重启设备生效
  adb -s %IP%:5555 shell "su -c 'rm -f /data/local/tmp/openlist_module.zip'" >nul 2>nul
) else (
  echo [%NAME%] X 模块目录未出现, 请在 root 管理器中查看失败原因
)
goto :eof

:VERIFY
for %%E in (192.168.1.11 192.168.1.193 192.168.1.250 192.168.1.173) do (
  adb connect %%E:5555 >nul 2>nul
  timeout /t 2 /nobreak >nul
  set PID=
  for /f %%P in ('adb -s %%E:5555 shell "su -c 'pidof openlist'" 2^>nul') do set PID=%%P
  if defined PID (echo [%%E] ^>^ openlist 运行中 PID=!PID!, Web: http://%%E:%MODULE_PORT%) else (echo [%%E] X 未运行, 请确认已重启且模块启用)
)
pause
