#!/bin/sh
# 在 Alpine Linux 上安装 GoBlog 并设置开机自启（需 root）
# 用法：把 goblog 二进制放到本脚本同一目录，然后执行 sh install.sh
#
# 安装后：
#   程序      /usr/local/bin/goblog
#   配置文件  /etc/goblog/goblog.conf
#   数据目录  /var/lib/goblog
#   运行用户  goblog（自动创建，不能登录）
set -e

DIR="$(cd "$(dirname "$0")" && pwd)"
BIN="$DIR/goblog"
[ -f "$BIN" ] || BIN="$DIR/../goblog"
if [ ! -f "$BIN" ]; then
	echo "找不到 goblog 二进制文件，请把它放到本脚本同一目录。" >&2
	exit 1
fi
CONF=/etc/goblog/goblog.conf

if [ -f "$CONF" ] && /usr/local/bin/goblog -c "$CONF" status >/dev/null 2>&1; then
	echo "==> 停止正在运行的旧版本"
	/usr/local/bin/goblog -c "$CONF" stop
fi

echo "==> 安装程序到 /usr/local/bin/goblog"
install -m 0755 "$BIN" /usr/local/bin/goblog

if ! id goblog >/dev/null 2>&1; then
	echo "==> 创建系统用户 goblog"
	addgroup -S goblog
	adduser -S -D -H -h /var/lib/goblog -s /sbin/nologin -G goblog goblog
fi
mkdir -p /var/lib/goblog
chown goblog:goblog /var/lib/goblog

NEWCONF=0
if [ ! -f "$CONF" ]; then
	echo "==> 生成配置文件 $CONF"
	/usr/local/bin/goblog -c "$CONF" init >/dev/null
	sed -i \
		-e 's|^data_dir = .*|data_dir = /var/lib/goblog|' \
		-e 's|^user =.*|user = goblog|' \
		"$CONF"
	NEWCONF=1
fi
chown root:goblog "$CONF"
chmod 640 "$CONF"

echo "==> 安装开机自启服务"
install -m 0755 "$DIR/goblog.openrc" /etc/init.d/goblog
rc-update add goblog default >/dev/null

echo
if [ "$NEWCONF" = 1 ]; then
	echo "安装完成！接下来："
	echo "  1. 编辑配置文件：vi $CONF"
	echo "     填写 [smtp] 发信服务器、[login] allowed_emails 白名单"
	echo "  2. 测试发信：goblog -c $CONF test-mail 你的邮箱"
	echo "  3. 启动：rc-service goblog start   （或 goblog -c $CONF start）"
else
	echo "==> 启动服务"
	rc-service goblog start
fi
