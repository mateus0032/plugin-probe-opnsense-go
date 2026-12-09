// Package xmlconfig lê a configuração do ProbeLink a partir de /conf/config.xml
// do OPNsense (mount //OPNsense/ProbeLink: <general> para Default Link e <groups_json>
// para Gateway Groups), com cache por (ModTime, Size).
// Espelha probelink/xmlconfig.py.
package xmlconfig

import (
	"encoding/json"
	"encoding/xml"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
)

type opnsenseConfigXML struct {
	OPNsense struct {
		ProbeLink struct {
			General           *generalNode `xml:"general"`
			GroupsJSON        string       `xml:"groups_json"`
			StateHygieneJSON  string       `xml:"state_hygiene_json"`
			SymmetryAuditJSON string       `xml:"symmetry_audit_json"`
		} `xml:"ProbeLink"`
	} `xml:"OPNsense"`
}

type generalNode struct {
	Enabled       string `xml:"enabled"`
	MonitorName   string `xml:"monitor_name"`
	Targets       string `xml:"targets"`
	Gateways      string `xml:"gateways"`
	Strategy      string `xml:"strategy"`
	LossThreshold string `xml:"loss_threshold"`
	LatThreshold  string `xml:"lat_threshold"`
	CheckInterval string `xml:"check_interval"`
	FailCount     string `xml:"fail_count"`
	RecoverCount  string `xml:"recover_count"`
}

func asString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		if t {
			return "1"
		}
		return "0"
	default:
		return ""
	}
}

func asFloat(v any, def float64) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			return f
		}
	}
	return def
}

func asInt(v any, def int) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case string:
		if i, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			return int(f)
		}
	}
	return def
}

func parseFloatStr(s string, def float64) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	return def
}

func parseIntStr(s string, def int) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	if i, err := strconv.Atoi(s); err == nil {
		return i
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return int(f)
	}
	return def
}

func normalizeTargetMap(m map[string]any) (config.TargetConfig, bool) {
	host := strings.TrimSpace(asString(m["host"]))
	if host == "" {
		return config.TargetConfig{}, false
	}
	method := strings.TrimSpace(asString(m["method"]))
	if method == "" {
		method = "icmp"
	}
	return config.TargetConfig{
		Host:     host,
		Method:   method,
		Port:     asInt(m["port"], 0),
		Path:     asString(m["path"]),
		DNSQuery: asString(m["dns_query"]),
	}, true
}

func parseTargetsRaw(raw string) []config.TargetConfig {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(raw), &list); err == nil {
		out := make([]config.TargetConfig, 0, len(list))
		for _, m := range list {
			if t, ok := normalizeTargetMap(m); ok {
				out = append(out, t)
			}
		}
		return out
	}
	// Fallback legado CSV ("8.8.8.8,1.1.1.1")
	var out []config.TargetConfig
	for _, part := range strings.Split(raw, ",") {
		h := strings.TrimSpace(part)
		if h != "" {
			out = append(out, config.TargetConfig{Host: h, Method: "icmp"})
		}
	}
	return out
}

func normalizeGatewayMap(g map[string]any) (config.GatewayProbe, bool) {
	gwName := strings.TrimSpace(asString(g["interface"]))
	if gwName == "" {
		gwName = strings.TrimSpace(asString(g["gateway_name"]))
	}
	if gwName == "" {
		return config.GatewayProbe{}, false
	}
	method := strings.TrimSpace(asString(g["monitor_method"]))
	if method == "" {
		method = "icmp"
	}
	return config.GatewayProbe{
		GatewayName:     gwName,
		MonitorIP:       asString(g["monitor_ip"]),
		MonitorMethod:   method,
		MonitorPort:     asInt(g["monitor_port"], 0),
		MonitorPath:     asString(g["monitor_path"]),
		MonitorDNSQuery: asString(g["monitor_dns_query"]),
		Interface:       gwName,
		LocalIP:         "",
	}, true
}

func parseGatewaysRaw(raw string) []config.GatewayProbe {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil
	}
	out := make([]config.GatewayProbe, 0, len(list))
	for _, g := range list {
		if gw, ok := normalizeGatewayMap(g); ok {
			out = append(out, gw)
		}
	}
	return out
}

// Snapshot contém a configuração completa lida de /conf/config.xml.
type Snapshot struct {
	Default       config.DefaultEntry
	Groups        []config.GroupEntry
	StateHygiene  config.StateHygieneConfig
	SymmetryAudit config.SymmetryAuditConfig
}

// LoadSnapshot lê Default Link + Gateway Groups + StateHygiene + SymmetryAudit de /conf/config.xml.
func LoadSnapshot(configXMLPath string) Snapshot {
	snap := Snapshot{
		StateHygiene:  config.DefaultStateHygieneConfig(),
		SymmetryAudit: config.DefaultSymmetryAuditConfig(),
	}
	data, err := os.ReadFile(configXMLPath)
	if err != nil {
		return snap
	}
	var doc opnsenseConfigXML
	if err := xml.Unmarshal(data, &doc); err != nil {
		return snap
	}

	if rawSH := strings.TrimSpace(doc.OPNsense.ProbeLink.StateHygieneJSON); rawSH != "" {
		sh := config.DefaultStateHygieneConfig()
		if err := json.Unmarshal([]byte(rawSH), &sh); err == nil {
			snap.StateHygiene = sh
		}
	}
	if rawSym := strings.TrimSpace(doc.OPNsense.ProbeLink.SymmetryAuditJSON); rawSym != "" {
		sym := config.DefaultSymmetryAuditConfig()
		if err := json.Unmarshal([]byte(rawSym), &sym); err == nil {
			snap.SymmetryAudit = sym
		}
	}

	// 1. Default Link (<OPNsense><ProbeLink><general>)
	if g := doc.OPNsense.ProbeLink.General; g != nil && strings.TrimSpace(g.Enabled) == "1" {
		strategy := strings.TrimSpace(g.Strategy)
		if strategy == "" {
			strategy = "loss_then_latency"
		}
		snap.Default = config.DefaultEntry{
			Config: &config.DefaultConfigData{
				Enabled:       true,
				MonitorName:   strings.TrimSpace(g.MonitorName),
				Targets:       parseTargetsRaw(g.Targets),
				Strategy:      strategy,
				LossThreshold: parseFloatStr(g.LossThreshold, 3.0),
				LatThreshold:  parseFloatStr(g.LatThreshold, 50.0),
				CheckInterval: float64(parseIntStr(g.CheckInterval, 1)),
				FailCount:     parseIntStr(g.FailCount, 3),
				RecoverCount:  parseIntStr(g.RecoverCount, 5),
			},
			Gateways: parseGatewaysRaw(g.Gateways),
		}
	}

	// 2. Gateway Groups (<OPNsense><ProbeLink><groups_json>)
	rawGroupsJSON := strings.TrimSpace(doc.OPNsense.ProbeLink.GroupsJSON)
	if rawGroupsJSON != "" {
		var rawGroups []map[string]any
		if err := json.Unmarshal([]byte(rawGroupsJSON), &rawGroups); err == nil {
			for _, grp := range rawGroups {
				if en, exists := grp["enabled"]; exists {
					s := asString(en)
					if s == "0" || strings.EqualFold(s, "false") || s == "" {
						continue
					}
				}
				gwGroup := strings.TrimSpace(asString(grp["gateway_group"]))
				if gwGroup == "" {
					continue
				}

				var targets []config.TargetConfig
				switch tv := grp["targets"].(type) {
				case []any:
					for _, item := range tv {
						if m, ok := item.(map[string]any); ok {
							if t, ok2 := normalizeTargetMap(m); ok2 {
								targets = append(targets, t)
							}
						}
					}
				case string:
					targets = parseTargetsRaw(tv)
				}

				var gateways []config.GatewayProbe
				if gws, ok := grp["gateways"].([]any); ok {
					for _, item := range gws {
						if m, ok := item.(map[string]any); ok {
							if gw, ok2 := normalizeGatewayMap(m); ok2 {
								gateways = append(gateways, gw)
							}
						}
					}
				}

				strategy := strings.TrimSpace(asString(grp["strategy"]))
				if strategy == "" {
					strategy = "loss_then_latency"
				}

				cfg := config.GroupConfig{
					GatewayGroup:  gwGroup,
					MonitorName:   asString(grp["monitor_name"]),
					Targets:       targets,
					Strategy:      strategy,
					LossThreshold: asFloat(grp["loss_threshold"], 3.0),
					LatThreshold:  asFloat(grp["lat_threshold"], 50.0),
					CheckInterval: float64(asInt(grp["check_interval"], 1)),
					FailCount:     asInt(grp["fail_count"], 3),
					RecoverCount:  asInt(grp["recover_count"], 5),
					Enabled:       true,
				}
				snap.Groups = append(snap.Groups, config.GroupEntry{
					Config:   cfg,
					Gateways: gateways,
				})
			}
		}
	}

	return snap
}

// CachedLoader faz cache de LoadSnapshot indexado por (ModTime, Size) de /conf/config.xml.
type CachedLoader struct {
	mu      sync.Mutex
	path    string
	modTime time.Time
	size    int64
	loaded  bool
	snap    Snapshot
}

// NewCachedLoader cria um leitor com cache por mtime/tamanho.
func NewCachedLoader(configXMLPath string) *CachedLoader {
	return &CachedLoader{path: configXMLPath}
}

// Load retorna o Snapshot de configuração, relendo do disco apenas quando o arquivo mudar.
func (c *CachedLoader) Load() Snapshot {
	st, err := os.Stat(c.path)
	if err != nil {
		c.mu.Lock()
		c.loaded = false
		c.snap = Snapshot{}
		c.mu.Unlock()
		return Snapshot{}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loaded && st.ModTime().Equal(c.modTime) && st.Size() == c.size {
		return c.snap
	}

	snap := LoadSnapshot(c.path)
	c.modTime = st.ModTime()
	c.size = st.Size()
	c.snap = snap
	c.loaded = true
	return snap
}
