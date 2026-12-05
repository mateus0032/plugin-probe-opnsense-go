#!/bin/sh
#
# pkg-deinstall.sh — hook de pós-remoção do pacote pkg(8) do ProbeLink
# para OPNsense.
#
# A REMOÇÃO dos arquivos em si é feita pelo próprio `pkg delete` (a
# partir da lista de arquivos do pacote) -- não apagamos arquivo nenhum
# aqui. Este script só faz a orquestração de "desligar e desregistrar"
# que só faz sentido rodar DEPOIS que os arquivos já sumiram: parar o
# daemon, tirar do rc.conf, e avisar configd/WebGUI. Mesmo trabalho que
# uninstall_probelink.py já fazia à mão, exceto a remoção do banco de
# dados: por segurança, um hook de pacote não-interativo NUNCA apaga
# /var/db/probelink.sqlite* automaticamente (a versão Python pergunta
# s/n; aqui não há como perguntar) -- quem quiser remover o banco faz
# isso manualmente.
#
# Referenciado pelo campo "scripts.post-deinstall" do +MANIFEST (ver
# build_package.sh).

set -e

echo "--- Parando e desabilitando o serviço ---"
service monitor_link stop 2>/dev/null || true
pkill -f probe_link.py 2>/dev/null || true
pkill -f monitor_links_wrapper.sh 2>/dev/null || true

rm -f /etc/rc.conf.d/monitor_link

# Limpeza de instalações antigas que ainda escreviam direto no /etc/rc.conf
# compartilhado (antes da migração para rc.conf.d).
if [ -f /etc/rc.conf ]; then
    sed -i '' '/monitor_link_enable/d' /etc/rc.conf 2>/dev/null || true
fi

echo "--- Reiniciando configd ---"
service configd restart || true

echo "--- Limpando cache da WebGUI ---"
rm -rf /usr/local/opnsense/mvc/app/cache/* 2>/dev/null || true
rm -rf /tmp/volt 2>/dev/null || true
rm -f /tmp/opnsense_menu_cache.xml 2>/dev/null || true
rm -f /tmp/opnsense_acl_cache.json 2>/dev/null || true
rm -f /var/lib/php/tmp/opnsense_menu_cache.xml 2>/dev/null || true
rm -f /var/lib/php/tmp/opnsense_acl_cache.json 2>/dev/null || true
/usr/local/sbin/pluginctl -c webgui || true

echo ""
echo "ProbeLink removido."
echo "O banco de telemetria em /var/db/probelink.sqlite* foi mantido -- apague-o"
echo "manualmente (junto com /var/db/probelink_backup.sqlite) se não for mais necessário."
echo "Se agendou o backup em System > Settings > Cron, remova o registro manualmente."
