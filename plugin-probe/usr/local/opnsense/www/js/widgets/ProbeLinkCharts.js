/*
 * ProbeLink Charts Widget
 * Similar pattern to Traffic.js used in OPNsense
 */

class ProbeLinkCharts extends BaseWidget {
    constructor(config) {
        super(config);

        this.charts = {
            loss: null,
            latency: null
        };
        this.initialized = false;
        this.datasets = { loss: [], latency: [] };
        this.configurable = false;
        this.translations = {
            title: config.title || "ProbeLink Charts",
            lossChart: "Perda de Pacotes (%)",
            latencyChart: "Latência (ms)",
            lastUpdate: "Última Atualização",
            totalRecords: "Total de Registros",
            activeGateways: "Gateways Ativos",
            avgLoss: "Perda Média",
            legend: "Legenda",
            loading: "Carregando...",
            noData: "Sem dados disponíveis"
        };
    }

    getGridOptions() {
        return { sizeToContent: 650 };
    }

    getMarkup() {
        return $(`
            <div class="probelink-charts-container" style="padding: 15px;">
                <style>
                    .probelink-charts-container .card { margin-bottom: 15px; }
                    .probelink-charts-container .chart-box { height: 250px; position: relative; }
                    .probelink-charts-container .info-box { display: flex; align-items: center; background: #fff; border-radius: 5px; box-shadow: 0 1px 3px rgba(0,0,0,0.1); padding: 15px; margin-bottom: 10px; }
                    .probelink-charts-container .info-box-icon { flex-shrink: 0; width: 40px; height: 40px; border-radius: 50%; display: flex; align-items: center; justify-content: center; font-size: 18px; color: #fff; margin-right: 12px; }
                    .probelink-charts-container .bg-aqua { background: #00c0ef; }
                    .probelink-charts-container .bg-green { background: #00a65a; }
                    .probelink-charts-container .bg-blue { background: #0073b7; }
                    .probelink-charts-container .bg-red { background: #dd4b39; }
                    .probelink-charts-container .info-box-content { flex: 1; }
                    .probelink-charts-container .info-box-text { font-size: 11px; color: #666; margin-bottom: 2px; }
                    .probelink-charts-container .info-box-number { font-size: 16px; font-weight: bold; color: #333; }
                    .probelink-charts-container .chart-title { font-size: 14px; font-weight: 600; margin-bottom: 10px; }
                    .probelink-charts-container .legend-item { display: inline-flex; align-items: center; margin-right: 15px; margin-bottom: 5px; }
                    .probelink-charts-container .legend-color { width: 15px; height: 15px; border-radius: 3px; margin-right: 5px; }
                </style>

                <div class="row">
                    <div class="col-md-12">
                        <div class="card">
                            <div class="card-header bg-danger">
                                <h3 class="card-title" style="color: #fff; font-size: 14px;">
                                    <i class="fa fa-exclamation-triangle"></i>&nbsp;${this.translations.lossChart}
                                </h3>
                            </div>
                            <div class="card-body">
                                <div class="chart-box">
                                    <canvas id="lossChart"></canvas>
                                </div>
                            </div>
                        </div>
                    </div>
                </div>

                <div class="row">
                    <div class="col-md-12">
                        <div class="card">
                            <div class="card-header bg-info">
                                <h3 class="card-title" style="color: #fff; font-size: 14px;">
                                    <i class="fa fa-clock-o"></i>&nbsp;${this.translations.latencyChart}
                                </h3>
                            </div>
                            <div class="card-body">
                                <div class="chart-box">
                                    <canvas id="latencyChart"></canvas>
                                </div>
                            </div>
                        </div>
                    </div>
                </div>

                <div class="row">
                    <div class="col-md-3">
                        <div class="info-box">
                            <span class="info-box-icon bg-aqua"><i class="fa fa-clock-o"></i></span>
                            <div class="info-box-content">
                                <span class="info-box-text">${this.translations.lastUpdate}</span>
                                <span class="info-box-number" id="last-update-time">--:--:--</span>
                            </div>
                        </div>
                    </div>
                    <div class="col-md-3">
                        <div class="info-box">
                            <span class="info-box-icon bg-green"><i class="fa fa-database"></i></span>
                            <div class="info-box-content">
                                <span class="info-box-text">${this.translations.totalRecords}</span>
                                <span class="info-box-number" id="total-records">0</span>
                            </div>
                        </div>
                    </div>
                    <div class="col-md-3">
                        <div class="info-box">
                            <span class="info-box-icon bg-blue"><i class="fa fa-network-wired"></i></span>
                            <div class="info-box-content">
                                <span class="info-box-text">${this.translations.activeGateways}</span>
                                <span class="info-box-number" id="active-gateways">0</span>
                            </div>
                        </div>
                    </div>
                    <div class="col-md-3">
                        <div class="info-box">
                            <span class="info-box-icon bg-red"><i class="fa fa-exclamation-triangle"></i></span>
                            <div class="info-box-content">
                                <span class="info-box-text">${this.translations.avgLoss}</span>
                                <span class="info-box-number" id="avg-loss">0%</span>
                            </div>
                        </div>
                    </div>
                </div>

                <div class="row">
                    <div class="col-md-12">
                        <div class="card">
                            <div class="card-header">
                                <h3 class="card-title" style="font-size: 14px;">
                                    <i class="fa fa-list"></i>&nbsp;${this.translations.legend}
                                </h3>
                            </div>
                            <div class="card-body" id="legend-container">
                                <p class="text-muted">${this.translations.loading}</p>
                            </div>
                        </div>
                    </div>
                </div>
            </div>
        `);
    }

    async onMarkupRendered() {
        await this.loadData();
        
        // Set up polling every 3 seconds
        this.tickTimeout = 3;
        setInterval(() => this.loadData(), 3000);
    }

    async loadData() {
        try {
            const data = await this.ajaxCall('/api/probelink/status/getGraphicsData');
            
            if (!data.success || !data.data || data.data.length === 0) {
                this.updateNoData();
                return;
            }

            // Initialize charts on first load
            if (!this.initialized) {
                this.initializeCharts(data.gateways || data.data.map(gw => gw.name));
            }

            // Update charts with new data
            this.updateCharts(data);

            // Update statistics
            this.updateStats(data);

            // Update timestamp
            if (data.timestamp) {
                $('#last-update-time').text(data.timestamp.split(' ')[1]);
            }

        } catch (error) {
            console.error('Error loading chart data:', error);
        }
    }

    initializeCharts(gateways) {
        const colors = ['#369ce7', '#ff6384', '#4bc9c9', '#ffce56', '#9966ff', '#ff9f40', '#2ecc71', '#e74c3c'];
        
        // Create datasets for each gateway
        this.datasets = { loss: [], latency: [] };
        
        gateways.forEach((gw, idx) => {
            const color = colors[idx % colors.length];
            
            // Loss dataset
            this.datasets.loss.push({
                label: gw,
                borderColor: color,
                backgroundColor: this._setAlpha(color, 0.1),
                pointBackgroundColor: color,
                pointBorderColor: '#fff',
                pointRadius: 2,
                pointHoverRadius: 4,
                fill: false,
                tension: 0.3,
                data: [],
                unit: '%'
            });
            
            // Latency dataset
            this.datasets.latency.push({
                label: gw,
                borderColor: color,
                backgroundColor: this._setAlpha(color, 0.1),
                pointBackgroundColor: color,
                pointBorderColor: '#fff',
                pointRadius: 2,
                pointHoverRadius: 4,
                fill: false,
                tension: 0.3,
                data: [],
                unit: ' ms'
            });
        });

        // Create Chart.js instances
        const canvasLoss = document.getElementById('lossChart');
        const canvasLatency = document.getElementById('latencyChart');

        if (canvasLoss && Chart) {
            this.charts.loss = new Chart(canvasLoss.getContext('2d'), {
                type: 'line',
                data: { datasets: this.datasets.loss },
                options: {
                    responsive: true,
                    maintainAspectRatio: false,
                    animation: { duration: 0 },
                    interaction: { mode: 'index', intersect: false },
                    plugins: {
                        legend: { display: false },
                        tooltip: {
                            mode: 'index',
                            callbacks: {
                                label: (ctx) => ctx.dataset.label + ': ' + ctx.parsed.y.toFixed(2) + ctx.dataset.unit
                            }
                        }
                    },
                    scales: {
                        x: {
                            display: true,
                            type: 'linear',
                            title: { display: true, text: 'Tempo' },
                            ticks: { maxTicksLimit: 6 }
                        },
                        y: {
                            beginAtZero: true,
                            max: 100,
                            title: { display: true, text: 'Perda (%)' }
                        }
                    }
                }
            });
        }

        if (canvasLatency && Chart) {
            this.charts.latency = new Chart(canvasLatency.getContext('2d'), {
                type: 'line',
                data: { datasets: this.datasets.latency },
                options: {
                    responsive: true,
                    maintainAspectRatio: false,
                    animation: { duration: 0 },
                    interaction: { mode: 'index', intersect: false },
                    plugins: {
                        legend: { display: false },
                        tooltip: {
                            mode: 'index',
                            callbacks: {
                                label: (ctx) => ctx.dataset.label + ': ' + ctx.parsed.y.toFixed(2) + ctx.dataset.unit
                            }
                        }
                    },
                    scales: {
                        x: {
                            display: true,
                            type: 'linear',
                            title: { display: true, text: 'Tempo' },
                            ticks: { maxTicksLimit: 6 }
                        },
                        y: {
                            beginAtZero: true,
                            title: { display: true, text: 'Latência (ms)' }
                        }
                    }
                }
            });
        }

        // Update legend
        this.updateLegend(gateways, colors);

        this.initialized = true;
    }

    updateCharts(data) {
        const oneHourAgo = Date.now() - (60 * 60 * 1000);

        data.data.forEach((gw, idx) => {
            if (this.datasets.loss[idx]) {
                // Update loss data
                gw.loss.forEach(point => {
                    const timeParts = point.x.split(':');
                    const pointTime = new Date();
                    pointTime.setHours(parseInt(timeParts[0]));
                    pointTime.setMinutes(parseInt(timeParts[1]));
                    pointTime.setSeconds(parseInt(timeParts[2]));
                    
                    this.datasets.loss[idx].data.push({
                        x: pointTime.getTime(),
                        y: point.y
                    });
                });

                // Keep only last hour
                this.datasets.loss[idx].data = this.datasets.loss[idx].data.filter(p => p.x > oneHourAgo);
            }

            if (this.datasets.latency[idx]) {
                // Update latency data
                gw.latency.forEach(point => {
                    const timeParts = point.x.split(':');
                    const pointTime = new Date();
                    pointTime.setHours(parseInt(timeParts[0]));
                    pointTime.setMinutes(parseInt(timeParts[1]));
                    pointTime.setSeconds(parseInt(timeParts[2]));
                    
                    this.datasets.latency[idx].data.push({
                        x: pointTime.getTime(),
                        y: point.y
                    });
                });

                // Keep only last hour
                this.datasets.latency[idx].data = this.datasets.latency[idx].data.filter(p => p.x > oneHourAgo);
            }
        });

        // Update chart displays
        if (this.charts.loss) {
            this.charts.loss.update('none');
        }
        if (this.charts.latency) {
            this.charts.latency.update('none');
        }
    }

    updateStats(data) {
        let totalLoss = 0, totalLat = 0, count = 0;
        
        data.data.forEach(gw => {
            gw.loss.forEach(p => {
                totalLoss += p.y;
                count++;
            });
            gw.latency.forEach(p => {
                totalLat += p.y;
            });
        });

        const avgLoss = count > 0 ? (totalLoss / count).toFixed(1) : 0;
        
        $('#total-records').text(count);
        $('#active-gateways').text((data.gateways || []).length);
        $('#avg-loss').text(avgLoss + '%');
    }

    updateLegend(gateways, colors) {
        let html = '<div class="row">';
        gateways.forEach((gw, idx) => {
            const color = colors[idx % colors.length];
            html += '<div class="col-md-3">' +
                '<div class="legend-item">' +
                '<span class="legend-color" style="background:' + color + ';"></span>' +
                '<strong>' + gw + '</strong>' +
                '</div></div>';
        });
        html += '</div>';
        $('#legend-container').html(html);
    }

    updateNoData() {
        const canvasLoss = document.getElementById('lossChart');
        const canvasLatency = document.getElementById('latencyChart');
        
        if (canvasLoss) {
            const ctx = canvasLoss.getContext('2d');
            ctx.fillStyle = '#999';
            ctx.font = '14px sans-serif';
            ctx.textAlign = 'center';
            ctx.fillText(this.translations.noData, canvasLoss.width / 2, canvasLoss.height / 2);
        }
        
        if (canvasLatency) {
            const ctx = canvasLatency.getContext('2d');
            ctx.fillStyle = '#999';
            ctx.font = '14px sans-serif';
            ctx.textAlign = 'center';
            ctx.fillText(this.translations.noData, canvasLatency.width / 2, canvasLatency.height / 2);
        }
        
        $('#legend-container').html('<p class="text-muted">' + this.translations.noData + '</p>');
    }

    onWidgetClose() {
        // Cleanup charts
        if (this.charts.loss) {
            this.charts.loss.destroy();
            this.charts.loss = null;
        }
        if (this.charts.latency) {
            this.charts.latency.destroy();
            this.charts.latency = null;
        }
    }
}