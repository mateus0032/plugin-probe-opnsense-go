// Package database gerencia o banco SQLite de telemetria (/var/db/probelink.sqlite)
// no OPNsense usando modernc.org/sqlite (100% pure Go, sem CGO).
// Mantém 100% de compatibilidade de schema com Status.php (def_* e grp_*),
// incluindo auto-migração de grp_state.group_id (INTEGER -> TEXT), escrita em lote
// e auto-recuperação em 3 níveis.
package database

import (
	"database/sql"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
	_ "modernc.org/sqlite"
)

// StatusRecord representa uma atualização de status/histórico de um gateway.
type StatusRecord struct {
	GroupID     string // vazio para def_*, nome do gateway_group para grp_*
	GatewayName string
	Interface   string
	Loss        float64
	Latency     float64
	Status      string
	Details     string
}

// Manager gerencia leitura/escrita de telemetria e estado em SQLite.
type Manager struct {
	DBPath     string
	BackupPath string
	Logger     *log.Logger
	db         *sql.DB
}

// NewManager abre (e recupera se necessário) o banco SQLite no caminho informado.
func NewManager(dbPath string, logger *log.Logger) (*Manager, error) {
	if logger == nil {
		logger = log.Default()
	}
	m := &Manager{
		DBPath:     dbPath,
		BackupPath: "/var/db/probelink_backup.sqlite",
		Logger:     logger,
	}

	m.ensureHealth()

	if err := m.openAndInit(); err != nil {
		m.Logger.Printf("WARNING: erro ao inicializar DB (%v), tentando auto-recuperacao", err)
		m.RecoverDatabase()
		if err2 := m.openAndInit(); err2 != nil {
			return nil, fmt.Errorf("failed to initialize sqlite database after recovery: %w", err2)
		}
	}

	m.setPermissions()
	return m, nil
}

// Close fecha o pool de conexões SQLite.
func (m *Manager) Close() error {
	if m.db != nil {
		return m.db.Close()
	}
	return nil
}

// DB expõe a conexão interna (útil em testes).
func (m *Manager) DB() *sql.DB {
	return m.db
}

func (m *Manager) dsn(path string) string {
	return fmt.Sprintf("file:%s?_pragma=busy_timeout(20000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)", path)
}

// IsHealthy testa a integridade do banco via PRAGMA integrity_check.
func (m *Manager) IsHealthy(path string) bool {
	st, err := os.Stat(path)
	if err != nil || st.Size() == 0 {
		return false
	}
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)", path))
	if err != nil {
		return false
	}
	defer db.Close()

	var result string
	if err := db.QueryRow("PRAGMA integrity_check;").Scan(&result); err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(result), "ok")
}

func (m *Manager) ensureHealth() {
	if _, err := os.Stat(m.DBPath); err == nil && !m.IsHealthy(m.DBPath) {
		m.RecoverDatabase()
	}
}

// RecoverDatabase executa a rotina de auto-recuperação em 3 etapas.
func (m *Manager) RecoverDatabase() {
	m.Logger.Println("WARNING: Iniciando rotina de Auto-Recuperacao para o banco de dados...")
	if m.db != nil {
		_ = m.db.Close()
		m.db = nil
	}

	for _, ext := range []string{"-wal", "-shm"} {
		_ = os.Remove(m.DBPath + ext)
	}

	tempDB := m.DBPath + ".tmp"
	recovered := false

	_ = os.Remove(tempDB)
	if sqliteBin, err := exec.LookPath("sqlite3"); err == nil {
		cmdDump := exec.Command(sqliteBin, m.DBPath, ".dump")
		cmdLoad := exec.Command(sqliteBin, tempDB)
		if pipe, err := cmdDump.StdoutPipe(); err == nil {
			cmdLoad.Stdin = pipe
			if err := cmdLoad.Start(); err == nil {
				if err := cmdDump.Run(); err == nil {
					_ = cmdLoad.Wait()
					if m.IsHealthy(tempDB) {
						if err := os.Rename(tempDB, m.DBPath); err == nil {
							m.Logger.Println("INFO: [SUCESSO] Banco corrigido nativamente.")
							recovered = true
						}
					}
				} else {
					_ = cmdLoad.Process.Kill()
				}
			}
		}
	}
	_ = os.Remove(tempDB)

	if !recovered {
		if _, err := os.Stat(m.BackupPath); err == nil {
			if err := copyFile(m.BackupPath, m.DBPath); err == nil && m.IsHealthy(m.DBPath) {
				m.Logger.Println("INFO: [SUCESSO] Backup restaurado e aprovado.")
				recovered = true
			}
		}
	}

	if !recovered {
		m.Logger.Println("ERROR: Recuperacoes falharam. Aplicando Hard Reset...")
		_ = os.Remove(m.DBPath)
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func (m *Manager) setPermissions() {
	_ = os.Chmod(m.DBPath, 0o666)
	for _, ext := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(m.DBPath + ext); err == nil {
			_ = os.Chmod(m.DBPath+ext, 0o666)
		}
	}
}

func (m *Manager) openAndInit() error {
	db, err := sql.Open("sqlite", m.dsn(m.DBPath))
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS def_status (
			gateway_name TEXT PRIMARY KEY,
			interface TEXT,
			loss REAL,
			latency REAL,
			status TEXT,
			details TEXT,
			last_update REAL
		)`,
		`CREATE TABLE IF NOT EXISTS def_state (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			current_gateway TEXT,
			pending_gateway TEXT,
			pending_count INTEGER DEFAULT 0,
			last_run REAL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS grp_status (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			group_id TEXT,
			gateway_name TEXT,
			interface TEXT,
			loss REAL,
			latency REAL,
			status TEXT,
			details TEXT,
			last_update REAL,
			UNIQUE(group_id, gateway_name)
		)`,
		`CREATE TABLE IF NOT EXISTS grp_state (
			group_id TEXT PRIMARY KEY,
			current_gateway TEXT,
			pending_gateway TEXT,
			pending_count INTEGER DEFAULT 0,
			last_run REAL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS def_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			gateway_name TEXT,
			loss REAL,
			latency REAL,
			timestamp REAL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_def_history_ts ON def_history(timestamp)`,
		`CREATE INDEX IF NOT EXISTS idx_def_history_gw_ts ON def_history(gateway_name, timestamp)`,
		`CREATE TABLE IF NOT EXISTS grp_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			group_id TEXT,
			gateway_name TEXT,
			loss REAL,
			latency REAL,
			timestamp REAL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_grp_history_ts ON grp_history(timestamp)`,
		`CREATE INDEX IF NOT EXISTS idx_grp_history_gw_ts ON grp_history(group_id, gateway_name, timestamp)`,
		`CREATE TABLE IF NOT EXISTS watchdog_status (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			total_pf_states INTEGER DEFAULT 0,
			total_stale INTEGER DEFAULT 0,
			total_protected INTEGER DEFAULT 0,
			dry_run INTEGER DEFAULT 1,
			findings_json TEXT DEFAULT '[]',
			last_scan REAL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS state_kill_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			timestamp REAL,
			group_id TEXT,
			gateway_name TEXT,
			interface TEXT,
			reason TEXT,
			policy TEXT,
			dry_run INTEGER DEFAULT 1,
			bulk_fallback INTEGER DEFAULT 0,
			matched INTEGER DEFAULT 0,
			killed INTEGER DEFAULT 0,
			failed INTEGER DEFAULT 0,
			protected INTEGER DEFAULT 0,
			samples_json TEXT DEFAULT '[]'
		)`,
		`CREATE INDEX IF NOT EXISTS idx_state_kill_history_ts ON state_kill_history(timestamp)`,
		`CREATE TABLE IF NOT EXISTS symmetry_audit_status (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			overall_status TEXT DEFAULT 'OK',
			error_count INTEGER DEFAULT 0,
			warn_count INTEGER DEFAULT 0,
			ok_count INTEGER DEFAULT 0,
			checks_json TEXT DEFAULT '[]',
			last_audit REAL DEFAULT 0
		)`,
	}

	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			_ = db.Close()
			return err
		}
	}

	// Auto-migração legada: grp_state.group_id INTEGER -> TEXT
	rows, err := db.Query("PRAGMA table_info(grp_state)")
	if err == nil {
		needMigrate := false
		for rows.Next() {
			var cid int
			var name, colType string
			var notnull, pk int
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &colType, &notnull, &dflt, &pk); err == nil {
				if name == "group_id" && strings.EqualFold(colType, "INTEGER") {
					needMigrate = true
				}
			}
		}
		_ = rows.Close()
		if needMigrate {
			_, _ = db.Exec("DROP TABLE grp_state")
			_, _ = db.Exec(`CREATE TABLE grp_state (
				group_id TEXT PRIMARY KEY,
				current_gateway TEXT,
				pending_gateway TEXT,
				pending_count INTEGER DEFAULT 0,
				last_run REAL DEFAULT 0
			)`)
		}
	}

	m.db = db
	return nil
}

// GetDefaultState lê o estado do Default Link (def_state id=1).
func (m *Manager) GetDefaultState() config.DefaultStateData {
	var st config.DefaultStateData
	var cur, pend sql.NullString
	err := m.db.QueryRow(
		`SELECT current_gateway, pending_gateway, pending_count, last_run FROM def_state WHERE id = 1`,
	).Scan(&cur, &pend, &st.PendingCount, &st.LastRun)
	if err != nil {
		return st
	}
	if cur.Valid {
		st.CurrentGateway = cur.String
	}
	if pend.Valid {
		st.PendingGateway = pend.String
	}
	return st
}

// UpdateDefState persiste o gateway ativo (e estado pendente) do Default Link.
func (m *Manager) UpdateDefState(st config.DefaultStateData) error {
	var cur, pend any
	if st.CurrentGateway != "" {
		cur = st.CurrentGateway
	}
	if st.PendingGateway != "" {
		pend = st.PendingGateway
	}
	_, err := m.db.Exec(
		`INSERT INTO def_state (id, current_gateway, pending_gateway, pending_count, last_run)
		 VALUES (1, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
			current_gateway=excluded.current_gateway,
			pending_gateway=excluded.pending_gateway,
			pending_count=excluded.pending_count,
			last_run=excluded.last_run`,
		cur, pend, st.PendingCount, st.LastRun,
	)
	return err
}

// UpdateDefStatusBatch persiste todos os gateways do Default Link em uma única transação SQLite.
func (m *Manager) UpdateDefStatusBatch(records []StatusRecord) error {
	if len(records) == 0 {
		return nil
	}
	now := float64(time.Now().UnixNano()) / 1e9
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmtStatus, err := tx.Prepare(`INSERT INTO def_status
		 (gateway_name, interface, loss, latency, status, details, last_update)
		 VALUES (?,?,?,?,?,?,?)
		 ON CONFLICT(gateway_name) DO UPDATE SET
			interface=excluded.interface,
			loss=excluded.loss,
			latency=excluded.latency,
			status=excluded.status,
			details=excluded.details,
			last_update=excluded.last_update`)
	if err != nil {
		return err
	}
	defer stmtStatus.Close()

	stmtHist, err := tx.Prepare(`INSERT INTO def_history (gateway_name, loss, latency, timestamp)
		 VALUES (?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmtHist.Close()

	for _, r := range records {
		if _, err := stmtStatus.Exec(r.GatewayName, r.Interface, r.Loss, r.Latency, r.Status, r.Details, now); err != nil {
			return err
		}
		if _, err := stmtHist.Exec(r.GatewayName, r.Loss, r.Latency, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetGroupState lê o estado de failover de um Gateway Group (chaveado por group_id).
func (m *Manager) GetGroupState(groupID string) config.StateData {
	st := config.StateData{GroupID: groupID}
	var cur, pend sql.NullString
	err := m.db.QueryRow(
		`SELECT current_gateway, pending_gateway, pending_count, last_run
		 FROM grp_state WHERE group_id = ?`,
		groupID,
	).Scan(&cur, &pend, &st.PendingCount, &st.LastRun)
	if err != nil {
		return st
	}
	if cur.Valid {
		st.CurrentGateway = cur.String
	}
	if pend.Valid {
		st.PendingGateway = pend.String
	}
	return st
}

// UpdateGrpState persiste o estado de failover de um Gateway Group.
func (m *Manager) UpdateGrpState(st config.StateData) error {
	var cur, pend any
	if st.CurrentGateway != "" {
		cur = st.CurrentGateway
	}
	if st.PendingGateway != "" {
		pend = st.PendingGateway
	}
	_, err := m.db.Exec(
		`INSERT INTO grp_state (group_id, current_gateway, pending_gateway, pending_count, last_run)
		 VALUES (?,?,?,?,?)
		 ON CONFLICT(group_id) DO UPDATE SET
			current_gateway=excluded.current_gateway,
			pending_gateway=excluded.pending_gateway,
			pending_count=excluded.pending_count,
			last_run=excluded.last_run`,
		st.GroupID, cur, pend, st.PendingCount, st.LastRun,
	)
	return err
}

// UpdateGrpStatusBatch persiste todos os gateways de um grupo em uma única transação SQLite.
func (m *Manager) UpdateGrpStatusBatch(records []StatusRecord) error {
	if len(records) == 0 {
		return nil
	}
	now := float64(time.Now().UnixNano()) / 1e9
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmtStatus, err := tx.Prepare(`INSERT INTO grp_status
		 (group_id, gateway_name, interface, loss, latency, status, details, last_update)
		 VALUES (?,?,?,?,?,?,?,?)
		 ON CONFLICT(group_id, gateway_name) DO UPDATE SET
			interface=excluded.interface,
			loss=excluded.loss,
			latency=excluded.latency,
			status=excluded.status,
			details=excluded.details,
			last_update=excluded.last_update`)
	if err != nil {
		return err
	}
	defer stmtStatus.Close()

	stmtHist, err := tx.Prepare(`INSERT INTO grp_history (group_id, gateway_name, loss, latency, timestamp)
		 VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmtHist.Close()

	for _, r := range records {
		if _, err := stmtStatus.Exec(r.GroupID, r.GatewayName, r.Interface, r.Loss, r.Latency, r.Status, r.Details, now); err != nil {
			return err
		}
		if _, err := stmtHist.Exec(r.GroupID, r.GatewayName, r.Loss, r.Latency, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CleanupHistory remove registros antigos de def_history e grp_history e executa VACUUM.
func (m *Manager) CleanupHistory(days int) error {
	if days <= 0 {
		days = 2
	}
	cutoff := float64(time.Now().Unix()) - float64(days*86400)
	if _, err := m.db.Exec(`DELETE FROM def_history WHERE timestamp < ?`, cutoff); err != nil {
		return err
	}
	if _, err := m.db.Exec(`DELETE FROM grp_history WHERE timestamp < ?`, cutoff); err != nil {
		return err
	}
	if _, err := m.db.Exec(`DELETE FROM state_kill_history WHERE timestamp < ?`, cutoff); err != nil {
		return err
	}
	if _, err := m.db.Exec(`VACUUM;`); err != nil {
		m.Logger.Printf("ERROR: Erro ao executar VACUUM: %v", err)
		return err
	}
	m.Logger.Println("INFO: VACUUM executado: historico antigo limpo com sucesso.")
	return nil
}

// WatchdogStatusRecord representa o último snapshot do Watchdog de stale states persistido em SQLite.
type WatchdogStatusRecord struct {
	TotalPFStates  int
	TotalStale     int
	TotalProtected int
	DryRun         bool
	FindingsJSON   string
	LastScan       float64
}

// SaveWatchdogStatus persiste o resultado mais recente da varredura do Watchdog (id=1).
func (m *Manager) SaveWatchdogStatus(rec WatchdogStatusRecord) error {
	dry := 0
	if rec.DryRun {
		dry = 1
	}
	if rec.FindingsJSON == "" {
		rec.FindingsJSON = "[]"
	}
	_, err := m.db.Exec(
		`INSERT INTO watchdog_status (id, total_pf_states, total_stale, total_protected, dry_run, findings_json, last_scan)
		 VALUES (1, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
			total_pf_states=excluded.total_pf_states,
			total_stale=excluded.total_stale,
			total_protected=excluded.total_protected,
			dry_run=excluded.dry_run,
			findings_json=excluded.findings_json,
			last_scan=excluded.last_scan`,
		rec.TotalPFStates, rec.TotalStale, rec.TotalProtected, dry, rec.FindingsJSON, rec.LastScan,
	)
	return err
}

// GetWatchdogStatus retorna o último snapshot salvo pelo Watchdog.
func (m *Manager) GetWatchdogStatus() WatchdogStatusRecord {
	var rec WatchdogStatusRecord
	var dry int
	var findings sql.NullString
	err := m.db.QueryRow(
		`SELECT total_pf_states, total_stale, total_protected, dry_run, findings_json, last_scan
		 FROM watchdog_status WHERE id = 1`,
	).Scan(&rec.TotalPFStates, &rec.TotalStale, &rec.TotalProtected, &dry, &findings, &rec.LastScan)
	if err != nil {
		rec.DryRun = true
		rec.FindingsJSON = "[]"
		return rec
	}
	rec.DryRun = dry != 0
	if findings.Valid {
		rec.FindingsJSON = findings.String
	} else {
		rec.FindingsJSON = "[]"
	}
	return rec
}

// GetAllDefStatuses retorna um mapa gateway_name -> status da tabela def_status.
func (m *Manager) GetAllDefStatuses() map[string]string {
	out := make(map[string]string)
	rows, err := m.db.Query(`SELECT gateway_name, status FROM def_status`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var gw, st string
		if err := rows.Scan(&gw, &st); err == nil {
			out[gw] = st
		}
	}
	return out
}

// GetAllGrpStatuses retorna um mapa gateway_name -> status da tabela grp_status para um grupo.
func (m *Manager) GetAllGrpStatuses(groupID string) map[string]string {
	out := make(map[string]string)
	rows, err := m.db.Query(`SELECT gateway_name, status FROM grp_status WHERE group_id = ?`, groupID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var gw, st string
		if err := rows.Scan(&gw, &st); err == nil {
			out[gw] = st
		}
	}
	return out
}

// StateKillRecord representa um evento de limpeza cirúrgica (ou dry-run) de estados do pf.
type StateKillRecord struct {
	Timestamp    float64
	GroupID      string
	GatewayName  string
	Interface    string
	Reason       string
	Policy       string
	DryRun       bool
	BulkFallback bool
	Matched      int
	Killed       int
	Failed       int
	Protected    int
	SamplesJSON  string
}

// RecordStateKill persiste um evento de kill (ou dry-run) em state_kill_history.
func (m *Manager) RecordStateKill(rec StateKillRecord) error {
	dry, bulk := 0, 0
	if rec.DryRun {
		dry = 1
	}
	if rec.BulkFallback {
		bulk = 1
	}
	if rec.SamplesJSON == "" {
		rec.SamplesJSON = "[]"
	}
	if rec.Timestamp == 0 {
		rec.Timestamp = float64(time.Now().UnixNano()) / 1e9
	}
	_, err := m.db.Exec(
		`INSERT INTO state_kill_history
		 (timestamp, group_id, gateway_name, interface, reason, policy, dry_run, bulk_fallback, matched, killed, failed, protected, samples_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.Timestamp, rec.GroupID, rec.GatewayName, rec.Interface, rec.Reason, rec.Policy,
		dry, bulk, rec.Matched, rec.Killed, rec.Failed, rec.Protected, rec.SamplesJSON,
	)
	return err
}

// GetRecentStateKills retorna os últimos N registros de state_kill_history (mais recentes primeiro).
func (m *Manager) GetRecentStateKills(limit int) []StateKillRecord {
	if limit <= 0 {
		limit = 50
	}
	rows, err := m.db.Query(
		`SELECT timestamp, group_id, gateway_name, interface, reason, policy, dry_run, bulk_fallback, matched, killed, failed, protected, samples_json
		 FROM state_kill_history ORDER BY timestamp DESC, id DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []StateKillRecord
	for rows.Next() {
		var r StateKillRecord
		var dry, bulk int
		var samples sql.NullString
		if err := rows.Scan(
			&r.Timestamp, &r.GroupID, &r.GatewayName, &r.Interface, &r.Reason, &r.Policy,
			&dry, &bulk, &r.Matched, &r.Killed, &r.Failed, &r.Protected, &samples,
		); err == nil {
			r.DryRun = dry != 0
			r.BulkFallback = bulk != 0
			if samples.Valid {
				r.SamplesJSON = samples.String
			} else {
				r.SamplesJSON = "[]"
			}
			out = append(out, r)
		}
	}
	return out
}

// SymmetryAuditRecord representa o último snapshot da auditoria de simetria em SQLite.
type SymmetryAuditRecord struct {
	OverallStatus string
	ErrorCount    int
	WarnCount     int
	OKCount       int
	ChecksJSON    string
	LastAudit     float64
}

// SaveSymmetryAudit persiste o último relatório da auditoria de simetria (id=1).
func (m *Manager) SaveSymmetryAudit(rec SymmetryAuditRecord) error {
	if rec.OverallStatus == "" {
		rec.OverallStatus = "OK"
	}
	if rec.ChecksJSON == "" {
		rec.ChecksJSON = "[]"
	}
	_, err := m.db.Exec(
		`INSERT INTO symmetry_audit_status (id, overall_status, error_count, warn_count, ok_count, checks_json, last_audit)
		 VALUES (1, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
			overall_status=excluded.overall_status,
			error_count=excluded.error_count,
			warn_count=excluded.warn_count,
			ok_count=excluded.ok_count,
			checks_json=excluded.checks_json,
			last_audit=excluded.last_audit`,
		rec.OverallStatus, rec.ErrorCount, rec.WarnCount, rec.OKCount, rec.ChecksJSON, rec.LastAudit,
	)
	return err
}

// GetSymmetryAudit retorna o último relatório de auditoria de simetria salvo.
func (m *Manager) GetSymmetryAudit() SymmetryAuditRecord {
	var rec SymmetryAuditRecord
	var checks sql.NullString
	err := m.db.QueryRow(
		`SELECT overall_status, error_count, warn_count, ok_count, checks_json, last_audit
		 FROM symmetry_audit_status WHERE id = 1`,
	).Scan(&rec.OverallStatus, &rec.ErrorCount, &rec.WarnCount, &rec.OKCount, &checks, &rec.LastAudit)
	if err != nil {
		rec.OverallStatus = "OK"
		rec.ChecksJSON = "[]"
		return rec
	}
	if checks.Valid {
		rec.ChecksJSON = checks.String
	} else {
		rec.ChecksJSON = "[]"
	}
	return rec
}
