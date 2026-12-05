#!/bin/sh
# Instalador do Probe Link (versao Go) para OPNsense
# Substitui automaticamente a versao Python (via pkg ou manual),
# preservando /conf/config.xml e /var/db/probelink.sqlite.
set -eu

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

if [ "$(id -u)" -ne 0 ]; then
	echo "Execute este script com sudo/root no OPNsense." >&2
	exit 1
fi

ARCH="$(uname -m)"
case "$ARCH" in
	amd64|x86_64) GO_ARCH="amd64" ;;
	arm64|aarch64) GO_ARCH="arm64" ;;
	*) GO_ARCH="amd64" ;;
esac

BIN_PATH="${ROOT_DIR}/dist/probelinkd-freebsd-${GO_ARCH}"
if [ ! -f "${BIN_PATH}" ]; then
	BIN_PATH="${ROOT_DIR}/dist/probelinkd-freebsd-amd64"
fi
if [ ! -f "${BIN_PATH}" ]; then
	echo "Binario probelinkd nao encontrado. Compile antes com 'make package'." >&2
	exit 1
fi

echo "==> Parando versao anterior do Probe Link (se estiver rodando)..."
if [ -x /usr/local/etc/rc.d/monitor_link ]; then
	service monitor_link stop 2>/dev/null || /usr/local/etc/rc.d/monitor_link stop 2>/dev/null || true
fi
pkill -TERM -f "monitor_links_wrapper.sh" 2>/dev/null || true
pkill -TERM -f "probe_link.py" 2>/dev/null || true
pkill -TERM -x "probelinkd" 2>/dev/null || true
sleep 1

if pkg info -e os-probelink >/dev/null 2>&1; then
	echo "==> Removendo pacote pkg antigo (os-probelink Python)..."
	pkg delete -y os-probelink || true
fi

# Limpa resquicios do daemon Python antigo
rm -f /usr/local/bin/probe_link.py
rm -rf /usr/local/bin/probelink

echo "==> Instalando binario probelinkd..."
install -m 0755 "${BIN_PATH}" /usr/local/bin/probelinkd

echo "==> Copiando arquivos do plugin OPNsense para /usr/local/..."
cp -R "${ROOT_DIR}/plugin-probe/usr/local/." /usr/local/

chmod 0755 /usr/local/bin/probelinkd \
           /usr/local/bin/monitor_links_wrapper.sh \
           /usr/local/etc/rc.d/monitor_link

echo "==> Configurando rotina de backup do banco (cron/configd)..."
cat > /usr/local/bin/probelink_backup.sh <<'EOF'
#!/bin/sh
rm -f /var/db/probelink_backup.sqlite
sqlite3 /var/db/probelink.sqlite "VACUUM INTO '/var/db/probelink_backup.sqlite'"
EOF
chmod 0755 /usr/local/bin/probelink_backup.sh

cat > /usr/local/opnsense/service/conf/actions.d/actions_probelink_backup.conf <<'EOF'
[backup]
command:/usr/local/bin/probelink_backup.sh
parameters:
type:script
message:Realizando backup do banco de dados do ProbeLink
description:ProbeLink: Backup do Banco de Dados
EOF
chmod 0644 /usr/local/opnsense/service/conf/actions.d/actions_probelink_backup.conf

echo "==> Habilitando servico em /etc/rc.conf.d/monitor_link..."
mkdir -p /etc/rc.conf.d
echo 'monitor_link_enable="YES"' > /etc/rc.conf.d/monitor_link

echo "==> Limpando caches de menu/ACL/templates do OPNsense..."
/usr/local/sbin/configctl -d template reload || true
rm -rf /usr/local/opnsense/mvc/app/cache/* 2>/dev/null || true
rm -f /tmp/opnsense_menu_cache.xml 2>/dev/null || true
rm -f /tmp/opnsense_acl_cache.json 2>/dev/null || true
rm -f /var/lib/php/tmp/opnsense_menu_cache.xml 2>/dev/null || true
rm -f /var/lib/php/tmp/opnsense_acl_cache.json 2>/dev/null || true

echo "==> Reiniciando configd e recarregando WebGUI..."
service configd restart || true
/usr/local/sbin/pluginctl -c webgui || true

echo "==> Validando binario (health check)..."
/usr/local/bin/probelinkd --check

echo "==> Iniciando servico monitor_link..."
service monitor_link start

echo "==> Concluido! Acesse no OPNsense: Monitoramento > ProbeLink"
