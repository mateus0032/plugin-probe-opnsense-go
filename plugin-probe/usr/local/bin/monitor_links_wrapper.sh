#!/bin/sh
# Probe Link (OPNsense Go) - Monitor Links Wrapper
BIN="/usr/local/bin/probelinkd"
LOG_FILE="/var/log/monitor_link.log"
PID_FILE="/var/run/monitor_link.pid"
DAEMON_PID=""

log_message() {
    echo "[$(date '+%Y-%m-%d %H:%M:%S')] $1" >> "$LOG_FILE"
}

cleanup() {
    log_message "Wrapper received signal, shutting down"
    if [ -n "$DAEMON_PID" ] && kill -0 "$DAEMON_PID" 2>/dev/null; then
        log_message "Sending SIGTERM to probelinkd ($DAEMON_PID)"
        kill -TERM "$DAEMON_PID"
        wait "$DAEMON_PID" 2>/dev/null
    fi
    rm -f "$PID_FILE"
    log_message "Wrapper stopped cleanly."
    exit 0
}

echo $$ > "$PID_FILE"
log_message "==================================================================="
log_message "Probe Link (OPNsense Go) Wrapper started (PID: $$)"
log_message "==================================================================="

if [ "$(id -u)" -ne 0 ]; then
    log_message "ERROR: Must run as root"
    exit 1
fi

"$BIN" --check
if [ $? -ne 0 ]; then
    log_message "ERROR: Health check failed"
    exit 1
fi

trap cleanup SIGTERM SIGINT

while true; do
    log_message "Starting Probe Link Go daemon (probelinkd)..."
    "$BIN" >> "$LOG_FILE" 2>&1 &
    DAEMON_PID=$!
    log_message "probelinkd started with PID: $DAEMON_PID"
    wait $DAEMON_PID
    log_message "probelinkd stopped unexpectedly. Restarting in 5 seconds..."
    sleep 5
done
