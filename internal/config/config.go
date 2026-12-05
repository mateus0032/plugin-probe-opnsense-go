// Package config define as structs de configuração e estado do ProbeLink para OPNsense.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const Version = "1.0.0-opnsense-go"

// ProbeLinkConfig armazena parâmetros globais do daemon no OPNsense.
type ProbeLinkConfig struct {
	DBPath               string
	LogPath              string
	ConfigXML            string
	CmdConfigctl         string
	PacketCount          int
	PingTimeout          time.Duration
	SmoothingAlpha       float64
	CheckIntervalDefault time.Duration
	FailCountDefault     int
	HistoryRetentionDays int
}

// DefaultConfig retorna a configuração padrão para OPNsense.
func DefaultConfig() ProbeLinkConfig {
	return ProbeLinkConfig{
		DBPath:               "/var/db/probelink.sqlite",
		LogPath:              "/var/log/monitor_link.log",
		ConfigXML:            "/conf/config.xml",
		CmdConfigctl:         "/usr/local/sbin/configctl",
		PacketCount:          5,
		PingTimeout:          1 * time.Second,
		SmoothingAlpha:       0.4,
		CheckIntervalDefault: 3 * time.Second,
		FailCountDefault:     3,
		HistoryRetentionDays: 2,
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
