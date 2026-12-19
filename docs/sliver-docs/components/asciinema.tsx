import "asciinema-player/dist/bundle/asciinema-player.css";
import captions from "@/util/__generated__/recording-labels.json";
import sizes from "@/util/__generated__/recording-sizes.json";
import React from "react";

export const consolePreview = "/asciinema/console-preview.cast";
export const recordingLabels: Readonly<Record<string, string | undefined>> = captions;
const recordingSizes: Readonly<Record<string, { rows: string; cols: string } | undefined>> = sizes;

type AsciinemaPlayerProps = {
  src: string;
  className?: string;
  hideControls?: boolean;
  onPlayingChange?: (playing: boolean) => void;
  paused?: boolean;

  cols?: string;
  rows?: string;
  autoPlay?: boolean;
  preload?: boolean;
  loop?: boolean | number;
  startAt?: number | string;
  speed?: number;
  idleTimeLimit?: number;
  theme?: string;
  poster?: string;
  fit?: string;
  fontSize?: string;
};

function AsciinemaPlayer({
  src,
  className,
  hideControls,
  onPlayingChange,
  paused,
  cols,
  rows,
  autoPlay,
  preload,
  loop,
  startAt,
  speed,
  idleTimeLimit,
  theme,
  poster,
  fit,
  fontSize,
}: AsciinemaPlayerProps) {
  const recordedSize = recordingSizes[new URL(src, "https://recording.invalid").pathname];
  const playerCols = recordedSize?.cols || cols;
  const playerRows = recordedSize?.rows || rows;
  const ref = React.useRef<HTMLDivElement>(null);
  const playerRef = React.useRef<ReturnType<
    typeof import("asciinema-player").create
  > | null>(null);
  const [prefersReducedMotion, setPrefersReducedMotion] = React.useState(false);
  const [player, setPlayer] =
    React.useState<typeof import("asciinema-player")>();
  const asciinemaOptions = React.useMemo(
    () => ({
      autoPlay: prefersReducedMotion ? false : autoPlay,
      cols: playerCols,
      controls: hideControls ? false : undefined,
      fit,
      fontSize,
      idleTimeLimit,
      loop: prefersReducedMotion ? false : loop,
      poster,
      preload,
      rows: playerRows,
      speed,
      startAt,
      theme,
    }),
    [
      autoPlay,
      playerCols,
      fit,
      fontSize,
      hideControls,
      idleTimeLimit,
      loop,
      poster,
      preload,
      prefersReducedMotion,
      playerRows,
      speed,
      startAt,
      theme,
    ],
  );
  React.useEffect(() => {
    const mediaQuery = window.matchMedia("(prefers-reduced-motion: reduce)");
    const syncPreference = () => setPrefersReducedMotion(mediaQuery.matches);
    syncPreference();
    mediaQuery.addEventListener("change", syncPreference);
    return () => mediaQuery.removeEventListener("change", syncPreference);
  }, []);
  React.useEffect(() => {
    import("asciinema-player").then((p) => {
      setPlayer(p);
    });
  }, []);
  React.useEffect(() => {
    const currentRef = ref.current;
    const instance = player?.create(src, currentRef, asciinemaOptions);
    playerRef.current = instance;
    if (instance && onPlayingChange) {
      instance.addEventListener("playing", () => onPlayingChange(true));
      instance.addEventListener("pause", () => onPlayingChange(false));
      instance.addEventListener("ended", () => onPlayingChange(false));
    }
    return () => {
      playerRef.current = null;
      instance?.dispose();
    };
  }, [src, player, asciinemaOptions, onPlayingChange]);

  // Controlled backgrounds pause in place without restarting the recording.
  React.useEffect(() => {
    const instance = playerRef.current;
    if (!instance || paused === undefined || prefersReducedMotion) return;
    if (paused) void instance.pause();
    else void instance.play();
  }, [paused, prefersReducedMotion, src, player, asciinemaOptions]);

  return (
    <div
      ref={ref}
      className={[
        className,
        hideControls ? "sliver-asciinema-controls-hidden" : undefined,
      ]
        .filter(Boolean)
        .join(" ")}
    />
  );
}

export default AsciinemaPlayer;
