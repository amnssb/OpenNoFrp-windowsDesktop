import { useEffect, useMemo, useRef, useState } from 'react';
import type { TrafficSample } from '../types';
import { formatRate } from '../lib/format';

interface TrafficChartProps {
  samples: TrafficSample[];
  resolvedTheme: 'light' | 'dark';
}

function formatAxisTick(bps: number): string {
  if (bps <= 0) return '0';
  if (bps < 1024) return `${Math.round(bps)}B`;
  if (bps < 1024 * 1024) return `${Math.round(bps / 1024)}K`;
  const mb = bps / (1024 * 1024);
  return mb >= 10 ? `${Math.round(mb)}M` : `${mb.toFixed(1)}M`;
}

function niceCeiling(maxVal: number): number {
  const minCeiling = 16 * 1024; // 16 KB/s baseline when idle
  const raw = Math.max(minCeiling, maxVal * 1.18);
  const mag = Math.pow(10, Math.floor(Math.log10(raw)));
  const norm = raw / mag;
  let step = 1;
  if (norm <= 1.2) step = 1.2;
  else if (norm <= 2) step = 2;
  else if (norm <= 3) step = 3;
  else if (norm <= 5) step = 5;
  else if (norm <= 8) step = 8;
  else step = 10;
  return step * mag;
}

export function TrafficChart({ samples, resolvedTheme }: TrafficChartProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const fallbackTsRef = useRef<number>(Math.floor(Date.now() / 1000));
  const [size, setSize] = useState({ width: 0, height: 0 });
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect;
      if (rect) {
        setSize((prev) =>
          prev.width === rect.width && prev.height === rect.height
            ? prev
            : { width: rect.width, height: rect.height },
        );
      }
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const themeColors = useMemo(() => {
    if (typeof document === 'undefined') {
      return {
        borderColor: '#334155',
        mutedColor: '#94a3b8',
        chartIn: '#345ee7',
        chartOut: '#06b6d4',
      };
    }
    const cs = getComputedStyle(document.documentElement);
    return {
      borderColor: cs.getPropertyValue('--border').trim() || '#334155',
      mutedColor: cs.getPropertyValue('--muted-foreground').trim() || '#94a3b8',
      chartIn: cs.getPropertyValue('--chart-1').trim() || '#345ee7',
      chartOut: cs.getPropertyValue('--chart-2').trim() || '#06b6d4',
    };
  }, [resolvedTheme]);

  // Ensure at least 20 visual points for a calm horizontal grid even on initial connect
  const normalized: TrafficSample[] = useMemo(() => {
    if (samples.length >= 2) return samples.slice(-60);
    const base = samples[0] ?? {
      timestamp: fallbackTsRef.current,
      bytes_in: 0,
      bytes_out: 0,
      rate_in_bps: 0,
      rate_out_bps: 0,
    };
    return Array.from({ length: 20 }, (_, i) => ({
      timestamp: base.timestamp - (19 - i),
      bytes_in: 0,
      bytes_out: 0,
      rate_in_bps: i === 19 ? base.rate_in_bps : 0,
      rate_out_bps: i === 19 ? base.rate_out_bps : 0,
    }));
  }, [samples]);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas || size.width <= 0 || size.height <= 0) return;

    const dpr = window.devicePixelRatio || 1;
    const targetW = Math.max(1, Math.floor(size.width * dpr));
    const targetH = Math.max(1, Math.floor(size.height * dpr));
    if (canvas.width !== targetW || canvas.height !== targetH) {
      canvas.width = targetW;
      canvas.height = targetH;
    }

    const ctx = canvas.getContext('2d');
    if (!ctx) return;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);

    const { borderColor, mutedColor, chartIn, chartOut } = themeColors;

    const w = size.width;
    const h = size.height;
    const padL = 46;
    const padR = 10;
    const padT = 12;
    const padB = 22;
    const cw = Math.max(1, w - padL - padR);
    const ch = Math.max(1, h - padT - padB);

    ctx.clearRect(0, 0, w, h);

    let peak = 0;
    for (const s of normalized) {
      if (s.rate_in_bps > peak) peak = s.rate_in_bps;
      if (s.rate_out_bps > peak) peak = s.rate_out_bps;
    }
    const maxVal = niceCeiling(peak);

    // Horizontal grid lines + Y-axis labels
    ctx.font = '11px ui-monospace, "Cascadia Mono", Consolas, monospace';
    ctx.fillStyle = mutedColor;
    ctx.strokeStyle = borderColor;
    ctx.lineWidth = 1;

    const ticks = 4;
    for (let i = 0; i <= ticks; i += 1) {
      const ratio = i / ticks;
      const val = maxVal * ratio;
      const y = Math.round(padT + ch - ratio * ch) + 0.5;

      ctx.beginPath();
      ctx.setLineDash(i === 0 ? [] : [3, 3]);
      ctx.moveTo(padL, y);
      ctx.lineTo(w - padR, y);
      ctx.stroke();
      ctx.setLineDash([]);

      ctx.textAlign = 'right';
      ctx.fillText(formatAxisTick(val), padL - 8, y + 3.5);
    }

    const stepX = cw / Math.max(1, normalized.length - 1);

    const plotSeries = (values: number[], color: string) => {
      ctx.beginPath();
      values.forEach((v, i) => {
        const x = padL + i * stepX;
        const clamped = Math.min(maxVal, Math.max(0, v));
        const y = padT + ch - (clamped / maxVal) * ch;
        if (i === 0) ctx.moveTo(x, y);
        else ctx.lineTo(x, y);
      });

      ctx.strokeStyle = color;
      ctx.lineWidth = 2;
      ctx.lineJoin = 'round';
      ctx.lineCap = 'round';
      ctx.stroke();

      // Gradient area fill
      ctx.lineTo(padL + (values.length - 1) * stepX, padT + ch);
      ctx.lineTo(padL, padT + ch);
      ctx.closePath();

      const grad = ctx.createLinearGradient(0, padT, 0, padT + ch);
      grad.addColorStop(0, resolvedTheme === 'dark' ? `${color}36` : `${color}28`);
      grad.addColorStop(1, `${color}00`);
      ctx.fillStyle = grad;
      ctx.fill();
    };

    plotSeries(
      normalized.map((s) => s.rate_in_bps),
      chartIn,
    );
    plotSeries(
      normalized.map((s) => s.rate_out_bps),
      chartOut,
    );

    // X-axis sparse timestamps
    ctx.fillStyle = mutedColor;
    ctx.textAlign = 'center';
    const labelIndexes = [0, Math.floor(normalized.length / 2), normalized.length - 1];
    for (const idx of labelIndexes) {
      const sample = normalized[idx];
      if (!sample?.timestamp) continue;
      const tsMs = sample.timestamp > 1e12 ? sample.timestamp : sample.timestamp * 1000;
      const label = new Date(tsMs).toTimeString().slice(0, 8);
      const x = padL + idx * stepX;
      ctx.textAlign = idx === 0 ? 'left' : idx === normalized.length - 1 ? 'right' : 'center';
      ctx.fillText(label, x, h - 5);
    }

    // Hover indicator line & dots
    if (hoverIdx !== null && normalized[hoverIdx]) {
      const s = normalized[hoverIdx];
      const hx = padL + hoverIdx * stepX;
      ctx.beginPath();
      ctx.strokeStyle = mutedColor;
      ctx.lineWidth = 1;
      ctx.setLineDash([2, 2]);
      ctx.moveTo(hx, padT);
      ctx.lineTo(hx, padT + ch);
      ctx.stroke();
      ctx.setLineDash([]);

      const drawDot = (val: number, color: string) => {
        const y = padT + ch - (Math.min(maxVal, Math.max(0, val)) / maxVal) * ch;
        ctx.beginPath();
        ctx.arc(hx, y, 3.5, 0, Math.PI * 2);
        ctx.fillStyle = color;
        ctx.fill();
      };
      drawDot(s.rate_in_bps, chartIn);
      drawDot(s.rate_out_bps, chartOut);
    }
  }, [normalized, size, resolvedTheme, themeColors, hoverIdx]);

  const handleMouseMove = (e: React.MouseEvent<HTMLDivElement>) => {
    const rect = containerRef.current?.getBoundingClientRect();
    if (!rect || normalized.length < 2) return;
    const padL = 46;
    const padR = 10;
    const cw = Math.max(1, rect.width - padL - padR);
    const relX = e.clientX - rect.left - padL;
    if (relX < -8 || relX > cw + 8) {
      setHoverIdx(null);
      return;
    }
    const idx = Math.round((Math.max(0, Math.min(cw, relX)) / cw) * (normalized.length - 1));
    setHoverIdx(idx);
  };

  const hovered = hoverIdx !== null ? normalized[hoverIdx] : null;

  return (
    <div
      ref={containerRef}
      onMouseMove={handleMouseMove}
      onMouseLeave={() => setHoverIdx(null)}
      className="w-full h-44 relative select-none"
    >
      <canvas ref={canvasRef} className="w-full h-full block" />
      {hovered && (
        <div className="pointer-events-none absolute top-1.5 right-2 surface-card rounded-lg px-2.5 py-1.5 shadow-md text-[11px] mono flex items-center gap-3">
          <span className="text-[var(--muted-foreground)]">
            {new Date(
              hovered.timestamp > 1e12 ? hovered.timestamp : hovered.timestamp * 1000,
            )
              .toTimeString()
              .slice(0, 8)}
          </span>
          <span className="text-[var(--chart-1)] font-medium">
            ↓ {formatRate(hovered.rate_in_bps)}
          </span>
          <span className="text-[var(--chart-2)] font-medium">
            ↑ {formatRate(hovered.rate_out_bps)}
          </span>
        </div>
      )}
    </div>
  );
}
