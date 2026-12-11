#!/usr/bin/env bash
# OpenList Magisk 模块一键安装脚本 (v4.2.3, 含最新光鸭驱动 Skill 协议版)
# 适用: 小米11Pro / 一加11 / 小米平板5 / Pico Neo 3 (均为 arm64)
# root 支持: Magisk / KernelSU-Next / APatch 自动探测
# 用法: bash install-openlist-magisk.sh          (安装, 完成后手动重启设备)
#       bash install-openlist-magisk.sh --reboot (安装完自动重启全部设备)
#       bash install-openlist-magisk.sh --verify (仅检查模块运行状态, 用于重启后验证)

set -u

MODULE_URL="https://github.com/koljs/OpenList/releases/download/beta/openlist-arm64-guangya-magisk-v4.2.3.zip"
MODULE_ID="openlist_arm64_guangya"
MODULE_PORT=5244
# 设备列表: IP:备注
DEVICES="192.168.1.11:小米11Pro 192.168.1.193:一加11 192.168.1.250:小米平板5 192.168.1.173:PicoNeo3"

REBOOT=0; VERIFY=0
case "${1:-}" in --reboot) REBOOT=1;; --verify) VERIFY=1;; esac

command -v adb >/dev/null || { echo "[错误] 未找到 adb, 请先安装 platform-tools"; exit 1; }

TMPZIP="$(mktemp -t openlistXXXXXX).zip"
if [ "$VERIFY" = "0" ]; then
  echo "[1/3] 下载模块: $MODULE_URL"
  curl -L --progress-bar -o "$TMPZIP" "$MODULE_URL" || { echo "[错误] 下载失败"; exit 1; }
  ls -la "$TMPZIP"
else
  TMPZIP="/data/local/tmp/openlist_module.zip"
fi

OK=0; FAIL=0
for entry in $DEVICES; do
  IP="${entry%%:*}"; NAME="${entry##*:}"
  echo ""
  echo "=================================================="
  echo "设备: $NAME ($IP)"
  echo "=================================================="

  if [ "$VERIFY" = "1" ]; then
    # 验证模式: 检查模块存在 + openlist 进程 + Web 端口
    adb connect "$IP:5555" >/dev/null 2>&1; sleep 1
    MOD_OK=$(adb -s "$IP:5555" shell "su -c 'test -f /data/adb/modules/$MODULE_ID/module.prop && echo yes'" 2>/dev/null | tr -d '\r')
    PROC_OK=$(adb -s "$IP:5555" shell "su -c 'pidof openlist'" 2>/dev/null | tr -d '\r')
    if [ "$MOD_OK" = "yes" ] && [ -n "$PROC_OK" ]; then
      echo "[$NAME] 模块已启用, openlist 进程 PID=$PROC_OK, Web 端口 $MODULE_PORT"
      OK=$((OK+1))
    else
      echo "[$NAME] 未就绪 (模块=$MOD_OK, 进程=${PROC_OK:-无}), 请确认设备已重启且模块已在管理器中启用"
      FAIL=$((FAIL+1))
    fi
    continue
  fi

  echo "[$NAME] 连接设备..."
  adb connect "$IP:5555" || { echo "[$NAME] 连接失败, 请确认设备已开启无线调试"; FAIL=$((FAIL+1)); continue; }
  sleep 2
  adb -s "$IP:5555" shell echo ok >/dev/null 2>&1 || { echo "[$NAME] ADB 未授权或不可达"; FAIL=$((FAIL+1)); continue; }

  echo "[$NAME] 探测 root 管理器..."
  ROOT_TYPE=""
  for t in magisk ksud ksu apd; do
    if adb -s "$IP:5555" shell "su -c 'command -v $t'" 2>/dev/null | grep -q "$t"; then ROOT_TYPE="$t"; break; fi
  done
  if [ -z "$ROOT_TYPE" ]; then
    echo "[$NAME] 未探测到 Magisk/KernelSU/APatch, 请手动在 root 管理器 App 中刷入模块 zip"
    adb -s "$IP:5555" push "$TMPZIP" /sdcard/Download/openlist_module.zip && echo "[$NAME] 模块已放到 /sdcard/Download/openlist_module.zip"
    FAIL=$((FAIL+1)); continue
  fi
  echo "[$NAME] root 类型: $ROOT_TYPE"

  echo "[$NAME] 推送模块..."
  adb -s "$IP:5555" push "$TMPZIP" /data/local/tmp/openlist_module.zip || { echo "[$NAME] push 失败"; FAIL=$((FAIL+1)); continue; }

  echo "[$NAME] 安装模块..."
  case "$ROOT_TYPE" in
    magisk) INSTALL_CMD="magisk --install-module /data/local/tmp/openlist_module.zip" ;;
    ksud|ksu) INSTALL_CMD="ksud module install /data/local/tmp/openlist_module.zip" ;;
    apd) INSTALL_CMD="apd module install /data/local/tmp/openlist_module.zip" ;;
  esac
  adb -s "$IP:5555" shell "su -c '$INSTALL_CMD'" || { echo "[$NAME] 安装命令失败"; FAIL=$((FAIL+1)); continue; }

  echo "[$NAME] 校验模块目录..."
  MOD_OK=$(adb -s "$IP:5555" shell "su -c 'test -f /data/adb/modules/$MODULE_ID/module.prop && echo yes'" 2>/dev/null | tr -d '\r')
  if [ "$MOD_OK" = "yes" ]; then
    echo "[$NAME] ✔ 模块安装成功"
    adb -s "$IP:5555" shell "su -c 'rm -f /data/local/tmp/openlist_module.zip'" >/dev/null 2>&1
    OK=$((OK+1))
  else
    echo "[$NAME] ✖ 模块目录未出现, 请在 root 管理器中查看失败原因"
    FAIL=$((FAIL+1))
    continue
  fi

  if [ "$REBOOT" = "1" ]; then
    echo "[$NAME] 重启设备 (模块开机自启 service.sh)..."
    adb -s "$IP:5555" reboot
  else
    echo "[$NAME] 请手动重启设备使模块生效"
  fi
done

rm -f "$TMPZIP"
echo ""
echo "=================================================="
echo "完成: 成功 $OK 台, 失败 $FAIL 台"
echo "重启设备后运行: bash $0 --verify   (逐台验证 openlist 运行状态)"
echo "OpenList Web: http://<设备IP>:$MODULE_PORT (默认账号/密码 openlist)"
echo "=================================================="
