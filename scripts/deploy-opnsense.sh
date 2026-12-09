#!/usr/bin/env bash
# Script de deploy/atualizacao remota do ProbeLink Go para OPNsense.
# Pode ser executado de qualquer diretorio (inclusive via symlink em /usr/local/bin).
set -euo pipefail

# Resolve o diretorio real do projeto mesmo quando chamado por symlink.
SOURCE="${BASH_SOURCE[0]}"
while [ -L "$SOURCE" ]; do
  DIR="$(cd -P "$(dirname "$SOURCE")" >/dev/null 2>&1 && pwd)"
  SOURCE="$(readlink "$SOURCE")"
  [[ "$SOURCE" != /* ]] && SOURCE="$DIR/$SOURCE"
done
SCRIPT_DIR="$(cd -P "$(dirname "$SOURCE")" >/dev/null 2>&1 && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

SSH_PORT="22"
ARCH="amd64"
DO_BUILD=0
FOLLOW_LOGS=0
TARGET="${PROBELINK_FW:-}"

usage() {
  cat <<EOF
Uso: $(basename "$0") [opcoes] [usuario@]IP_DO_FIREWALL

Opcoes:
  -p, --port PORT   Porta SSH do OPNsense (padrao: 22)
  -b, --build       Recompila 'make package' antes de enviar
      --arm64       Usa pacote FreeBSD arm64 em vez de amd64
  -l, --logs        Acompanha /var/log/monitor_link.log apos atualizar
  -h, --help        Mostra esta ajuda

Exemplos:
  $(basename "$0") 192.168.1.1
  $(basename "$0") -p 2222 -b -l root@10.0.0.1
  PROBELINK_FW=root@192.168.1.1 $(basename "$0") --logs
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -p|--port)
      SSH_PORT="${2:-}"
      shift 2
      ;;
    -b|--build)
      DO_BUILD=1
      shift
      ;;
    --arm64)
      ARCH="arm64"
      shift
      ;;
    -l|--logs)
      FOLLOW_LOGS=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    -*)
      echo "Opcao desconhecida: $1" >&2
      usage >&2
      exit 1
      ;;
    *)
      TARGET="$1"
      shift
      ;;
  esac
done

if [[ -z "$TARGET" ]]; then
  read -r -p "IP ou usuario@IP do OPNsense (ex: 192.168.1.1): " TARGET
fi

if [[ -z "$TARGET" ]]; then
  echo "Erro: destino nao informado." >&2
  exit 1
fi

# Se o usuario informou apenas o IP/host, assume root@
if [[ "$TARGET" != *"@"* ]]; then
  TARGET="root@${TARGET}"
fi

TARBALL="${PROJECT_DIR}/dist/opnsense-probelink-freebsd-${ARCH}.tar.gz"
REMOTE_TARBALL="/tmp/opnsense-probelink-freebsd-${ARCH}.tar.gz"

if [[ "$DO_BUILD" -eq 1 || ! -f "$TARBALL" ]]; then
  echo "==> Compilando pacote FreeBSD (${ARCH}) em ${PROJECT_DIR}..."
  if [[ "$ARCH" == "arm64" ]]; then
    make -C "$PROJECT_DIR" package-arm64
  else
    make -C "$PROJECT_DIR" package
  fi
fi

echo "==> Enviando $(basename "$TARBALL") para ${TARGET} (porta ${SSH_PORT})..."
scp -P "$SSH_PORT" "$TARBALL" "${TARGET}:${REMOTE_TARBALL}"

echo "==> Instalando/atualizando ProbeLink no OPNsense..."
ssh -p "$SSH_PORT" "$TARGET" "rm -rf /tmp/probelink-upgrade && mkdir -p /tmp/probelink-upgrade && tar -xzf '${REMOTE_TARBALL}' -C /tmp/probelink-upgrade && sh /tmp/probelink-upgrade/scripts/install-opnsense.sh && rm -rf /tmp/probelink-upgrade '${REMOTE_TARBALL}'"

echo "==> Atualizacao concluida em ${TARGET}!"

if [[ "$FOLLOW_LOGS" -eq 1 ]]; then
  echo "==> Acompanhando /var/log/monitor_link.log (Ctrl+C para sair)..."
  ssh -p "$SSH_PORT" "$TARGET" "tail -f /var/log/monitor_link.log"
fi
