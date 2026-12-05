<?php

namespace OPNsense\ProbeLink;

use OPNsense\Base\IndexController;
use OPNsense\ProbeLink\Status;

class SettingsController extends IndexController
{
  public function indexAction()
  {
    $this->view->title = "ProbeLink Settings";
    $this->view->plugin_version = trim(@file_get_contents(__DIR__ . '/../../../models/OPNsense/ProbeLink/version') ?: 'dev');

    // 1. Carrega opções para os Selects
    $this->view->gateways = Status::getInterfacesWithIp();     // Gateways reais do sistema
    $this->view->gatewayGroups = Status::getGatewayGroups();   // Grupos do sistema

    // 2. Lógica para carregar configuração de um Grupo Específico
    $group = $this->request->get('group', 'string', '');

    // Carrega do banco
    $gCfg = Status::loadGroupConfig($group);

    // Preenche a View com dados do banco ou defaults
    $this->view->gateway_group = !empty($gCfg['gateway_group']) ? $gCfg['gateway_group'] : $group;
    $this->view->monitor_name = $gCfg['monitor_name'] ?? '';
    $this->view->targets_list = Status::normalizeTargets($gCfg['targets'] ?? '8.8.8.8');
    $this->view->strategy = $gCfg['strategy'] ?? 'loss_then_latency';
    $this->view->loss_threshold = $gCfg['loss_threshold'] ?? 3.0;
    $this->view->lat_threshold = $gCfg['lat_threshold'] ?? 50.0;
    $this->view->check_interval = $gCfg['check_interval'] ?? 1.0;
    $this->view->fail_count = $gCfg['fail_count'] ?? 3;

    // Lista de gateways (agora contendo interface E monitor_ip)
    $this->view->gateways_list = $gCfg['gateways'] ?? [];

    // 3. Lógica para carregar configuração do Default Link
    $dCfg = Status::loadDefaultConfig();

    $this->view->default_enabled = $dCfg['enabled'];
    $this->view->def_targets_list = Status::normalizeTargets($dCfg['targets'] ?? '8.8.8.8');
    $this->view->def_strategy = $dCfg['strategy'] ?? 'loss_then_latency';
    $this->view->def_loss_threshold = $dCfg['loss_threshold'] ?? 3.0;
    $this->view->def_lat_threshold = $dCfg['lat_threshold'] ?? 50.0;
    $this->view->def_check_interval = $dCfg['check_interval'] ?? 1.0;
    $this->view->def_fail_count = $dCfg['fail_count'] ?? 3;

    // Lista de gateways default
    $this->view->default_gateways = $dCfg['gateways'] ?? [];

    $this->view->pick('OPNsense/ProbeLink/settings');
  }
}
