<?php

namespace OPNsense\ProbeLink\Api;

use OPNsense\Base\ApiControllerBase;
use OPNsense\Core\Backend;
use OPNsense\ProbeLink\Status;

class StatusController extends ApiControllerBase
{
    /**
     * GET get - Retorna status geral (simplificado)
     */
    public function getAction()
    {
        return array('status' => 'ok');
    }

    /**
     * GET monitoringstatus - Retorna status do serviço
     */
    public function monitoringstatusAction()
    {
        $pid_file = '/var/run/monitor_link.pid';

        if (!file_exists($pid_file)) {
            return array('monitoring' => 0);
        }

        $pid = intval(trim(file_get_contents($pid_file)));

        if ($pid > 0) {
            $backend = new Backend();
            $output = trim($backend->configdRun('probelink status'));

            if (stripos($output, 'ATIVO') !== false || stripos($output, 'ACTIVE') !== false) {
                return array('monitoring' => 1, 'pid' => $pid);
            }
        }

        return array('monitoring' => 0);
    }

    /**
     * GET getgroups - Retorna dados dos grupos
     *
     * A lista de "quais grupos existem" agora vem do Model (config.xml),
     * não mais de grp_config/grp_probes (SQLite só guarda telemetria --
     * ver Status::getGroupsStatus()). O contrato de resposta pro JS
     * (widgets/getgroups) não muda: {success, data: {grupo: {targets,
     * strategy, active_gateway, gateways: [...]}}}.
     */
    public function getgroupsAction()
    {
        $result = array('success' => false, 'data' => array());

        try {
            $data = array();
            foreach (Status::getGroupsStatus() as $gname => $g) {
                $cfg = Status::loadGroupConfig($gname);

                $gateways = array();
                foreach ($g['ranking'] as $r) {
                    $gateways[] = array(
                        'interface' => $r['gateway_name'],
                        'monitor_ip' => $r['monitor_ip'],
                        'loss' => $r['loss'],
                        'latency' => $r['latency'],
                        'status' => $r['status'],
                    );
                }

                $data[$gname] = array(
                    'targets' => Status::targetsToDisplayString($cfg['targets'] ?? array()),
                    'strategy' => $cfg['strategy'] ?? 'loss_then_latency',
                    'active_gateway' => $g['active_gateway'],
                    'gateways' => $gateways,
                );
            }

            $result['data'] = $data;
            $result['success'] = true;
        } catch (\Exception $e) {
            $result['error'] = $e->getMessage();
        }

        return $result;
    }

    /**
     * GET getdefault - Retorna dados do link default
     */
    public function getdefaultAction()
    {
        $result = array('success' => false, 'data' => array());

        try {
            $cfg = Status::loadDefaultConfig();
            if (empty($cfg['enabled'])) {
                return $result;
            }

            $status = Status::getDefaultStatus();

            $gateways = array();
            foreach ($status['ranking'] as $r) {
                $gateways[] = array(
                    'interface' => $r['gateway_name'],
                    'monitor_ip' => $r['monitor_ip'],
                    'loss' => $r['loss'],
                    'latency' => $r['latency'],
                    'status' => $r['status'],
                );
            }

            $result['success'] = true;
            $result['data'] = array(
                'targets' => Status::targetsToDisplayString($cfg['targets'] ?? array()),
                'strategy' => $cfg['strategy'] ?? 'loss_then_latency',
                'active_gateway' => $status['active_gateway'],
                'gateways' => $gateways,
            );
        } catch (\Exception $e) {
            $result['error'] = $e->getMessage();
        }

        return $result;
    }

    /**
     * POST getselected - Salva/retorna grupos selecionados
     */
    public function getselectedAction()
    {
        $selected = $this->request->getPost('selected', 'array', array());

        if (!empty($selected)) {
            file_put_contents('/var/db/probelink_selected', json_encode($selected));
        } else {
            $selected = json_decode(file_get_contents('/var/db/probelink_selected'), true);
        }

        return array('selected' => $selected ?: array());
    }

    /**
     * POST saveprobes - Salva configuração de um grupo (agora escrita em
     * config.xml via Status::saveGroupConfig() / Model General, não mais
     * em SQLite -- ver o comentário extenso em Status.php).
     */
    public function saveprobesAction()
    {
        $gateway_group = $this->request->getPost('gateway_group', 'string', '');

        if (empty($gateway_group)) {
            return array('success' => false, 'error' => 'Grupo não especificado', 'status' => 'error');
        }

        try {
            $monitor_name = $this->request->getPost('monitor_name', 'string', '');
            // targets/gateways chegam como JSON (ver settings.volt::
            // collectTargets()/collectGateways()) -- precisa de
            // urldecode()+html_entity_decode() porque o filtro 'string' do
            // Phalcon HTML-encoda aspas/caracteres especiais (proteção XSS
            // padrão), o que corromperia o JSON antes do json_decode().
            $targets_json = $this->request->getPost('targets', 'string', '[]');
            $targets_json = html_entity_decode(urldecode($targets_json));
            $targets = json_decode($targets_json, true);
            if (!is_array($targets)) {
                $targets = array();
            }

            $strategy = $this->request->getPost('strategy', 'string', 'loss_then_latency');
            $loss_threshold = floatval($this->request->getPost('loss_threshold', 'string', '3.0'));
            $lat_threshold = floatval($this->request->getPost('lat_threshold', 'string', '50.0'));
            $check_interval = floatval($this->request->getPost('check_interval', 'string', '1.0'));
            $fail_count = intval($this->request->getPost('fail_count', 'string', '3'));
            $recover_count = intval($this->request->getPost('recover_count', 'string', '5'));

            $gateways_json = $this->request->getPost('gateways', 'string', '[]');
            $gateways_json = html_entity_decode(urldecode($gateways_json));
            $gateways = json_decode($gateways_json, true);
            if (!is_array($gateways)) {
                $gateways = array();
            }

            Status::saveGroupConfig($gateways, $gateway_group, array(
                'monitor_name' => $monitor_name,
                'targets' => $targets,
                'strategy' => $strategy,
                'loss_threshold' => $loss_threshold,
                'lat_threshold' => $lat_threshold,
                'check_interval' => $check_interval,
                'fail_count' => $fail_count,
                'recover_count' => $recover_count,
            ));

            return array('success' => true, 'status' => 'ok');
        } catch (\Throwable $e) {
            return array('success' => false, 'error' => $e->getMessage(), 'trace' => $e->getTraceAsString(), 'status' => 'error');
        }
    }

    /**
     * POST savedefault - Salva configuração do Default Link (config.xml
     * via Status::saveDefaultConfig(), mesmo motivo do saveprobesAction).
     */
    public function savedefaultAction()
    {
        try {
            $targets_json = $this->request->getPost('targets', 'string', '[]');
            $targets_json = html_entity_decode(urldecode($targets_json));
            $targets = json_decode($targets_json, true);
            if (!is_array($targets)) {
                $targets = array();
            }

            $strategy = $this->request->getPost('strategy', 'string', 'loss_then_latency');
            $loss_threshold = floatval($this->request->getPost('loss_threshold', 'string', '3.0'));
            $lat_threshold = floatval($this->request->getPost('lat_threshold', 'string', '50.0'));
            $check_interval = floatval($this->request->getPost('check_interval', 'string', '1.0'));
            $fail_count = intval($this->request->getPost('fail_count', 'string', '3'));
            $recover_count = intval($this->request->getPost('recover_count', 'string', '5'));
            $enabled = $this->request->getPost('enabled', 'string', '0') === '1' ? 1 : 0;

            $gateways_json = $this->request->getPost('gateways', 'string', '[]');
            $gateways_json = html_entity_decode(urldecode($gateways_json));
            $gateways = json_decode($gateways_json, true);
            if (!is_array($gateways)) {
                $gateways = array();
            }

            Status::saveDefaultConfig($gateways, array(
                'enabled' => $enabled,
                'targets' => $targets,
                'strategy' => $strategy,
                'loss_threshold' => $loss_threshold,
                'lat_threshold' => $lat_threshold,
                'check_interval' => $check_interval,
                'fail_count' => $fail_count,
                'recover_count' => $recover_count,
            ));

            return array('success' => true, 'status' => 'ok');
        } catch (\Throwable $e) {
            return array('success' => false, 'error' => $e->getMessage(), 'trace' => $e->getTraceAsString(), 'status' => 'error');
        }
    }

    /**
     * POST deletemonitor - Remove monitoramento de grupo (do config.xml;
     * ver Status::deleteMonitor(), que também limpa a telemetria órfã).
     */
    public function deletemonitorAction()
    {
        $gateway_group = $this->request->getPost('gateway_group', 'string', '');

        try {
            Status::deleteMonitor($gateway_group);
            return array('success' => true);
        } catch (\Exception $e) {
            return array('success' => false, 'error' => $e->getMessage());
        }
    }

    public function startAction()
    {
        $backend = new Backend();
        $output = $backend->configdRun('probelink start');
        return array('status' => 'ok', 'output' => $output);
    }

    public function startserviceAction()
    {
        return $this->startAction();
    }

    public function stopAction()
    {
        $backend = new Backend();
        $output = $backend->configdRun('probelink stop');
        return array('status' => 'ok', 'output' => $output);
    }

    public function stopserviceAction()
    {
        return $this->stopAction();
    }

    public function restartAction()
    {
        $backend = new Backend();
        $output = $backend->configdRun('probelink restart');
        return array('status' => 'ok', 'output' => $output);
    }

    /**
     * API: Retorna dados históricos para gráficos (Downsampling via SQLite)
     *
     * A lista de grupos pra popular o seletor de gráficos agora vem do
     * Model (config.xml) em vez de checar a existência de def_config/
     * grp_config (que não existem mais) -- os dados de série temporal em
     * si continuam vindo de def_history/grp_history, sem mudança de
     * schema aí além de group_id agora ser o NOME do grupo (TEXT) em vez
     * do id autoincrement antigo (ver Status.php/database.py).
     */
    public function getGraphicsDataAction()
    {
        $db_path = '/var/db/probelink.sqlite';
        $result = array('success' => false, 'data' => array(), 'groups' => array(), 'error' => null);

        if (!file_exists($db_path)) {
            $result['error'] = 'Database not found';
            return $result;
        }

        try {
            $db = new \SQLITE3($db_path);
            $db->busyTimeout(5000);

            $groups = array();

            $defCfg = Status::loadDefaultConfig();
            if (!empty($defCfg['enabled'])) {
                $groups[] = array('id' => 0, 'name' => 'Default', 'type' => 'default');
            }

            foreach (Status::getConfiguredGroupNames() as $gname) {
                $groups[] = array('id' => $gname, 'name' => $gname, 'type' => 'group');
            }

            // Usando string -> floatval para suportar 0.5 (30 Minutos) sem ser barrado por filtros de int
            $hours_raw = $this->request->getQuery('hours', 'string', '0.5');
            $hours = floatval($hours_raw);
            $time_limit = time() - intval($hours * 3600);

            // Ajuste dinâmico da janela de tempo (bucket) em segundos
            if ($hours <= 0.5) {
                $interval = 60;       // 30 min: pontos a cada 1 min (60s)
            } elseif ($hours <= 1) {
                $interval = 60;       // 1 hora: pontos a cada 1 min (60s)
            } elseif ($hours <= 24) {
                $interval = 300;      // 24 horas: pontos a cada 5 min (300s)
            } else {
                $interval = 3600;     // > 24 horas: pontos a cada 1 hora (3600s)
            }

            $table_exists = function ($dbname, $table_name) use ($db) {
                $check = $db->query("SELECT name FROM sqlite_master WHERE type='table' AND name='$table_name'");
                return $check && $check->fetchArray();
            };

            $all_data = array();

            foreach ($groups as $group) {
                $gid = $group['id'];
                $gtype = $group['type'];
                $gname = $group['name'];

                $table = ($gtype === 'default') ? 'def_history' : 'grp_history';

                if (!$table_exists($db, $table)) {
                    continue;
                }

                // CORREÇÃO: Agrupamento matemático nativo com CAST para forçar número Inteiro antes da divisão
                if ($gtype === 'default') {
                    $sql = "SELECT gateway_name,
                                   ROUND(AVG(loss), 2) as avg_loss,
                                   ROUND(AVG(latency), 2) as avg_latency,
                                   (CAST(timestamp AS INTEGER) / $interval) * $interval as window_time
                            FROM $table
                            WHERE timestamp >= :ts
                            GROUP BY gateway_name, window_time
                            ORDER BY window_time ASC";
                    $stmt = $db->prepare($sql);
                } else {
                    $sql = "SELECT gateway_name,
                                   ROUND(AVG(loss), 2) as avg_loss,
                                   ROUND(AVG(latency), 2) as avg_latency,
                                   (CAST(timestamp AS INTEGER) / $interval) * $interval as window_time
                            FROM $table
                            WHERE group_id = :gid AND timestamp >= :ts
                            GROUP BY gateway_name, window_time
                            ORDER BY window_time ASC";
                    $stmt = $db->prepare($sql);
                    $stmt->bindValue(':gid', $gid, \SQLITE3_TEXT);
                }

                $stmt->bindValue(':ts', $time_limit, \SQLITE3_INTEGER);
                $query = $stmt->execute();

                $group_data_map = array();

                while ($row = $query->fetchArray(\SQLITE3_ASSOC)) {
                    $gw = $row['gateway_name'];

                    // CORREÇÃO: Proteção intval() para garantir que a função date entenda o unix_timestamp
                    $time_iso = date('Y-m-d\TH:i:s', intval($row['window_time']));

                    if (!isset($group_data_map[$gw])) {
                        $group_data_map[$gw] = array(
                            'name' => $gw,
                            'loss' => array(),
                            'latency' => array()
                        );
                    }

                    $group_data_map[$gw]['loss'][] = array('x' => $time_iso, 'y' => floatval($row['avg_loss']));
                    $group_data_map[$gw]['latency'][] = array('x' => $time_iso, 'y' => floatval($row['avg_latency']));
                }

                if (!empty($group_data_map)) {
                    $all_data[$gid] = array(
                        'id' => $gid,
                        'name' => $gname,
                        'type' => $gtype,
                        'gateways' => array_keys($group_data_map),
                        'data' => array_values($group_data_map)
                    );
                }
            }

            $db->close();

            $result['success'] = true;
            $result['groups'] = $groups;
            $result['data'] = $all_data;
            $result['timestamp'] = date('Y-m-d H:i:s');

        } catch (\Exception $e) {
            $result['error'] = $e->getMessage();
        }

        return $result;
    }

    public function debugLogsAction()
    {
        $log_file = '/var/log/monitor_link.log';
        if (file_exists($log_file)) {
            $content = $this->tailFile($log_file, 100);
            return array('logs' => $content);
        }

        $content = 'Log file empty or not found at: ' . $log_file;
        return array('logs' => $content);
    }

    /**
     * Lê apenas as últimas $lines linhas de um arquivo usando fseek a partir do fim,
     * evitando carregar arquivos grandes inteiros na memória RAM.
     */
    private function tailFile($path, $lines = 100, $maxBytes = 262144)
    {
        $fp = @fopen($path, 'rb');
        if ($fp === false) {
            return '';
        }

        try {
            if (fseek($fp, 0, SEEK_END) !== 0) {
                return '';
            }
            $fileSize = ftell($fp);
            if ($fileSize === false || $fileSize <= 0) {
                return '';
            }

            $chunkSize = 8192;
            $pos = $fileSize;
            $buffer = '';
            $lineCount = 0;
            $bytesRead = 0;

            while ($pos > 0 && $lineCount <= $lines && $bytesRead < $maxBytes) {
                $readSize = min($chunkSize, $pos, $maxBytes - $bytesRead);
                $pos -= $readSize;
                if (fseek($fp, $pos, SEEK_SET) !== 0) {
                    break;
                }
                $chunk = fread($fp, $readSize);
                if ($chunk === false || $chunk === '') {
                    break;
                }
                $buffer = $chunk . $buffer;
                $bytesRead += strlen($chunk);
                $lineCount = substr_count($buffer, "\n");
            }

            $trimmed = rtrim($buffer, "\r\n");
            if ($trimmed === '') {
                return '';
            }
            $allLines = explode("\n", $trimmed);
            $tail = array_slice($allLines, -$lines);
            return implode("\n", $tail) . "\n";
        } finally {
            fclose($fp);
        }
    }

    public function debugStatusAction()
    {
        $db_path = '/var/db/probelink.sqlite';
        $html = '<div class="table-responsive">';

        if (file_exists($db_path)) {
            clearstatcache(true, $db_path);
            $size_mb = round(filesize($db_path) / (1024 * 1024), 2);
            $html .= "<strong>Tamanho Total: {$size_mb} MB</strong><br/><br/>";
            $html .= '<table class="table table-condensed"><thead><tr><th>Table</th><th>Records</th></tr></thead><tbody>';
            try {
                $db = new \SQLITE3($db_path);
                $db->busyTimeout(5000);
                // NOT LIKE 'sqlite_%' impede a leitura de índices e metadados ocultos que causavam o Erro Fatal
                $query = $db->query("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'");

                if ($query) {
                    while ($row = $query->fetchArray(\SQLITE3_ASSOC)) {
                        $tbl = $row['name'];
                        $cntQuery = $db->query("SELECT COUNT(*) FROM $tbl");
                        if ($cntQuery) {
                            $cnt = $cntQuery->fetchArray(\SQLITE3_NUM);
                            $count = isset($cnt[0]) ? $cnt[0] : 0;
                            $html .= "<tr><td>{$tbl}</td><td>{$count}</td></tr>";
                        } else {
                            $html .= "<tr><td>{$tbl}</td><td><span class='text-danger'>Erro</span></td></tr>";
                        }
                    }
                }
                $db->close();
            } catch (\Exception $e) {
                $html .= "<tr><td colspan='2'>Erro ao ler o banco: " . $e->getMessage() . "</td></tr>";
            }
            $html .= '</tbody></table>';
        } else {
            $html .= '<div class="alert alert-warning">Banco de dados não encontrado.</div>';
        }

        $html .= '</div>';
        return array('html' => $html);
    }

    /**
     * GET getwatchdog - Retorna o último relatório do Watchdog de State Hygiene (Fase 1: leitura)
     */
    public function getwatchdogAction()
    {
        try {
            return array(
                'success' => true,
                'data' => Status::getWatchdogStatus(),
            );
        } catch (\Exception $e) {
            return array(
                'success' => false,
                'error' => $e->getMessage(),
            );
        }
    }

    /**
     * GET getsymmetry - Retorna o último relatório da Auditoria de Simetria
     */
    public function getsymmetryAction()
    {
        try {
            return array(
                'success' => true,
                'data' => Status::getSymmetryAudit(),
            );
        } catch (\Exception $e) {
            return array(
                'success' => false,
                'error' => $e->getMessage(),
            );
        }
    }

    /**
     * POST runsymmetryaudit - Dispara a auditoria de simetria sob demanda via configd
     */
    public function runsymmetryauditAction()
    {
        try {
            $backend = new Backend();
            $output = trim($backend->configdRun('probelink audit_symmetry'));
            return array(
                'success' => true,
                'output' => $output,
                'data' => Status::getSymmetryAudit(),
            );
        } catch (\Exception $e) {
            return array(
                'success' => false,
                'error' => $e->getMessage(),
            );
        }
    }

    /**
     * GET getstatehygiene - Retorna configurações de State Hygiene e Auditoria de Simetria
     */
    public function getstatehygieneAction()
    {
        try {
            return array(
                'success' => true,
                'data' => Status::loadStateHygieneSettings(),
            );
        } catch (\Exception $e) {
            return array(
                'success' => false,
                'error' => $e->getMessage(),
            );
        }
    }

    /**
     * POST savestatehygiene - Salva configurações de State Hygiene e Auditoria de Simetria no config.xml
     */
    public function savestatehygieneAction()
    {
        try {
            $shRaw = $this->request->getPost('state_hygiene', 'string', '{}');
            $symRaw = $this->request->getPost('symmetry_audit', 'string', '{}');
            $shRaw = html_entity_decode(urldecode($shRaw), ENT_QUOTES, 'UTF-8');
            $symRaw = html_entity_decode(urldecode($symRaw), ENT_QUOTES, 'UTF-8');

            $sh = json_decode($shRaw, true);
            $sym = json_decode($symRaw, true);
            if (!is_array($sh)) {
                $sh = array();
            }
            if (!is_array($sym)) {
                $sym = array();
            }
            $saved = Status::saveStateHygieneSettings($sh, $sym);
            return array(
                'status' => 'ok',
                'data' => $saved,
            );
        } catch (\Throwable $e) {
            return array(
                'status' => 'error',
                'message' => $e->getMessage(),
            );
        }
    }

    /**
     * GET getkillhistory - Retorna histórico recente de kills de estados do pf
     */
    public function getkillhistoryAction()
    {
        try {
            $limit = intval($this->request->getQuery('limit', 'int', 30));
            return array(
                'success' => true,
                'data' => Status::getRecentStateKills($limit),
            );
        } catch (\Exception $e) {
            return array(
                'success' => false,
                'error' => $e->getMessage(),
            );
        }
    }
}
