package symmetry

import (
	"encoding/json"

	"github.com/mateus0032/probelink-opnsense-go/internal/database"
)

// DBReportSink persiste o relatório da auditoria de simetria na tabela symmetry_audit_status.
type DBReportSink struct {
	DB *database.Manager
}

// SaveSymmetryReport grava o relatório mais recente no SQLite.
func (s *DBReportSink) SaveSymmetryReport(report AuditReport) error {
	if s.DB == nil {
		return nil
	}
	checksBytes, err := json.Marshal(report.Checks)
	if err != nil {
		checksBytes = []byte("[]")
	}
	return s.DB.SaveSymmetryAudit(database.SymmetryAuditRecord{
		OverallStatus: string(report.OverallStatus),
		ErrorCount:    report.ErrorCount,
		WarnCount:     report.WarnCount,
		OKCount:       report.OKCount,
		ChecksJSON:    string(checksBytes),
		LastAudit:     float64(report.Timestamp.UnixNano()) / 1e9,
	})
}
