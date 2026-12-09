<div class="content container-fluid">
  <h2 style="margin-bottom: 15px;">{{ lang._('Configuração de Monitoramento') }} <small class="text-muted">v{{ plugin_version }}</small></h2>

  <div class="panel panel-default" style="margin-top: 15px;">
    <div class="panel-heading">
      <h3 class="panel-title">
        <a data-toggle="collapse" href="#probelink-recommendations" style="color:inherit; text-decoration:none; display:block;">
          <i class="fa fa-lightbulb-o" style="margin-right:6px;"></i>{{ lang._('Recomendações de Configuração (Intervalos e Alvos)') }}
          <small class="text-muted" style="margin-left:6px;">({{ lang._('clique para expandir/recolher') }})</small>
        </a>
      </h3>
    </div>
    <div id="probelink-recommendations" class="panel-collapse collapse">
      <div class="panel-body">
        <div class="row">
          <div class="col-md-7">
            <h4 style="margin-top:0; font-size:13px; text-transform:uppercase; font-weight:700;">{{ lang._('Intervalos e Contadores Recomendados') }}</h4>
            <div class="table-responsive">
              <table class="table table-condensed table-striped table-bordered">
                <thead>
                  <tr>
                    <th>{{ lang._('Cenário / Método') }}</th>
                    <th class="text-center">{{ lang._('Intervalo') }}</th>
                    <th class="text-center">{{ lang._('Falhas') }}</th>
                    <th class="text-center">{{ lang._('Recuperação') }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <td><strong>{{ lang._('ICMP (Uso geral — padrão)') }}</strong></td>
                    <td class="text-center"><code>3 a 5s</code></td>
                    <td class="text-center"><code>3</code></td>
                    <td class="text-center"><code>5</code></td>
                  </tr>
                  <tr>
                    <td>{{ lang._('ICMP (Crítico: VoIP, Teams, VPN)') }}</td>
                    <td class="text-center"><code>2 a 3s</code></td>
                    <td class="text-center"><code>3</code></td>
                    <td class="text-center"><code>6</code></td>
                  </tr>
                  <tr>
                    <td>{{ lang._('TCP Connect / DNS Query') }}</td>
                    <td class="text-center"><code>5s</code></td>
                    <td class="text-center"><code>3</code></td>
                    <td class="text-center"><code>5</code></td>
                  </tr>
                  <tr>
                    <td>{{ lang._('HTTP / HTTPS (sites e sistemas web)') }}</td>
                    <td class="text-center"><code>5 a 10s</code></td>
                    <td class="text-center"><code>3</code></td>
                    <td class="text-center"><code>5</code></td>
                  </tr>
                </tbody>
              </table>
            </div>
            <small class="text-muted">
              <i class="fa fa-info-circle"></i>
              {{ lang._('Evite usar 1s no dia a dia: quedas físicas de cabo/link já são detectadas em milissegundos via PF_ROUTE do kernel, e intervalos de 3–5s reduzem risco de rate-limit externo e escrita em disco.') }}
            </small>
          </div>
          <div class="col-md-5">
            <h4 style="margin-top:0; font-size:13px; text-transform:uppercase; font-weight:700;">{{ lang._('Exemplos de Alvos (com Quórum)') }}</h4>
            <ul style="padding-left:18px; line-height:1.65;">
              <li><strong>{{ lang._('Internet geral:') }}</strong> <code>1.1.1.1</code>, <code>8.8.8.8</code> e <code>9.9.9.9</code> via <strong>ICMP</strong>.</li>
              <li><strong>{{ lang._('WhatsApp Web:') }}</strong> <code>web.whatsapp.com</code> e <code>g.whatsapp.net</code> via <strong>TCP Connect</strong> porta <code>443</code> (evite ICMP; para <strong>HTTPS</strong> use caminho <code>/</code> e limite de latência <code>100–150 ms</code>).</li>
              <li><strong>{{ lang._('Servidores DNS:') }}</strong> <code>1.1.1.1</code> e <code>8.8.8.8</code> via <strong>DNS Query</strong> porta <code>53</code>.</li>
              <li><strong>{{ lang._('Quórum:') }}</strong> {{ lang._('configure 2 ou 3 alvos por grupo para que a queda de um único destino externo não cause failover falso.') }}</li>
            </ul>
          </div>
        </div>
      </div>
    </div>
  </div>

  <div class="panel panel-primary" style="margin-top: 20px;">
    <div class="panel-heading">
      <h3 class="panel-title"><i class="fa fa-sitemap"></i> {{ lang._('Monitor de Grupo (Failover)') }}</h3>
    </div>
    <div class="panel-body">
      <div class="row">
        <div class="col-md-6">
          <label>{{ lang._('Selecione o Grupo de Gateway') }}</label>
          <select class="form-control" id="gatewayGroupSelect">
            <option value="">{{ lang._('-- Selecione para Carregar --') }}</option>
            {% for gname, g in gatewayGroups %}
            <option value="{{ gname }}" {% if gname==gateway_group %}selected{% endif %}>{{ gname }}</option>
            {% endfor %}
          </select>
        </div>
        <div class="col-md-6">
          <label>{{ lang._('Nome do Monitor') }}</label>
          <input type="text" class="form-control" id="monitorName" value="{{ monitor_name|default('') }}"
            placeholder="{{ lang._('Opcional') }}">
        </div>
      </div>
      <hr>
      <div class="row">
        <div class="col-md-12">
          <label>{{ lang._('Alvos de Verificação (Padrão)') }}</label>
          <div class="table-responsive">
            <table class="table table-condensed">
              <thead>
                <tr>
                  <th>{{ lang._('Host/IP') }}</th>
                  <th style="width:170px;">{{ lang._('Método') }}</th>
                  <th style="width:100px;">{{ lang._('Porta') }}</th>
                  <th style="width:160px;">{{ lang._('Caminho') }}</th>
                  <th style="width:180px;">{{ lang._('Consulta DNS') }}</th>
                  <th style="width:50px;"></th>
                </tr>
              </thead>
              <tbody id="groupTargetsBody"></tbody>
            </table>
          </div>
          <button type="button" class="btn btn-success btn-xs" id="addTargetBtn"><i class="fa fa-plus"></i> {{
            lang._('Adicionar alvo') }}</button>
          <br><br>
          <small class="text-muted">{{ lang._('Usado apenas se o Gateway não tiver um alvo específico definido na tabela de gateways abaixo. Métodos TCP/HTTP/HTTPS/DNS abrem uma conexão real a cada ciclo -- para grupos que usam esses métodos, considere um Intervalo (s) mais alto (5-10s).') }}</small>
        </div>
      </div>
      <br>
      <div class="row">
        <div class="col-md-3">
          <label>{{ lang._('Estratégia') }}</label>
          <select class="form-control" id="strategy">
            <option value="loss_then_latency" {% if strategy=='loss_then_latency' %}selected{% endif %}>Perda e depois
              Latência</option>
            <option value="loss_only" {% if strategy=='loss_only' %}selected{% endif %}>Somente Perda</option>
            <option value="latency_only" {% if strategy=='latency_only' %}selected{% endif %}>Somente Latência</option>
          </select>
        </div>
        <div class="col-md-2">
          <label>{{ lang._('Intervalo (s)') }}</label>
          <input type="number" class="form-control" id="checkInterval" value="{{ check_interval|default(3) }}">
        </div>
        <div class="col-md-2">
          <label>{{ lang._('Falhas p/ Troca') }}</label>
          <input type="number" class="form-control" id="failCount" value="{{ fail_count|default(3) }}">
        </div>
        <div class="col-md-2" id="lossThresholdDiv">
          <label>{{ lang._('Limite Perda (%)') }}</label>
          <input type="number" step="0.1" class="form-control" id="lossThreshold"
            value="{{ loss_threshold|default(3.0) }}">
        </div>
        <div class="col-md-3" id="latThresholdDiv">
          <label>{{ lang._('Limite Latência (ms)') }}</label>
          <input type="number" class="form-control" id="latThreshold" value="{{ lat_threshold|default(50) }}">
        </div>
      </div>
      <br>
      <div class="table-responsive">
        <div class="panel panel-default">
          <div class="panel-heading">{{ lang._('Gateways do Grupo') }}</div>
          <div class="panel-body">
            <table class="table table-condensed">
              <thead>
                <tr>
                  <th>Gateway (Interface)</th>
                  <th>IP/Host Monitor Específico (Opcional)</th>
                  <th style="width:170px;">Método</th>
                  <th style="width:100px;">Porta</th>
                  <th style="width:140px;">Caminho</th>
                  <th style="width:160px;">Consulta DNS</th>
                  <th style="width: 50px;"></th>
                </tr>
              </thead>
              <tbody id="probesBody"></tbody>
            </table>
            <button type="button" class="btn btn-success btn-xs" id="addProbeBtn"><i class="fa fa-plus"></i> {{
              lang._('Adicionar Gateway') }}</button>
          </div>
        </div>
      </div>
      <div class="text-right">
        <button type="button" class="btn btn-primary" id="saveGroupBtn"><i class="fa fa-save"></i> {{ lang._('Salvar
          Grupo') }}</button>
        <button type="button" class="btn btn-danger" id="delBtn"><i class="fa fa-trash"></i> {{ lang._('Excluir')
          }}</button>
      </div>
    </div>
  </div>

  <div class="panel panel-info" style="margin-top: 30px; border-left: 5px solid #5bc0de;">
    <div class="panel-heading">
      <h3 class="panel-title"><i class="fa fa-globe"></i> {{ lang._('Default Link (Rota Padrão)') }}</h3>
    </div>
    <div class="panel-body">
      <div class="checkbox">
        <label>
          <input type="checkbox" id="defaultEnabled" {% if default_enabled %}checked{% endif %}> <b>{{ lang._('Habilitar
            Gerenciamento') }}</b>
        </label>
      </div>
      <hr>
      <div class="row">
        <div class="col-md-12">
          <label>{{ lang._('Alvos de Verificação (Padrão)') }}</label>
          <div class="table-responsive">
            <table class="table table-condensed">
              <thead>
                <tr>
                  <th>{{ lang._('Host/IP') }}</th>
                  <th style="width:170px;">{{ lang._('Método') }}</th>
                  <th style="width:100px;">{{ lang._('Porta') }}</th>
                  <th style="width:160px;">{{ lang._('Caminho') }}</th>
                  <th style="width:180px;">{{ lang._('Consulta DNS') }}</th>
                  <th style="width:50px;"></th>
                </tr>
              </thead>
              <tbody id="defaultTargetsBody"></tbody>
            </table>
          </div>
          <button type="button" class="btn btn-success btn-xs" id="addDefaultTargetBtn"><i class="fa fa-plus"></i> {{
            lang._('Adicionar alvo') }}</button>
        </div>
      </div>
      <br>
      <div class="row">
        <div class="col-md-3">
          <label>{{ lang._('Estratégia') }}</label>
          <select class="form-control" id="def_Strategy">
            <option value="loss_then_latency" {% if def_strategy=='loss_then_latency' %}selected{% endif %}>Perda e
              depois Latência</option>
            <option value="loss_only" {% if def_strategy=='loss_only' %}selected{% endif %}>Somente Perda</option>
            <option value="latency_only" {% if def_strategy=='latency_only' %}selected{% endif %}>Somente Latência
            </option>
          </select>
        </div>
        <div class="col-md-2">
          <label>{{ lang._('Intervalo (s)') }}</label>
          <input type="number" class="form-control" id="def_Interval" value="{{ def_check_interval|default(1) }}">
        </div>
        <div class="col-md-2">
          <label>{{ lang._('Falhas p/ Troca') }}</label>
          <input type="number" class="form-control" id="def_FailCount" value="{{ def_fail_count|default(3) }}">
        </div>
        <div class="col-md-2" id="def_LossThrDiv">
          <label>{{ lang._('Limite Perda (%)') }}</label>
          <input type="number" step="0.1" class="form-control" id="def_LossThr"
            value="{{ def_loss_threshold|default(3.0) }}">
        </div>
        <div class="col-md-3" id="def_LatThrDiv">
          <label>{{ lang._('Limite Latência (ms)') }}</label>
          <input type="number" class="form-control" id="def_LatThr" value="{{ def_lat_threshold|default(50) }}">
        </div>
      </div>
      <br>
      <div class="table-responsive">
        <div class="panel panel-default">
          <div class="panel-heading">{{ lang._('Gateways Candidatos') }}</div>
          <div class="panel-body">
            <table class="table table-condensed">
              <thead>
                <tr>
                  <th>Gateway (Interface)</th>
                  <th>IP/Host Monitor Específico (Opcional)</th>
                  <th style="width:170px;">Método</th>
                  <th style="width:100px;">Porta</th>
                  <th style="width:140px;">Caminho</th>
                  <th style="width:160px;">Consulta DNS</th>
                  <th style="width: 50px;"></th>
                </tr>
              </thead>
              <tbody id="defaultProbesBody"></tbody>
            </table>
            <button type="button" class="btn btn-success btn-xs" id="addDefaultProbeBtn"><i class="fa fa-plus"></i> {{
              lang._('Adicionar Gateway') }}</button>
          </div>
        </div>
      </div>
      <div class="text-right">
        <button type="button" class="btn btn-info" id="saveDefaultBtn"><i class="fa fa-save"></i> {{ lang._('Salvar
          Default Link') }}</button>
      </div>
    </div>
  </div>

  <div class="panel panel-warning" style="margin-top: 20px;">
    <div class="panel-heading">
      <h3 class="panel-title"><i class="fa fa-shield"></i> {{ lang._('State Hygiene (Limpeza Cirúrgica de Stale States) & Auditoria de Simetria') }}</h3>
    </div>
    <div class="panel-body">
      <div class="row">
        <div class="col-md-3">
          <div class="checkbox">
            <label>
              <input type="checkbox" id="shEnabled" checked>
              <strong>{{ lang._('Habilitar State Hygiene') }}</strong>
            </label>
          </div>
        </div>
        <div class="col-md-3">
          <div class="checkbox">
            <label>
              <input type="checkbox" id="shDryRun" checked>
              <strong>{{ lang._('Modo Dry-Run (Observação)') }}</strong>
            </label>
          </div>
          <small class="text-muted">{{ lang._('Loga sem executar pfctl -k.') }}</small>
        </div>
        <div class="col-md-3">
          <div class="checkbox">
            <label>
              <input type="checkbox" id="shKillOnFailover" checked>
              <strong>{{ lang._('Failover Kill Cirúrgico') }}</strong>
            </label>
          </div>
          <small class="text-muted">{{ lang._('Encerra sessões presas no túnel degradado/caído.') }}</small>
        </div>
        <div class="col-md-3">
          <div class="checkbox">
            <label>
              <input type="checkbox" id="shWatchdogAutoClean">
              <strong>{{ lang._('Watchdog Auto-Clean') }}</strong>
            </label>
          </div>
          <small class="text-muted">{{ lang._('Permite ao Watchdog encerrar stale states.') }}</small>
        </div>
      </div>
      <hr>
      <div class="row">
        <div class="col-md-3">
          <label>{{ lang._('Failback Drain Mode') }}</label>
          <select class="form-control" id="shFailbackDrainMode">
            <option value="udp_only">UDP Only (VoIP/SIP/RTP — Recomendado)</option>
            <option value="all">TCP + UDP (Todos)</option>
            <option value="none">Desativado (None)</option>
          </select>
        </div>
        <div class="col-md-2">
          <label>{{ lang._('Hold-Down (s)') }}</label>
          <input type="number" class="form-control" id="shHoldDownSec" value="90" min="10">
        </div>
        <div class="col-md-2">
          <label>{{ lang._('Cooldown Kill (s)') }}</label>
          <input type="number" class="form-control" id="shCooldownSec" value="15" min="5">
        </div>
        <div class="col-md-2">
          <label>{{ lang._('Watchdog (s)') }}</label>
          <input type="number" class="form-control" id="shWatchdogIntervalSec" value="30" min="10">
        </div>
        <div class="col-md-3">
          <label>{{ lang._('Portas Protegidas (CSV)') }}</label>
          <input type="text" class="form-control" id="shProtectedPorts" value="51820,51821" placeholder="51820,51821">
        </div>
      </div>
      <hr>
      <div class="row">
        <div class="col-md-3">
          <div class="checkbox" style="margin-top: 25px;">
            <label>
              <input type="checkbox" id="symEnabled" checked>
              <strong>{{ lang._('Auditoria de Simetria') }}</strong>
            </label>
          </div>
        </div>
        <div class="col-md-3">
          <div class="checkbox" style="margin-top: 25px;">
            <label>
              <input type="checkbox" id="symOnlyGatewayTunnels" checked>
              <strong>{{ lang._('Apenas Túneis com Gateway') }}</strong>
            </label>
          </div>
          <small class="text-muted">{{ lang._('Ignora road-warriors (celular/PC).') }}</small>
        </div>
        <div class="col-md-2">
          <label>{{ lang._('Intervalo (s)') }}</label>
          <input type="number" class="form-control" id="symIntervalSec" value="300" min="30">
        </div>
        <div class="col-md-4">
          <label>{{ lang._('Ignorar Interfaces WG (CSV)') }}</label>
          <input type="text" class="form-control" id="symIgnoredInterfaces" placeholder="wg0,wg4">
        </div>
      </div>
      <div class="row" style="margin-top: 12px;">
        <div class="col-md-8">
          <label>{{ lang._('Ignorar Redes / VLANs no SNAT (CSV)') }}</label>
          <input type="text" class="form-control" id="symIgnoredSNATSubnets" placeholder="192.168.50.0/24,vlan50,VLAN_GUEST">
          <small class="text-muted">{{ lang._('Aceita CIDR, interface física ou nome da VLAN que propositalmente não vai para o SNAT dos túneis.') }}</small>
        </div>
        <div class="col-md-4 text-right" style="margin-top: 24px;">
          <button type="button" class="btn btn-warning" id="saveStateHygieneBtn">
            <i class="fa fa-save"></i> {{ lang._('Salvar State Hygiene & Simetria') }}
          </button>
        </div>
      </div>
    </div>
  </div>

  <div id="msgContainer" style="margin-top: 20px;"></div>

  <script>
    var availableGateways = {{ gateways| json_encode }};
    var currentGroupProbes = {{ gateways_list| json_encode }};
    var currentDefaultProbes = {{ default_gateways| json_encode }};
    var currentGroupTargets = {{ targets_list| json_encode }};
    var currentDefaultTargets = {{ def_targets_list| json_encode }};

    // Inicialização segura
    if (!Array.isArray(currentGroupProbes)) currentGroupProbes = [];
    if (!Array.isArray(currentDefaultProbes)) currentDefaultProbes = [];
    if (!Array.isArray(currentGroupTargets)) currentGroupTargets = [];
    if (!Array.isArray(currentDefaultTargets)) currentDefaultTargets = [];

    // Métodos de verificação disponíveis por alvo -- ver
    // probelink/ping.py::PingEngine.probe_target() para a implementação
    // correspondente no daemon.
    var probeMethods = [
      ['icmp', 'ICMP (Ping)'],
      ['tcp', 'TCP Connect'],
      ['http', 'HTTP'],
      ['https', 'HTTPS'],
      ['dns', 'DNS Query']
    ];

    function buildMethodSelect(selectedMethod) {
      var html = '';
      var sel = selectedMethod || 'icmp';
      probeMethods.forEach(function (m) {
        html += '<option value="' + m[0] + '" ' + (m[0] === sel ? 'selected' : '') + '>' + m[1] + '</option>';
      });
      return html;
    }

    // Helper: Constrói opções do Select
    function buildGatewaySelect(selectedIf) {
      var html = '<option value="">Selecione...</option>';
      for (var k in availableGateways) {
        var gw = availableGateways[k];
        var sel = (k === selectedIf) ? 'selected' : '';
        var label = gw.name + ' (' + gw.ip + ')';
        html += '<option value=\"' + k + '\" ' + sel + '>' + label + '</option>';
      }
      return html;
    }

    // Mostra/esconde Porta/Caminho/Consulta DNS de acordo com o método
    // escolhido na própria linha (tcp/dns usam Porta; http/https usam
    // Porta+Caminho; dns usa Consulta DNS; icmp não usa nenhum dos três).
    function updateMethodRowVisibility(tr, methodSelector, portSelector, pathSelector, dnsSelector) {
      var method = tr.find(methodSelector).val();
      tr.find(portSelector).closest('td').toggle(method === 'tcp' || method === 'http' || method === 'https' || method === 'dns');
      tr.find(pathSelector).closest('td').toggle(method === 'http' || method === 'https');
      tr.find(dnsSelector).closest('td').toggle(method === 'dns');
    }

    // Helper: Adiciona Linha na Tabela de Gateways (Com campos de Monitor IP + Método)
    function addRow(tbodyId, data) {
      var iface = (data && data.interface) ? data.interface : (typeof data === 'string' ? data : '');
      var monitorIp = (data && data.monitor_ip) ? data.monitor_ip : '';
      var monitorMethod = (data && data.monitor_method) ? data.monitor_method : 'icmp';
      var monitorPort = (data && data.monitor_port) ? data.monitor_port : '';
      var monitorPath = (data && data.monitor_path) ? data.monitor_path : '';
      var monitorDns = (data && data.monitor_dns_query) ? data.monitor_dns_query : '';

      var tr = $('<tr>');

      var td1 = $('<td>').html('<select class="form-control gw-select">' + buildGatewaySelect(iface) + '</select>');
      var td2 = $('<td>').html('<input type="text" class="form-control gw-monitor-ip" placeholder="Ex: 10.10.10.1 (VPN Endpoint)" value="' + monitorIp + '">');
      var td3 = $('<td>').html('<select class="form-control gw-method">' + buildMethodSelect(monitorMethod) + '</select>');
      var td4 = $('<td>').html('<input type="number" class="form-control gw-port" placeholder="Porta" value="' + monitorPort + '">');
      var td5 = $('<td>').html('<input type="text" class="form-control gw-path" placeholder="/" value="' + monitorPath + '">');
      var td6 = $('<td>').html('<input type="text" class="form-control gw-dns" placeholder="Ex: www.google.com" value="' + monitorDns + '">');
      var td7 = $('<td>').html('<button type="button" class="btn btn-xs btn-danger remove-btn"><i class="fa fa-trash"></i></button>');

      tr.append(td1).append(td2).append(td3).append(td4).append(td5).append(td6).append(td7);

      // Validação em tempo real de duplicatas
      tr.find('.gw-select').change(function () {
        var currentVal = $(this).val();
        var count = 0;
        $('#' + tbodyId + ' .gw-select').each(function () {
          if ($(this).val() == currentVal && currentVal != "") count++;
        });
        if (count > 1) {
          alert("{{ lang._('Este gateway já foi adicionado a este monitor!') }}");
          $(this).val("");
        }
      });

      tr.find('.gw-method').change(function () {
        updateMethodRowVisibility($(this).closest('tr'), '.gw-method', '.gw-port', '.gw-path', '.gw-dns');
      });

      tr.find('.remove-btn').click(function () {
        tr.remove();
      });
      $('#' + tbodyId).append(tr);
      updateMethodRowVisibility(tr, '.gw-method', '.gw-port', '.gw-path', '.gw-dns');
    }

    // Helper: Adiciona Linha na Tabela de Alvos de Verificação (Padrão do Grupo/Default)
    function addTargetRow(tbodyId, data) {
      data = data || {};
      var tr = $('<tr>');

      var td1 = $('<td>').html('<input type="text" class="form-control tgt-host" placeholder="Ex: 8.8.8.8 ou dominio.com" value="' + (data.host || '') + '">');
      var td2 = $('<td>').html('<select class="form-control tgt-method">' + buildMethodSelect(data.method) + '</select>');
      var td3 = $('<td>').html('<input type="number" class="form-control tgt-port" placeholder="Porta" value="' + (data.port || '') + '">');
      var td4 = $('<td>').html('<input type="text" class="form-control tgt-path" placeholder="/" value="' + (data.path || '') + '">');
      var td5 = $('<td>').html('<input type="text" class="form-control tgt-dns" placeholder="Ex: www.google.com" value="' + (data.dns_query || '') + '">');
      var td6 = $('<td>').html('<button type="button" class="btn btn-xs btn-danger remove-btn"><i class="fa fa-trash"></i></button>');

      tr.append(td1).append(td2).append(td3).append(td4).append(td5).append(td6);

      tr.find('.tgt-method').change(function () {
        updateMethodRowVisibility($(this).closest('tr'), '.tgt-method', '.tgt-port', '.tgt-path', '.tgt-dns');
      });

      tr.find('.remove-btn').click(function () {
        tr.remove();
      });

      $('#' + tbodyId).append(tr);
      updateMethodRowVisibility(tr, '.tgt-method', '.tgt-port', '.tgt-path', '.tgt-dns');
    }

    // Atualiza visibilidade dos campos com base na estratégia
    function updateUiStrategy() {
      // Grupo
      var strat = $('#strategy').val();
      if (strat === 'loss_only') {
        $('#lossThresholdDiv').show();
        $('#latThresholdDiv').hide();
      } else if (strat === 'latency_only') {
        $('#lossThresholdDiv').hide();
        $('#latThresholdDiv').show();
      } else {
        $('#lossThresholdDiv').show();
        $('#latThresholdDiv').show();
      }

      // Default
      var defStrat = $('#def_Strategy').val();
      if (defStrat === 'loss_only') {
        $('#def_LossThrDiv').show();
        $('#def_LatThrDiv').hide();
      } else if (defStrat === 'latency_only') {
        $('#def_LossThrDiv').hide();
        $('#def_LatThrDiv').show();
      } else {
        $('#def_LossThrDiv').show();
        $('#def_LatThrDiv').show();
      }
    }

    // Helper: Coletar dados da tabela de gateways para salvar
    function collectGateways(tbodyId) {
      var gateways = [];
      $('#' + tbodyId + ' tr').each(function () {
        var iface = $(this).find('.gw-select').val();
        var monIp = $(this).find('.gw-monitor-ip').val();
        if (iface) {
          var item = {
            interface: iface,
            monitor_ip: monIp,
            monitor_method: $(this).find('.gw-method').val() || 'icmp'
          };
          var port = $(this).find('.gw-port').val();
          if (port) item.monitor_port = parseInt(port, 10);
          var path = $(this).find('.gw-path').val();
          if (path) item.monitor_path = path;
          var dnsQuery = $(this).find('.gw-dns').val();
          if (dnsQuery) item.monitor_dns_query = dnsQuery;
          gateways.push(item);
        }
      });
      return gateways;
    }

    // Helper: Coletar dados da tabela de alvos de verificação para salvar
    function collectTargets(tbodyId) {
      var targets = [];
      $('#' + tbodyId + ' tr').each(function () {
        var host = $(this).find('.tgt-host').val();
        if (!host) return;
        var item = {
          host: host,
          method: $(this).find('.tgt-method').val() || 'icmp'
        };
        var port = $(this).find('.tgt-port').val();
        if (port) item.port = parseInt(port, 10);
        var path = $(this).find('.tgt-path').val();
        if (path) item.path = path;
        var dnsQuery = $(this).find('.tgt-dns').val();
        if (dnsQuery) item.dns_query = dnsQuery;
        targets.push(item);
      });
      return targets;
    }

    $(document).ready(function () {
      // Popula tabelas iniciais
      if (currentGroupProbes.length > 0) $.each(currentGroupProbes, function (i, p) { addRow('probesBody', p); });
      else addRow('probesBody');

      if (currentDefaultProbes.length > 0) $.each(currentDefaultProbes, function (i, p) { addRow('defaultProbesBody', p); });
      else addRow('defaultProbesBody');

      if (currentGroupTargets.length > 0) $.each(currentGroupTargets, function (i, t) { addTargetRow('groupTargetsBody', t); });
      else addTargetRow('groupTargetsBody', { host: '8.8.8.8', method: 'icmp' });

      if (currentDefaultTargets.length > 0) $.each(currentDefaultTargets, function (i, t) { addTargetRow('defaultTargetsBody', t); });
      else addTargetRow('defaultTargetsBody', { host: '8.8.8.8', method: 'icmp' });

      // Eventos botões adicionar
      $('#addProbeBtn').click(function () { addRow('probesBody'); });
      $('#addDefaultProbeBtn').click(function () { addRow('defaultProbesBody'); });
      $('#addTargetBtn').click(function () { addTargetRow('groupTargetsBody'); });
      $('#addDefaultTargetBtn').click(function () { addTargetRow('defaultTargetsBody'); });

      // Evento troca de grupo para carregar
      $('#gatewayGroupSelect').change(function () {
        var val = $(this).val();
        if (val) window.location.href = '/ui/probelink/settings?group=' + val;
      });

      // Evento troca estratégia
      $('#strategy, #def_Strategy').change(updateUiStrategy);
      updateUiStrategy();

      // SALVAR GRUPO
      $('#saveGroupBtn').click(function () {
        var group = $('#gatewayGroupSelect').val();
        if (!group) { alert('Selecione um Grupo!'); return; }

        var gws = collectGateways('probesBody');
        if (gws.length === 0) {
          alert("{{ lang._('Adicione pelo menos um gateway para monitorar.') }}");
          return;
        }

        var targets = collectTargets('groupTargetsBody');
        if (targets.length === 0) {
          alert("{{ lang._('Adicione pelo menos um alvo de verificação.') }}");
          return;
        }

        var payload = {
          gateway_group: group,
          monitor_name: $('#monitorName').val(),
          targets: JSON.stringify(targets),
          gateways: JSON.stringify(gws),
          strategy: $('#strategy').val(),
          check_interval: $('#checkInterval').val(),
          loss_threshold: $('#lossThreshold').val(),
          lat_threshold: $('#latThreshold').val(),
          fail_count: $('#failCount').val()
        };

        $.post('/api/probelink/status/saveprobes', payload, function (data) {
          if (data.status == 'ok') {
            $('#msgContainer').html('<div class="alert alert-success">Grupo Salvo!</div>');
            setTimeout(function () { location.reload(); }, 1000);
          } else $('#msgContainer').html('<div class="alert alert-danger">Erro: ' + data.message + '</div>');
        });
      });

      // SALVAR DEFAULT
      $('#saveDefaultBtn').click(function () {
        var gws = collectGateways('defaultProbesBody');
        if ($('#defaultEnabled').is(':checked') && gws.length === 0) {
          alert("{{ lang._('Adicione pelo menos um gateway para gerenciar a rota padrão.') }}");
          return;
        }

        var targets = collectTargets('defaultTargetsBody');
        if ($('#defaultEnabled').is(':checked') && targets.length === 0) {
          alert("{{ lang._('Adicione pelo menos um alvo de verificação.') }}");
          return;
        }

        var payload = {
          enabled: $('#defaultEnabled').is(':checked') ? 1 : 0,
          targets: JSON.stringify(targets),
          gateways: JSON.stringify(gws),
          strategy: $('#def_Strategy').val(),
          check_interval: $('#def_Interval').val(),
          loss_threshold: $('#def_LossThr').val(),
          lat_threshold: $('#def_LatThr').val(),
          fail_count: $('#def_FailCount').val()
        };

        $.post('/api/probelink/status/savedefault', payload, function (data) {
          if (data.status == 'ok') $('#msgContainer').html('<div class="alert alert-info">Default Link Salvo!</div>');
          else $('#msgContainer').html('<div class="alert alert-danger">Erro: ' + data.message + '</div>');
        });
      });

      $('#delBtn').click(function () {
        var group = $('#gatewayGroupSelect').val();
        if (!group) return;
        if (confirm('Excluir monitor?')) {
          $.post('/api/probelink/status/deletemonitor', { gateway_group: group }, function () {
            window.location.href = '/ui/probelink/settings';
          });
        }
      });

      // Carregar configurações de State Hygiene & Simetria
      $.get('/api/probelink/status/getstatehygiene', function (res) {
        if (!res || !res.success || !res.data) return;
        var sh = res.data.state_hygiene || {};
        var sym = res.data.symmetry_audit || {};

        $('#shEnabled').prop('checked', sh.enabled !== false);
        $('#shDryRun').prop('checked', sh.dry_run !== false);
        $('#shKillOnFailover').prop('checked', sh.kill_on_failover !== false);
        $('#shWatchdogAutoClean').prop('checked', !!sh.watchdog_auto_clean);
        $('#shFailbackDrainMode').val(sh.failback_drain_mode || 'udp_only');
        $('#shHoldDownSec').val(sh.failback_hold_down_sec || 90);
        $('#shCooldownSec').val(sh.kill_cooldown_sec || 15);
        $('#shWatchdogIntervalSec').val(sh.watchdog_interval_sec || 30);
        if (Array.isArray(sh.protected_ports)) {
          $('#shProtectedPorts').val(sh.protected_ports.join(','));
        }

        $('#symEnabled').prop('checked', sym.enabled !== false);
        $('#symOnlyGatewayTunnels').prop('checked', sym.only_gateway_tunnels !== false);
        $('#symIntervalSec').val(sym.interval_sec || 300);
        if (Array.isArray(sym.ignored_interfaces)) {
          $('#symIgnoredInterfaces').val(sym.ignored_interfaces.join(','));
        }
        if (Array.isArray(sym.ignored_snat_subnets)) {
          $('#symIgnoredSNATSubnets').val(sym.ignored_snat_subnets.join(','));
        }
      });

      // Salvar State Hygiene & Simetria
      $('#saveStateHygieneBtn').click(function () {
        var portsRaw = ($('#shProtectedPorts').val() || '').split(',');
        var ports = [];
        portsRaw.forEach(function (p) {
          var n = parseInt(p.trim(), 10);
          if (!isNaN(n) && n > 0 && n <= 65535) ports.push(n);
        });

        var shPayload = {
          enabled: $('#shEnabled').is(':checked'),
          dry_run: $('#shDryRun').is(':checked'),
          kill_on_failover: $('#shKillOnFailover').is(':checked'),
          failback_hold_down_sec: parseInt($('#shHoldDownSec').val(), 10) || 90,
          failback_drain_mode: $('#shFailbackDrainMode').val() || 'udp_only',
          kill_cooldown_sec: parseInt($('#shCooldownSec').val(), 10) || 15,
          watchdog_interval_sec: parseInt($('#shWatchdogIntervalSec').val(), 10) || 30,
          watchdog_auto_clean: $('#shWatchdogAutoClean').is(':checked'),
          protected_ports: ports
        };

        var ignoredRaw = ($('#symIgnoredInterfaces').val() || '').split(',');
        var ignoredIfs = [];
        ignoredRaw.forEach(function (item) {
          var s = item.trim();
          if (s) ignoredIfs.push(s);
        });

        var ignoredSNATRaw = ($('#symIgnoredSNATSubnets').val() || '').split(',');
        var ignoredSNAT = [];
        ignoredSNATRaw.forEach(function (item) {
          var s = item.trim();
          if (s) ignoredSNAT.push(s);
        });

        var symPayload = {
          enabled: $('#symEnabled').is(':checked'),
          only_gateway_tunnels: $('#symOnlyGatewayTunnels').is(':checked'),
          interval_sec: parseInt($('#symIntervalSec').val(), 10) || 300,
          ignored_interfaces: ignoredIfs,
          ignored_snat_subnets: ignoredSNAT
        };

        $.post('/api/probelink/status/savestatehygiene', {
          state_hygiene: JSON.stringify(shPayload),
          symmetry_audit: JSON.stringify(symPayload)
        }, function (data) {
          if (data && data.status === 'ok') {
            $('#msgContainer').html('<div class="alert alert-success">Configurações de State Hygiene & Simetria salvas! O daemon aplicará automaticamente.</div>');
          } else {
            $('#msgContainer').html('<div class="alert alert-danger">Erro ao salvar: ' + ((data && data.message) || 'desconhecido') + '</div>');
          }
        });
      });
    });
  </script>
</div>
