import type { ReactNode } from "react";

/**
 * Keep the wrapper tree stable so changing modes does not remount the reader.
 */
export function EvaShell({
  enabled = true,
  theme = "original",
  postProcessing = true,
  className,
  children,
}: {
  enabled?: boolean;
  theme?: "original";
  postProcessing?: boolean;
  className?: string;
  children: ReactNode;
}) {
  return (
    <div className={enabled ? "eva-root" : undefined}>
      <div
        className={[enabled && "eu-shell", className].filter(Boolean).join(" ")}
        data-theme={enabled && theme === "original" ? "amber" : undefined}
        data-halation={enabled ? (postProcessing ? "on" : "off") : undefined}
      >
        {children}
      </div>
    </div>
  );
}
