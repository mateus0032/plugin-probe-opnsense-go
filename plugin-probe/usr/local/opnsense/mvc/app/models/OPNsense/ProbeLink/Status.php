<?php

namespace OPNsense\ProbeLink;

use OPNsense\Base\BaseModel;
use OPNsense\Core\Config;
use SQLite3;

/**
 * Status.php faz dois papéis bem separados agora:
 *
 * 1) TELEMETRIA (SQLite, /var/db/probelink.sqlite): status mais recente
 *    (def_status/grp_status), estado da máquina de failover
 *    (def_state/grp_state) e histórico de série temporal
 *    (def_history/grp_history) -- é a MESMA responsabilidade do daemon
 *    Python (probelink/database.py), que também só grava telemetria.
 *
 * 2) CONFIGURAÇÃO (config.xml, Model `General`): quais grupos são
 *    monitorados, com quais alvos/métodos/thresholds -- isso deixou de
 *    ser SQLite (def_config/grp_config/def_probes/grp_probes, que
 *    existiam antes desta versão) e passou a ser o Model nativo do
 *    OPNsense (ver models/OPNsense/ProbeLink/General.xml, mount
 *    //OPNsense/ProbeLink), lido/escrito via `new General()` +
 *    Config::getInstance()->save(). Isso dá de graça o que SQLite nunca
 *    teve: diff legível em System > Configuration History, backup/
 *    restore nativo do OPNsense, e sincronização HA.
 *
 * `grp_status`/`grp_state`/`grp_history.group_id` passou a guardar o
 * NOME do gateway_group (TEXT, já único por ser um Gateway Group real do
 * OPNsense) em vez do antigo `id` autoincrement de grp_config -- essa
 * tabela não existe mais, então não há mais nada pra referenciar por id.
 *
 * MIGRAÇÃO: instalações que já tinham grupos configurados em SQLite
 * (antes desta versão) são migradas automaticamente para o Model na
 * primeira chamada a getDB() após o upgrade -- ver migrateLegacyConfig().
 * As tabelas antigas são renomeadas (não apagadas) como rede de
 * segurança.
 */
class Status
{
  private const DB_FILE = '/var/db/probelink.sqlite';

  private static $migrationChecked = false;

  public static function getDB()
  {
    try {
      $db = new SQLite3(self::DB_FILE);
      $db->busyTimeout(5000);
      self::initDB($db);

      if (!self::$migrationChecked) {
        self::$migrationChecked = true;
        self::migrateLegacyConfig($db);
      }

      return $db;
    } catch (\Exception $e) {
      return null;
    }
  }

  private static function initDB(SQLite3 $db)
  {
    $db->exec('PRAGMA journal_mode=WAL;');

    // Status/state -- telemetria pura (configuração vive em config.xml,
    // ver classe General). Nomes de coluna (`details`/`last_update`)
    // alinhados com probelink/database.py -- antes desta versão essas
    // duas tabelas tinham `targets_stats`/`updated_at` aqui, um drift de
    // schema entre PHP e Python já documentado no CLAUDE.md do projeto;
    // corrigido junto com esta mudança maior.
    $db->exec("CREATE TABLE IF NOT EXISTS def_status (gateway_name TEXT PRIMARY KEY, interface TEXT, loss REAL, latency REAL, status TEXT, details TEXT, last_update REAL);");
    $db->exec("CREATE TABLE IF NOT EXISTS def_state (id INTEGER PRIMARY KEY CHECK (id = 1), current_gateway TEXT, pending_gateway TEXT, pending_count INTEGER DEFAULT 0, last_run REAL DEFAULT 0);");

    // group_id guarda o NOME do gateway_group (TEXT), não mais um id
    // autoincrement de uma tabela de config que deixou de existir.
    $db->exec("CREATE TABLE IF NOT EXISTS grp_status (id INTEGER PRIMARY KEY AUTOINCREMENT, group_id TEXT, gateway_name TEXT, interface TEXT, loss REAL, latency REAL, status TEXT, details TEXT, last_update REAL, UNIQUE(group_id, gateway_name));");
    $db->exec("CREATE TABLE IF NOT EXISTS grp_state (group_id TEXT PRIMARY KEY, current_gateway TEXT, pending_gateway TEXT, pending_count INTEGER DEFAULT 0, last_run REAL DEFAULT 0);");
    $db->exec("CREATE TABLE IF NOT EXISTS watchdog_status (id INTEGER PRIMARY KEY CHECK (id = 1), total_pf_states INTEGER DEFAULT 0, total_stale INTEGER DEFAULT 0, total_protected INTEGER DEFAULT 0, dry_run INTEGER DEFAULT 1, findings_json TEXT DEFAULT '[]', last_scan REAL DEFAULT 0);");
    $db->exec("CREATE TABLE IF NOT EXISTS symmetry_audit_status (id INTEGER PRIMARY KEY CHECK (id = 1), overall_status TEXT DEFAULT 'OK', error_count INTEGER DEFAULT 0, warn_count INTEGER DEFAULT 0, ok_count INTEGER DEFAULT 0, checks_json TEXT DEFAULT '[]', last_audit REAL DEFAULT 0);");
    $db->exec("CREATE TABLE IF NOT EXISTS state_kill_history (id INTEGER PRIMARY KEY AUTOINCREMENT, timestamp REAL, group_id TEXT, gateway_name TEXT, interface TEXT, reason TEXT, policy TEXT, dry_run INTEGER DEFAULT 1, bulk_fallback INTEGER DEFAULT 0, matched INTEGER DEFAULT 0, killed INTEGER DEFAULT 0, failed INTEGER DEFAULT 0, protected INTEGER DEFAULT 0, samples_json TEXT DEFAULT '[]');");
  }

  // --- MIGRAÇÃO ONE-SHOT (SQLite legado -> config.xml) ---

  private static function tableExists(SQLite3 $db, string $name): bool
  {
    $safe = $db->escapeString($name);
    $row = $db->querySingle("SELECT name FROM sqlite_master WHERE type='table' AND name='$safe'");
    return !empty($row);
  }

  private static function migrateLegacyConfig(SQLite3 $db): void
  {
    if (!self::tableExists($db, 'grp_config') && !self::tableExists($db, 'def_config')) {
      return; // instalação nova, ou já migrado antes (tabelas renomeadas)
    }

    // Se alguém já configurou algo pelo Model novo, não sobrescreve --
    // só limpa as tabelas legadas pra parar de checar isso em toda request.
    $mdl = new General();
    $alreadyConfigured = ((string) $mdl->general->enabled === '1');
    if (!$alreadyConfigured) {
      $alreadyConfigured = !empty(self::decodeGroupsList((string) $mdl->groups_json));
    }
    if ($alreadyConfigured) {
      self::renameLegacyTables($db);
      return;
    }

    $migratedGroups = 0;

    if (self::tableExists($db, 'def_config')) {
      $cfg = $db->querySingle("SELECT * FROM def_config WHERE id=1", true);
      if ($cfg) {
        $probes = self::legacyProbesToArray($db, 'def_probes', null);
        self::saveDefaultConfig($probes, [
          'enabled' => $cfg['enabled'],
          'targets' => self::normalizeTargets($cfg['targets'] ?? '8.8.8.8'),
          'strategy' => $cfg['strategy'] ?? 'loss_then_latency',
          'loss_threshold' => $cfg['loss_threshold'] ?? 3.0,
          'lat_threshold' => $cfg['lat_threshold'] ?? 50.0,
          'check_interval' => $cfg['check_interval'] ?? 1,
          'fail_count' => $cfg['fail_count'] ?? 3,
          'recover_count' => $cfg['recover_count'] ?? 5,
        ]);
      }
    }

    if (self::tableExists($db, 'grp_config')) {
      $res = $db->query("SELECT * FROM grp_config");
      if ($res) {
        while ($grp = $res->fetchArray(SQLITE3_ASSOC)) {
          if (empty($grp['gateway_group'])) {
            continue;
          }
          $probes = self::legacyProbesToArray($db, 'grp_probes', intval($grp['id']));
          self::saveGroupConfig($probes, $grp['gateway_group'], [
            'monitor_name' => $grp['monitor_name'] ?? '',
            'targets' => self::normalizeTargets($grp['targets'] ?? '8.8.8.8'),
            'strategy' => $grp['strategy'] ?? 'loss_then_latency',
            'loss_threshold' => $grp['loss_threshold'] ?? 3.0,
            'lat_threshold' => $grp['lat_threshold'] ?? 50.0,
            'check_interval' => $grp['check_interval'] ?? 1,
            'fail_count' => $grp['fail_count'] ?? 3,
            'recover_count' => $grp['recover_count'] ?? 5,
          ]);
          $migratedGroups++;
        }
      }
    }

    error_log("ProbeLink: migração automática SQLite->config.xml concluída ({$migratedGroups} grupo(s) de grupo, mais Default Link se configurado).");

    self::renameLegacyTables($db);
  }

  /** Nomes das colunas existentes numa tabela (via PRAGMA table_info) --
   *  usado por legacyProbesToArray() porque def_probes/grp_probes só
   *  ganharam monitor_method/monitor_port/monitor_path/monitor_dns_query
   *  na versão que introduziu métodos de verificação alternativos
   *  (ICMP/TCP/HTTP/HTTPS/DNS); um backup de produção tirado ANTES dessa
   *  versão não tem essas colunas -- um SELECT que as referencia direto
   *  falha (SQLite3::query() do PHP retorna false, não lança exceção, já
   *  que não chamamos enableExceptions()), e sem essa checagem o erro
   *  passava em silêncio: a query falhava, o `if ($res)` pulava o laço,
   *  e TODO grupo migrava com zero gateways -- confirmado contra um dump
   *  real de produção nesta mesma versão do banco. */
  private static function tableColumns(SQLite3 $db, string $table): array
  {
    $cols = [];
    $res = $db->query("PRAGMA table_info($table)");
    if ($res) {
      while ($row = $res->fetchArray(SQLITE3_ASSOC)) {
        $cols[] = $row['name'];
      }
    }
    return $cols;
  }

  private static function legacyProbesToArray(SQLite3 $db, string $table, ?int $groupId): array
  {
    $baseCols = ['interface', 'gateway_name', 'local_ip', 'monitor_ip'];
    $optionalCols = ['monitor_method', 'monitor_port', 'monitor_path', 'monitor_dns_query'];
    $existingCols = self::tableColumns($db, $table);

    $selectCols = $baseCols;
    foreach ($optionalCols as $c) {
      if (in_array($c, $existingCols, true)) {
        $selectCols[] = $c;
      }
    }

    $sql = "SELECT " . implode(', ', $selectCols) . " FROM $table";
    if ($groupId !== null) {
      $sql .= " WHERE group_id=" . intval($groupId);
    }
    $probes = [];
    $res = $db->query($sql);
    if ($res) {
      while ($row = $res->fetchArray(SQLITE3_ASSOC)) {
        $probes[] = [
          'interface' => $row['gateway_name'],
          'monitor_ip' => $row['monitor_ip'],
          'monitor_method' => ($row['monitor_method'] ?? '') ?: 'icmp',
          'monitor_port' => $row['monitor_port'] ?? null,
          'monitor_path' => $row['monitor_path'] ?? null,
          'monitor_dns_query' => $row['monitor_dns_query'] ?? null,
        ];
      }
    }
    return $probes;
  }

  private static function renameLegacyTables(SQLite3 $db): void
  {
    foreach (['grp_config', 'def_config', 'grp_probes', 'def_probes'] as $table) {
      if (self::tableExists($db, $table)) {
        $db->exec("ALTER TABLE $table RENAME TO {$table}_migrated_do_not_use");
      }
    }
  }

  // --- LEITURA DE STATUS (Dashboard) ---

  public static function getDefaultStatus()
  {
    $cfg = self::loadDefaultConfig();
    if (empty($cfg['enabled'])) {
      return ['ranking' => []];
    }

    $db = self::getDB();
    if (!$db) {
      return ['ranking' => []];
    }

    $mon = ['name' => 'Default Link', 'active_gateway' => null, 'ranking' => []];

    foreach ($cfg['gateways'] as $gw) {
      $gwName = $gw['interface'];
      if ($gwName === '') {
        continue;
      }
      $safe = $db->escapeString($gwName);
      $row = $db->querySingle("SELECT loss, latency, status, details FROM def_status WHERE gateway_name='$safe'", true);

      $mon['ranking'][] = [
        'gateway_name' => $gwName,
        'interface' => $gwName,
        'monitor_ip' => $gw['monitor_ip'],
        'loss' => ($row && $row['loss'] !== null) ? (float) $row['loss'] : null,
        'latency' => ($row && $row['latency'] !== null) ? (float) $row['latency'] : null,
        'status' => $row['status'] ?? 'pending',
        'targets' => json_decode($row['details'] ?? '[]', true),
      ];
    }

    $state = $db->querySingle("SELECT current_gateway FROM def_state WHERE id=1", true);
    $activeGw = self::getActiveDefaultGateway();

    if ($activeGw !== null) {
      // Gateway ativo é o que tem priority=1 no XML
      $mon['active_gateway'] = $activeGw;
    } elseif ($state && isset($state['current_gateway']) && !empty($state['current_gateway'])) {
      // Fallback: se não encontrou no XML, usa o do banco
      $mon['active_gateway'] = $state['current_gateway'];
    } else {
      $mon['active_gateway'] = null;
    }

    return $mon;
  }

  public static function getGroupsStatus(?array $filterGroups = null)
  {
    if ($filterGroups !== null && empty($filterGroups)) {
      return [];
    }

    $db = self::getDB();
    if (!$db) {
      return [];
    }

    $groups = [];
    $mdl = new General();
    $list = self::decodeGroupsList((string) $mdl->groups_json);

    foreach ($list as $g) {
      if (empty($g['enabled'])) {
        continue;
      }

      $gname = $g['gateway_group'];
      if ($gname === '' || ($filterGroups !== null && !in_array($gname, $filterGroups, true))) {
        continue;
      }

      $gData = ['group_name' => $gname, 'monitor_name' => $g['monitor_name'], 'ranking' => []];
      $safeGroup = $db->escapeString($gname);

      foreach ($g['gateways'] as $gw) {
        $gwName = $gw['interface'];
        if ($gwName === '') {
          continue;
        }
        $safeGw = $db->escapeString($gwName);
        $row = $db->querySingle("SELECT loss, latency, status, details FROM grp_status WHERE group_id='$safeGroup' AND gateway_name='$safeGw'", true);

        $gData['ranking'][] = [
          'gateway_name' => $gwName,
          'interface' => $gwName,
          'monitor_ip' => $gw['monitor_ip'],
          'loss' => ($row && $row['loss'] !== null) ? (float) $row['loss'] : null,
          'latency' => ($row && $row['latency'] !== null) ? (float) $row['latency'] : null,
          'status' => $row['status'] ?? 'pending',
          'targets' => json_decode($row['details'] ?? '[]', true),
        ];
      }

      $gData['active_gateway'] = self::getActiveGroupGateway($gname);
      $groups[$gname] = $gData;
    }

    return $groups;
  }

  /** Lista só os nomes dos grupos configurados (Model), sem telemetria --
   *  usado pelo seletor de grupos da tela de Gráficos. */
  public static function getConfiguredGroupNames(): array
  {
    $mdl = new General();
    return array_column(self::decodeGroupsList((string) $mdl->groups_json), 'gateway_group');
  }

  // --- SALVAMENTO (SAVE) -- agora contra o Model (config.xml) ---

  public static function saveGroupConfig(array $gateways, string $groupName, array $opt): array
  {
    $mdl = new General();
    $groups = self::decodeGroupsList((string) $mdl->groups_json);

    $entry = [
      'gateway_group' => $groupName,
      'monitor_name' => $opt['monitor_name'] ?? '',
      'enabled' => 1,
      'strategy' => $opt['strategy'] ?? 'loss_then_latency',
      'loss_threshold' => (float) ($opt['loss_threshold'] ?? 3.0),
      'lat_threshold' => (float) ($opt['lat_threshold'] ?? 50.0),
      'check_interval' => (float) ($opt['check_interval'] ?? 1),
      'fail_count' => (int) ($opt['fail_count'] ?? 3),
      'recover_count' => (int) ($opt['recover_count'] ?? 5),
      'targets' => self::cleanTargets(is_array($opt['targets'] ?? null) ? $opt['targets'] : []),
      'gateways' => self::cleanGateways($gateways),
    ];

    $found = false;
    foreach ($groups as $i => $g) {
      if (($g['gateway_group'] ?? '') === $groupName) {
        $groups[$i] = $entry;
        $found = true;
        break;
      }
    }
    if (!$found) {
      $groups[] = $entry;
    }

    $mdl->groups_json = json_encode($groups);
    self::saveModel($mdl);

    return ['status' => 'ok'];
  }

  public static function saveDefaultConfig(array $gateways, array $opt): array
  {
    $mdl = new General();
    $general = $mdl->general;

    $general->enabled = !empty($opt['enabled']) ? '1' : '0';
    $general->strategy = $opt['strategy'] ?? 'loss_then_latency';
    $general->loss_threshold = $opt['loss_threshold'] ?? 3.0;
    $general->lat_threshold = $opt['lat_threshold'] ?? 50.0;
    $general->check_interval = $opt['check_interval'] ?? 1;
    $general->fail_count = $opt['fail_count'] ?? 3;
    $general->recover_count = $opt['recover_count'] ?? 5;

    $general->targets = self::encodeTargets(is_array($opt['targets'] ?? null) ? $opt['targets'] : []);
    $general->gateways = self::encodeGateways($gateways);

    self::saveModel($mdl);

    return ['status' => 'ok'];
  }

  private static function saveModel(BaseModel $mdl): void
  {
    $mdl->serializeToConfig();
    Config::getInstance()->save();
  }

  /** targets/gateways/groups guardados como JSON (ver comentário em
   *  General.xml). clean*() normaliza/valida um item antes de guardar;
   *  encode*() serializa pra string; decode*() reidrata de volta pro shape
   *  estruturado usado pelo resto do código. */
  private static function cleanTargets(array $targets): array
  {
    $clean = [];
    foreach ($targets as $t) {
      if (empty($t['host'])) {
        continue;
      }
      $item = ['host' => $t['host'], 'method' => $t['method'] ?? 'icmp'];
      if (!empty($t['port'])) {
        $item['port'] = $t['port'];
      }
      if (!empty($t['path'])) {
        $item['path'] = $t['path'];
      }
      if (!empty($t['dns_query'])) {
        $item['dns_query'] = $t['dns_query'];
      }
      $clean[] = $item;
    }
    return $clean;
  }

  private static function encodeTargets(array $targets): string
  {
    return json_encode(self::cleanTargets($targets));
  }

  private static function decodeTargets($raw): array
  {
    return self::normalizeTargets($raw);
  }

  private static function cleanGateways(array $gateways): array
  {
    $clean = [];
    foreach ($gateways as $gw) {
      $gwName = is_array($gw) ? ($gw['interface'] ?? '') : $gw;
      if (empty($gwName)) {
        continue;
      }
      $item = ['interface' => $gwName];
      $item['monitor_ip'] = is_array($gw) ? ($gw['monitor_ip'] ?? '') : '';
      $item['monitor_method'] = is_array($gw) ? ($gw['monitor_method'] ?? 'icmp') : 'icmp';
      if (is_array($gw)) {
        if (!empty($gw['monitor_port'])) {
          $item['monitor_port'] = $gw['monitor_port'];
        }
        if (!empty($gw['monitor_path'])) {
          $item['monitor_path'] = $gw['monitor_path'];
        }
        if (!empty($gw['monitor_dns_query'])) {
          $item['monitor_dns_query'] = $gw['monitor_dns_query'];
        }
      }
      $clean[] = $item;
    }
    return $clean;
  }

  private static function encodeGateways(array $gateways): string
  {
    return json_encode(self::cleanGateways($gateways));
  }

  private static function decodeGateways($raw): array
  {
    $decoded = is_array($raw) ? $raw : json_decode((string) $raw, true);
    if (!is_array($decoded)) {
      return [];
    }
    $result = [];
    foreach ($decoded as $gw) {
      if (!is_array($gw) || empty($gw['interface'])) {
        continue;
      }
      $result[] = [
        'interface' => $gw['interface'],
        'monitor_ip' => $gw['monitor_ip'] ?? '',
        'monitor_method' => $gw['monitor_method'] ?? 'icmp',
        'monitor_port' => $gw['monitor_port'] ?? '',
        'monitor_path' => $gw['monitor_path'] ?? '',
        'monitor_dns_query' => $gw['monitor_dns_query'] ?? '',
      ];
    }
    return $result;
  }

  /** Lista inteira de grupos, guardada em groups_json (ver General.xml). */
  private static function decodeGroupsList($raw): array
  {
    $decoded = is_array($raw) ? $raw : json_decode((string) $raw, true);
    if (!is_array($decoded)) {
      return [];
    }
    $result = [];
    foreach ($decoded as $g) {
      if (!is_array($g) || empty($g['gateway_group'])) {
        continue;
      }
      $result[] = [
        'gateway_group' => $g['gateway_group'],
        'monitor_name' => $g['monitor_name'] ?? '',
        'enabled' => !empty($g['enabled']) ? 1 : 0,
        'strategy' => $g['strategy'] ?? 'loss_then_latency',
        'loss_threshold' => (float) ($g['loss_threshold'] ?? 3.0),
        'lat_threshold' => (float) ($g['lat_threshold'] ?? 50.0),
        'check_interval' => (float) ($g['check_interval'] ?? 1),
        'fail_count' => (int) ($g['fail_count'] ?? 3),
        'recover_count' => (int) ($g['recover_count'] ?? 5),
        'targets' => self::normalizeTargets($g['targets'] ?? []),
        'gateways' => self::decodeGateways($g['gateways'] ?? []),
      ];
    }
    return $result;
  }

  // --- CARREGAMENTO (LOAD - Para Editar) ---

  public static function loadGroupConfig($groupName)
  {
    $mdl = new General();
    foreach (self::decodeGroupsList((string) $mdl->groups_json) as $g) {
      if ($g['gateway_group'] === $groupName) {
        return $g;
      }
    }
    return [];
  }

  public static function loadDefaultConfig()
  {
    $mdl = new General();
    $general = $mdl->general;

    return [
      'enabled' => ((string) $general->enabled === '1') ? 1 : 0,
      'targets' => self::decodeTargets((string) $general->targets),
      'strategy' => (string) $general->strategy ?: 'loss_then_latency',
      'loss_threshold' => (float) (string) $general->loss_threshold,
      'lat_threshold' => (float) (string) $general->lat_threshold,
      'check_interval' => (float) (string) $general->check_interval,
      'fail_count' => (int) (string) $general->fail_count,
      'gateways' => self::decodeGateways((string) $general->gateways),
    ];
  }

  /** Aceita o formato NOVO (lista de dicts já estruturados, vindos do
   *  Model) ou o formato ANTIGO (string CSV "8.8.8.8,1.1.1.1", sempre
   *  ICMP -- só relevante para dados ainda não migrados, ver
   *  migrateLegacyConfig()). */
  public static function normalizeTargets($raw): array
  {
    if (is_array($raw)) {
      return array_values(array_filter($raw, function ($t) {
        return is_array($t) && !empty($t['host']);
      }));
    }

    if (is_string($raw)) {
      $text = trim($raw);
      if ($text !== '' && $text[0] === '[') {
        $decoded = json_decode($text, true);
        if (is_array($decoded)) {
          return array_values(array_filter($decoded, function ($t) {
            return is_array($t) && !empty($t['host']);
          }));
        }
      }

      $hosts = array_filter(array_map('trim', explode(',', $text)));
      return array_values(array_map(function ($h) {
        return ['host' => $h, 'method' => 'icmp'];
      }, $hosts));
    }

    return [];
  }

  /** Junta os hosts de uma lista de alvos estruturados numa string curta
   *  só pra exibição (ex: widget do Dashboard) -- não usado por nada que
   *  precise reconstruir o alvo estruturado de volta. */
  public static function targetsToDisplayString(array $targets): string
  {
    return implode(', ', array_filter(array_map(function ($t) {
      return $t['host'] ?? '';
    }, $targets)));
  }

  public static function deleteMonitor($group)
  {
    $mdl = new General();
    $groups = self::decodeGroupsList((string) $mdl->groups_json);
    $groups = array_values(array_filter($groups, function ($g) use ($group) {
      return $g['gateway_group'] !== $group;
    }));
    $mdl->groups_json = json_encode($groups);
    self::saveModel($mdl);

    // Limpa telemetria órfã do grupo removido (chaveada por nome, ver
    // comentário de classe).
    $db = self::getDB();
    if ($db) {
      $safe = $db->escapeString($group);
      $db->exec("DELETE FROM grp_status WHERE group_id='$safe'");
      $db->exec("DELETE FROM grp_state WHERE group_id='$safe'");
    }

    return ['status' => 'ok'];
  }

  // --- HELPERS (Infos do Sistema) ---

  public static function getRealGateways(): array
  {
    $result = [];
    $cfgObj = Config::getInstance()->object();
    $logicalToPhysical = [];
    if (isset($cfgObj->interfaces)) {
      foreach ($cfgObj->interfaces->children() as $ifName => $ifNode) {
        $logicalToPhysical[(string) $ifName] = (string) $ifNode->if;
      }
    }
    $ifData = [];
    @exec('/sbin/ifconfig', $lines);
    $currIf = null;
    foreach ($lines as $line) {
      if (preg_match('/^([a-z0-9\.]+):\s+flags=/i', $line, $m)) {
        $currIf = $m[1];
        continue;
      }
      if ($currIf && preg_match('/\s+inet\s+([0-9\.]+)/', $line, $m)) {
        $ifData[$currIf] = $m[1];
      }
    }
    $gwModel = new \OPNsense\Routing\Gateways();
    foreach ($gwModel->getGateways() as $gw) {
      if (!empty($gw['disabled']))
        continue;
      $gwName = $gw['name'];
      $logicalIf = $gw['interface'];
      $physicalIf = $logicalToPhysical[$logicalIf] ?? $logicalIf;
      if (preg_match('/^(lo|pfsync|enc|pflog|null|bridge)/', $physicalIf))
        continue;
      $ip = $ifData[$physicalIf] ?? '0.0.0.0';
      $result[$gwName] = ['name' => $gwName, 'interface' => $physicalIf, 'ip' => $ip];
    }
    uasort($result, function ($a, $b) {
      return strnatcmp($a['name'], $b['name']);
    });
    return $result;
  }

  public static function getInterfacesWithIp()
  {
    return self::getRealGateways();
  }

  public static function getGatewayGroups()
  {
    $groups = [];
    $cfg = Config::getInstance()->object();
    if (!empty($cfg->gateways->gateway_group)) {
      foreach ($cfg->gateways->gateway_group as $g)
        $groups[(string) $g->name] = ['name' => (string) $g->name];
    }
    return $groups;
  }

  public static function isMonitoringActive(): bool
  {
    exec('/bin/pgrep -x "probelinkd"', $o);
    return !empty($o);
  }

  // --- LEITURA DO XML DO OPNsense PARA VERIFICAR GATEWAY ATIVO ---
  private static function getActiveDefaultGateway(): ?string
  {
    $cfg = Config::getInstance()->object();
    $activeGw = null;

    // Tentar diferentes paths
    $gatewayItems = null;

    if (isset($cfg->OPNsense->Gateways->gateway_item)) {
      $gatewayItems = $cfg->OPNsense->Gateways->gateway_item;
    } elseif (isset($cfg->gateways->gateway_item)) {
      $gatewayItems = $cfg->gateways->gateway_item;
    } elseif (isset($cfg->Gateways->gateway_item)) {
      $gatewayItems = $cfg->Gateways->gateway_item;
    }

    if ($gatewayItems) {
      $minPrio = PHP_INT_MAX;
      foreach ($gatewayItems as $gwItem) {
        $prio = (int) ($gwItem->priority ?? PHP_INT_MAX);
        $gwName = (string) ($gwItem->name ?? 'N/A');
        if ($prio < $minPrio && $prio != 255) {
          $minPrio = $prio;
          $activeGw = $gwName;
        }
      }
    }

    return $activeGw;
  }

  private static function getActiveGroupGateway(string $groupName): ?string
  {
    $cfg = Config::getInstance()->object();
    $activeGw = null;

    if (isset($cfg->gateways->gateway_group)) {
      foreach ($cfg->gateways->gateway_group as $grp) {
        if ((string) $grp->name === $groupName) {
          // Suporta OPNsense 26.7+ (<item>GW1,GW2</item> = Tier 1 em CSV)
          // e formato legado (<item>GW|1</item>).
          if (isset($grp->item)) {
            foreach ($grp->item as $item) {
              $itemStr = trim((string) $item);
              if ($itemStr === '') {
                continue;
              }
              if (strpos($itemStr, '|') !== false) {
                $parts = explode('|', $itemStr);
                if (count($parts) >= 2 && trim($parts[1]) === '1') {
                  $activeGw = trim($parts[0]);
                  break 2;
                }
              } else {
                $names = array_filter(array_map('trim', explode(',', $itemStr)));
                if (!empty($names)) {
                  $activeGw = reset($names);
                  break 2;
                }
              }
            }
          }
        }
      }
    }

    return $activeGw;
  }

  // --- BACKUP & RESTORE ---

  public static function exportConfig(): array
  {
    $mdl = new General();

    return [
      'version' => 2,
      'exported_at' => time(),
      'general' => self::loadDefaultConfig(),
      'groups' => self::decodeGroupsList((string) $mdl->groups_json),
    ];
  }

  public static function validateAndImportConfig(array $data): array
  {
    $version = $data['version'] ?? 1;
    if ($version < 2) {
      return [
        'success' => false,
        'error' => 'Backup em formato antigo (configuração via SQLite) não é compatível com esta versão do ProbeLink -- reconfigure e exporte um novo backup.',
      ];
    }

    $sysIfs = self::getRealGateways();
    $sysGroups = self::getGatewayGroups();

    $divergences = [];

    $general = $data['general'] ?? [];
    foreach ($general['gateways'] ?? [] as $gw) {
      $gwName = $gw['interface'] ?? '';
      if (!empty($gwName) && !isset($sysIfs[$gwName])) {
        $divergences[] = "Gateway Padrão não encontrado no OPNsense: $gwName";
      }
    }

    $groups = $data['groups'] ?? [];
    foreach ($groups as $grp) {
      $grpName = $grp['gateway_group'] ?? '';
      if (!empty($grpName) && !isset($sysGroups[$grpName])) {
        $divergences[] = "Grupo de Gateway não encontrado no OPNsense: $grpName";
      }
      foreach ($grp['gateways'] ?? [] as $gw) {
        $gwName = $gw['interface'] ?? '';
        if (!empty($gwName) && !isset($sysIfs[$gwName])) {
          $divergences[] = "Gateway ($gwName) em grupo '$grpName' não encontrado no OPNsense";
        }
      }
    }

    if (!empty($divergences)) {
      return ['success' => false, 'divergences' => $divergences];
    }

    try {
      self::saveDefaultConfig($general['gateways'] ?? [], [
        'enabled' => $general['enabled'] ?? 0,
        'targets' => $general['targets'] ?? [],
        'strategy' => $general['strategy'] ?? 'loss_then_latency',
        'loss_threshold' => $general['loss_threshold'] ?? 3.0,
        'lat_threshold' => $general['lat_threshold'] ?? 50.0,
        'check_interval' => $general['check_interval'] ?? 1,
        'fail_count' => $general['fail_count'] ?? 3,
        'recover_count' => $general['recover_count'] ?? 5,
      ]);

      foreach ($groups as $grp) {
        if (empty($grp['gateway_group'])) {
          continue;
        }
        self::saveGroupConfig($grp['gateways'] ?? [], $grp['gateway_group'], [
          'monitor_name' => $grp['monitor_name'] ?? '',
          'targets' => $grp['targets'] ?? [],
          'strategy' => $grp['strategy'] ?? 'loss_then_latency',
          'loss_threshold' => $grp['loss_threshold'] ?? 3.0,
          'lat_threshold' => $grp['lat_threshold'] ?? 50.0,
          'check_interval' => $grp['check_interval'] ?? 1,
          'fail_count' => $grp['fail_count'] ?? 3,
          'recover_count' => $grp['recover_count'] ?? 5,
        ]);
      }

      return ['success' => true];
    } catch (\Exception $e) {
      return ['success' => false, 'error' => $e->getMessage()];
    }
  }

  /**
   * Retorna o último snapshot do Watchdog de State Hygiene (modo observação/dry-run).
   */
  public static function getWatchdogStatus(): array
  {
    $default = [
      'total_pf_states' => 0,
      'total_stale' => 0,
      'total_protected' => 0,
      'dry_run' => true,
      'findings' => [],
      'last_scan' => 0,
    ];

    $db = self::getDB();
    if (!$db) {
      return $default;
    }

    try {
      $row = $db->querySingle(
        "SELECT total_pf_states, total_stale, total_protected, dry_run, findings_json, last_scan FROM watchdog_status WHERE id = 1",
        true
      );
      if (!$row) {
        return $default;
      }
      $findings = json_decode($row['findings_json'] ?? '[]', true);
      if (!is_array($findings)) {
        $findings = [];
      }
      return [
        'total_pf_states' => intval($row['total_pf_states'] ?? 0),
        'total_stale' => intval($row['total_stale'] ?? 0),
        'total_protected' => intval($row['total_protected'] ?? 0),
        'dry_run' => intval($row['dry_run'] ?? 1) !== 0,
        'findings' => $findings,
        'last_scan' => floatval($row['last_scan'] ?? 0),
      ];
    } catch (\Exception $e) {
      return $default;
    }
  }

  /**
   * Retorna o último relatório da Auditoria Automática de Simetria.
   */
  public static function getSymmetryAudit(): array
  {
    $default = [
      'overall_status' => 'OK',
      'error_count' => 0,
      'warn_count' => 0,
      'ok_count' => 0,
      'checks' => [],
      'last_audit' => 0,
    ];

    $db = self::getDB();
    if (!$db) {
      return $default;
    }

    try {
      $row = $db->querySingle(
        "SELECT overall_status, error_count, warn_count, ok_count, checks_json, last_audit FROM symmetry_audit_status WHERE id = 1",
        true
      );
      if (!$row) {
        return $default;
      }
      $checks = json_decode($row['checks_json'] ?? '[]', true);
      if (!is_array($checks)) {
        $checks = [];
      }
      return [
        'overall_status' => $row['overall_status'] ?? 'OK',
        'error_count' => intval($row['error_count'] ?? 0),
        'warn_count' => intval($row['warn_count'] ?? 0),
        'ok_count' => intval($row['ok_count'] ?? 0),
        'checks' => $checks,
        'last_audit' => floatval($row['last_audit'] ?? 0),
      ];
    } catch (\Exception $e) {
      return $default;
    }
  }

  /**
   * Carrega configurações de State Hygiene e Auditoria de Simetria do config.xml.
   */
  public static function loadStateHygieneSettings(): array
  {
    $defaultSH = [
      'enabled' => true,
      'dry_run' => true,
      'only_tunnel_ifaces' => true,
      'kill_on_failover' => true,
      'failback_hold_down_sec' => 90,
      'failback_drain_mode' => 'udp_only',
      'kill_cooldown_sec' => 15,
      'watchdog_interval_sec' => 30,
      'watchdog_auto_clean' => false,
      'protected_ports' => [51820, 51821],
    ];
    $defaultSym = [
      'enabled' => true,
      'interval_sec' => 300,
      'only_gateway_tunnels' => true,
      'ignored_interfaces' => [],
      'ignored_snat_subnets' => [],
    ];

    try {
      $mdl = new General();
      $shRaw = trim((string) $mdl->state_hygiene_json);
      if ($shRaw !== '' && $shRaw !== '{}') {
        $parsed = json_decode($shRaw, true);
        if (is_array($parsed)) {
          $defaultSH = array_merge($defaultSH, $parsed);
        }
      }
      $symRaw = trim((string) $mdl->symmetry_audit_json);
      if ($symRaw !== '' && $symRaw !== '{}') {
        $parsed = json_decode($symRaw, true);
        if (is_array($parsed)) {
          $defaultSym = array_merge($defaultSym, $parsed);
        }
      }
    } catch (\Exception $e) {
      // mantém defaults
    }

    return [
      'state_hygiene' => $defaultSH,
      'symmetry_audit' => $defaultSym,
    ];
  }

  /**
   * Salva configurações de State Hygiene e Auditoria de Simetria no config.xml (Model General).
   */
  public static function saveStateHygieneSettings(array $sh, array $sym): array
  {
    $ports = [];
    if (isset($sh['protected_ports']) && is_array($sh['protected_ports'])) {
      foreach ($sh['protected_ports'] as $p) {
        $pi = intval($p);
        if ($pi > 0 && $pi <= 65535) {
          $ports[] = $pi;
        }
      }
    }

    $drainMode = strtolower(trim((string) ($sh['failback_drain_mode'] ?? 'udp_only')));
    if (!in_array($drainMode, ['none', 'udp_only', 'all'], true)) {
      $drainMode = 'udp_only';
    }

    $cleanSH = [
      'enabled' => !empty($sh['enabled']),
      'dry_run' => !empty($sh['dry_run']),
      'only_tunnel_ifaces' => array_key_exists('only_tunnel_ifaces', $sh) ? !empty($sh['only_tunnel_ifaces']) : true,
      'kill_on_failover' => !empty($sh['kill_on_failover']),
      'failback_hold_down_sec' => max(10, intval($sh['failback_hold_down_sec'] ?? 90)),
      'failback_drain_mode' => $drainMode,
      'kill_cooldown_sec' => max(5, intval($sh['kill_cooldown_sec'] ?? 15)),
      'watchdog_interval_sec' => max(10, intval($sh['watchdog_interval_sec'] ?? 30)),
      'watchdog_auto_clean' => !empty($sh['watchdog_auto_clean']),
      'protected_ports' => $ports,
    ];

    $ignored = [];
    if (isset($sym['ignored_interfaces']) && is_array($sym['ignored_interfaces'])) {
      foreach ($sym['ignored_interfaces'] as $ifn) {
        $s = trim((string) $ifn);
        if ($s !== '') {
          $ignored[] = $s;
        }
      }
    }

    $ignoredSNAT = [];
    if (isset($sym['ignored_snat_subnets']) && is_array($sym['ignored_snat_subnets'])) {
      foreach ($sym['ignored_snat_subnets'] as $net) {
        $s = trim((string) $net);
        if ($s !== '') {
          $ignoredSNAT[] = $s;
        }
      }
    }

    $cleanSym = [
      'enabled' => !empty($sym['enabled']),
      'interval_sec' => max(30, intval($sym['interval_sec'] ?? 300)),
      'only_gateway_tunnels' => !empty($sym['only_gateway_tunnels']),
      'ignored_interfaces' => $ignored,
      'ignored_snat_subnets' => $ignoredSNAT,
    ];

    $mdl = new General();
    $mdl->state_hygiene_json = json_encode($cleanSH);
    $mdl->symmetry_audit_json = json_encode($cleanSym);
    $mdl->serializeToConfig();
    Config::getInstance()->save();

    return [
      'state_hygiene' => $cleanSH,
      'symmetry_audit' => $cleanSym,
    ];
  }

  /**
   * Retorna o histórico recente de kills cirúrgicos (e dry-run) de estados do pf.
   */
  public static function getRecentStateKills(int $limit = 30): array
  {
    $db = self::getDB();
    if (!$db) {
      return [];
    }
    $limit = max(1, min(200, $limit));
    $rows = [];
    try {
      $res = $db->query(
        "SELECT timestamp, group_id, gateway_name, interface, reason, policy, dry_run, bulk_fallback, matched, killed, failed, protected, samples_json
         FROM state_kill_history ORDER BY timestamp DESC, id DESC LIMIT {$limit}"
      );
      if ($res) {
        while ($row = $res->fetchArray(SQLITE3_ASSOC)) {
          $samples = json_decode($row['samples_json'] ?? '[]', true);
          if (!is_array($samples)) {
            $samples = [];
          }
          $rows[] = [
            'timestamp' => floatval($row['timestamp'] ?? 0),
            'group_id' => $row['group_id'] ?? '',
            'gateway_name' => $row['gateway_name'] ?? '',
            'interface' => $row['interface'] ?? '',
            'reason' => $row['reason'] ?? '',
            'policy' => $row['policy'] ?? '',
            'dry_run' => intval($row['dry_run'] ?? 1) !== 0,
            'bulk_fallback' => intval($row['bulk_fallback'] ?? 0) !== 0,
            'matched' => intval($row['matched'] ?? 0),
            'killed' => intval($row['killed'] ?? 0),
            'failed' => intval($row['failed'] ?? 0),
            'protected' => intval($row['protected'] ?? 0),
            'samples' => $samples,
          ];
        }
      }
    } catch (\Exception $e) {
      return [];
    }
    return $rows;
  }
}
