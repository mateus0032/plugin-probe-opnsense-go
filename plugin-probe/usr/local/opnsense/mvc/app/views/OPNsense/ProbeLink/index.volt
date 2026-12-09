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

    <div id="groupsSection" style="margin-bottom: 30px;">
        <h4><i class="fa fa-sitemap"></i> {{ lang._('Grupos de Gateway (Failover)') }}</h4>
        <div id="gatewayGroupsContainer" style="transition: opacity 0.5s;">
            <div class="panel panel-default table-responsive">
                <div class="panel-body text-center text-muted"><i class="fa fa-spinner fa-spin"></i> Carregando...</div>
            </div>
        </div>
    </div>

    <div id="watchdogSection" style="margin-bottom: 30px;">
        <h4>
            <i class="fa fa-shield"></i> {{ lang._('State Hygiene Watchdog') }}
            <span id="watchdogModeBadge" class="label label-info" style="margin-left: 6px;">DRY-RUN</span>
        </h4>
        <div id="watchdogContainer" style="transition: opacity 0.5s;">
            <div class="panel panel-default table-responsive">
                <div class="panel-body text-center text-muted"><i class="fa fa-spinner fa-spin"></i> Aguardando varredura do PF...</div>
            </div>
        </div>
    </div>

    <div id="symmetrySection" style="margin-bottom: 30px;">
        <h4>
            <i class="fa fa-check-square-o"></i> {{ lang._('Auditoria de Simetria (SNAT / reply-to / Pinning / Anti-Leak)') }}
            <span id="symmetryOverallBadge" class="label label-default" style="margin-left: 6px;">--</span>
            <button id="runSymmetryAuditBtn" class="btn btn-xs btn-default pull-right" title="{{ lang._('Executar auditoria agora') }}">
                <i class="fa fa-search"></i> {{ lang._('Auditar Agora') }}
            </button>
        </h4>
        <div id="symmetryContainer" style="transition: opacity 0.5s;">
            <div class="panel panel-default table-responsive">
                <div class="panel-body text-center text-muted"><i class="fa fa-spinner fa-spin"></i> Aguardando auditoria de simetria...</div>
            </div>
        </div>
    </div>

    <div id="killHistorySection">
        <h4>
            <i class="fa fa-history"></i> {{ lang._('Histórico Recente de Limpeza de Estados (State Hygiene)') }}
        </h4>
        <div id="killHistoryContainer" style="transition: opacity 0.5s;">
            <div class="panel panel-default table-responsive">
                <div class="panel-body text-center text-muted"><i class="fa fa-spinner fa-spin"></i> Carregando histórico...</div>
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

        function escapeHtml(text) {
            return $('<div>').text(text == null ? '' : String(text)).html();
        }

        function renderWatchdog(data) {
            if (!data || !data.last_scan) {
                $('#watchdogContainer').html('<div class="panel panel-default"><div class="panel-body text-muted">Nenhuma varredura do PF registrada ainda.</div></div>');
                return;
            }

            if (data.dry_run) {
                $('#watchdogModeBadge').removeClass('label-warning').addClass('label-info').text('DRY-RUN (Observação)');
            } else {
                $('#watchdogModeBadge').removeClass('label-info').addClass('label-warning').text('ATIVO');
            }

            var staleClass = (data.total_stale > 0) ? 'label-danger' : 'label-success';
            var lastDate = new Date(data.last_scan * 1000).toLocaleTimeString();

            var html = '<div class="panel panel-default">';
            html += '<div class="panel-body">';
            html += '<span style="margin-right: 15px;"><strong>Stale States Detectados:</strong> <span class="label ' + staleClass + '">' + data.total_stale + '</span></span>';
            html += '<span style="margin-right: 15px;"><strong>Protegidos (Whitelist):</strong> <span class="label label-default">' + data.total_protected + '</span></span>';
            html += '<span style="margin-right: 15px;"><strong>Estados PF Analisados:</strong> ' + data.total_pf_states + '</span>';
            html += '<span class="text-muted pull-right"><i class="fa fa-clock-o"></i> Última varredura: ' + escapeHtml(lastDate) + '</span>';

            if (data.findings && data.findings.length > 0) {
                html += '<div class="table-responsive" style="margin-top: 12px;"><table class="table table-striped table-condensed">';
                html += '<thead><tr><th>Domínio</th><th>Gateway</th><th>Interface</th><th>Motivo</th><th>Stale</th><th>Protegidos</th></tr></thead><tbody>';
                data.findings.forEach(function (f) {
                    html += '<tr>';
                    html += '<td>' + escapeHtml(f.group_id) + '</td>';
                    html += '<td><strong>' + escapeHtml(f.gateway_name) + '</strong></td>';
                    html += '<td><code>' + escapeHtml(f.interface) + '</code></td>';
                    html += '<td>' + escapeHtml(f.reason) + '</td>';
                    html += '<td><span class="label label-danger">' + (f.stale_count || 0) + '</span></td>';
                    html += '<td>' + (f.protected_count || 0) + '</td>';
                    html += '</tr>';
                });
                html += '</tbody></table></div>';
            }

            html += '</div></div>';
            $('#watchdogContainer').html(html);
        }

        function renderSymmetry(data) {
            if (!data || !data.last_audit) {
                $('#symmetryContainer').html('<div class="panel panel-default"><div class="panel-body text-muted">Nenhuma auditoria de simetria registrada ainda. Clique em "Auditar Agora" para executar.</div></div>');
                return;
            }

            var overall = (data.overall_status || 'OK').toUpperCase();
            var badgeClass = 'label-success';
            if (overall === 'ERROR') badgeClass = 'label-danger';
            else if (overall === 'WARN') badgeClass = 'label-warning';
            $('#symmetryOverallBadge').removeClass('label-default label-success label-warning label-danger').addClass(badgeClass).text(overall);

            var lastDate = new Date(data.last_audit * 1000).toLocaleTimeString();
            var html = '<div class="panel panel-default">';
            html += '<div class="panel-body">';
            html += '<span style="margin-right: 15px;"><strong>OK:</strong> <span class="label label-success">' + (data.ok_count || 0) + '</span></span>';
            html += '<span style="margin-right: 15px;"><strong>Avisos:</strong> <span class="label label-warning">' + (data.warn_count || 0) + '</span></span>';
            html += '<span style="margin-right: 15px;"><strong>Erros:</strong> <span class="label label-danger">' + (data.error_count || 0) + '</span></span>';
            html += '<span class="text-muted pull-right"><i class="fa fa-clock-o"></i> Última auditoria: ' + escapeHtml(lastDate) + '</span>';

            if (data.checks && data.checks.length > 0) {
                html += '<div class="table-responsive" style="margin-top: 12px;"><table class="table table-striped table-condensed">';
                html += '<thead><tr><th style="width: 28%;">Verificação</th><th style="width: 10%;">Status</th><th>Resumo / Detalhes</th></tr></thead><tbody>';
                data.checks.forEach(function (c) {
                    var st = (c.status || 'OK').toUpperCase();
                    var stCls = 'label-success';
                    if (st === 'ERROR') stCls = 'label-danger';
                    else if (st === 'WARN') stCls = 'label-warning';

                    var detailHtml = '<div>' + escapeHtml(c.summary) + '</div>';
                    if (c.details && c.details.length > 0) {
                        detailHtml += '<ul style="margin: 4px 0 0 18px; padding: 0; font-size: 12px;">';
                        c.details.forEach(function (d) {
                            detailHtml += '<li>' + escapeHtml(d) + '</li>';
                        });
                        detailHtml += '</ul>';
                    }

                    html += '<tr>';
                    html += '<td><strong>' + escapeHtml(c.name || c.id) + '</strong></td>';
                    html += '<td><span class="label ' + stCls + '">' + escapeHtml(st) + '</span></td>';
                    html += '<td>' + detailHtml + '</td>';
                    html += '</tr>';
                });
                html += '</tbody></table></div>';
            }

            html += '</div></div>';
            $('#symmetryContainer').html(html);
        }

        function renderKillHistory(rows) {
            if (!rows || rows.length === 0) {
                $('#killHistoryContainer').html('<div class="panel panel-default"><div class="panel-body text-muted">Nenhum evento de limpeza (ou dry-run) registrado recentemente.</div></div>');
                return;
            }

            var html = '<div class="panel panel-default"><div class="table-responsive"><table class="table table-striped table-condensed">';
            html += '<thead><tr><th>Data/Hora</th><th>Domínio</th><th>Túnel / Interface</th><th>Motivo</th><th>Modo</th><th>Estados</th><th>Protegidos</th></tr></thead><tbody>';

            rows.forEach(function (r) {
                var ts = r.timestamp ? new Date(r.timestamp * 1000).toLocaleString() : '--';
                var modeBadge = r.dry_run
                    ? '<span class="label label-info">DRY-RUN</span>'
                    : (r.bulk_fallback ? '<span class="label label-warning">BULK</span>' : '<span class="label label-danger">KILL</span>');
                var countText = r.dry_run
                    ? (r.matched || 0) + ' elegível(is)'
                    : (r.killed || 0) + ' / ' + (r.matched || 0) + ' encerrado(s)';

                html += '<tr>';
                html += '<td>' + escapeHtml(ts) + '</td>';
                html += '<td>' + escapeHtml(r.group_id) + '</td>';
                html += '<td><strong>' + escapeHtml(r.gateway_name) + '</strong> <code>' + escapeHtml(r.interface) + '</code></td>';
                html += '<td>' + escapeHtml(r.reason) + ' <small class="text-muted">(' + escapeHtml(r.policy) + ')</small></td>';
                html += '<td>' + modeBadge + '</td>';
                html += '<td>' + escapeHtml(countText) + '</td>';
                html += '<td>' + (r.protected || 0) + '</td>';
                html += '</tr>';
            });

            html += '</tbody></table></div></div>';
            $('#killHistoryContainer').html(html);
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

            $.get("/api/probelink/status/getwatchdog", function (res) {
                if (res && res.success) {
                    renderWatchdog(res.data);
                }
            });

            $.get("/api/probelink/status/getsymmetry", function (res) {
                if (res && res.success) {
                    renderSymmetry(res.data);
                }
            });

            $.get("/api/probelink/status/getkillhistory?limit=20", function (res) {
                if (res && res.success) {
                    renderKillHistory(res.data);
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

            // Auditoria de simetria sob demanda
            $('#runSymmetryAuditBtn').click(function () {
                var btn = $(this);
                btn.prop('disabled', true).html('<i class="fa fa-spinner fa-spin"></i> Auditando...');
                $.post('/api/probelink/status/runsymmetryaudit', {}, function (res) {
                    if (res && res.success && res.data) {
                        renderSymmetry(res.data);
                    }
                }).always(function () {
                    btn.prop('disabled', false).html('<i class="fa fa-search"></i> Auditar Agora');
                });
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