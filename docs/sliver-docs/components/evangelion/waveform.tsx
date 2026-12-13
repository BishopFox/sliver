"use client";

import { useCallback } from "react";
import { HARMONICS_SKIN as skin } from "./theme";
import { useCanvas, type PrepareCanvas } from "./use-canvas";

export interface EvaWaveformColors {
  background?: string;
  carrier?: string;
  signal?: string | [string, string, string];
  offset?: string | [string, string];
}

export interface EvaWaveformProps {
  phase?: number;
  amplitude?: number;
  speed?: number;
  cycles?: number;
  paused?: boolean;
  colors?: EvaWaveformColors;
  ariaLabel?: string;
  className?: string;
}

/** EVA-UI dual-phase ribbon with no axis, labels or rails. */
export function EvaWaveform({
  phase = 12,
  amplitude = 0.36,
  speed = 1,
  cycles = 1.25,
  paused = false,
  colors,
  ariaLabel = "Dual-phase waveform",
  className,
}: EvaWaveformProps) {
  const prepare = useCallback<PrepareCanvas>(
    (ctx, w, h) => {
      const midY = h * 0.5;
      const amp = h * Math.max(0, Math.min(0.5, amplitude));
      const drift = (phase / 50) * 1.15;
      const span = Math.PI * 2 * cycles;
      const signal = colors?.signal ?? skin.main;
      const offset = colors?.offset ?? skin.trim;

      return (elapsed) => {
        ctx.clearRect(0, 0, w, h);
        ctx.fillStyle = colors?.background ?? skin.bg;
        ctx.fillRect(0, 0, w, h);

        function tube(
          off: number,
          color: (fraction: number) => string,
          lineWidth: number,
          strands: number,
          rings: number,
        ) {
          const steps = 96;
          const angle = off - elapsed * speed * 1.55;
          for (let k = 0; k < strands; k++) {
            const f = k / (strands - 1);
            ctx.beginPath();
            for (let i = 0; i <= steps; i++) {
              const u = i / steps;
              const y = midY + Math.sin(u * span + angle + f * 1.25) * amp;
              if (i === 0) ctx.moveTo(u * w, y);
              else ctx.lineTo(u * w, y);
            }
            ctx.strokeStyle = color(f);
            ctx.lineWidth = lineWidth;
            ctx.stroke();
          }
          if (!rings) return;
          ctx.lineWidth = 1;
          ctx.strokeStyle = color(0.5);
          for (let i = 0; i <= steps; i += rings) {
            const u = i / steps;
            const y0 = midY + Math.sin(u * span + angle) * amp;
            const y1 = midY + Math.sin(u * span + angle + 1.25) * amp;
            ctx.beginPath();
            ctx.ellipse(
              u * w,
              (y0 + y1) * 0.5,
              6,
              Math.max(3, Math.abs(y1 - y0) * 0.5),
              0,
              0,
              Math.PI * 2,
            );
            ctx.stroke();
          }
        }

        tube(1.9 + drift * 0.7, () => colors?.carrier ?? skin.back, 1.6, 5, 0);
        tube(
          0,
          (f) =>
            typeof signal === "string"
              ? signal
              : signal[f < 0.35 ? 0 : f < 0.7 ? 1 : 2],
          1.5,
          11,
          5,
        );
        tube(
          drift + 0.35,
          () =>
            typeof offset === "string"
              ? offset
              : offset[Math.abs(phase) > 22 ? 1 : 0],
          1.3,
          6,
          0,
        );
      };
    },
    [amplitude, colors, cycles, phase, speed],
  );
  const ref = useCanvas(prepare, paused || speed === 0);

  return (
    <div className={className ? `eu-wf ${className}` : "eu-wf"}>
      <div className="eu-wf-plot">
        <canvas
          ref={ref}
          className="eu-wf-canvas"
          role="img"
          aria-label={ariaLabel}
        />
      </div>
    </div>
  );
}
