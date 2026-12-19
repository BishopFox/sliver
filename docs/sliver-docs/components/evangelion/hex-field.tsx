"use client";

import { useCallback, useRef, type MouseEvent } from "react";
import { FIELD_SKIN as skin } from "./theme";
import { useCanvas, type PrepareCanvas } from "./use-canvas";

export interface EvaHexFieldProps {
  intensity?: number;
  interactive?: boolean;
  className?: string;
  ariaLabel?: string;
}

type Point = { x: number; y: number };

function position(event: MouseEvent<HTMLDivElement>): Point {
  const rect = event.currentTarget.getBoundingClientRect();
  return {
    x: (event.clientX - rect.left) / rect.width,
    y: (event.clientY - rect.top) / rect.height,
  };
}

function hex(path: Path2D, x: number, y: number, r: number) {
  for (let i = 0; i < 6; i++) {
    const angle = (Math.PI / 3) * i - Math.PI / 2;
    const px = x + r * Math.cos(angle);
    const py = y + r * Math.sin(angle);
    if (i === 0) path.moveTo(px, py);
    else path.lineTo(px, py);
  }
  path.closePath();
}

/** EVA-UI operation field, with pointer glow and click ripples. */
export function EvaHexField({
  intensity = 74,
  interactive = true,
  className,
  ariaLabel = "Hex field",
}: EvaHexFieldProps) {
  const pointer = useRef<Point | null>(null);
  const ripples = useRef<(Point & { t: number })[]>([]);

  const prepare = useCallback<PrepareCanvas>(
    (ctx, w, h) => {
      const strength = Math.max(0.15, Math.min(1, intensity / 100));
      const bg = ctx.createLinearGradient(0, 0, 0, h);
      bg.addColorStop(0, skin.bg[0]);
      bg.addColorStop(0.42, skin.bg[1]);
      bg.addColorStop(1, skin.bg[2]);

      const wire = ctx.createLinearGradient(0, 0, 0, h);
      wire.addColorStop(0, skin.wire[0]);
      wire.addColorStop(0.32, skin.wire[1]);
      wire.addColorStop(0.68, skin.wire[2]);
      wire.addColorStop(1, skin.wire[3]);

      const glow = ctx.createRadialGradient(
        w * 0.5,
        h * 0.43,
        4,
        w * 0.5,
        h * 0.43,
        w * 0.24,
      );
      glow.addColorStop(0, "rgba(244, 108, 42, 0.22)");
      glow.addColorStop(1, "rgba(244, 108, 42, 0)");

      // The lattice and rulers stay fixed between resizes.
      const mesh = new Path2D();
      const cells: (Point & { shape: Path2D })[] = [];
      const cols = Math.max(14, Math.min(24, Math.round(w / 20)));
      const dx = w / cols;
      const r = dx / Math.sqrt(3);
      const dy = r * 1.5;
      for (let row = -1; row <= Math.ceil(h / dy) + 2; row++) {
        const y = row * dy + r * 0.4;
        const xOff = row % 2 === 0 ? 0 : dx * 0.5;
        for (let col = -1; col <= cols + 1; col++) {
          const x = col * dx + xOff;
          const shape = new Path2D();
          hex(shape, x, y, r * 0.92);
          hex(mesh, x, y, r);
          cells.push({ x: x / w, y: y / h, shape });
        }
      }

      const rulers = new Path2D();
      const left = Math.round(w * 0.026) + 0.5;
      const right = Math.round(w * 0.974) - 0.5;
      rulers.moveTo(left, 0);
      rulers.lineTo(left, h);
      rulers.moveTo(right, 0);
      rulers.lineTo(right, h);
      for (let y = 6, i = 0; y < h - 4; y += 9, i++) {
        const length = i % 5 === 0 ? 9 : 4.5;
        rulers.moveTo(left, y);
        rulers.lineTo(left + length, y);
        rulers.moveTo(right, y);
        rulers.lineTo(right - length, y);
      }

      return (t, moving) => {
        ctx.fillStyle = bg;
        ctx.fillRect(0, 0, w, h);
        const now = performance.now();
        const target = moving && interactive ? pointer.current : null;
        ripples.current = ripples.current.filter(
          (p) => moving && interactive && now - p.t < 1100,
        );

        for (const { x, y, shape } of cells) {
          const dist = Math.hypot((x - 0.5) * 1.05, (y - 0.43) * 1.05);
          const pulse = 0.012 * Math.sin(t * 2.6 + x * 6 + y * 5);
          const radius = 0.08 + strength * 0.065 + pulse;
          let energy = Math.max(0, 1 - dist / radius);
          if (target) {
            const dp = Math.hypot(x - target.x, y - target.y);
            energy = Math.max(energy, (1 - dp / 0.15) * 0.72);
          }
          for (const ripple of ripples.current) {
            const age = (now - ripple.t) / 1100;
            const d = Math.hypot(x - ripple.x, y - ripple.y);
            const band =
              Math.max(0, 1 - Math.abs(d - age * 0.42) / 0.065) * (1 - age);
            energy = Math.max(energy, band * 0.92);
          }
          if (energy > 0.08) {
            ctx.fillStyle =
              skin.operation[energy > 0.68 ? 0 : energy > 0.36 ? 1 : 2];
            ctx.fill(shape);
          }
        }

        ctx.save();
        ctx.globalCompositeOperation = "lighter";
        ctx.fillStyle = glow;
        ctx.fillRect(0, 0, w, h);
        ctx.restore();

        ctx.strokeStyle = wire;
        ctx.lineWidth = 1.05;
        ctx.globalAlpha = 0.72;
        ctx.stroke(mesh);
        ctx.globalAlpha = 0.92;
        ctx.lineWidth = 1.5;
        ctx.stroke(rulers);
        ctx.globalAlpha = 1;

        // CRT grille and scanlines.
        ctx.fillStyle = "rgba(0, 0, 0, 0.2)";
        for (let x = 0; x < w; x += 3) ctx.fillRect(x, 0, 1, h);
        ctx.fillStyle = "rgba(0, 0, 0, 0.1)";
        for (let y = 0; y < h; y += 3) ctx.fillRect(0, y, w, 1);
      };
    },
    [intensity, interactive],
  );
  const ref = useCanvas(prepare);

  return (
    <div className={className ? `eu-atf ${className}` : "eu-atf"}>
      <div
        className="eu-atf-stage"
        onPointerMove={(event) => {
          if (interactive) pointer.current = position(event);
        }}
        onPointerLeave={() => {
          pointer.current = null;
        }}
        onClick={(event) => {
          if (
            interactive &&
            !window.matchMedia("(prefers-reduced-motion: reduce)").matches
          ) {
            ripples.current.push({ ...position(event), t: performance.now() });
          }
        }}
      >
        <canvas
          ref={ref}
          className="eu-atf-canvas"
          role="img"
          aria-label={ariaLabel}
        />
      </div>
    </div>
  );
}
