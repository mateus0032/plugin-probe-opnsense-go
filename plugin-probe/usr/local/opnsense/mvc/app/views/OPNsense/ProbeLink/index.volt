<div class="content container-fluid">
    <div class="row">
        <div class="col-md-6">
            <h2 style="margin-bottom: 15px;">{{ lang._('Monitoramento de Links') }}</h2>
        </div>
        <div class="col-md-6 text-right" style="margin-top: 20px;">
            <button id="serviceStatusBtn" class="btn btn-default" style="margin-right: 10px; font-weight: bold;">
                <i class="fa fa-question-circle"></i> Verificando...
            </button>

            <button class="btn btn-default" id="refreshBtn" title="{{ lang._('Atualizar dados') }}">
                <i class="fa fa-refresh"></i>
            </button>

            <a href="/ui/probelink/settings" class="btn btn-primary">
                <i class="fa fa-cogs"></i> {{ lang._('Configurações') }}
            </a>
        </div>
    </div>
    <hr>

    <div id="defaultLinkSection" style="margin-bottom: 30px;">
        <h4 class="text-info"><i class="fa fa-globe"></i> {{ lang._('Rota Padrão do Sistema (Default Link)') }}</h4>
        <div id="defaultLinkContainer" style="transition: opacity 0.5s;">
            <div class="panel panel-default table-responsive">
                <div class="panel-body text-center text-muted"><i class="fa fa-spinner fa-spin"></i> Carregando...</div>
            </div>
        </div>
    </div>

    <div id="groupsSection">
        <h4><i class="fa fa-sitemap"></i> {{ lang._('Grupos de Gateway (Failover)') }}</h4>
        <div id="gatewayGroupsContainer" style="transition: opacity 0.5s;">
            <div class="panel panel-default table-responsive">
                <div class="panel-body text-center text-muted"><i class="fa fa-spinner fa-spin"></i> Carregando...</div>
            </div>
        </div>
    </div>


    <script>
        // Variável de controle de estado
        var isServiceRunning = false;
        var isActionPending = false;

        function findActiveGateway(gateways, strategy) {
            if (!gateways || gateways.length === 0) return null;

            var online = gateways.filter(function (g) { return g.status === 'online'; });
            if (online.length === 0) return gateways[0].interface || gateways[0].gateway_name;

            if (strategy === 'latency_only') {
                online.sort(function (a, b) { return (a.latency || 9999) - (b.latency || 9999); });
                return online[0].interface || online[0].gateway_name;
            } else if (strategy === 'loss_only') {
                online.sort(function (a, b) { return (a.loss || 100) - (b.loss || 100); });
                return online[0].interface || online[0].gateway_name;
            } else {
                online.sort(function (a, b) {
                    var lossDiff = (a.loss || 0) - (b.loss || 0);
                    if (lossDiff !== 0) return lossDiff;
                    return (a.latency || 9999) - (b.latency || 9999);
                });
                return online[0].interface || online[0].gateway_name;
            }
        }

        function buildMonitorTable(title, info, isDefaultLink) {
            var activeGwName = info.active_gateway || null;
            var panelClass = isDefaultLink ? 'panel-info' : 'panel-default';
            var headerIcon = isDefaultLink ? 'fa-globe' : 'fa-server';
            var displayTitle = isDefaultLink ? 'Default Gateway' : (info.monitor_name || title);

            var html = '<div class="panel ' + panelClass + '">';
            html += '<div class="panel-heading"><h3 class="panel-title"><i class="fa ' + headerIcon + '"></i> <strong>' + displayTitle + '</strong></h3></div>';
            html += '<div class="table-responsive"><table class="table table-striped table-hover table-condensed">';
            html += '<thead><tr><th style="width: 25%;">Gateway</th><th style="width: 15%;">Status</th><th style="width: 15%;">Perda</th><th style="width: 15%;">Latência</th><th style="width: 30%;">Destinos</th></tr></thead><tbody>';

            if (info.gateways && info.gateways.length > 0) {
                var activeGateway = info.active_gateway || findActiveGateway(info.gateways, info.strategy);

                info.gateways.forEach(function (gw) {
                    var gwKey = gw.interface || gw.gateway_name;
                    var isActive = (activeGateway === gwKey);

                    var statusBadge = '';
                    if (gw.status === 'online') statusBadge = '<span class="label label-success"><i class="fa fa-check"></i> Online</span>';
                    else if (gw.status === 'warning' || gw.status === 'degraded') statusBadge = '<span class="label label-warning"><i class="fa fa-exclamation"></i> Instável</span>';
                    else statusBadge = '<span class="label label-danger"><i class="fa fa-times"></i> Offline</span>';

                    var activeBadge = isActive ? '<span class="label label-primary" style="margin-left: 5px; font-size: 11px;"><i class="fa fa-star"></i> ATIVO</span>' : '';

                    var currentTarget = gw.monitor_ip ? gw.monitor_ip : (info.targets || 'N/A');
                    var targetsHtml = '<span class="text-muted">Targets: ' + currentTarget + '</span>';

                    var displayLoss = (typeof gw.loss === 'number') ? gw.loss.toFixed(1) + '%' : '--';
                    var displayLat = (typeof gw.latency === 'number') ? gw.latency.toFixed(1) + ' ms' : '--';
                    var lossColor = (gw.loss && gw.loss > 0.5) ? 'text-danger' : 'text-success';

                    html += '<tr>';
                    html += '<td style="vertical-align: middle;"><strong>' + (gw.interface || gw.gateway_name || 'N/A') + '</strong> ' + activeBadge + '</td>';
                    html += '<td style="vertical-align: middle;">' + statusBadge + '</td>';
                    html += '<td style="vertical-align: middle;" class="' + lossColor + '"><strong>' + displayLoss + '</strong></td>';
                    html += '<td style="vertical-align: middle;">' + displayLat + '</td>';
                    html += '<td style="vertical-align: middle;">' + targetsHtml + '</td>';
                    html += '</tr>';
                });
            } else {
                html += '<tr><td colspan="5" class="text-center text-muted" style="padding: 20px;">Aguardando dados do backend...</td></tr>';
            }
            html += '</tbody></table></div></div>';
            return html;
        }

        function loadServiceStatus(isInitial = false) {
            // Não atualiza se o usuário acabou de clicar no botão
            if (isActionPending) return;

            $.ajax({
                url: "/api/probelink/status/monitoringstatus",
                cache: false,
                success: function (response) {
                    var btn = $('#serviceStatusBtn');

                    // Atualiza variável global
                    isServiceRunning = (response.monitoring == 1);

                    if (isServiceRunning) {
                        // SERVIÇO ATIVO
                        btn.removeClass('btn-danger btn-default').addClass('btn-success');
                        btn.html('<i class="fa fa-play-circle"></i> Monitorando');
                        btn.attr('title', 'O serviço está rodando. Clique para PARAR.');

                        // Restaura opacidade e carrega dados
                        $('#defaultLinkContainer, #gatewayGroupsContainer').css('opacity', '1');
                        loadData();
                    } else {
                        // SERVIÇO PARADO
                        btn.removeClass('btn-success btn-default').addClass('btn-danger');
                        btn.html('<i class="fa fa-stop-circle"></i> Parado');
                        btn.attr('title', 'O serviço está parado. Clique para INICIAR.');

                        // Diminui opacidade para indicar dados obsoletos e NÃO carrega novos dados
                        $('#defaultLinkContainer, #gatewayGroupsContainer').css('opacity', '0.5');

                        // Mas na primeira carga, mostra o que tem no banco para tirar o 'Carregando...'
                        if (isInitial) {
                            loadData();
                        }
                    }
                }
            });
        }

        function loadData() {
            $.get("/api/probelink/status/getgroups", function (res) {
                var groups = res.data;
                console.log(groups);

                if (!groups || $.isEmptyObject(groups)) {
                    if ($('#gatewayGroupsContainer').html().indexOf('Nenhum grupo') === -1) {
                        var existing = $('#gatewayGroupsContainer').find('table').length;
                        if (existing > 0) return;
                        $('#gatewayGroupsContainer').html('<div class="alert alert-info">Nenhum grupo configurado.</div>');
                    }
                } else {
                    var html = '';
                    $.each(groups, function (grpName, info) { html += buildMonitorTable(grpName, info, false); });
                    $('#gatewayGroupsContainer').html(html);
                }
            });

            $.get("/api/probelink/status/getdefault", function (res) {
                var info = res.data;
                if (!info || !info.gateways || info.gateways.length === 0) {
                    if ($('#defaultLinkContainer').html().indexOf('não configurado') === -1) {
                        var existing = $('#defaultLinkContainer').find('table').length;
                        if (existing > 0) return;
                        $('#defaultLinkContainer').html('<div class="alert alert-warning">Default Link não configurado.</div>');
                    }
                } else {
                    $('#defaultLinkContainer').html(buildMonitorTable('Default Link', info, true));
                }
            });
        }

        $(document).ready(function () {
            // Carga inicial
            loadServiceStatus(true);

            // Loop de atualização: Agora chama APENAS loadServiceStatus
            setInterval(function () {
                loadServiceStatus(false);
            }, 3000);

            // Botão refresh manual (Força a carga mesmo se parado, se o usuário quiser)
            $('#refreshBtn').click(function () {
                loadServiceStatus(); // Atualiza status
                loadData(); // Força atualização dos dados
            });

            // AÇÃO DO BOTÃO DE STATUS (LIGAR/DESLIGAR)
            $('#serviceStatusBtn').click(function () {
                var btn = $(this);

                var action = isServiceRunning ? 'stopservice' : 'startservice';
                var confirmMsg = isServiceRunning
                    ? 'Tem certeza que deseja PARAR o monitoramento? O failover deixará de funcionar.'
                    : 'Deseja INICIAR o serviço de monitoramento?';

                if (confirm(confirmMsg)) {
                    isActionPending = true;
                    btn.prop('disabled', true);
                    btn.html('<i class="fa fa-spinner fa-spin"></i> Processando...');

                    $.post('/api/probelink/status/' + action, {}, function (data) {
                        setTimeout(function () {
                            isActionPending = false;
                            btn.prop('disabled', false);
                            loadServiceStatus(); // Força atualização imediata após ação
                        }, 2000);

                        if (data.status !== 'ok') {
                            alert('Erro ao executar comando: ' + (data.message || 'Erro desconhecido'));
                        }
                    }).fail(function () {
                        alert('Falha de comunicação com o servidor.');
                        isActionPending = false;
                        btn.prop('disabled', false);
                    });
                }
            });
        });
    </script>
</div>