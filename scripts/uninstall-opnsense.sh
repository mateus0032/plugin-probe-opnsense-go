#!/bin/sh
# Desinstalador do Probe Link (versao Go) para OPNsense
# Preserva /conf/config.xml e /var/db/probelink.sqlite.
set -eu

if [ "$(id -u)" -ne 0 ]; then
	echo "Execute este script com sudo/root no OPNsense." >&2
	exit 1
fi

echo "==> Parando servico monitor_link..."
service monitor_link stop 2>/dev/null || true
pkill -TERM -f "monitor_links_wrapper.sh" 2>/dev/null || true
pkill -TERM -x "probelinkd" 2>/dev/null || true

echo "==> Removendo arquivos do Probe Link..."
rm -f /usr/local/bin/probelinkd \
      /usr/local/bin/monitor_links_wrapper.sh \
      /usr/local/bin/probelink_backup.sh \
      /usr/local/etc/rc.d/monitor_link \
      /usr/local/etc/inc/plugins.inc.d/probelink.inc \
      /usr/local/opnsense/service/conf/actions.d/actions_probelink.conf \
      /usr/local/opnsense/service/conf/actions.d/actions_probelink_backup.conf \
      /usr/local/opnsense/www/js/widgets/Metadata/OPNsense.ProbeLink.xml \
      /usr/local/opnsense/www/js/widgets/ProbeLinkChart.js \
      /usr/local/opnsense/www/js/widgets/ProbeLinkCharts.js \
      /usr/local/opnsense/www/js/widgets/ProbeLinkStatusWidget.js \
      /etc/rc.conf.d/monitor_link
rm -rf /usr/local/opnsense/mvc/app/controllers/OPNsense/ProbeLink \
       /usr/local/opnsense/mvc/app/models/OPNsense/ProbeLink \
       /usr/local/opnsense/mvc/app/views/OPNsense/ProbeLink

rm -rf /usr/local/opnsense/mvc/app/cache/* 2>/dev/null || true
rm -f /tmp/opnsense_menu_cache.xml /tmp/opnsense_acl_cache.json \
      /var/lib/php/tmp/opnsense_menu_cache.xml /var/lib/php/tmp/opnsense_acl_cache.json 2>/dev/null || true

service configd restart || true
/usr/local/sbin/pluginctl -c webgui || true

echo "==> Probe Link removido. Configuracao (/conf/config.xml) e /var/db/probelink.sqlite foram mantidos."
