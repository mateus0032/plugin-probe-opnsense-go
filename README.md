# Probe Link para OPNsense — Versão Go (`probelinkd`)

Daemon de monitoramento avançado e failover inteligente para **OPNsense** (Default Link e Gateway Groups), escrito em **Go** (binário único estático `CGO_ENABLED=0` com SQLite pure-Go via `modernc.org/sqlite`), mantendo o frontend nativo Phalcon MVC e os widgets de Dashboard do OPNsense.

## Principais recursos

- **Binário único estático (`probelinkd`):** leve, baixo consumo de RAM e sem dependência de módulos Python externos.
- **Motor de alta performance:**
  - **Pool de sockets ICMP persistentes** por interface (sem abrir/fechar socket a cada ciclo).
  - **Janela deslizante (ring buffer de 20 amostras)** com cálculo de perda, latência média, **P95** e **Jitter (RFC 3550)**.
  - **Quórum multi-alvo:** evita failover falso se apenas 1 alvo externo cair ou bloquear sondas.
  - **Listener `PF_ROUTE` do kernel FreeBSD:** detecta cabo desconectado (`no carrier`) ou mudança de IP em milissegundos e acorda os monitores imediatamente.
  - **Goroutines independentes** para o **Default Link** (`def_*`) e cada **Gateway Group** (`grp_*`), com escrita em lote (batch) no SQLite.
  - **Histerese assimétrica:** failover rápido (`fail_count`) e retorno estável ao link principal (`recover_count`), evitando *flapping*.
  - **Cache de `/conf/config.xml` por `mtime`:** zero I/O de leitura XML quando a configuração não mudou.
- **Integração nativa com o OPNsense:**
  - Configuração salva em `/conf/config.xml` (`//OPNsense/ProbeLink`), telemetria em `/var/db/probelink.sqlite`.
  - Reload nativo via `/usr/local/sbin/configctl` (`interface routes configure` / `filter reload`) e registro no Service Manager (`plugins.inc.d/probelink.inc`).

---

## Screenshots

<!-- Adicione suas imagens na pasta screenshots/ e descomente/ajuste os links abaixo -->
<!--
![Status](screenshots/status.png)
![Configurações](screenshots/settings.png)
![Gráficos](screenshots/graphics.png)
-->

---

## Recomendações de Configuração

### 1. Intervalo de verificação, `fail_count` e `recover_count`

Para a maioria dos cenários, o ponto ideal é **`3` a `5` segundos**:

| Tipo de monitoramento / método | Intervalo recomendado | `fail_count` | `recover_count` | Tempo estimado de failover |
|---|---|---|---|---|
| **ICMP (Uso geral — padrão recomendado)** | **`3` a `5s`** | `3` | `5` | ~9 a 15s |
| **ICMP (Crítico: VoIP, Teams, VPN)** | **`2` a `3s`** | `3` | `6` | ~6 a 9s |
| **TCP Connect / DNS** | **`5s`** | `3` | `5` | ~15s |
| **HTTP / HTTPS (sites e sistemas web)** | **`5` a `10s`** | `3` | `5` | ~15 a 30s |

**Por que evitar `1s` no dia a dia?**
- **Queda física já é instantânea:** o listener `PF_ROUTE` detecta `no carrier` / interface fora em **milissegundos**, sem depender do intervalo de verificação.
- **Evita *rate-limit*:** provedores e servidores externos (especialmente em TCP/HTTPS) podem descartar conexões muito frequentes e gerar falsos positivos.
- **Menos I/O de disco:** intervalos de `3` a `5s` reduzem o desgaste em SSD/eMMC mantendo gráficos detalhados.

### 2. Exemplos de alvos recomendados (aproveitando o Quórum)

Configure **2 ou 3 alvos** por grupo para que o quórum ignore quedas isoladas de um único destino externo:

- **Internet geral (mais leve e confiável):**
  - `1.1.1.1` — `ICMP (Ping)`
  - `8.8.8.8` — `ICMP (Ping)`
  - `9.9.9.9` — `ICMP (Ping)` *(opcional, fecha quórum 2 de 3)*
- **WhatsApp Web (evite ICMP — a borda da Meta costuma descartar ping):**
  - `web.whatsapp.com` — `TCP Connect` — Porta `443` *(recomendado: mede handshake TCP limpo sem bloqueio de WAF)*
  - `g.whatsapp.net` — `TCP Connect` — Porta `443` *(ou `5222`)*
  - *Alternativa HTTPS:* `web.whatsapp.com` — `HTTPS` — Caminho `/` (use `lat_threshold` entre `100–150 ms` e intervalo `5–10s`, pois inclui handshake TLS + resposta HTTP).
- **Resolução DNS:**
  - `1.1.1.1` — `DNS Query` — Porta `53` — Consulta `www.google.com`
  - `8.8.8.8` — `DNS Query` — Porta `53` — Consulta `www.google.com`

---

## Compilação e Empacotamento (macOS / Linux)

```sh
# Rodar todos os testes unitários (com detector de race condition)
make test

# Compilar e gerar tarball pronto para OPNsense amd64 (x86_64)
make package

# Compilar e gerar tarball para ARM64
make package-arm64
```

Saída gerada: `dist/opnsense-probelink-freebsd-amd64.tar.gz` (ou `arm64`).

## Instalação no OPNsense

1. **Enviar o pacote para o OPNsense:**
   ```sh
   scp -P 22123 dist/opnsense-probelink-freebsd-amd64.tar.gz dev@192.168.0.111:/tmp/
   ```
2. **Extrair e instalar via SSH (com `sudo`):**
   ```sh
   ssh -t -p 22123 dev@192.168.0.111 'rm -rf /tmp/probelink-opn-go && mkdir -p /tmp/probelink-opn-go && tar -xzf /tmp/opnsense-probelink-freebsd-amd64.tar.gz -C /tmp/probelink-opn-go && sudo sh /tmp/probelink-opn-go/scripts/install-opnsense.sh'
   ```
   *(Substitui automaticamente a versão Python antiga, preservando `/conf/config.xml` e `/var/db/probelink.sqlite`.)*

3. Acesse na WebGUI do OPNsense: **Monitoramento > ProbeLink**.

## Desinstalação

```sh
sudo sh /tmp/probelink-opn-go/scripts/uninstall-opnsense.sh
```
