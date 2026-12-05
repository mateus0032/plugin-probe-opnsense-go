export default class ProbeLinkStatusWidget extends BaseWidget {
  constructor(config) {
    super(config);
    this.title = this.translations.title || "Monitor de Links";
    this.refreshInterval = 0;
    this.configurable = true;
    this.selectedGroups = [];
    this.isDestroyed = false;
    this.cachedData = null;
  }

  getGridOptions() {
    return {};
  }

  getMarkup() {
    return $(`
      <div class="probelink-widget-container">
        <style>
          .probelink-widget-container { font-size: 13px; padding: 6px 10px; }
          .probelink-header-line { display: flex; justify-content: space-between; align-items: center; margin-bottom: 4px; }
          .probelink-status-badge { border-radius: 999px; padding: 2px 10px; font-size: 11px; color: #fff; }
          .probelink-badge-monitoring { background-color: #28a745; }
          .probelink-badge-stopped { background-color: #d9534f; }
          .probelink-updated { font-size: 11px; color: #666; }
          .probelink-group-card { padding: 8px 0 6px 0; border-top: 1px solid rgba(0,0,0,0.12); }
          .probelink-group-title { font-weight: 600; font-size: 13px; margin-bottom: 6px; text-align: center; }
          .probelink-dot { display: inline-block; width: 12px; height: 12px; border-radius: 50%; margin-right: 9px; margin-top: 4px; }
          .probelink-dot-ok { background-color: #5cb85c; }
          .probelink-dot-warn { background-color: #f0ad4e; }
          .probelink-dot-bad { background-color: #d9534f; }
          .probelink-gw-block { margin-left: 10px; padding: 6px 0; }
          .probelink-gw-row { display: flex; align-items: flex-start; }
          .probelink-gw-main { flex: 1; }
          .probelink-gw-name-line { display: flex; align-items: baseline; gap: 6px; margin-bottom: 2px; }
          .probelink-gw-name { font-weight: 600; font-size: 13px; }
          .probelink-gw-active { font-size: 11px; color: #5cb85c; font-weight: 600; }
          .probelink-gw-detail { font-size: 11px; color: #777; }
          .probelink-widget-body { max-height: 500px; min-height: 320px; overflow-y: auto; text-align: left; }
          .probelink-metric-block { display: flex; flex-direction: column; margin-top: 2px; }
          .probelink-metric-row { display: flex; font-size: 11px; line-height: 1.4; }
          .probelink-metric-label { font-weight: bold; width: 50px; color: #333; flex-shrink: 0; }
          .probelink-metric-value { font-weight: normal; font-size: 14px; color: #555; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
        </style>

        <div class="probelink-header-line">
          <span class="probelink-status-badge" id="probelink-widget-badge">--</span>
          <span class="probelink-updated" id="probelink-widget-updated"></span>
        </div>

        <div class="probelink-widget-body" id="probelink-widget-body">
        </div>
      </div>
    `);
  }

  onMarkupRendered() {
    this.isDestroyed = false;
    this.getWidgetConfig().then((cfg) => {
      if (cfg && cfg.groups && Array.isArray(cfg.groups)) {
        this.selectedGroups = cfg.groups;
      } else {
        this.selectedGroups = [];
      }
      this.runStatusLoop();
    }).catch((e) => {
      console.error("Config load error", e);
      this.runStatusLoop();
    });
  }

  onWidgetDestroy() {
    this.isDestroyed = true;
  }

  async runStatusLoop() {
    if (this.isDestroyed) return;

    const startTime = Date.now();

    try {
      const [statusData, groupsData, defData] = await Promise.all([
        this.ajaxCall("/api/probelink/status/monitoringstatus", {}, "GET"),
        this.ajaxCall("/api/probelink/status/getgroups", {}, "GET"),
        this.ajaxCall("/api/probelink/status/getdefault", {}, "GET")
      ]);

      if (!this.isDestroyed) {
        this.renderBadge(statusData);
        this.renderLinks(groupsData, defData);
      }

    } catch (e) {
      console.error("Erro no loop de status:", e);
      if (!this.isDestroyed) {
        $("#probelink-widget-updated").text("Erro conexão");
      }
    }

    if (this.isDestroyed) return;

    const elapsed = Date.now() - startTime;
    const desiredInterval = 2000;
    const waitTime = Math.max(100, desiredInterval - elapsed);

    setTimeout(() => this.runStatusLoop(), waitTime);
  }

  renderBadge(data) {
    const $badge = $("#probelink-widget-badge");
    if (!$badge.length) return;
    
    const active = data && (data.monitoring === 1 || data.monitoring === true);

    $badge.removeClass("probelink-badge-monitoring probelink-badge-stopped");

    if (active) {
      $badge.addClass("probelink-badge-monitoring").text(this.translations.monitoring || "Monitorando");
    } else {
      $badge.addClass("probelink-badge-stopped").text(this.translations.stopped || "Parado");
    }
  }

  findActiveGateway(gateways, strategy) {
    if (!gateways || gateways.length === 0) return null;
    
    const online = gateways.filter(g => g.status === 'online');
    if (online.length === 0) return gateways[0].interface || gateways[0].gateway_name;
    
    if (strategy === 'latency_only') {
      online.sort((a, b) => (a.latency || 9999) - (b.latency || 9999));
    } else if (strategy === 'loss_only') {
      online.sort((a, b) => (a.loss || 100) - (b.loss || 100));
    } else {
      online.sort((a, b) => (a.loss || 100) - (b.loss || 100));
      if (online[0].loss > 0) {
        online.sort((a, b) => (a.latency || 9999) - (b.latency || 9999));
      }
    }
    return online[0].interface || online[0].gateway_name;
  }

  renderLinks(groupsResponse, defResponse) {
      const $body = $("#probelink-widget-body");
      const $updated = $("#probelink-widget-updated");

      if (!groupsResponse || !groupsResponse.success) {
        return;
      }

      const now = new Date();
      $updated.text(now.toLocaleTimeString());

      const groupData = groupsResponse.data || {};
      const defData = defResponse && defResponse.data ? defResponse.data : null;
      
      const allData = {};
      if (defData && defData.gateways && defData.gateways.length > 0) {
        allData['DEFAULT_LINK'] = defData;
      }
      Object.keys(groupData).forEach(k => allData[k] = groupData[k]);

      const selectedSet = new Set(this.selectedGroups);
      let groups = Object.keys(allData);

      groups.sort((a, b) => {
        if (a === 'DEFAULT_LINK') return -1;
        if (b === 'DEFAULT_LINK') return 1;
        return a.localeCompare(b);
      });

      const visibleIds = new Set();

      groups.forEach((groupName) => {
        if (selectedSet.size > 0 && !selectedSet.has(groupName)) return;

        const groupId = 'probelink-group-' + groupName.replace(/[^a-zA-Z0-9]/g, '_');
        visibleIds.add(groupId);

        const mon = allData[groupName] || {};
        const gateways = Array.isArray(mon.gateways) ? mon.gateways : [];
        const strategy = mon.strategy || 'loss_then_latency';
        const activeGateway = mon.active_gateway || this.findActiveGateway(gateways, strategy);

        let $group = $body.find('#' + groupId);

        if ($group.length === 0 && gateways.length > 0) {
          const html = this.buildGroupHtml(groupName, gateways, activeGateway, mon);
          $body.append(html);
          $group = $body.find('#' + groupId);
        }

        if ($group.length > 0 && gateways.length > 0) {
          this.updateGroupData($group, gateways, activeGateway);
        }
      });

      // Remove cards for groups that got deselected in the widget's config
      // (or dropped from the API response, e.g. deleted in Settings) -- the
      // loop above only adds/updates cards, it never deletes, so without this
      // a deselected group's last-rendered card would stay in the DOM forever.
      $body.children('.probelink-group-card').each(function () {
        if (!visibleIds.has(this.id)) {
          $(this).remove();
        }
      });
    }

    buildGroupHtml(groupName, gateways, activeGateway, mon) {
      const groupId = 'probelink-group-' + groupName.replace(/[^a-zA-Z0-9]/g, '_');
      let html = `<div class="probelink-group-card" id="${groupId}">
                 <div class="probelink-group-title">${groupName === 'DEFAULT_LINK' ? 'LINK PADRÃO' : groupName}</div>`;

      gateways.forEach((gw, idx) => {
        const gwKey = gw.interface || gw.gateway_name;
        const isActive = (activeGateway === gwKey);
        const rowId = groupId + '-row-' + idx;

        html += `<div class="probelink-gw-block" id="${rowId}" data-gwkey="${gwKey}">
                  <div class="probelink-gw-row">`;
        
        let perdaVal = typeof gw.loss === "number" ? gw.loss : null;
        let latVal = typeof gw.latency === "number" ? gw.latency : null;
        let dotClass = "probelink-dot-warn";
        if (perdaVal !== null && perdaVal < 3 && latVal !== null) dotClass = "probelink-dot-ok";
        else if (perdaVal !== null && perdaVal >= 20) dotClass = "probelink-dot-bad";

        html += `<span class="probelink-dot ${dotClass}"></span>
                 <div class="probelink-gw-main">
                   <div class="probelink-gw-name-line">
                     <span class="probelink-gw-name">${gwKey}</span>
                     ${isActive ? '<span class="probelink-gw-active">(ativo)</span>' : ''}
                   </div>
                   <div class="probelink-metric-block">
                     <div class="probelink-metric-row">
                       <span class="probelink-metric-label">Monit:</span>
                       <span class="probelink-metric-value">${gw.monitor_ip ? gw.monitor_ip : (mon.targets || '--')}</span>
                     </div>
                     <div class="probelink-metric-row">
                       <span class="probelink-metric-label">Perda:</span>
                       <span class="probelink-metric-value">
                         <span class="loss-value">${perdaVal !== null ? perdaVal.toFixed(1) : '--'}</span>%
                       </span>
                     </div>
                     <div class="probelink-metric-row">
                       <span class="probelink-metric-label">Lat:</span>
                       <span class="probelink-metric-value">
                         <span class="lat-value">${latVal !== null ? latVal.toFixed(1) : '--'}</span>ms
                       </span>
                     </div>
                   </div>
                 </div>
               </div>
             </div>`;
      });

      html += `</div>`;
      return html;
    }

    updateGroupData($group, gateways, activeGateway) {
      $group.find('.probelink-gw-block').each(function(idx) {
        if (idx >= gateways.length) {
          $(this).remove();
          return;
        }

        const gw = gateways[idx];
        const gwKey = gw.interface || gw.gateway_name;
        const isActive = (activeGateway === gwKey);
        
        const $row = $(this);
        
        const oldGwKey = $row.attr('data-gwkey');
        if (oldGwKey !== gwKey) {
          $row.attr('data-gwkey', gwKey);
          $row.find('.probelink-gw-name').text(gwKey);
        }

        let perdaVal = typeof gw.loss === "number" ? gw.loss : null;
        let latVal = typeof gw.latency === "number" ? gw.latency : null;

        let $lossVal = $row.find('.loss-value');
        if ($lossVal.length) {
          $lossVal.text(perdaVal !== null ? perdaVal.toFixed(1) : '--');
        }

        let $latVal = $row.find('.lat-value');
        if ($latVal.length) {
          $latVal.text(latVal !== null ? latVal.toFixed(1) : '--');
        }

        const $dot = $row.find('.probelink-dot');
        let dotClass = "probelink-dot-warn";
        if (perdaVal !== null && perdaVal < 3 && latVal !== null) dotClass = "probelink-dot-ok";
        else if (perdaVal !== null && perdaVal >= 20) dotClass = "probelink-dot-bad";
        
        $dot.removeClass('probelink-dot-ok probelink-dot-warn probelink-dot-bad').addClass(dotClass);

        const $active = $row.find('.probelink-gw-active');
        if (isActive && !$active.length) {
          $row.find('.probelink-gw-name-line').append('<span class="probelink-gw-active">(ativo)</span>');
        } else if (!isActive && $active.length) {
          $active.remove();
        }
      });
    }

  async getWidgetOptions() {
    let options = [];
    try {
      const grpData = await this.ajaxCall("/api/probelink/status/getgroups", {}, "GET");
      const groups = (grpData && grpData.data) ? grpData.data : {};

      const defData = await this.ajaxCall("/api/probelink/status/getdefault", {}, "GET");
      const def = (defData && defData.data) ? defData.data : {};

      Object.keys(groups).forEach(g => {
        options.push({ value: g, label: g });
      });

      if (def && def.gateways && def.gateways.length > 0) {
        options.push({ value: 'DEFAULT_LINK', label: 'Link Padrão (Default)' });
      }

    } catch (e) {
      console.error("Erro ao carregar opções do widget:", e);
    }

    return {
      groups: {
        title: this.translations.groups_title || "Grupos de gateway a exibir",
        type: "select_multiple",
        options: options,
        default: []
      }
    };
  }

  async onWidgetOptionsChanged(options) {
    if (options && options.groups && Array.isArray(options.groups)) {
      this.selectedGroups = options.groups;
    } else {
      this.selectedGroups = [];
    }
  }
}