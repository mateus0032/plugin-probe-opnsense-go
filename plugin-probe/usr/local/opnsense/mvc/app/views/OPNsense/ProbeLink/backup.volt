{#
# Copyright (c) 2026 ProbeLink
# All rights reserved.
#}

{% set theme_name = ui_theme|default('opnsense') %}
<div class="content container-fluid">
  <div class="row">
    <div class="col-md-6">
      <h2 style="margin-bottom: 15px;">{{ lang._('ProbeLink Backup & Restore') }}</h2>
    </div>
    <div class="col-md-6 text-right" style="margin-top: 20px;">
      <a href="/ui/probelink/" class="btn btn-default">
        <i class="fa fa-arrow-left"></i> {{ lang._('Voltar') }}
      </a>
    </div>
  </div>
  <hr>

  <div class="row">
    <!-- Export Section -->
    <div class="col-md-6">
      <div class="panel panel-default">
        <div class="panel-heading">
          <h3 class="panel-title"><i class="fa fa-download"></i> <strong>Exportar Configurações</strong></h3>
        </div>
        <div class="panel-body">
          <p>Exporte todas as configurações de rotas, grupos e limiares de latência/perda do ProbeLink para um arquivo
            de backup seguro (.json).</p>
          <br>
          <a href="/api/probelink/backup/export" class="btn btn-primary" target="_blank">
            <i class="fa fa-save"></i> Baixar Backup
          </a>
        </div>
      </div>
    </div>

    <!-- Import Section -->
    <div class="col-md-6">
      <div class="panel panel-default">
        <div class="panel-heading">
          <h3 class="panel-title"><i class="fa fa-upload"></i> <strong>Importar Configurações</strong></h3>
        </div>
        <div class="panel-body">
          <p>Restaure suas configurações a partir de um arquivo de backup do ProbeLink. O sistema validará se os
            gateways do backup existem no OPNsense atual antes de aplicar as mudanças.</p>

          <form id="importForm" enctype="multipart/form-data">
            <div class="form-group">
              <label for="backupFile">Arquivo de Backup (.json)</label>
              <input type="file" id="backupFile" name="backupFile" accept=".json" class="form-control"
                style="padding-bottom: 30px;">
            </div>
            <button type="button" id="importBtn" class="btn btn-warning">
              <i class="fa fa-upload"></i> Validar e Importar
            </button>
          </form>
        </div>
      </div>
    </div>
  </div>

  <!-- Divergences Alert -->
  <div class="row" id="divergencesContainer" style="display: none; margin-top: 20px;">
    <div class="col-md-12">
      <div class="alert alert-danger">
        <h4><i class="fa fa-exclamation-triangle"></i> Atenção: Importação Bloqueada!</h4>
        <p>Os dados do seu arquivo de backup não correspondem à configuração atual deste firewall. Foram encontradas as
          seguintes divergências:</p>
        <ul id="divergencesList" style="margin-top: 10px;"></ul>
        <hr>
        <p class="mb-0">A importação foi abortada. Por favor, ajuste as interfaces ou os grupos de gateway neste
          OPNsense para que correspondam aos exigidos pelo backup.</p>
      </div>
    </div>
  </div>

  <script>
    $(document).ready(function () {
      $('#importBtn').click(function () {
        var fileInput = $('#backupFile')[0];
        if (fileInput.files.length === 0) {
          alert('Por favor, selecione um arquivo de backup (.json).');
          return;
        }

        if (!confirm("Tem certeza que deseja importar estas configurações? Os dados atuais do ProbeLink serão completamente sobrescritos!")) {
          return;
        }

        var formData = new FormData();
        formData.append('backupFile', fileInput.files[0]);

        var btn = $(this);
        btn.prop('disabled', true);
        btn.html('<i class="fa fa-spinner fa-spin"></i> Processando...');

        $('#divergencesContainer').hide();
        $('#divergencesList').empty();

        $.ajax({
          url: '/api/probelink/backup/import',
          type: 'POST',
          data: formData,
          processData: false,
          contentType: false,
          success: function (response) {
            btn.prop('disabled', false);
            btn.html('<i class="fa fa-upload"></i> Validar e Importar');

            if (response.status === 'ok') {
              alert(response.message);
              window.location.reload();
            } else if (response.status === 'divergences') {
              // Show divergences alert
              var list = $('#divergencesList');
              response.divergences.forEach(function (div) {
                list.append('<li>' + div + '</li>');
              });
              $('#divergencesContainer').show();
            } else {
              alert('Erro: ' + response.message);
            }
          },
          error: function () {
            btn.prop('disabled', false);
            btn.html('<i class="fa fa-upload"></i> Validar e Importar');
            alert('Falha de comunicação com o servidor. Tente novamente.');
          }
        });
      });
    });
  </script>
</div>