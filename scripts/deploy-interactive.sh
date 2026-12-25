#!/usr/bin/env bash
# Script interativo: compila o pacote (make package) e envia/instala via SSH com suporte a sudo.
set -euo pipefail

# Resolve o diretorio real do projeto mesmo se chamado de outro lugar ou via symlink.
SOURCE="${BASH_SOURCE[0]}"
while [ -L "$SOURCE" ]; do
  DIR="$(cd -P "$(dirname "$SOURCE")" >/dev/null 2>&1 && pwd)"
  SOURCE="$(readlink "$SOURCE")"
  [[ "$SOURCE" != /* ]] && SOURCE="$DIR/$SOURCE"
done
SCRIPT_DIR="$(cd -P "$(dirname "$SOURCE")" >/dev/null 2>&1 && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

SSH_USER="${PROBELINK_SSH_USER:-dev}"
SSH_PORT="${PROBELINK_SSH_PORT:-22123}"
ARCH="${PROBELINK_ARCH:-amd64}"

SERVERS=(
  "192.168.0.111"
  "192.168.10.1"
  "192.168.20.1"
)

TARBALL="${PROJECT_DIR}/dist/opnsense-probelink-freebsd-${ARCH}.tar.gz"
REMOTE_TARBALL="/tmp/opnsense-probelink-freebsd-${ARCH}.tar.gz"

echo "============================================================"
echo " ProbeLink Go - Build e Deploy Interativo (OPNsense)"
echo "============================================================"
echo ""
echo "==> [1/2] Gerando pacote (make package)..."
if [[ "$ARCH" == "arm64" ]]; then
  make -C "$PROJECT_DIR" package-arm64
else
  make -C "$PROJECT_DIR" package
fi

if [[ ! -f "$TARBALL" ]]; then
  echo "ERRO: Pacote nao encontrado em ${TARBALL}" >&2
  exit 1
fi

echo ""
echo "==> [2/2] Selecione o servidor de destino"
echo "    Usuario: ${SSH_USER} | Porta SSH: ${SSH_PORT}"
echo ""
for i in "${!SERVERS[@]}"; do
  printf "  %d) %s\n" "$((i + 1))" "${SERVERS[$i]}"
done
ALL_OPT=$(( ${#SERVERS[@]} + 1 ))
CUSTOM_OPT=$(( ${#SERVERS[@]} + 2 ))
printf "  %d) Todos os servidores acima\n" "$ALL_OPT"
printf "  %d) Informar outro IP/host\n" "$CUSTOM_OPT"
printf "  0) Sair\n"
echo ""

read -r -p "Opcao (pode informar mais de uma separada por espaco, ex: 1 3): " CHOICE_RAW
if [[ -z "${CHOICE_RAW// /}" || "$CHOICE_RAW" == "0" ]]; then
  echo "Operacao cancelada."
  exit 0
fi

TARGETS=()
# Aceita virgula ou espaco como separador
CHOICE_NORM="${CHOICE_RAW//,/ }"

for token in $CHOICE_NORM; do
  if [[ "$token" == "$ALL_OPT" ]]; then
    TARGETS=("${SERVERS[@]}")
    break
  elif [[ "$token" == "$CUSTOM_OPT" ]]; then
    read -r -p "Digite o IP/host (ou usuario@IP): " CUSTOM_HOST
    if [[ -n "$CUSTOM_HOST" ]]; then
      TARGETS+=("$CUSTOM_HOST")
    fi
  elif [[ "$token" =~ ^[0-9]+$ ]] && (( token >= 1 && token <= ${#SERVERS[@]} )); then
    TARGETS+=("${SERVERS[$((token - 1))]}")
  else
    echo "Opcao invalida ignorada: $token" >&2
  fi
done

if [[ "${#TARGETS[@]}" -eq 0 ]]; then
  echo "Nenhum servidor valido selecionado. Saindo."
  exit 1
fi

deploy_to() {
  local target_raw="$1"
  local target="$target_raw"
  if [[ "$target" != *"@"* ]]; then
    target="${SSH_USER}@${target}"
  fi

  echo ""
  echo "------------------------------------------------------------"
  echo "==> Enviando pacote para ${target} (porta ${SSH_PORT})..."
  echo "------------------------------------------------------------"
  if ! scp -P "$SSH_PORT" "$TARBALL" "${target}:${REMOTE_TARBALL}"; then
    echo "ERRO: Falha ao enviar arquivo via scp para ${target}." >&2
    return 1
  fi

  echo "==> Instalando ProbeLink em ${target} (usando sudo se necessario)..."
  local remote_cmd
  remote_cmd="rm -rf /tmp/probelink-upgrade && mkdir -p /tmp/probelink-upgrade && tar -xzf '${REMOTE_TARBALL}' -C /tmp/probelink-upgrade && if [ \"\$(id -u)\" -eq 0 ]; then sh /tmp/probelink-upgrade/scripts/install-opnsense.sh; else sudo sh /tmp/probelink-upgrade/scripts/install-opnsense.sh; fi && rm -rf /tmp/probelink-upgrade '${REMOTE_TARBALL}'"

  if ! ssh -t -p "$SSH_PORT" "$target" "$remote_cmd"; then
    echo "ERRO: Falha na instalacao em ${target}." >&2
    return 1
  fi

  echo "==> Sucesso em ${target}!"
  return 0
}

OK_LIST=()
FAIL_LIST=()

for host in "${TARGETS[@]}"; do
  if deploy_to "$host"; then
    OK_LIST+=("$host")
  else
    FAIL_LIST+=("$host")
  fi
done

echo ""
echo "============================================================"
echo " Resumo do Deploy"
echo "============================================================"
echo "  Sucesso (${#OK_LIST[@]}): ${OK_LIST[*]:-nenhum}"
echo "  Falha   (${#FAIL_LIST[@]}): ${FAIL_LIST[*]:-nenhum}"
echo "============================================================"

if [[ "${#FAIL_LIST[@]}" -gt 0 ]]; then
  exit 1
fi
