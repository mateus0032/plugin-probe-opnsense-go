{#
# Copyright (c) 2026 ProbeLink
# All rights reserved.
#}

{% set theme_name = ui_theme|default('opnsense') %}
<script src="{{ cache_safe('/ui/js/chart.umd.min.js') }}"></script>
<script src="{{ cache_safe('/ui/js/chartjs-plugin-colorschemes.min.js') }}"></script>
<script src="{{ cache_safe('/ui/js/moment-with-locales.min.js') }}"></script>
<script src="{{ cache_safe('/ui/js/chartjs-adapter-moment.min.js') }}"></script>
<link rel="stylesheet" type="text/css" href="{{ cache_safe(theme_file_or_default('/css/chart.css', theme_name)) }}"
  rel="stylesheet" />

<style>
  .chart-container {
    position: relative;
    margin: auto;
    height: 450px;
    width: 100%;
  }

  .stats-table {
    margin-top: 30px;
    background-color: #f9f9f9;
    border-radius: 5px;
    padding: 15px;
  }
</style>

<div class="content container-fluid">
  <div class="row">
    <div class="col-md-6">
      <h2 class="mb-3">
        <i class="fa fa-chart-area"></i> {{ lang._('Monitoramento de Links') }}
      </h2>
    </div>
    <div class="col-md-6 text-right" style="margin-top: 20px;">
      <div class="btn-group" role="group">
        <button type="button" class="btn btn-primary time-range-btn" id="btn-range-05" data-hours="0.5">
          {{ lang._('30 Min') }}
        </button>
        <button type="button" class="btn btn-default time-range-btn" id="btn-range-1" data-hours="1">
          {{ lang._('1 Hora') }}
        </button>
        <button type="button" class="btn btn-default time-range-btn" id="btn-range-24" data-hours="24">
          {{ lang._('24 Horas') }}
        </button>
        <button type="button" class="btn btn-default time-range-btn" id="btn-range-48" data-hours="48">
          {{ lang._('48 Horas') }}
        </button>
      </div>
    </div>
  </div>

  <div id="graph-content" style="margin-top: 20px;">
    <ul class="nav nav-tabs" data-tabs="tabs" id="graphtabs"></ul>
    <div class="tab-content" id="graphtabs-content"
      style="background-color: #fff; padding: 20px; border: 1px solid #ddd; border-top: none;"></div>
  </div>
</div>

<script>
  let g_hours = 0.5;
  let g_interval = 10000;
  let g_charts = {};
  let g_initialized = false;

  $('.time-range-btn').click(function () {
    $('.time-range-btn').removeClass('btn-primary').addClass('btn-default');
    $(this).removeClass('btn-default').addClass('btn-primary');
    g_hours = parseFloat($(this).data('hours'));
    load_data();
  });

  function createTab(groupId, groupName, isFirst) {
    let activeClass = isFirst ? 'active' : '';
    $('#graphtabs').append('<li class="' + activeClass + '"><a data-toggle="tab" href="#tab_' + groupId + '">' + groupName + '</a></li>');

    let contentHtml = '<div class="tab-pane ' + activeClass + '" id="tab_' + groupId + '">' +
      '<div class="row">' +
      '<div class="col-md-6"><h4 class="text-center">{{ lang._("Perda de Pacotes (%)") }}</h4><div class="chart-container"><canvas id="loss_' + groupId + '"></canvas></div></div>' +
      '<div class="col-md-6"><h4 class="text-center">{{ lang._("Latência (ms)") }}</h4><div class="chart-container"><canvas id="latency_' + groupId + '"></canvas></div></div>' +
      '</div>' +
      '<div class="row"><div class="col-md-12" id="stats_' + groupId + '"></div></div>' +
      '</div>';
    $('#graphtabs-content').append(contentHtml);
  }

  function updateOrCreateChart(canvasId, datasets, yLabel) {
    if (g_charts[canvasId]) {
      g_charts[canvasId].data.datasets = datasets;
      g_charts[canvasId].update('none');
    } else {
      let ctx = document.getElementById(canvasId).getContext('2d');
      g_charts[canvasId] = new Chart(ctx, {
        type: 'line',
        data: { datasets: datasets },
        options: {
          responsive: true,
          maintainAspectRatio: false,
          interaction: { mode: 'nearest', axis: 'x', intersect: false },
          plugins: {
            legend: { display: false },
            colorschemes: { scheme: 'brewer.Set1-9' }
          },
          scales: {
            x: {
              type: 'time',
              time: { tooltipFormat: 'll HH:mm:ss' },
              title: { display: true, text: 'Hora' }
            },
            y: {
              beginAtZero: true,
              title: { display: true, text: yLabel }
            }
          }
        }
      });
    }
  }

  function loadAndRenderCharts(response) {
    if (!response.data || Object.keys(response.data).length === 0) {
      $('#graph-content').html('<div class="alert alert-warning">Nenhum dado encontrado para o período.</div>');
      g_initialized = false;
      return;
    }

    if (!g_initialized) {
      $('#graphtabs').empty();
      $('#graphtabs-content').empty();
      g_charts = {};
      g_initialized = true;
    }

    for (let gid in response.data) {
      if (document.getElementById('tab_' + gid) === null) {
        let isFirst = $('#graphtabs li').length === 0;
        createTab(gid, response.data[gid].name, isFirst);
      }
    }

    let colorPalette = ['#e6194B', '#377eb8', '#4daf4a', '#984ea3', '#ff7f00', '#ffff33', '#a65628', '#f781bf', '#999999'];

    for (let gid in response.data) {
      let group = response.data[gid];
      let lossDatasets = [];
      let latDatasets = [];

      // ORDENAÇÃO ALFABÉTICA PELO NOME DO GATEWAY
      // Isso previne que a tabela fique mudando de lugar e as cores dos links se alterem nos gráficos
      group.data.sort(function (a, b) {
        return a.name.localeCompare(b.name);
      });

      let statsHtml = '<div class="stats-table">';
      statsHtml += '<h4 class="text-center" style="margin-bottom: 15px;"><i class="fa fa-calculator"></i> {{ lang._("Médias do Período") }}</h4>';
      statsHtml += '<table class="table table-striped table-condensed table-hover">';
      statsHtml += '<thead><tr><th>{{ lang._("Gateway") }}</th><th class="text-center">{{ lang._("Média de Perda") }}</th><th class="text-center">{{ lang._("Média de Latência") }}</th></tr></thead><tbody>';

      group.data.forEach(function (gw, idx) {
        let color = colorPalette[idx % colorPalette.length];

        let sumLoss = 0;
        let countLoss = gw.loss.length;
        let sumLat = 0;
        let countLat = gw.latency.length;

        gw.loss.forEach(function (p) { sumLoss += p.y; });
        let avgLoss = countLoss > 0 ? (sumLoss / countLoss).toFixed(2) : '0.00';

        lossDatasets.push({
          label: gw.name,
          data: gw.loss,
          borderColor: color,
          backgroundColor: color,
          borderWidth: 2,
          fill: false,
          tension: 0.2,
          pointRadius: 0
        });

        gw.latency.forEach(function (p) { sumLat += p.y; });
        let avgLat = countLat > 0 ? (sumLat / countLat).toFixed(2) : '0.00';

        latDatasets.push({
          label: gw.name,
          data: gw.latency,
          borderColor: color,
          backgroundColor: color,
          borderWidth: 2,
          fill: false,
          tension: 0.2,
          pointRadius: 0
        });

        statsHtml += '<tr>';
        statsHtml += '<td><span style="color:' + color + ';">&#9608;</span> <strong>' + gw.name + '</strong></td>';
        statsHtml += '<td class="text-center">' + avgLoss + '%</td>';
        statsHtml += '<td class="text-center">' + avgLat + ' ms</td>';
        statsHtml += '</tr>';
      });

      statsHtml += '</tbody></table></div>';

      updateOrCreateChart('loss_' + gid, lossDatasets, 'Perda (%)');
      updateOrCreateChart('latency_' + gid, latDatasets, 'Latência (ms)');

      $('#stats_' + gid).html(statsHtml);
    }
  }

  function load_data() {
    ajaxGet('/api/probelink/status/monitoringstatus', {}, function (data, status) {
      if (data.monitoring !== 1) {
        $('#graph-content').html('<div class="alert alert-warning text-center" style="padding: 20px;"><i class="fa fa-exclamation-triangle fa-2x mb-2"></i><br><h4>{{ lang._("O serviço ProbeLink está parado.") }}</h4></div>');
        g_initialized = false;
        return;
      }

      ajaxGet('/api/probelink/status/getGraphicsData?hours=' + g_hours, {}, function (response, status) {
        if (status !== 'success' || !response || !response.success) {
          let errMsg = response ? response.error : 'Unknown';
          if (errMsg === 'Database not found') {
            $('#graph-content').html('<div class="alert alert-info text-center" style="padding: 30px;"><i class=\"fa fa-database fa-3x mb-3\"></i><br><h4>{{ lang._("Banco de dados não encontrado.") }}</h4><p>{{ lang._("Aguardando a primeira execução do serviço para gerar dados...") }}</p></div>');
            $('#graphtabs').html('');
            g_initialized = false;
          } else {
            $('#graph-content').html('<div class="alert alert-danger">Erro ao carregar dados: ' + errMsg + '</div>');
          }
          return;
        }

        if ($('#graphtabs').length === 0) {
          $('#graph-content').html('<ul class="nav nav-tabs" data-tabs="tabs" id="graphtabs"></ul><div class="tab-content" id="graphtabs-content" style="background-color: #fff; padding: 20px; border: 1px solid #ddd; border-top: none;"></div>');
        }

        loadAndRenderCharts(response);
      });
    });
  }

  $(document).ready(function () {
    (function poller() {
      load_data();
      setTimeout(poller, g_interval);
    })();
  });
</script>