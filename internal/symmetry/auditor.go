// Package symmetry implementa a Auditoria Automática de Simetria para OPNsense/FreeBSD,
// verificando 4 invariantes críticas para túneis WireGuard em Multi-WAN:
//  1. Cobertura de SNAT (todas as sub-redes LAN/VLAN ativas cobertas em cada wgX);
//  2. Regra de entrada explícita com reply-to por optN (não depender apenas do grupo WireGuard);
//  3. Pinning (route-to) + Anti-Leak (block) na WAN física correspondente;
//  4. Detecção de vazamento de túnel (endpoint UDP saindo pela WAN errada).
package symmetry

import (
	"context"
	"encoding/xml"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/pfstate"
)

// Severity representa o nível de alerta de um check de simetria.
type Severity string

const (
	SeverityOK    Severity = "OK"
	SeverityWarn  Severity = "WARN"
	SeverityError Severity = "ERROR"
)

// CheckResult representa o resultado individual de um dos 4 checks de simetria.
type CheckResult struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Status   Severity `json:"status"`
	Summary  string   `json:"summary"`
	Details  []string `json:"details,omitempty"`
	Affected []string `json:"affected,omitempty"`
}

// AuditReport consolida o resultado completo de uma execução da auditoria de simetria.
type AuditReport struct {
	Timestamp     time.Time     `json:"timestamp"`
	OverallStatus Severity      `json:"overall_status"`
	ErrorCount    int           `json:"error_count"`
	WarnCount     int           `json:"warn_count"`
	OKCount       int           `json:"ok_count"`
	Checks        []CheckResult `json:"checks"`
}

// ReportSink persiste o relatório de simetria (ex: SQLite).
type ReportSink interface {
	SaveSymmetryReport(report AuditReport) error
}

// DataCollector abstrai a coleta de dados do sistema (config.xml, ifconfig, pfctl, wg).
type DataCollector interface {
	ReadConfigXML() ([]byte, error)
	Ifconfig(ctx context.Context) (string, error)
	PfctlNAT(ctx context.Context) (string, error)
	PfctlRules(ctx context.Context) (string, error)
	PfctlTable(ctx context.Context, tableName string) ([]string, error)
	WGShow(ctx context.Context) (string, error)
	ListPFStates(ctx context.Context) ([]pfstate.PFState, error)
}

// ExecCollector coleta dados reais no FreeBSD/OPNsense via utilitários nativos.
type ExecCollector struct {
	ConfigXMLPath string
	IfconfigPath  string
	PfctlPath     string
	WGPath        string
	StateSource   pfstate.StateSource
	CmdTimeout    time.Duration
}

// NewExecCollector cria o coletor nativo para OPNsense.
func NewExecCollector(configXMLPath string, stateSrc pfstate.StateSource) *ExecCollector {
	if configXMLPath == "" {
		configXMLPath = "/conf/config.xml"
	}
	if stateSrc == nil {
		stateSrc = pfstate.NewExecSource()
	}
	return &ExecCollector{
		ConfigXMLPath: configXMLPath,
		IfconfigPath:  "/sbin/ifconfig",
		PfctlPath:     "/sbin/pfctl",
		WGPath:        "/usr/bin/wg",
		StateSource:   stateSrc,
		CmdTimeout:    10 * time.Second,
	}
}

func (c *ExecCollector) runCmd(ctx context.Context, bin string, args ...string) (string, error) {
	timeout := c.CmdTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(cctx, bin, args...).Output()
	return string(out), err
}

func (c *ExecCollector) ReadConfigXML() ([]byte, error) {
	return os.ReadFile(c.ConfigXMLPath)
}

func (c *ExecCollector) Ifconfig(ctx context.Context) (string, error) {
	return c.runCmd(ctx, c.IfconfigPath)
}

func (c *ExecCollector) PfctlNAT(ctx context.Context) (string, error) {
	return c.runCmd(ctx, c.PfctlPath, "-sn")
}

func (c *ExecCollector) PfctlRules(ctx context.Context) (string, error) {
	return c.runCmd(ctx, c.PfctlPath, "-sr")
}

func (c *ExecCollector) PfctlTable(ctx context.Context, tableName string) ([]string, error) {
	out, err := c.runCmd(ctx, c.PfctlPath, "-t", tableName, "-T", "show")
	if err != nil {
		return nil, err
	}
	var entries []string
	for _, line := range strings.Split(out, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			entries = append(entries, s)
		}
	}
	return entries, nil
}

func (c *ExecCollector) WGShow(ctx context.Context) (string, error) {
	bin := c.WGPath
	if _, err := os.Stat(bin); err != nil {
		if alt, err2 := exec.LookPath("wg"); err2 == nil {
			bin = alt
		}
	}
	return c.runCmd(ctx, bin, "show")
}

func (c *ExecCollector) ListPFStates(ctx context.Context) ([]pfstate.PFState, error) {
	return c.StateSource.ListStates(ctx)
}

// Options controla quais túneis WG e sub-redes entram na auditoria de simetria.
type Options struct {
	OnlyGatewayTunnels bool     // se true, audita apenas wgX que possuem gateway no config.xml
	IgnoredInterfaces  []string // interfaces wgX ignoradas explicitamente (ex: ["wg0", "wg4"])
	IgnoredSNATSubnets []string // CIDRs, interfaces físicas ou nomes de VLAN ignorados no check de SNAT
}

// Auditor executa os 4 checks de simetria periodicamente ou sob demanda.
type Auditor struct {
	Collector       DataCollector
	Sink            ReportSink
	Interval        time.Duration
	Options         Options
	OptionsProvider func() Options
	Logger          *log.Logger
	Now             func() time.Time

	mu         sync.Mutex
	lastReport AuditReport
}

// NewAuditor cria um auditor de simetria com intervalo padrão de 5 minutos.
func NewAuditor(collector DataCollector, sink ReportSink, interval time.Duration, logger *log.Logger) *Auditor {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	if logger == nil {
		logger = log.Default()
	}
	return &Auditor{
		Collector: collector,
		Sink:      sink,
		Interval:  interval,
		Logger:    logger,
		Now:       time.Now,
	}
}

// LastReport retorna o último relatório gerado (thread-safe).
func (a *Auditor) LastReport() AuditReport {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastReport
}

// Run executa a auditoria periodicamente até o cancelamento do contexto.
func (a *Auditor) Run(ctx context.Context) {
	a.Logger.Printf("[Symmetry] Auditor iniciado (intervalo=%s)", a.Interval)

	// Primeira execução após breve atraso de inicialização.
	initTimer := time.NewTimer(10 * time.Second)
	select {
	case <-ctx.Done():
		initTimer.Stop()
		return
	case <-initTimer.C:
		_, _ = a.AuditOnce(ctx)
	}

	ticker := time.NewTicker(a.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			a.Logger.Println("[Symmetry] Auditor encerrado")
			return
		case <-ticker.C:
			_, _ = a.AuditOnce(ctx)
		}
	}
}

// AuditOnce executa todos os 4 checks de simetria e persiste o relatório.
func (a *Auditor) AuditOnce(ctx context.Context) (AuditReport, error) {
	now := a.Now()
	report := AuditReport{
		Timestamp:     now,
		OverallStatus: SeverityOK,
		Checks:        make([]CheckResult, 0, 4),
	}

	if a.Collector == nil {
		return report, nil
	}

	cfgBytes, _ := a.Collector.ReadConfigXML()
	ifOut, _ := a.Collector.Ifconfig(ctx)
	natOut, _ := a.Collector.PfctlNAT(ctx)
	rulesOut, _ := a.Collector.PfctlRules(ctx)
	wgOut, _ := a.Collector.WGShow(ctx)
	pfStates, _ := a.Collector.ListPFStates(ctx)

	lanSubnets, wgIfaces, wgWithGateway := extractConfigTopology(cfgBytes, ifOut)
	wgPeers := parseWGShow(wgOut)

	opts := a.Options
	if a.OptionsProvider != nil {
		opts = a.OptionsProvider()
	}

	// Complementa lista de interfaces wgX caso existam em wg show mas não em config.xml
	// (apenas quando OnlyGatewayTunnels=false).
	if !opts.OnlyGatewayTunnels {
		seenWG := make(map[string]bool)
		for _, w := range wgIfaces {
			seenWG[w] = true
		}
		for iface := range wgPeers {
			if !seenWG[iface] {
				wgIfaces = append(wgIfaces, iface)
				seenWG[iface] = true
			}
		}
	}

	// Aplica filtro OnlyGatewayTunnels (ignora road-warriors sem gateway) + IgnoredInterfaces.
	wgIfaces = filterWGInterfaces(wgIfaces, wgWithGateway, opts)

	// Executa os 4 checks.
	wgStaticEndpoints := parseWGStaticEndpointsFromXML(cfgBytes)
	c1 := a.checkSNATCoverage(ctx, filterLANSubnets(lanSubnets, opts.IgnoredSNATSubnets), wgIfaces, natOut)
	c2 := checkReplyTo(wgIfaces, rulesOut)
	c3, expectedWAN := checkPinningAndAntiLeak(wgIfaces, wgPeers, wgStaticEndpoints, rulesOut)
	c4 := checkTunnelLeak(wgIfaces, wgPeers, expectedWAN, pfStates)

	report.Checks = append(report.Checks, c1, c2, c3, c4)

	for _, c := range report.Checks {
		switch c.Status {
		case SeverityError:
			report.ErrorCount++
			report.OverallStatus = SeverityError
		case SeverityWarn:
			report.WarnCount++
			if report.OverallStatus == SeverityOK {
				report.OverallStatus = SeverityWarn
			}
		default:
			report.OKCount++
		}
	}

	a.mu.Lock()
	a.lastReport = report
	a.mu.Unlock()

	if report.ErrorCount > 0 || report.WarnCount > 0 {
		a.Logger.Printf("[Symmetry] Auditoria concluida: status=%s errors=%d warns=%d ok=%d",
			report.OverallStatus, report.ErrorCount, report.WarnCount, report.OKCount)
		for _, c := range report.Checks {
			if c.Status != SeverityOK {
				a.Logger.Printf("[Symmetry][%s] %s: %s", c.Status, c.ID, c.Summary)
			}
		}
	}

	if a.Sink != nil {
		if err := a.Sink.SaveSymmetryReport(report); err != nil {
			a.Logger.Printf("[Symmetry] WARNING: falha ao salvar relatorio: %v", err)
		}
	}

	return report, nil
}

// --- Estruturas auxiliares de topologia ---

type lanSubnet struct {
	Logical  string
	Descr    string
	PhysIf   string
	CIDR     string
	Net      *net.IPNet
}

type wgTunnelInfo struct {
	Interface     string
	ListenPort    uint16
	EndpointIP    net.IP
	EndpointPort  uint16
}

// extractConfigTopology lê <interfaces> e <gateways> do config.xml
// para descobrir todas as sub-redes LAN/VLAN ativas, os túneis WireGuard atribuídos
// e quais túneis WG possuem gateway configurado (túneis site-to-site / Multi-WAN).
func extractConfigTopology(cfgXML []byte, ifconfigOut string) ([]lanSubnet, []string, map[string]bool) {
	if len(cfgXML) == 0 {
		return nil, nil, nil
	}

	activeIfaces := parseActiveIfconfigIPs(ifconfigOut)

	dec := xml.NewDecoder(strings.NewReader(string(cfgXML)))
	var stack []string
	var curLogic, curIf, curDescr, curIP, curSubnet, curGW string
	var curEnable bool
	var curGWItemIf string

	var lans []lanSubnet
	var wgs []string
	seenWG := make(map[string]bool)
	logicToPhys := make(map[string]string)
	logicHasGW := make(map[string]bool)

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			if len(stack) == 3 && stack[1] == "interfaces" {
				curLogic = t.Name.Local
				curIf, curDescr, curIP, curSubnet, curGW = "", "", "", "", ""
				curEnable = false
			} else if len(stack) == 4 && stack[1] == "interfaces" && t.Name.Local == "enable" {
				curEnable = true
			} else if t.Name.Local == "gateway_item" {
				curGWItemIf = ""
			}
		case xml.CharData:
			text := strings.TrimSpace(string(t))
			if text == "" || len(stack) < 2 {
				continue
			}
			if len(stack) >= 4 && stack[1] == "interfaces" {
				switch stack[3] {
				case "if":
					curIf += text
				case "descr":
					curDescr += text
				case "ipaddr":
					curIP += text
				case "subnet":
					curSubnet += text
				case "gateway":
					curGW += text
				case "enable":
					if text == "0" || strings.EqualFold(text, "false") {
						curEnable = false
					}
				}
			} else if len(stack) >= 2 && stack[len(stack)-2] == "gateway_item" && stack[len(stack)-1] == "interface" {
				curGWItemIf += text
			}
		case xml.EndElement:
			if t.Name.Local == "gateway_item" && curGWItemIf != "" {
				logicHasGW[strings.TrimSpace(curGWItemIf)] = true
			} else if len(stack) == 3 && stack[1] == "interfaces" && curLogic != "" {
				phys := strings.TrimSpace(curIf)
				lowerPhys := strings.ToLower(phys)
				if phys != "" {
					logicToPhys[curLogic] = phys
				}
				if strings.TrimSpace(curGW) != "" {
					logicHasGW[curLogic] = true
				}

				if strings.HasPrefix(lowerPhys, "wg") && (curEnable || activeIfaces[phys]) {
					if !seenWG[phys] {
						wgs = append(wgs, phys)
						seenWG[phys] = true
					}
				} else if curEnable &&
					!strings.EqualFold(curLogic, "wan") &&
					!strings.HasPrefix(lowerPhys, "lo") &&
					!strings.HasPrefix(lowerPhys, "wg") &&
					!strings.HasPrefix(lowerPhys, "pppoe") &&
					curGW == "" {
					// Interface LAN/VLAN com IP estático (sem gateway = não é WAN)
					if ip := net.ParseIP(strings.TrimSpace(curIP)); ip != nil && ip.To4() != nil {
						prefixLen, err := strconv.Atoi(strings.TrimSpace(curSubnet))
						if err == nil && prefixLen > 0 && prefixLen <= 32 {
							_, ipNet, err := net.ParseCIDR(fmt.Sprintf("%s/%d", ip.String(), prefixLen))
							if err == nil {
								label := curDescr
								if label == "" {
									label = curLogic
								}
								lans = append(lans, lanSubnet{
									Logical: curLogic,
									Descr:   label,
									PhysIf:  phys,
									CIDR:    ipNet.String(),
									Net:     ipNet,
								})
							}
						}
					}
				}
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}

	wgWithGateway := make(map[string]bool)
	for logic := range logicHasGW {
		if phys, ok := logicToPhys[logic]; ok && strings.HasPrefix(strings.ToLower(phys), "wg") {
			wgWithGateway[phys] = true
		}
	}

	return lans, wgs, wgWithGateway
}

func filterWGInterfaces(wgIfaces []string, wgWithGateway map[string]bool, opts Options) []string {
	ignored := make(map[string]bool, len(opts.IgnoredInterfaces))
	for _, raw := range opts.IgnoredInterfaces {
		if s := strings.ToLower(strings.TrimSpace(raw)); s != "" {
			ignored[s] = true
		}
	}

	out := make([]string, 0, len(wgIfaces))
	for _, wg := range wgIfaces {
		if ignored[strings.ToLower(strings.TrimSpace(wg))] {
			continue
		}
		if opts.OnlyGatewayTunnels && len(wgWithGateway) > 0 && !wgWithGateway[wg] {
			continue
		}
		out = append(out, wg)
	}
	return out
}

func filterLANSubnets(lans []lanSubnet, ignored []string) []lanSubnet {
	if len(ignored) == 0 {
		return lans
	}
	ignSet := make(map[string]bool, len(ignored))
	for _, raw := range ignored {
		if s := strings.ToLower(strings.TrimSpace(raw)); s != "" {
			ignSet[s] = true
		}
	}
	if len(ignSet) == 0 {
		return lans
	}
	out := make([]lanSubnet, 0, len(lans))
	for _, lan := range lans {
		if ignSet[strings.ToLower(lan.CIDR)] ||
			ignSet[strings.ToLower(lan.PhysIf)] ||
			ignSet[strings.ToLower(lan.Logical)] ||
			ignSet[strings.ToLower(lan.Descr)] {
			continue
		}
		out = append(out, lan)
	}
	return out
}

var reIfName = regexp.MustCompile(`(?m)^([a-zA-Z0-9_.-]+):\s+flags=\w+<([^>]*)>`)

func parseActiveIfconfigIPs(out string) map[string]bool {
	res := make(map[string]bool)
	for _, m := range reIfName.FindAllStringSubmatch(out, -1) {
		if strings.Contains(m[2], "UP") {
			res[m[1]] = true
		}
	}
	return res
}

// --- Check #1: Cobertura de SNAT ---

var (
	reNATLine  = regexp.MustCompile(`(?i)^\s*nat\s+on\s+([a-zA-Z0-9_.-]+)\b.*\bfrom\s+(.+?)\s+to\b`)
	reTableRef = regexp.MustCompile(`<([^>]+)>`)
	reCIDR     = regexp.MustCompile(`\b(\d+\.\d+\.\d+\.\d+(?:/\d+)?)\b`)
)

func (a *Auditor) checkSNATCoverage(ctx context.Context, lans []lanSubnet, wgIfaces []string, natOut string) CheckResult {
	res := CheckResult{
		ID:     "snat_coverage",
		Name:   "Cobertura de SNAT (LANs/VLANs nos Túneis WG)",
		Status: SeverityOK,
	}

	if len(wgIfaces) == 0 {
		res.Summary = "Nenhum túnel WireGuard atribuído detectado."
		return res
	}
	if len(lans) == 0 {
		res.Summary = "Nenhuma sub-rede LAN/VLAN estática encontrada no config.xml."
		return res
	}

	// Mapa: wgIface -> {any: bool, nets: []*net.IPNet}
	type natCoverage struct {
		coversAny bool
		nets      []*net.IPNet
	}
	covByWG := make(map[string]*natCoverage)
	tableCache := make(map[string][]*net.IPNet)

	for _, line := range strings.Split(natOut, "\n") {
		m := reNATLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		iface := strings.TrimSpace(m[1])
		srcExpr := strings.TrimSpace(m[2])
		cov := covByWG[iface]
		if cov == nil {
			cov = &natCoverage{}
			covByWG[iface] = cov
		}

		if strings.EqualFold(srcExpr, "any") || strings.Contains(srcExpr, "0.0.0.0/0") {
			cov.coversAny = true
			continue
		}

		// Expande tabelas/aliases <TableName>
		for _, tm := range reTableRef.FindAllStringSubmatch(srcExpr, -1) {
			tName := tm[1]
			nets, cached := tableCache[tName]
			if !cached {
				entries, err := a.Collector.PfctlTable(ctx, tName)
				if err == nil {
					for _, e := range entries {
						if n := parseIPOrCIDR(e); n != nil {
							nets = append(nets, n)
						}
					}
				}
				tableCache[tName] = nets
			}
			cov.nets = append(cov.nets, nets...)
		}

		// CIDRs ou IPs literais diretamente na regra
		for _, cm := range reCIDR.FindAllStringSubmatch(srcExpr, -1) {
			if n := parseIPOrCIDR(cm[1]); n != nil {
				cov.nets = append(cov.nets, n)
			}
		}
	}

	var missing []string
	var affected []string
	checkedWithSNAT := 0
	skippedNoSNAT := 0

	for _, wg := range wgIfaces {
		cov := covByWG[wg]
		if cov == nil {
			skippedNoSNAT++
			continue
		}

		if cov.coversAny {
			checkedWithSNAT++
			continue
		}

		// Verifica quantas sub-redes LAN/VLAN ativas são cobertas pelo NAT deste túnel.
		// No OPNsense, regras automáticas (ex: 127.0.0.0/8 / loopback / ISAKMP) criam
		// `nat on wgX` sem cobrir nenhuma LAN/VLAN. Se cobrir 0 sub-redes LAN/VLAN,
		// o túnel não usa SNAT de LAN (ex: roteamento direto ou road-warrior) e é ignorado.
		// Se cobrir >= 1 sub-rede LAN/VLAN mas faltar alguma (ex: VLAN nova esquecida),
		// dispara ERROR identificando exatamente a sub-rede faltante.
		coveredCount := 0
		var wgMissing []string
		var wgAffected []string
		for _, lan := range lans {
			if isSubnetCovered(lan.Net, cov.nets) {
				coveredCount++
			} else {
				wgMissing = append(wgMissing, fmt.Sprintf("Túnel %s sem SNAT para %s (%s / %s)", wg, lan.Descr, lan.PhysIf, lan.CIDR))
				wgAffected = append(wgAffected, fmt.Sprintf("%s:%s", wg, lan.CIDR))
			}
		}

		if coveredCount == 0 {
			skippedNoSNAT++
			continue
		}

		checkedWithSNAT++
		missing = append(missing, wgMissing...)
		affected = append(affected, wgAffected...)
	}

	if len(missing) > 0 {
		res.Status = SeverityError
		res.Summary = fmt.Sprintf("%d combinação(ões) de sub-rede LAN/VLAN fora do Outbound NAT nos túneis com SNAT.", len(missing))
		res.Details = missing
		res.Affected = affected
		return res
	}

	if checkedWithSNAT == 0 {
		res.Summary = fmt.Sprintf("Nenhum dos %d túnel(is) WG utiliza SNAT (roteamento direto).", len(wgIfaces))
		return res
	}
	if skippedNoSNAT > 0 {
		res.Summary = fmt.Sprintf("Todas as %d sub-redes LAN/VLAN cobertas nos %d túnel(is) com SNAT (%d túnel(is) sem SNAT ignorados).", len(lans), checkedWithSNAT, skippedNoSNAT)
		return res
	}
	res.Summary = fmt.Sprintf("Todas as %d sub-redes LAN/VLAN estão cobertas por SNAT em %d túnel(is) WG.", len(lans), checkedWithSNAT)
	return res
}

func parseIPOrCIDR(s string) *net.IPNet {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "!") {
		return nil
	}
	if strings.Contains(s, "/") {
		_, n, err := net.ParseCIDR(s)
		if err == nil && n.IP.To4() != nil {
			return n
		}
		return nil
	}
	if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
		return &net.IPNet{IP: ip.To4(), Mask: net.CIDRMask(32, 32)}
	}
	return nil
}

// isSubnetCovered retorna true se `sub` estiver inteiramente contida em alguma rede de `covered`.
func isSubnetCovered(sub *net.IPNet, covered []*net.IPNet) bool {
	if sub == nil {
		return false
	}
	subOnes, subBits := sub.Mask.Size()
	for _, c := range covered {
		if c == nil {
			continue
		}
		cOnes, cBits := c.Mask.Size()
		if cBits == subBits && cOnes <= subOnes && c.Contains(sub.IP) {
			return true
		}
	}
	return false
}

// --- Check #2: reply-to por optN ---

var (
	rePassInReplyTo = regexp.MustCompile(`(?i)^\s*pass\s+in\b.*\bon\s+([a-zA-Z0-9_.-]+)\b.*\breply-to\s*\(\s*([a-zA-Z0-9_.-]+)\s+([^\s)]+)\s*\)`)
	rePassInWGGroup = regexp.MustCompile(`(?i)^\s*pass\s+in\b.*\bon\s+WireGuard\b`)
)

func checkReplyTo(wgIfaces []string, rulesOut string) CheckResult {
	res := CheckResult{
		ID:     "reply_to_opt",
		Name:   "Regra reply-to Explícita por Túnel (optN)",
		Status: SeverityOK,
	}

	if len(wgIfaces) == 0 {
		res.Summary = "Nenhum túnel WireGuard atribuído detectado."
		return res
	}

	hasReplyTo := make(map[string]bool)
	hasGroupRule := false

	for _, line := range strings.Split(rulesOut, "\n") {
		if m := rePassInReplyTo.FindStringSubmatch(line); m != nil {
			hasReplyTo[m[1]] = true
		}
		if rePassInWGGroup.MatchString(line) && !strings.Contains(strings.ToLower(line), "reply-to") {
			hasGroupRule = true
		}
	}

	var details []string
	var affected []string
	for _, wg := range wgIfaces {
		if !hasReplyTo[wg] {
			msg := fmt.Sprintf("Túnel %s não possui regra 'pass in on %s ... reply-to (%s GW)'", wg, wg, wg)
			if hasGroupRule {
				msg += " (tráfego depende apenas do grupo WireGuard — risco de roteamento assimétrico)"
			}
			details = append(details, msg)
			affected = append(affected, wg)
		}
	}

	if len(details) > 0 {
		res.Status = SeverityError
		res.Summary = fmt.Sprintf("%d túnel(is) sem regra explícita de reply-to.", len(details))
		res.Details = details
		res.Affected = affected
		return res
	}

	res.Summary = fmt.Sprintf("Todos os %d túnel(is) WG possuem regra de entrada explícita com reply-to.", len(wgIfaces))
	return res
}

// --- Check #3: Pinning (route-to) + Anti-Leak (block) na WAN ---

var (
	reWGInterface = regexp.MustCompile(`(?m)^interface:\s*(\S+)`)
	reWGPort      = regexp.MustCompile(`listening port:\s*(\d+)`)
	reWGEndpoint  = regexp.MustCompile(`endpoint:\s*([^\s]+)`)
	reRouteTo     = regexp.MustCompile(`(?i)^\s*pass\b.*\broute-to\s*\(\s*([a-zA-Z0-9_.-]+)\s+([^\s)]+)\s*\)`)
	reBlockRule   = regexp.MustCompile(`(?i)^\s*block\b`)
)

func parseWGShow(out string) map[string]wgTunnelInfo {
	res := make(map[string]wgTunnelInfo)
	if strings.TrimSpace(out) == "" {
		return res
	}
	locs := reWGInterface.FindAllStringSubmatchIndex(out, -1)
	for i, loc := range locs {
		iface := out[loc[2]:loc[3]]
		end := len(out)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		block := out[loc[1]:end]
		info := wgTunnelInfo{Interface: iface}
		if pm := reWGPort.FindStringSubmatch(block); pm != nil {
			if p, err := strconv.Atoi(pm[1]); err == nil && p > 0 && p <= 65535 {
				info.ListenPort = uint16(p)
			}
		}
		if em := reWGEndpoint.FindStringSubmatch(block); em != nil {
			if host, portStr, err := net.SplitHostPort(em[1]); err == nil {
				info.EndpointIP = net.ParseIP(host)
				if p, err := strconv.Atoi(portStr); err == nil && p > 0 && p <= 65535 {
					info.EndpointPort = uint16(p)
				}
			}
		}
		res[iface] = info
	}
	return res
}

func lineMatchesTunnel(line string, info wgTunnelInfo) bool {
	if info.EndpointIP != nil && strings.Contains(line, info.EndpointIP.String()) {
		return true
	}
	if info.EndpointPort > 0 && strings.Contains(line, fmt.Sprintf("port = %d", info.EndpointPort)) {
		return true
	}
	if info.ListenPort > 0 && strings.Contains(line, fmt.Sprintf("port = %d", info.ListenPort)) {
		return true
	}
	return false
}

func checkPinningAndAntiLeak(wgIfaces []string, wgPeers map[string]wgTunnelInfo, wgStaticEndpoints map[string]bool, rulesOut string) (CheckResult, map[string]string) {
	res := CheckResult{
		ID:     "wan_pinning_antileak",
		Name:   "Pinning (route-to) e Anti-Leak (block) na WAN",
		Status: SeverityOK,
	}
	expectedWAN := make(map[string]string)

	if len(wgIfaces) == 0 {
		res.Summary = "Nenhum túnel WireGuard atribuído detectado."
		return res, expectedWAN
	}

	lines := strings.Split(rulesOut, "\n")
	var details []string
	var affected []string
	responderCount := 0

	for _, wg := range wgIfaces {
		info, hasPeer := wgPeers[wg]
		// Túneis sem endpoint remoto configurado (ex: road-warrior / servidor passivo "endpoint -:0")
		// não iniciam tráfego de saída para endpoint fixo e não exigem Pinning/Anti-Leak na WAN.
		if !hasPeer || info.EndpointIP == nil {
			continue
		}

		// Se o config.xml informa explicitamente que esta instância WG não tem <serveraddress>
		// configurado em nenhum peer (túnel responder/CGNAT que apenas recebe conexões),
		// não exige regra de saída route-to/block para IPs/portas efêmeros de CGNAT.
		if hasStatic, known := wgStaticEndpoints[wg]; known && !hasStatic {
			responderCount++
			continue
		}

		hasPinning := false
		hasAntiLeak := false
		hasInboundReplyTo := false

		for _, line := range lines {
			if info.ListenPort > 0 &&
				strings.Contains(strings.ToLower(line), "pass in") &&
				strings.Contains(strings.ToLower(line), "reply-to") &&
				strings.Contains(line, fmt.Sprintf("port = %d", info.ListenPort)) {
				hasInboundReplyTo = true
			}
			if !lineMatchesTunnel(line, info) {
				continue
			}
			if m := reRouteTo.FindStringSubmatch(line); m != nil {
				hasPinning = true
				expectedWAN[wg] = m[1]
			} else if reBlockRule.MatchString(line) {
				hasAntiLeak = true
			}
		}

		// Fallback: se o endpoint tem porta efêmera diferente da ListenPort e já existe
		// regra de entrada com reply-to na WAN para a ListenPort, é túnel responder/CGNAT.
		if !hasPinning && !hasAntiLeak && hasInboundReplyTo && info.ListenPort > 0 && info.EndpointPort != info.ListenPort {
			responderCount++
			continue
		}

		if !hasPinning || !hasAntiLeak {
			var missingParts []string
			if !hasPinning {
				missingParts = append(missingParts, "Pinning (route-to)")
			}
			if !hasAntiLeak {
				missingParts = append(missingParts, "Anti-Leak (block)")
			}
			details = append(details, fmt.Sprintf("Túnel %s (endpoint %s:%d): ausente %s",
				wg, ipOrDash(info.EndpointIP), info.EndpointPort, strings.Join(missingParts, " e ")))
			affected = append(affected, wg)
		}
	}

	if len(details) > 0 {
		res.Status = SeverityWarn
		res.Summary = fmt.Sprintf("%d túnel(is) sem Pinning/Anti-Leak completo nas regras da WAN.", len(details))
		res.Details = details
		res.Affected = affected
		return res, expectedWAN
	}

	if responderCount > 0 {
		res.Summary = fmt.Sprintf("Pinning (route-to) e Anti-Leak (block) OK (%d túnel(is) responder/CGNAT sem endpoint fixo dispensados).", responderCount)
		return res, expectedWAN
	}
	res.Summary = "Pinning (route-to) e Anti-Leak (block) verificados para os túneis WG."
	return res, expectedWAN
}

// parseWGStaticEndpointsFromXML lê <OPNsense><wireguard> no config.xml para identificar
// quais instâncias wgN possuem ao menos um peer com <serveraddress> (endpoint fixo de saída).
// Instâncias cujos peers não possuem <serveraddress> são túneis responder/CGNAT.
func parseWGStaticEndpointsFromXML(cfgXML []byte) map[string]bool {
	res := make(map[string]bool)
	if len(cfgXML) == 0 {
		return res
	}

	type wgXML struct {
		OPNsense struct {
			WireGuard struct {
				Client struct {
					Clients struct {
						List []struct {
							UUID          string `xml:"uuid,attr"`
							ServerAddress string `xml:"serveraddress"`
						} `xml:"client"`
					} `xml:"clients"`
				} `xml:"client"`
				Server struct {
					Servers struct {
						List []struct {
							Instance string `xml:"instance"`
							Peers    string `xml:"peers"`
						} `xml:"server"`
					} `xml:"servers"`
				} `xml:"server"`
			} `xml:"wireguard"`
		} `xml:"OPNsense"`
	}

	var doc wgXML
	if err := xml.Unmarshal(cfgXML, &doc); err != nil {
		return res
	}

	peerHasEndpoint := make(map[string]bool, len(doc.OPNsense.WireGuard.Client.Clients.List))
	for _, c := range doc.OPNsense.WireGuard.Client.Clients.List {
		if uuid := strings.TrimSpace(c.UUID); uuid != "" {
			peerHasEndpoint[uuid] = strings.TrimSpace(c.ServerAddress) != ""
		}
	}

	for _, s := range doc.OPNsense.WireGuard.Server.Servers.List {
		inst := strings.TrimSpace(s.Instance)
		if inst == "" {
			continue
		}
		wgName := "wg" + inst
		hasStatic := false
		for _, pid := range strings.Split(s.Peers, ",") {
			if peerHasEndpoint[strings.TrimSpace(pid)] {
				hasStatic = true
				break
			}
		}
		res[wgName] = hasStatic
	}

	return res
}

// --- Check #4: Vazamento de Túnel ---

func checkTunnelLeak(wgIfaces []string, wgPeers map[string]wgTunnelInfo, expectedWAN map[string]string, states []pfstate.PFState) CheckResult {
	res := CheckResult{
		ID:     "tunnel_leak",
		Name:   "Vazamento de Endpoint WireGuard entre WANs",
		Status: SeverityOK,
	}

	if len(wgIfaces) == 0 {
		res.Summary = "Nenhum túnel WireGuard atribuído detectado."
		return res
	}

	var details []string
	var affected []string

	for _, wg := range wgIfaces {
		info, ok := wgPeers[wg]
		if !ok || info.EndpointIP == nil {
			continue
		}
		wantWAN := expectedWAN[wg]

		observedIfaces := make(map[string]bool)
		for _, st := range states {
			if strings.ToLower(st.Protocol) != "udp" {
				continue
			}
			if st.Interface == "" || st.Interface == "all" || strings.HasPrefix(strings.ToLower(st.Interface), "wg") {
				continue
			}
			dstMatches := st.DstIP != nil && st.DstIP.Equal(info.EndpointIP) && (info.EndpointPort == 0 || st.DstPort == info.EndpointPort)
			srcMatches := st.SrcIP != nil && st.SrcIP.Equal(info.EndpointIP) && (info.EndpointPort == 0 || st.SrcPort == info.EndpointPort)
			if !dstMatches && !srcMatches {
				continue
			}

			observedIfaces[st.Interface] = true
			if wantWAN != "" && !strings.EqualFold(st.Interface, wantWAN) {
				details = append(details, fmt.Sprintf("VAZAMENTO em %s: endpoint %s:%d saindo por %s (WAN esperada: %s, state id=%s)",
					wg, info.EndpointIP.String(), info.EndpointPort, st.Interface, wantWAN, st.ID))
				affected = append(affected, wg)
			}
		}

		// Se não há pinning explícito, mas o mesmo endpoint WG aparece em 2+ WANs simultaneamente, alerta vazamento.
		if wantWAN == "" && len(observedIfaces) > 1 {
			ifList := make([]string, 0, len(observedIfaces))
			for ifn := range observedIfaces {
				ifList = append(ifList, ifn)
			}
			details = append(details, fmt.Sprintf("VAZAMENTO em %s: endpoint %s:%d com estados ativos em múltiplas WANs (%s)",
				wg, info.EndpointIP.String(), info.EndpointPort, strings.Join(ifList, ", ")))
			affected = append(affected, wg)
		}
	}

	if len(details) > 0 {
		res.Status = SeverityError
		res.Summary = fmt.Sprintf("Detectado vazamento de endpoint WireGuard em %d estado(s).", len(details))
		res.Details = details
		res.Affected = affected
		return res
	}

	res.Summary = "Nenhum vazamento de túnel WireGuard detectado nas WANs."
	return res
}

func ipOrDash(ip net.IP) string {
	if ip == nil {
		return "-"
	}
	return ip.String()
}
