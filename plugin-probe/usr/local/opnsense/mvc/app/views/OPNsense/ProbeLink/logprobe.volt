<div class="content container-fluid">
    <div class="row">
        <div class="col-md-6">
            <h2 style="margin-bottom: 15px;"><i class="fa fa-bug"></i> {{ lang._('Debug ProbeLink') }}</h2>
        </div>
        <div class="col-md-6 text-right" style="margin-top: 20px;">
            <button class="btn btn-default" id="refreshBtn" title="{{ lang._('Atualizar') }}">
                <i class="fa fa-refresh"></i>
            </button>
            <a href="/ui/probelink/index" class="btn btn-primary">
                <i class="fa fa-arrow-left"></i> {{ lang._('Voltar') }}
            </a>
        </div>
    </div>
    <hr>

    <div class="panel panel-default">
        <div class="panel-heading">
            <i class="fa fa-file-log-o"></i> {{ lang._('Logs em tempo real') }}
        </div>
        <div class="panel-body">
            <pre id="logContent"
                style="height: 500px; overflow-y: scroll; background: #1e1e1e; color: #00ff00; padding: 10px; font-family: monospace; font-size: 11px;">
Carregando logs...
            </pre>
        </div>
    </div>

    <div class="row" style="margin-top: 20px;">
        <div class="col-md-12">
            <div class="panel panel-info">
                <div class="panel-heading">
                    <i class="fa fa-info-circle"></i> {{ lang._('Status Atual do Banco de Dados') }}
                </div>
                <div class="panel-body" id="dbStatus">
                    <div class="text-center text-muted">
                        <i class="fa fa-spinner fa-spin"></i><br>
                        {{ lang._('Carregando métricas...') }}
                    </div>
                </div>
            </div>
        </div>
    </div>
</div>

<script>
    $(document).ready(function () {
        function loadLogs() {
            $.ajax({
                url: '/api/probelink/status/debugLogs',
                method: 'GET',
                success: function (data) {
                    if (data.logs) {
                        $('#logContent').text(data.logs);
                        $('#logContent').scrollTop($('#logContent')[0].scrollHeight);
                    }
                },
                error: function () {
                    $('#logContent').text('Erro ao carregar logs');
                }
            });
        }

        function loadDbStatus() {
            $.ajax({
                url: '/api/probelink/status/debugStatus',
                method: 'GET',
                success: function (data) {
                    if (data.html) {
                        // Cria um elemento invisível para decodificar o HTML que o OPNsense escapou
                        var decodedHtml = $('<textarea/>').html(data.html).text();

                        // Agora sim, injeta o HTML real e renderizado na tela
                        $('#dbStatus').html(decodedHtml);
                    }
                },
                error: function () {
                    $('#dbStatus').html('<div class="alert alert-danger">Erro ao carregar status do banco de dados.</div>');
                }
            });
        }

        loadLogs();
        loadDbStatus();

        $('#refreshBtn').click(function () {
            loadLogs();
            loadDbStatus();
        });

        setInterval(loadLogs, 3000);
        setInterval(loadDbStatus, 5000);
    });
</script>