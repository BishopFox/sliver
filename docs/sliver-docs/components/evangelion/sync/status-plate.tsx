import type { HTMLAttributes, ReactNode } from "react";

/**
 * EvaStatusPlate: a state badge. An outlined plate whose colour follows its
 * tone; the alert tone fills it. Announces changes politely by default.
 */

export type EvaStatusTone = "neutral" | "ok" | "warn" | "alert";

const DEFAULT_LABEL: Record<EvaStatusTone, string> = {
  neutral: "STANDBY",
  ok: "NOMINAL",
  warn: "WARNING",
  alert: "ALERT",
};

export interface EvaStatusPlateProps
  extends Omit<HTMLAttributes<HTMLDivElement>, "children"> {
  tone?: EvaStatusTone;
  /** main text; defaults to a word for the tone. null hides it. */
  label?: ReactNode;
  /** secondary text after the label, in the accent face */
  labelJp?: ReactNode;
  /** role="status" with aria-live="polite"; false for a static badge */
  live?: boolean;
}

export function EvaStatusPlate({
  tone = "neutral",
  label,
  labelJp,
  live = true,
  className,
  ...rest
}: EvaStatusPlateProps) {
  const text = label === undefined ? DEFAULT_LABEL[tone] : label;
  return (
    <div
      role={live ? "status" : undefined}
      aria-live={live ? "polite" : undefined}
      {...rest}
      className={["eu-sync-plate", "eu-sync-part", className]
        .filter(Boolean)
        .join(" ")}
      data-tone={tone}
    >
      {text}
      {labelJp != null ? (
        <>
          {text != null ? " " : null}
          <i>{labelJp}</i>
        </>
      ) : null}
    </div>
  );
}
