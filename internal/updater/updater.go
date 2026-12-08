// Package updater gerencia modificações cirúrgicas em /conf/config.xml do OPNsense:
//   - Default Link: reescreve <priority> em <gateway_item> e dispara `configctl interface routes configure`
//   - Gateway Groups: reescreve tiers em <gateway_group> (suportando tanto o formato OPNsense 26.7+
//     com <item> para Tier 1 e <item2>..<item5> em CSV quanto o formato legado <item>GW|tier</item>)
//     e dispara `configctl filter reload`.
//
// Usa substituição cirúrgica por offset com escrita atômica e mutex para manter
// 100% do restante de /conf/config.xml intacto (preservando permissões e dono).
package updater

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"log/syslog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
	"github.com/mateus0032/probelink-opnsense-go/internal/logic"
)

// XMLUpdater gerencia leitura e escrita segura de prioridades e tiers no /conf/config.xml.
type XMLUpdater struct {
	Config       config.ProbeLinkConfig
	Logger       *log.Logger
	RunConfigctl func(args ...string) bool
	sysWriter    *syslog.Writer

	fileMu sync.Mutex

	cacheMu    sync.Mutex
	xmlModTime time.Time
	xmlSize    int64
	xmlParsed  bool
	xmlItems   []parsedGatewayItem
	xmlGroups  []parsedGroup
}

// NewXMLUpdater cria um XMLUpdater configurado para OPNsense.
func NewXMLUpdater(cfg config.ProbeLinkConfig, logger *log.Logger) *XMLUpdater {
	if logger == nil {
		logger = log.Default()
	}
	sw, _ := syslog.New(syslog.LOG_DAEMON|syslog.LOG_NOTICE, "probelink")
	u := &XMLUpdater{
		Config:    cfg,
		Logger:    logger,
		sysWriter: sw,
	}
	u.RunConfigctl = u.defaultRunConfigctl
	return u
}

func (u *XMLUpdater) logInfo(format string, args ...any) {
	u.Logger.Printf("[INFO] "+format, args...)
}

func (u *XMLUpdater) syslogAlert(msg string, warning bool) {
	if u.sysWriter == nil {
		return
	}
	if warning {
		_ = u.sysWriter.Warning(msg)
	} else {
		_ = u.sysWriter.Notice(msg)
	}
}

func (u *XMLUpdater) backupConfig() error {
	data, err := os.ReadFile(u.Config.ConfigXML)
	if err != nil {
		return err
	}
	return os.WriteFile(u.Config.ConfigXML+".backup_probelink", data, 0o640)
}

// writeConfigAtomic escreve o arquivo de forma atômica (temp + rename no mesmo diretório),
// preservando permissões e uid/gid originais (ex.: wwwonly:wheel 0640 no OPNsense).
func writeConfigAtomic(path string, data []byte) error {
	mode := os.FileMode(0o640)
	uid, gid := -1, -1
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			uid = int(sys.Uid)
			gid = int(sys.Gid)
		}
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config.xml.probelink.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return err
	}
	if uid >= 0 && gid >= 0 {
		_ = os.Chown(tmpPath, uid, gid)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (u *XMLUpdater) defaultRunConfigctl(args ...string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, u.Config.CmdConfigctl, args...)
	if err := cmd.Run(); err != nil {
		u.logInfo("Falha ao executar configctl %v: %v", args, err)
		return false
	}
	return true
}

func (u *XMLUpdater) invalidateCache() {
	u.cacheMu.Lock()
	u.xmlParsed = false
	u.xmlItems = nil
	u.xmlGroups = nil
	u.cacheMu.Unlock()
}

type textSpan struct {
	start int64
	end   int64
	text  string
}

type elemSpan struct {
	fullStart  int64 // início de '<tag...'
	fullEnd    int64 // fim após '</tag>' ou '/>'
	innerStart int64 // início do texto interno
	innerEnd   int64 // fim do texto interno
	text       string
}

type parsedGatewayItem struct {
	name      string
	hasPrio   bool
	prioSpan  textSpan
	endOffset int64 // offset do início de </gateway_item> (para inserir <priority> se ausente)
}

type parsedGroup struct {
	name      string
	hasUUID   bool
	items     []elemSpan       // tags <item>
	tierElems map[int]elemSpan // tags <item2>..<item5> (OPNsense 26.7+)
	endOffset int64            // offset do início de </gateway_group>
}

// isNewSchema retorna true se o <gateway_group> usa o modelo MVC do OPNsense 26.7+
// (<item> = Tier 1 em CSV, <item2>..<item5> = Tiers 2..5 em CSV).
func (g *parsedGroup) isNewSchema() bool {
	if len(g.tierElems) > 0 || g.hasUUID {
		return true
	}
	if len(g.items) == 1 && !strings.Contains(g.items[0].text, "|") {
		return true
	}
	return false
}

func parseTierTag(tag string) (int, bool) {
	switch tag {
	case "item2":
		return 2, true
	case "item3":
		return 3, true
	case "item4":
		return 4, true
	case "item5":
		return 5, true
	default:
		return 0, false
	}
}

func parseConfigXML(raw []byte) ([]parsedGatewayItem, []parsedGroup, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var gwItems []parsedGatewayItem
	var groups []parsedGroup

	var stack []string
	var curItem *parsedGatewayItem
	var curGroup *parsedGroup

	inItemName, inItemPrio := false, false
	inGrpName, inGrpItem := false, false
	inGrpTier := 0
	var elemStart, spanStart int64
	var buf strings.Builder

	for {
		tokStart := dec.InputOffset()
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		tokEnd := dec.InputOffset()

		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name.Local)
			if t.Name.Local == "gateway_item" {
				curItem = &parsedGatewayItem{}
			} else if curItem != nil && len(stack) >= 2 && stack[len(stack)-2] == "gateway_item" {
				switch t.Name.Local {
				case "name":
					inItemName = true
					buf.Reset()
				case "priority":
					inItemPrio = true
					spanStart = tokEnd
					buf.Reset()
				}
			} else if t.Name.Local == "gateway_group" {
				hasUUID := false
				for _, attr := range t.Attr {
					if attr.Name.Local == "uuid" && strings.TrimSpace(attr.Value) != "" {
						hasUUID = true
						break
					}
				}
				curGroup = &parsedGroup{
					hasUUID:   hasUUID,
					tierElems: make(map[int]elemSpan),
				}
			} else if curGroup != nil && len(stack) >= 2 && stack[len(stack)-2] == "gateway_group" {
				if t.Name.Local == "name" {
					inGrpName = true
					buf.Reset()
				} else if t.Name.Local == "item" {
					inGrpItem = true
					elemStart = tokStart
					spanStart = tokEnd
					buf.Reset()
				} else if tier, ok := parseTierTag(t.Name.Local); ok {
					inGrpTier = tier
					elemStart = tokStart
					spanStart = tokEnd
					buf.Reset()
				}
			}

		case xml.CharData:
			if inItemName || inItemPrio || inGrpName || inGrpItem || inGrpTier > 0 {
				buf.Write(t)
			}

		case xml.EndElement:
			if curItem != nil {
				if inItemName && t.Name.Local == "name" {
					curItem.name = strings.TrimSpace(buf.String())
					inItemName = false
				} else if inItemPrio && t.Name.Local == "priority" {
					curItem.hasPrio = true
					curItem.prioSpan = textSpan{start: spanStart, end: tokStart, text: buf.String()}
					inItemPrio = false
				} else if t.Name.Local == "gateway_item" {
					curItem.endOffset = tokStart
					gwItems = append(gwItems, *curItem)
					curItem = nil
				}
			}
			if curGroup != nil {
				if inGrpName && t.Name.Local == "name" {
					curGroup.name = strings.TrimSpace(buf.String())
					inGrpName = false
				} else if inGrpItem && t.Name.Local == "item" {
					curGroup.items = append(curGroup.items, elemSpan{
						fullStart:  elemStart,
						fullEnd:    tokEnd,
						innerStart: spanStart,
						innerEnd:   tokStart,
						text:       buf.String(),
					})
					inGrpItem = false
				} else if inGrpTier > 0 {
					if tier, ok := parseTierTag(t.Name.Local); ok && tier == inGrpTier {
						curGroup.tierElems[tier] = elemSpan{
							fullStart:  elemStart,
							fullEnd:    tokEnd,
							innerStart: spanStart,
							innerEnd:   tokStart,
							text:       buf.String(),
						}
						inGrpTier = 0
					}
				} else if t.Name.Local == "gateway_group" {
					curGroup.endOffset = tokStart
					groups = append(groups, *curGroup)
					curGroup = nil
				}
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}

	return gwItems, groups, nil
}

func (u *XMLUpdater) loadCached() ([]parsedGatewayItem, []parsedGroup, error) {
	st, err := os.Stat(u.Config.ConfigXML)
	if err != nil {
		return nil, nil, err
	}
	u.cacheMu.Lock()
	defer u.cacheMu.Unlock()
	if u.xmlParsed && st.ModTime().Equal(u.xmlModTime) && st.Size() == u.xmlSize {
		return u.xmlItems, u.xmlGroups, nil
	}
	raw, err := os.ReadFile(u.Config.ConfigXML)
	if err != nil {
		return nil, nil, err
	}
	items, groups, err := parseConfigXML(raw)
	if err != nil {
		return nil, nil, err
	}
	u.xmlModTime = st.ModTime()
	u.xmlSize = st.Size()
	u.xmlItems = items
	u.xmlGroups = groups
	u.xmlParsed = true
	return items, groups, nil
}

// GetCurrentGatewayFromXML retorna o gateway padrão ativo (menor prioridade != 255).
func (u *XMLUpdater) GetCurrentGatewayFromXML() string {
	items, _, err := u.loadCached()
	if err != nil {
		return ""
	}
	minPrio := 999
	active := ""
	for _, it := range items {
		if it.name == "" || !it.hasPrio {
			continue
		}
		prio, err := strconv.Atoi(strings.TrimSpace(it.prioSpan.text))
		if err != nil {
			prio = 255
		}
		if prio != 255 && prio < minPrio {
			minPrio = prio
			active = strings.ToUpper(it.name)
		}
	}
	return active
}

// parseGatewayNamesFromValue extrai nomes de gateways de um valor CSV ou legado "GW|tier".
func parseGatewayNamesFromValue(val string) []string {
	val = strings.TrimSpace(val)
	if val == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(val, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if idx := strings.IndexByte(part, '|'); idx >= 0 {
			part = strings.TrimSpace(part[:idx])
		}
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// GetCurrentGroupGatewayFromXML retorna o gateway ativo (Tier 1) de um <gateway_group>.
// Suporta tanto OPNsense 26.7+ (<item>GW_NAME</item>) quanto legado (<item>GW_NAME|1</item>).
func (u *XMLUpdater) GetCurrentGroupGatewayFromXML(groupName string) string {
	_, groups, err := u.loadCached()
	if err != nil {
		return ""
	}
	targetGroup := strings.ToUpper(strings.TrimSpace(groupName))
	for i := range groups {
		g := &groups[i]
		if strings.ToUpper(g.name) != targetGroup {
			continue
		}
		if g.isNewSchema() {
			for _, it := range g.items {
				names := parseGatewayNamesFromValue(it.text)
				if len(names) > 0 {
					return strings.ToUpper(names[0])
				}
			}
			return ""
		}
		for _, it := range g.items {
			parts := strings.Split(strings.TrimSpace(it.text), "|")
			if len(parts) >= 2 && strings.TrimSpace(parts[1]) == "1" {
				return strings.ToUpper(strings.TrimSpace(parts[0]))
			}
		}
		return ""
	}
	return ""
}

type byteReplacement struct {
	start int64
	end   int64
	raw   []byte
}

func applyReplacements(orig []byte, reps []byteReplacement) []byte {
	sorted := append([]byteReplacement(nil), reps...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].start < sorted[j].start
	})
	out := append([]byte(nil), orig...)
	for i := len(sorted) - 1; i >= 0; i-- {
		r := sorted[i]
		next := make([]byte, 0, len(out)-int(r.end-r.start)+len(r.raw))
		next = append(next, out[:r.start]...)
		next = append(next, r.raw...)
		next = append(next, out[r.end:]...)
		out = next
	}
	return out
}

func xmlTagBytes(tag, text string) []byte {
	if text == "" {
		return []byte("<" + tag + "/>")
	}
	var buf bytes.Buffer
	buf.WriteString("<" + tag + ">")
	_ = xml.EscapeText(&buf, []byte(text))
	buf.WriteString("</" + tag + ">")
	return buf.Bytes()
}

// UpdateDefaultGatewayPriorities reescreve <priority> dos <gateway_item> no /conf/config.xml
// e recarrega rotas via `configctl interface routes configure`.
func (u *XMLUpdater) UpdateDefaultGatewayPriorities(bestGWID string, ranked []logic.GatewayResult) bool {
	u.logInfo("update_default_gateway_priorities called: best=%s", bestGWID)
	if len(ranked) < 2 {
		u.logInfo("Monitoring single gateway: skipping XML priority updates.")
		return true
	}

	u.fileMu.Lock()
	raw, err := os.ReadFile(u.Config.ConfigXML)
	if err != nil {
		u.fileMu.Unlock()
		u.logInfo("ERROR: Could not read config.xml: %v", err)
		return false
	}
	items, _, err := parseConfigXML(raw)
	if err != nil || len(items) == 0 {
		u.fileMu.Unlock()
		u.logInfo("ERROR: No gateway items found in config.xml")
		return false
	}

	prioMap := make(map[string]int, len(ranked))
	for idx, r := range ranked {
		name := strings.ToUpper(strings.TrimSpace(r.Probe.GatewayName))
		if name != "" {
			prioMap[name] = idx + 1
		}
	}

	var reps []byteReplacement
	for _, it := range items {
		if it.name == "" {
			continue
		}
		currID := strings.ToUpper(it.name)
		newPrio, isCand := prioMap[currID]

		if !isCand {
			if it.hasPrio {
				if oldVal, err := strconv.Atoi(strings.TrimSpace(it.prioSpan.text)); err == nil && oldVal != 255 {
					u.logInfo("XML RESET Default: %s prio %d -> 255", currID, oldVal)
					u.syslogAlert(fmt.Sprintf("Default Link Failover: Gateway %s failed and was removed from active routing (priority 255)", currID), true)
					reps = append(reps, byteReplacement{start: it.prioSpan.start, end: it.prioSpan.end, raw: []byte("255")})
				}
			}
			continue
		}

		oldVal := 255
		if it.hasPrio {
			if v, err := strconv.Atoi(strings.TrimSpace(it.prioSpan.text)); err == nil {
				oldVal = v
			}
		}

		if oldVal != newPrio || !it.hasPrio {
			u.logInfo("XML UPDATE Default: %s prio %d -> %d", currID, oldVal, newPrio)
			if oldVal == 255 {
				u.syslogAlert(fmt.Sprintf("Default Link Recovery: Gateway %s is back online (priority %d)", currID, newPrio), false)
			} else {
				u.syslogAlert(fmt.Sprintf("Default Link Shift: Gateway %s priority changed from %d to %d", currID, oldVal, newPrio), false)
			}
			if it.hasPrio {
				reps = append(reps, byteReplacement{start: it.prioSpan.start, end: it.prioSpan.end, raw: []byte(strconv.Itoa(newPrio))})
			} else {
				reps = append(reps, byteReplacement{start: it.endOffset, end: it.endOffset, raw: []byte(fmt.Sprintf("<priority>%d</priority>", newPrio))})
			}
		}
	}

	if len(reps) == 0 {
		u.fileMu.Unlock()
		return true
	}

	out := applyReplacements(raw, reps)
	_ = u.backupConfig()
	if err := writeConfigAtomic(u.Config.ConfigXML, out); err != nil {
		u.fileMu.Unlock()
		u.logInfo("ERROR: failed to write config.xml: %v", err)
		return false
	}
	u.invalidateCache()
	u.fileMu.Unlock()

	if u.RunConfigctl("interface", "routes", "configure") {
		return true
	}
	return u.RunConfigctl("service", "reload", "routing")
}

// UpdateGatewayGroupTiers reescreve os tiers (1=vencedor, 2=backups) de um <gateway_group>
// e dispara `configctl filter reload`.
// Suporta automaticamente o schema OPNsense 26.7+ (<item> + <item2>..<item5> CSV) e o legado (<item>GW|tier</item>).
func (u *XMLUpdater) UpdateGatewayGroupTiers(bestGWID, groupName string, ranked []logic.GatewayResult) bool {
	u.logInfo("update_gateway_group_tiers called: best=%s, group=%s", bestGWID, groupName)
	if len(ranked) < 2 {
		u.logInfo("Group %s has a single probe: skipping XML tier updates.", groupName)
		return true
	}

	u.fileMu.Lock()
	raw, err := os.ReadFile(u.Config.ConfigXML)
	if err != nil {
		u.fileMu.Unlock()
		u.logInfo("ERROR: Could not read config.xml: %v", err)
		return false
	}
	_, groups, err := parseConfigXML(raw)
	if err != nil {
		u.fileMu.Unlock()
		u.logInfo("ERROR: Could not parse config.xml: %v", err)
		return false
	}

	targetGroup := strings.ToUpper(strings.TrimSpace(groupName))
	var found *parsedGroup
	for i := range groups {
		if strings.ToUpper(groups[i].name) == targetGroup {
			found = &groups[i]
			break
		}
	}
	if found == nil {
		u.fileMu.Unlock()
		u.logInfo("ERROR: Group %s not found in XML", targetGroup)
		return false
	}

	var reps []byteReplacement
	if found.isNewSchema() {
		reps = u.buildNewSchemaGroupReplacements(found, bestGWID, groupName, ranked)
	} else {
		reps = u.buildLegacyGroupReplacements(found, bestGWID, groupName, ranked)
	}

	if len(reps) == 0 {
		u.fileMu.Unlock()
		return true
	}

	out := applyReplacements(raw, reps)
	_ = u.backupConfig()
	if err := writeConfigAtomic(u.Config.ConfigXML, out); err != nil {
		u.fileMu.Unlock()
		u.logInfo("ERROR: failed to write config.xml: %v", err)
		return false
	}
	u.invalidateCache()
	u.fileMu.Unlock()
	return u.RunConfigctl("filter", "reload")
}

// buildNewSchemaGroupReplacements gera substituições para o formato OPNsense 26.7+:
//   - <item>: apenas o gateway vencedor (Tier 1, sem "|1")
//   - <item2>: demais gateways em CSV (Tier 2)
//   - <item3>..<item5>: remove qualquer gateway que foi promovido para Tier 1/2 para evitar duplicatas
func (u *XMLUpdater) buildNewSchemaGroupReplacements(found *parsedGroup, bestGWID, groupName string, ranked []logic.GatewayResult) []byteReplacement {
	targetBestUpper := strings.ToUpper(strings.TrimSpace(bestGWID))
	winnerName := strings.TrimSpace(bestGWID)
	for _, r := range ranked {
		name := strings.TrimSpace(r.Probe.GatewayName)
		if strings.ToUpper(name) == targetBestUpper {
			winnerName = name
			break
		}
	}

	// Coleta gateways de Tier 2: todos de ranked (exceto o vencedor), preservando ordem,
	// mais quaisquer outros que estavam em <item> ou <item2> (evitando perda silenciosa).
	seen := map[string]bool{targetBestUpper: true}
	var tier2 []string
	addTier2 := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		upper := strings.ToUpper(name)
		if seen[upper] {
			return
		}
		seen[upper] = true
		tier2 = append(tier2, name)
	}

	for _, r := range ranked {
		addTier2(r.Probe.GatewayName)
	}
	for _, it := range found.items {
		for _, n := range parseGatewayNamesFromValue(it.text) {
			addTier2(n)
		}
	}
	if t2, ok := found.tierElems[2]; ok {
		for _, n := range parseGatewayNamesFromValue(t2.text) {
			addTier2(n)
		}
	}

	newTier1Str := winnerName
	newTier2Str := strings.Join(tier2, ",")

	var reps []byteReplacement

	// 1. Atualiza <item> (Tier 1)
	if len(found.items) > 0 {
		first := found.items[0]
		if strings.TrimSpace(first.text) != newTier1Str {
			u.logInfo("XML UPDATE Group %s (26.7+): Tier 1 %q -> %q", groupName, strings.TrimSpace(first.text), newTier1Str)
			u.syslogAlert(fmt.Sprintf("Gateway Group '%s' Shift: active Tier 1 gateway changed to %s", groupName, newTier1Str), false)
			reps = append(reps, byteReplacement{
				start: first.fullStart,
				end:   first.fullEnd,
				raw:   xmlTagBytes("item", newTier1Str),
			})
		}
		// Remove eventuais <item> extras legados dentro de um grupo já no schema novo
		for _, extra := range found.items[1:] {
			reps = append(reps, byteReplacement{start: extra.fullStart, end: extra.fullEnd, raw: nil})
		}
	} else {
		u.logInfo("XML UPDATE Group %s (26.7+): inserting Tier 1 %q", groupName, newTier1Str)
		reps = append(reps, byteReplacement{
			start: found.endOffset,
			end:   found.endOffset,
			raw:   append(xmlTagBytes("item", newTier1Str), '\n'),
		})
	}

	// 2. Atualiza <item2> (Tier 2)
	if t2, ok := found.tierElems[2]; ok {
		if strings.TrimSpace(t2.text) != newTier2Str {
			u.logInfo("XML UPDATE Group %s (26.7+): Tier 2 %q -> %q", groupName, strings.TrimSpace(t2.text), newTier2Str)
			reps = append(reps, byteReplacement{
				start: t2.fullStart,
				end:   t2.fullEnd,
				raw:   xmlTagBytes("item2", newTier2Str),
			})
		}
	} else if newTier2Str != "" {
		u.logInfo("XML UPDATE Group %s (26.7+): inserting Tier 2 %q", groupName, newTier2Str)
		reps = append(reps, byteReplacement{
			start: found.endOffset,
			end:   found.endOffset,
			raw:   append(xmlTagBytes("item2", newTier2Str), '\n'),
		})
	}

	// 3. Remove duplicatas de <item3>..<item5> (se algum gateway estiver em Tier 1 ou Tier 2)
	for tier := 3; tier <= 5; tier++ {
		elem, ok := found.tierElems[tier]
		if !ok {
			continue
		}
		existing := parseGatewayNamesFromValue(elem.text)
		if len(existing) == 0 {
			continue
		}
		var kept []string
		for _, n := range existing {
			if !seen[strings.ToUpper(n)] {
				kept = append(kept, n)
			}
		}
		newVal := strings.Join(kept, ",")
		if newVal != strings.TrimSpace(elem.text) {
			tag := fmt.Sprintf("item%d", tier)
			reps = append(reps, byteReplacement{
				start: elem.fullStart,
				end:   elem.fullEnd,
				raw:   xmlTagBytes(tag, newVal),
			})
		}
	}

	return reps
}

func (u *XMLUpdater) buildLegacyGroupReplacements(found *parsedGroup, bestGWID, groupName string, ranked []logic.GatewayResult) []byteReplacement {
	targetBest := strings.ToUpper(strings.TrimSpace(bestGWID))
	tierMap := make(map[string]int, len(ranked))
	for _, r := range ranked {
		gwName := strings.ToUpper(strings.TrimSpace(r.Probe.GatewayName))
		if gwName != "" {
			if gwName == targetBest {
				tierMap[gwName] = 1
			} else {
				tierMap[gwName] = 2
			}
		}
	}

	var reps []byteReplacement
	for _, it := range found.items {
		if strings.TrimSpace(it.text) == "" {
			continue
		}
		parts := strings.Split(it.text, "|")
		if len(parts) == 0 {
			continue
		}
		currID := strings.ToUpper(strings.TrimSpace(parts[0]))
		oldTier := 1
		if len(parts) > 1 {
			if v, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil {
				oldTier = v
			}
		}

		newTier, monitored := tierMap[currID]
		if !monitored {
			if oldTier != 2 {
				u.logInfo("XML RESET Group %s: %s tier %d -> 2 (removed from group)", groupName, currID, oldTier)
				u.syslogAlert(fmt.Sprintf("Gateway Group '%s' Failover: Gateway %s failed and was demoted to tier 2", groupName, currID), true)
				for len(parts) < 2 {
					parts = append(parts, "2")
				}
				parts[1] = "2"
				var esc bytes.Buffer
				_ = xml.EscapeText(&esc, []byte(strings.Join(parts, "|")))
				reps = append(reps, byteReplacement{start: it.innerStart, end: it.innerEnd, raw: esc.Bytes()})
			}
			continue
		}

		if oldTier != newTier {
			u.logInfo("XML UPDATE Group %s: %s tier %d -> %d", groupName, currID, oldTier, newTier)
			if oldTier == 2 && newTier == 1 {
				u.syslogAlert(fmt.Sprintf("Gateway Group '%s' Recovery: Gateway %s is back online (tier %d)", groupName, currID, newTier), false)
			} else {
				u.syslogAlert(fmt.Sprintf("Gateway Group '%s' Shift: Gateway %s tier changed from %d to %d", groupName, currID, oldTier, newTier), false)
			}
			for len(parts) < 2 {
				parts = append(parts, strconv.Itoa(newTier))
			}
			parts[1] = strconv.Itoa(newTier)
			var esc bytes.Buffer
			_ = xml.EscapeText(&esc, []byte(strings.Join(parts, "|")))
			reps = append(reps, byteReplacement{start: it.innerStart, end: it.innerEnd, raw: esc.Bytes()})
		}
	}
	return reps
}
