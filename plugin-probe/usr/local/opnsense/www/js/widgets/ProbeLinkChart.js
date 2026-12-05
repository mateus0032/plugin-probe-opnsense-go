/**
 * ProbeLink Graphics - Simple Canvas Chart
 * No external dependencies required
 */

(function() {
    'use strict';
    
    function ProbeLinkChart(canvasId) {
        this.canvas = document.getElementById(canvasId);
        this.ctx = this.canvas ? this.canvas.getContext('2d') : null;
        this.data = [];
        this.colors = [
            { stroke: '#369ce7', fill: 'rgba(54, 156, 235, 0.1)' },
            { stroke: '#ff6384', fill: 'rgba(255, 99, 132, 0.1)' },
            { stroke: '#4bc9c9', fill: 'rgba(75, 201, 201, 0.1)' },
            { stroke: '#ffce56', fill: 'rgba(255, 206, 86, 0.1)' },
            { stroke: '#9966ff', fill: 'rgba(153, 102, 255, 0.1)' },
            { stroke: '#ff9f40', fill: 'rgba(255, 159, 64, 0.1)' }
        ];
        this.padding = 50;
        this.onResize();
        
        window.addEventListener('resize', function() {
            this.onResize();
            this.draw();
        }.bind(this));
    }
    
    ProbeLinkChart.prototype.onResize = function() {
        if (!this.canvas) return;
        var container = this.canvas.parentElement;
        this.canvas.width = container.clientWidth - 20;
        this.canvas.height = container.clientHeight - 20;
        this.width = this.canvas.width;
        this.height = this.canvas.height;
    };
    
    ProbeLinkChart.prototype.draw = function() {
        if (!this.ctx || !this.data || this.data.length === 0) {
            this.drawEmpty();
            return;
        }
        
        this.ctx.clearRect(0, 0, this.width, this.height);
        
        var maxLoss = 100;
        var maxLat = 0;
        
        this.data.forEach(function(gw) {
            gw.loss.forEach(function(p) {
                if (p.y > maxLoss) maxLoss = p.y;
            });
            gw.latency.forEach(function(p) {
                if (p.y > maxLat) maxLat = p.y;
            });
        });
        
        maxLat = Math.max(maxLat, 10);
        var chartWidth = this.width - 2 * this.padding;
        var chartHeight = this.height - 2 * this.padding;
        
        // Draw grid
        this.ctx.strokeStyle = '#e0e0e0';
        this.ctx.lineWidth = 1;
        
        for (var i = 0; i <= 4; i++) {
            var y = this.padding + (chartHeight * i / 4);
            this.ctx.beginPath();
            this.ctx.moveTo(this.padding, y);
            this.ctx.lineTo(this.width - this.padding, y);
            this.ctx.stroke();
        }
        
        // Draw axes labels
        this.ctx.fillStyle = '#666';
        this.ctx.font = '11px sans-serif';
        this.ctx.textAlign = 'right';
        
        for (var i = 0; i <= 4; i++) {
            var y = this.padding + (chartHeight * i / 4);
            var val = Math.round(maxLoss * (4 - i) / 4);
            this.ctx.fillText(val + '%', this.padding - 5, y + 4);
        }
        
        this.ctx.textAlign = 'center';
        this.ctx.fillText('Hora', this.width / 2, this.height - 10);
        
        var self = this;
        
        // Draw each gateway
        this.data.forEach(function(gw, idx) {
            var color = self.colors[idx % self.colors.length];
            
            // Draw loss line (left axis)
            self.drawLine(gw.loss, color.stroke, chartWidth, chartHeight, maxLoss, false);
            
            // Draw latency line (right axis) - dashed
            self.drawLine(gw.latency, color.stroke, chartWidth, chartHeight, maxLat, true);
        });
    };
    
    ProbeLinkChart.prototype.drawLine = function(points, color, chartW, chartH, maxVal, isRightAxis) {
        if (!points || points.length === 0) return;
        
        var self = this;
        var xScale = chartW / 3600; // 1 hour = 3600 seconds
        var xOffset = this.padding;
        var yScale = chartH / maxVal;
        var yOffset = this.padding;
        var xAxis = this.height - this.padding;
        
        this.ctx.strokeStyle = color;
        this.ctx.lineWidth = 2;
        if (isRightAxis) {
            this.ctx.setLineDash([5, 5]);
        } else {
            this.ctx.setLineDash([]);
        }
        
        this.ctx.beginPath();
        var first = true;
        
        points.forEach(function(p, i) {
            var x = xOffset + ((p.x - points[0].x) / 1000) * xScale;
            var y = yAxis - (p.y * yScale);
            
            if (first) {
                self.ctx.moveTo(x, y);
                first = false;
            } else {
                self.ctx.lineTo(x, y);
            }
        });
        
        this.ctx.stroke();
        this.ctx.setLineDash([]);
    };
    
    ProbeLinkChart.prototype.drawEmpty = function() {
        if (!this.ctx) return;
        this.ctx.clearRect(0, 0, this.width, this.height);
        this.ctx.fillStyle = '#999';
        this.ctx.font = '16px sans-serif';
        this.ctx.textAlign = 'center';
        this.ctx.fillText('Aguardando dados...', this.width / 2, this.height / 2);
    };
    
    ProbeLinkChart.prototype.update = function(data) {
        this.data = data;
        this.draw();
    };
    
    // Export to global
    window.ProbeLinkChart = ProbeLinkChart;
    
})();