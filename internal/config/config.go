// Package config define as structs de configuração e estado do ProbeLink para OPNsense.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const Version = "1.0.0-opnsense-go"

// StateHygieneConfig armazena os parâmetros de detecção/limpeza de stale states.
type StateHygieneConfig struct {
	Enabled             bool     `json:"enabled"`
	DryRun              bool     `json:"dry_run"`
	OnlyTunnelIfaces    bool     `json:"only_tunnel_ifaces"` // atua apenas em interfaces de túnel (wg*/ovpnc*/ipsec*), nunca em WAN física
	KillOnFailover      bool     `json:"kill_on_failover"`
	FailbackHoldDownSec int      `json:"failback_hold_down_sec"`
	FailbackDrainMode   string   `json:"failback_drain_mode"`
	KillCooldownSec     int      `json:"kill_cooldown_sec"`
	WatchdogIntervalSec int      `json:"watchdog_interval_sec"`
	WatchdogAutoClean   bool     `json:"watchdog_auto_clean"`
	ProtectedPorts      []uint16 `json:"protected_ports"`
}

// DefaultStateHygieneConfig retorna a configuração segura padrão (dry_run=true, only_tunnel_ifaces=true).
func DefaultStateHygieneConfig() StateHygieneConfig {
	return StateHygieneConfig{
		Enabled:             true,
		DryRun:              true,
		OnlyTunnelIfaces:    true,
		KillOnFailover:      true,
		FailbackHoldDownSec: 90,
		FailbackDrainMode:   "udp_only",
		KillCooldownSec:     15,
		WatchdogIntervalSec: 30,
		WatchdogAutoClean:   false,
		ProtectedPorts:      []uint16{51820, 51821},
	}
}

// SymmetryAuditConfig armazena os parâmetros da auditoria automática de simetria.
type SymmetryAuditConfig struct {
	Enabled            bool     `json:"enabled"`
	IntervalSec        int      `json:"interval_sec"`
	OnlyGatewayTunnels bool     `json:"only_gateway_tunnels"` // ignora túneis road-warrior sem gateway configurado
	IgnoredInterfaces  []string `json:"ignored_interfaces"`   // interfaces wgX a ignorar explicitamente (ex: ["wg0"])
	IgnoredSNATSubnets []string `json:"ignored_snat_subnets"` // CIDRs, interfaces ou nomes de VLANs fora do SNAT (ex: ["192.168.50.0/24", "vlan50", "GUEST"])
}

// DefaultSymmetryAuditConfig retorna o padrão da auditoria de simetria (habilitada, a cada 5 min).
func DefaultSymmetryAuditConfig() SymmetryAuditConfig {
	return SymmetryAuditConfig{
		Enabled:            true,
		IntervalSec:        300,
		OnlyGatewayTunnels: true,
		IgnoredInterfaces:  []string{},
		IgnoredSNATSubnets: []string{},
	}
}

// ProbeLinkConfig armazena parâmetros globais do daemon no OPNsense.
type ProbeLinkConfig struct {
	DBPath               string
	LogPath              string
	LogMaxSizeBytes      int64
	ConfigXML            string
	CmdConfigctl         string
	PacketCount          int
	PingTimeout          time.Duration
	SmoothingAlpha       float64
	CheckIntervalDefault time.Duration
	FailCountDefault     int
	HistoryRetentionDays int
	StateHygiene         StateHygieneConfig
	SymmetryAudit        SymmetryAuditConfig
}

// DefaultConfig retorna a configuração padrão para OPNsense.
func DefaultConfig() ProbeLinkConfig {
	return ProbeLinkConfig{
		DBPath:               "/var/db/probelink.sqlite",
		LogPath:              "/var/log/monitor_link.log",
		LogMaxSizeBytes:      5 * 1024 * 1024, // 5 MB antes de rotacionar para .old
		ConfigXML:            "/conf/config.xml",
		CmdConfigctl:         "/usr/local/sbin/configctl",
		PacketCount:          5,
		PingTimeout:          1 * time.Second,
		SmoothingAlpha:       0.4,
		CheckIntervalDefault: 3 * time.Second,
		FailCountDefault:     3,
		HistoryRetentionDays: 2,
		StateHygiene:         DefaultStateHygieneConfig(),
		SymmetryAudit:        DefaultSymmetryAuditConfig(),
	}
}

// Validate executa o health check equivalente ao --check do daemon Python.
func (c ProbeLinkConfig) Validate() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("Must run as root")
	}
	dbDir := filepath.Dir(c.DBPath)
	if _, err := os.Stat(dbDir); err != nil {
		return fmt.Errorf("Database directory does not exist: %s", dbDir)
	}
	if _, err := os.Stat(c.ConfigXML); err != nil {
		return fmt.Errorf("config.xml not found: %s", c.ConfigXML)
	}
	return nil
}

// TargetConfig representa um alvo estruturado de monitoramento (ICMP/TCP/HTTP/HTTPS/DNS).
type TargetConfig struct {
	Host     string `json:"host"`
	Method   string `json:"method"`
	Port     int    `json:"port,omitempty"`
	Path     string `json:"path,omitempty"`
	DNSQuery string `json:"dns_query,omitempty"`
}

// GatewayProbe representa um gateway candidato (Default Link ou membro de Gateway Group).
type GatewayProbe struct {
	GatewayName     string
	MonitorIP       string
	MonitorMethod   string
	MonitorPort     int
	MonitorPath     string
	MonitorDNSQuery string
	Interface       string
	LocalIP         string
}

// DefaultConfigData representa a configuração do domínio Default Link (<OPNsense><ProbeLink><general>).
type DefaultConfigData struct {
	Enabled       bool
	MonitorName   string
	Targets       []TargetConfig
	Strategy      string
	LossThreshold float64
	LatThreshold  float64
	CheckInterval float64
	FailCount     int
	RecoverCount  int
}

// DefaultEntry pareia a config do Default Link com seus gateways candidatos.
type DefaultEntry struct {
	Config   *DefaultConfigData
	Gateways []GatewayProbe
}

// GroupConfig representa um Gateway Group monitorado (<OPNsense><ProbeLink><groups_json>).
type GroupConfig struct {
	GatewayGroup  string
	MonitorName   string
	Targets       []TargetConfig
	LossThreshold float64
	LatThreshold  float64
	CheckInterval float64
	FailCount     int
	RecoverCount  int
	Strategy      string
	Enabled       bool
}

// GroupEntry pareia a configuração de um grupo com seus membros.
type GroupEntry struct {
	Config   GroupConfig
	Gateways []GatewayProbe
}

// StateData representa o estado persistido em grp_state (chaveado por group_id = nome do grupo).
type StateData struct {
	GroupID        string
	CurrentGateway string
	PendingGateway string
	PendingCount   int
	LastRun        float64
}

// DefaultStateData representa o estado persistido em def_state (id = 1).
type DefaultStateData struct {
	CurrentGateway string
	PendingGateway string
	PendingCount   int
	LastRun        float64
}
