import { useEffect, useRef } from "react";

export type PrepareCanvas = (
  ctx: CanvasRenderingContext2D,
  width: number,
  height: number,
) => (time: number, moving: boolean) => void;

/** Share the EVA canvas lifecycle and keep a still frame for reduced motion. */
export function useCanvas(prepare: PrepareCanvas, paused = false) {
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const elapsed = useRef(0);

  useEffect(() => {
    const canvas = canvasRef.current;
    const ctx = canvas?.getContext("2d");
    if (!canvas || !ctx) return;

    const motion = window.matchMedia("(prefers-reduced-motion: reduce)");
    let inView = false;
    let last = 0;
    let frame = 0;
    let paint: ReturnType<PrepareCanvas> | undefined;

    function tick(now: number) {
      // Keep decorative canvases at or below 30 fps on high-refresh screens.
      if (now - last >= 1000 / 30 - 1) {
        elapsed.current += Math.min(0.08, (now - last) / 1000);
        last = now;
        paint?.(elapsed.current, true);
      }
      frame = requestAnimationFrame(tick);
    }

    function sync() {
      cancelAnimationFrame(frame);
      if (!inView || document.hidden || !paint) return;
      const moving = !motion.matches && !paused;
      paint(elapsed.current, moving);
      if (moving) {
        last = performance.now();
        frame = requestAnimationFrame(tick);
      }
    }

    const resize = new ResizeObserver(([{ contentRect }]) => {
      const { width, height } = contentRect;
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.round(width * dpr);
      canvas.height = Math.round(height * dpr);
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      paint = width && height ? prepare(ctx, width, height) : undefined;
      sync();
    });
    const visibility = new IntersectionObserver(([entry]) => {
      inView = entry.isIntersecting;
      sync();
    });

    resize.observe(canvas);
    visibility.observe(canvas);
    document.addEventListener("visibilitychange", sync);
    motion.addEventListener("change", sync);
    return () => {
      cancelAnimationFrame(frame);
      resize.disconnect();
      visibility.disconnect();
      motion.removeEventListener("change", sync);
      document.removeEventListener("visibilitychange", sync);
    };
  }, [prepare, paused]);

  return canvasRef;
}
