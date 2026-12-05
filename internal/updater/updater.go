// Package updater gerencia modificações cirúrgicas em /conf/config.xml do OPNsense:
//   - Default Link: reescreve <priority> em <gateway_item> e dispara `configctl interface routes configure`
//   - Gateway Groups: reescreve tiers (1/2) em <gateway_group>/<item> e dispara `configctl filter reload`
//
// Usa substituição cirúrgica por offset para manter 100% do restante de /conf/config.xml intacto.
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
	"strconv"
	"strings"
	"sync"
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
	return os.WriteFile(u.Config.ConfigXML+".backup_probelink", data, 0o600)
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

type parsedGatewayItem struct {
	name      string
	hasPrio   bool
	prioSpan  textSpan
	endOffset int64 // offset do início de </gateway_item> (para inserir <priority> se ausente)
}

type parsedGroup struct {
	name  string
	items []textSpan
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
	var spanStart int64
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
					spanStart = dec.InputOffset()
					buf.Reset()
				}
			} else if t.Name.Local == "gateway_group" {
				curGroup = &parsedGroup{}
			} else if curGroup != nil && len(stack) >= 2 && stack[len(stack)-2] == "gateway_group" {
				switch t.Name.Local {
				case "name":
					inGrpName = true
					buf.Reset()
				case "item":
					inGrpItem = true
					spanStart = dec.InputOffset()
					buf.Reset()
				}
			}

		case xml.CharData:
			if inItemName || inItemPrio || inGrpName || inGrpItem {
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
					curGroup.items = append(curGroup.items, textSpan{start: spanStart, end: tokStart, text: buf.String()})
					inGrpItem = false
				} else if t.Name.Local == "gateway_group" {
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

type byteReplacement struct {
	start int64
	end   int64
	raw   []byte
}

func applyReplacements(orig []byte, reps []byteReplacement) []byte {
	out := append([]byte(nil), orig...)
	for i := len(reps) - 1; i >= 0; i-- {
		r := reps[i]
		next := make([]byte, 0, len(out)-int(r.end-r.start)+len(r.raw))
		next = append(next, out[:r.start]...)
		next = append(next, r.raw...)
		next = append(next, out[r.end:]...)
		out = next
	}
	return out
}

// UpdateDefaultGatewayPriorities reescreve <priority> dos <gateway_item> no /conf/config.xml
// e recarrega rotas via `configctl interface routes configure`.
func (u *XMLUpdater) UpdateDefaultGatewayPriorities(bestGWID string, ranked []logic.GatewayResult) bool {
	u.logInfo("update_default_gateway_priorities called: best=%s", bestGWID)
	if len(ranked) < 2 {
		u.logInfo("Monitoring single gateway: skipping XML priority updates.")
		return true
	}

	raw, err := os.ReadFile(u.Config.ConfigXML)
	if err != nil {
		u.logInfo("ERROR: Could not read config.xml: %v", err)
		return false
	}
	items, _, err := parseConfigXML(raw)
	if err != nil || len(items) == 0 {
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
		return true
	}

	out := applyReplacements(raw, reps)
	_ = u.backupConfig()
	if err := os.WriteFile(u.Config.ConfigXML, out, 0o644); err != nil {
		u.logInfo("ERROR: failed to write config.xml: %v", err)
		return false
	}
	u.invalidateCache()

	if u.RunConfigctl("interface", "routes", "configure") {
		return true
	}
	return u.RunConfigctl("service", "reload", "routing")
}

// UpdateGatewayGroupTiers reescreve os tiers (1=vencedor, 2=backups) de um <gateway_group>
// e dispara `configctl filter reload`.
func (u *XMLUpdater) UpdateGatewayGroupTiers(bestGWID, groupName string, ranked []logic.GatewayResult) bool {
	u.logInfo("update_gateway_group_tiers called: best=%s, group=%s", bestGWID, groupName)
	if len(ranked) < 2 {
		u.logInfo("Group %s has a single probe: skipping XML tier updates.", groupName)
		return true
	}

	raw, err := os.ReadFile(u.Config.ConfigXML)
	if err != nil {
		u.logInfo("ERROR: Could not read config.xml: %v", err)
		return false
	}
	_, groups, err := parseConfigXML(raw)
	if err != nil {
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
		u.logInfo("ERROR: Group %s not found in XML", targetGroup)
		return false
	}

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
				reps = append(reps, byteReplacement{start: it.start, end: it.end, raw: esc.Bytes()})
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
			reps = append(reps, byteReplacement{start: it.start, end: it.end, raw: esc.Bytes()})
		}
	}

	if len(reps) == 0 {
		return true
	}

	out := applyReplacements(raw, reps)
	_ = u.backupConfig()
	if err := os.WriteFile(u.Config.ConfigXML, out, 0o644); err != nil {
		u.logInfo("ERROR: failed to write config.xml: %v", err)
		return false
	}
	u.invalidateCache()
	return u.RunConfigctl("filter", "reload")
}
