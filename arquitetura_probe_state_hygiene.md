# Arquitetura e Plano de Implementação: State Hygiene & Simetria no `plugin-probe-opnsense-go`

Este documento define a arquitetura técnica e o plano de implementação em fases para evoluir o **`plugin-probe-opnsense-go`** com:

1. **Detecção e limpeza cirúrgica de *Stale States*** no `pf` (FreeBSD / OPNsense 26.x+);
2. **Failback controlado com *Hold-Down*** e drenagem seletiva (UDP-only ou TCP+UDP) de links de backup (ex.: Starlink);
3. **Watchdog contínuo** de estados presos em túneis `DOWN` ou de backup;
4. **Auditoria automática de simetria** (SNAT, `reply-to`, Pinning e Anti-Leak).

---

## 1. Visão Geral da Arquitetura

```mermaid
flowchart TD
    A["Motor de Probe (SLA: Latência / Perda / Jitter)"] --> B["FSM de Link (HEALTHY / DEGRADED / DOWN / RECOVERING)"]
    B -->|"Transição para DOWN/DEGRADED"| C["Action: Failover State Kill (Túnel degradado)"]
    B -->|"Hold-Down concluído -> HEALTHY"| D["Action: Failback Drain (Túnel backup: UDP ou ALL)"]
    E["Watchdog Periódico (30s)"] --> F["PF State Parser (pfctl -vvss)"]
    C --> F
    D --> F
    F --> G["Safety Filter (Whitelist: Probe, WG UDP, Mgmt)"]
    G --> H{"Modo Dry-Run?"}
    H -->|"Sim"| I["Log / Métrica na WebGUI"]
    H -->|"Não"| J["PF Killer (pfctl -k id -k <id> / pfctl -k <ip>)"]
    K["Auditoria de Simetria (5 min / sob demanda)"] --> L["Checa config.xml + ifconfig + pfctl -sn/-sr"]
    L --> I
```

### Princípios de Design
- **Zero dependências externas (`CGO_ENABLED=0`)**: comunicação direta com utilitários nativos do FreeBSD (`pfctl`, `ifconfig`) e leitura de `/conf/config.xml`.
- **Cirúrgico, nunca global**: **nunca** executar `pfctl -F states`. Encerrar exclusivamente estados vinculados ao túnel afetado.
- **Seguro por padrão**: suporte a `dry_run` para validar em produção antes de ativar o encerramento real, além de *whitelist* fixa para nunca derrubar o próprio túnel WireGuard nem o tráfego de probe.

---

## 2. Máquina de Estados (FSM) com *Hold-Down*

Para evitar *flapping* (especialmente em links **Starlink** com micro-oscilações de 1–3s), a troca de estado e a limpeza de sessões seguem uma FSM com histerese:

```mermaid
stateDiagram-v2
    [*] --> HEALTHY
    HEALTHY --> DEGRADED: "SLA violado N ciclos seguidos"
    HEALTHY --> DOWN: "Perda 100% N ciclos seguidos"
    DEGRADED --> DOWN: "Perda 100%"
    DEGRADED --> RECOVERING: "SLA normalizado"
    DOWN --> RECOVERING: "Link voltou a responder"
    RECOVERING --> DEGRADED: "Nova falha durante Hold-Down"
    RECOVERING --> DOWN: "Queda durante Hold-Down"
    RECOVERING --> HEALTHY: "Estável por Hold-Down (ex.: 60s-120s)"
```

### Gatilhos de Limpeza de Estados
| Evento | Ação Padrão | Objetivo |
| :--- | :--- | :--- |
| `HEALTHY → DOWN` ou `DEGRADED` | **Failover Kill** no túnel que caiu/degradou | Matar imediatamente sessões presas no túnel ruim para forçar reconexão pelo túnel backup. |
| `RECOVERING → HEALTHY` (no link Tier 1) | **Failback Drain** no túnel de backup (`none` \| `udp_only` \| `all`) | Puxar sessões persistentes (ex.: VoIP SIP/RTP) de volta da Starlink para a Fibra sem derrubar conexões durante oscilações curtas. |
| **Watchdog (a cada 30s)** | Detecta estados ativos em túnel `DOWN` ou estados UDP antigos no backup com Tier 1 `HEALTHY` há > 2 min | Garantir que nenhum *stale state* sobreviva mesmo após reinícios ou eventos externos. |

---

## 3. Parser e Limpeza Cirúrgica do `pf` (`internal/pfstate`)

### Formato do `pfctl -vvss` no FreeBSD 14 / OPNsense 26.x
Cada estado no `pfctl -vvss` ocupa 3 linhas estruturadas:

```text
wg0 udp 10.250.0.2:51420 (192.168.10.50:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:12:45, expires in 00:00:58, 1520:1498 pkts, 412000:398000 bytes, rule 142
   id: 0100000067a1b2c3 creatorid: 9f8e7d6c gateway: 10.250.0.1
```

O parser em Go extrai uma struct estruturada:

```go
type PFState struct {
    ID          string        // ex: "0100000067a1b2c3"
    CreatorID   string        // ex: "9f8e7d6c"
    Interface   string        // ex: "wg0", "all"
    Protocol    string        // "tcp", "udp", "icmp"
    SrcIP       net.IP        // IP pós-NAT (ex: 10.250.0.2)
    SrcPort     uint16
    OrigSrcIP   net.IP        // IP real da LAN dentro de (...) se houver SNAT
    OrigSrcPort uint16
    DstIP       net.IP
    DstPort     uint16
    Gateway     net.IP        // campo "gateway:" se presente
    StateDesc   string        // ex: "ESTABLISHED:ESTABLISHED", "MULTIPLE:MULTIPLE"
    Age         time.Duration
    PktsIn      uint64
    PktsOut     uint64
}
```

### Regras de Filtragem e Segurança (*Safety Filter*)
Antes de executar qualquer kill, o filtro aplica **regras obrigatórias de proteção**:
1. **Nunca matar tráfego de controle do próprio túnel/probe:**
   - Ignorar `icmp` cujo destino seja o IP remoto do `/30` monitorado pelo Probe.
   - Ignorar estados nas interfaces WAN (o filtro atua apenas em estados cuja `Interface == wgX`, `SrcIP == localWgIP`, ou `Gateway == remoteWgIP`).
2. **Seleção por Política:**
   - **Failover Kill (`DOWN`/`DEGRADED`):** seleciona `tcp` + `udp` associados ao `wgX` degradado.
   - **Failback Drain (`udp_only`):** seleciona apenas `udp` no túnel de backup (ideal para VoIP SIP/5060, RTP, VPNs aninhadas, sem derrubar transferências TCP/RDP em andamento).
   - **Failback Drain (`all`):** seleciona `tcp` + `udp` no túnel de backup.
3. **Execução do Kill:**
   - **Via ID exato (preferencial):** `pfctl -k id -k <state.ID>` — permite logar exatamente quais sessões foram encerradas (`OrigSrcIP -> DstIP:DstPort [proto] via wgX`) e respeitar políticas por protocolo (`udp_only`).
   - **Fallback em lote (em queda total com milhares de estados):** `pfctl -k <localWgIP>` quando o volume de estados ultrapassar um limite configurável (ex.: > 500 estados simultâneos no túnel caído).
4. **Cooldown de proteção:** impedir que o mesmo túnel receba mais de 1 rajada de kill em menos de `N` segundos (ex.: `15s`) em caso de *flapping* extremo.

---

## 4. Auditoria Automática de Simetria (`internal/symmetry`)

Para evitar que erros humanos futuros reintroduzam assimetria no firewall, um módulo de auditoria roda periodicamente (ex.: a cada 5 min ou sob demanda na WebGUI) e verifica **4 invariantes**:

| Check | Fonte de Dados | O que valida | Severidade |
| :--- | :--- | :--- | :---: |
| **1. Cobertura de SNAT** | `/conf/config.xml` + `ifconfig` + `pfctl -sn` | Se **todas** as sub-redes LAN/VLAN ativas estão cobertas pela regra de Outbound NAT (`SNAT - TUNEIS WG`) em cada interface `wgX`. | `ERROR` |
| **2. `reply-to` por `optN`** | `pfctl -sr` | Se cada túnel `wgX` atribuído possui regra de entrada explícita com `reply-to (<wgX> <remote_gw>)` (e alerta se o tráfego depender apenas da aba de grupo `WireGuard`). | `ERROR` |
| **3. Pinning + Anti-Leak na WAN** | `pfctl -sr` | Se cada túnel `wgX` possui regra `route-to` (Pinning) + `block` (Anti-Leak) na WAN física correspondente. | `WARN` |
| **4. Vazamento de Túnel** | `wg show` + `pfctl -vvss` | Se o endpoint/estado UDP do `wgX` está saindo realmente pela WAN física esperada (e não vazando pela Starlink). | `ERROR` |

> [!TIP]
> O check #1 (Cobertura de SNAT) evita o erro mais comum em produção: um administrador cria uma **VLAN nova** no OPNsense e esquece de adicioná-la ao alias/regra de SNAT dos túneis, gerando assimetria silenciosa apenas para aquela VLAN.

---

## 5. Estrutura de Pacotes Sugerida (Go)

```text
plugin-probe-opnsense-go/
├── internal/
│   ├── pfstate/
│   │   ├── parser.go        # Parser de `pfctl -vvss`
│   │   ├── parser_test.go   # Testes unitários com dumps reais do FreeBSD 14
│   │   ├── filter.go        # Whitelist + seleção por túnel/protocolo/idade
│   │   └── killer.go        # Execução de `pfctl -k id -k` / `-k <ip>` + dry-run + cooldown
│   ├── failover/
│   │   ├── fsm.go           # Máquina de estados (HEALTHY/DEGRADED/DOWN/RECOVERING)
│   │   ├── policy.go        # Políticas de Failover Kill e Failback Drain
│   │   └── fsm_test.go      # Testes de histerese, hold-down e anti-flapping
│   ├── watchdog/
│   │   └── scanner.go       # Varredura periódica de stale states em túneis DOWN/BACKUP
│   └── symmetry/
│       ├── auditor.go       # Checks de SNAT, reply-to, Pinning/Anti-Leak e vazamento
│       └── auditor_test.go
```

### Parâmetros Configuráveis (WebGUI / JSON de Config)
```json
{
  "state_hygiene": {
    "enabled": true,
    "dry_run": true,
    "kill_on_failover": true,
    "failback_hold_down_sec": 90,
    "failback_drain_mode": "udp_only",
    "kill_cooldown_sec": 15,
    "watchdog_interval_sec": 30,
    "watchdog_auto_clean": false,
    "protected_ports": [51820, 51821]
  },
  "symmetry_audit": {
    "enabled": true,
    "interval_sec": 300
  }
}
```

---

## 6. Plano de Implementação em Fases

### Fase 1 — Parser `pfctl -vvss` + Modo Observação (`dry_run`)
- Implementar `internal/pfstate/parser.go` e `filter.go` com testes unitários usando saídas reais de `pfctl -vvss` coletadas do seu OPNsense 26.x.
- Implementar o `watchdog/scanner.go` rodando **apenas em leitura** (somente log e contador na UI).
- **Critério de conclusão:** simular queda de 1 túnel em laboratório e confirmar que o Probe identifica exatamente os *stale states* do túnel caído sem falsos positivos.

### Fase 2 — FSM com *Hold-Down* + Failover Kill Cirúrgico
- Implementar `internal/failover/fsm.go` com timers de degradação e *hold-down* de recuperação.
- Conectar a transição `HEALTHY → DOWN/DEGRADED` ao `pfstate/killer.go` (inicialmente com `dry_run: true`, depois `false`).
- **Critério de conclusão:** com chamada VoIP/ping/sessão TCP ativa passando pela Fibra (`wg0`), simular perda de 20% ou queda da Fibra e validar virada imediata para a Starlink (`wg1`) sem sessões presas.

### Fase 3 — Failback Controlado (`udp_only` / `all`)
- Ativar drenagem do túnel backup após conclusão do `failback_hold_down_sec`.
- Validar que sessões UDP (VoIP/SIP) retornam automaticamente para a Fibra assim que ela estabiliza, sem causar *flapping* em quedas breves.
- **Critério de conclusão:** restaurar a Fibra, aguardar o *hold-down* e verificar via `pfctl -vvss` que o tráfego UDP migrou de `wg1` para `wg0`.

### Fase 4 — Auditoria Automática de Simetria
- Implementar `internal/symmetry/auditor.go` validando SNAT (todas as VLANs), `reply-to` por `optN`, Pinning e Anti-Leak.
- Expor o relatório na aba de Status da WebGUI do `plugin-probe-opnsense-go`.
- **Critério de conclusão:** criar propositalmente uma VLAN de teste fora do SNAT e confirmar que o auditor dispara alerta `ERROR` identificando a sub-rede faltante.

### Fase 5 — Interface WebGUI e Telemetria
- Adicionar os controles de configuração (`dry_run`, `failback_hold_down_sec`, `failback_drain_mode`, `watchdog_auto_clean`) na WebGUI MVC do plugin.
- Exibir histórico recente de kills executados (timestamp, túnel, quantidade de estados encerrados, motivo: failover/failback/watchdog).
