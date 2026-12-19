import { Themes, useDisplayTheme } from "@/util/themes";
import React from "react";

type MermaidProps = {
  diagram: string;
  minHeight?: number;
};

const Mermaid = ({ diagram, minHeight }: MermaidProps) => {
  const theme = useDisplayTheme();
  const containerRef = React.useRef<HTMLDivElement>(null);
  const [expanded, setExpanded] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const normalizedMinHeight =
    Number.isFinite(minHeight) && minHeight
      ? Math.min(1200, Math.max(120, Math.floor(minHeight)))
      : undefined;

  React.useEffect(() => {
    let cancelled = false;
    const target = containerRef.current;
    const source = diagram.trim();

    if (!target || !source) {
      return;
    }

    const renderDiagram = async () => {
      try {
        const mermaidModule = await import("mermaid");
        const mermaid = mermaidModule.default;
        const mermaidTheme = theme === Themes.LIGHT ? "default" : "dark";

        mermaid.initialize({
          startOnLoad: false,
          securityLevel: "strict",
          theme: mermaidTheme,
        });

        const graphId = `sliver-mermaid-${Math.random()
          .toString(36)
          .slice(2, 10)}`;
        const { svg, bindFunctions } = await mermaid.render(graphId, source);

        if (cancelled || !containerRef.current) {
          return;
        }

        target.innerHTML = svg;
        bindFunctions?.(target);

        const svgEl = target.querySelector("svg");
        if (svgEl) {
          // Treat minh as a preferred size. The article width takes priority.
          const { width, height } = svgEl.viewBox.baseVal;
          if (width > 0 && height > 0) {
            const scale = Math.max(1, (normalizedMinHeight ?? 0) / height);
            target.style.setProperty("--diagram-width", `${width}px`);
            svgEl.style.maxWidth = `${width * scale}px`;
          }
          svgEl.style.width = "100%";
          svgEl.style.height = "auto";
        }

        setError(null);
      } catch (renderError) {
        if (cancelled || !containerRef.current) {
          return;
        }
        containerRef.current.innerHTML = "";
        const message =
          renderError instanceof Error
            ? renderError.message
            : "Unknown Mermaid rendering error";
        setError(message);
      }
    };

    void renderDiagram();

    return () => {
      cancelled = true;
      if (target) {
        target.innerHTML = "";
      }
    };
  }, [diagram, normalizedMinHeight, theme]);

  if (error) {
    return (
      <div className="not-prose my-6 rounded-2xl bg-danger-soft p-4 text-sm text-danger-soft-foreground">
        Failed to render Mermaid diagram: {error}
      </div>
    );
  }

  return (
    <div className="not-prose @container my-6">
      <div className="overflow-x-auto [&_svg]:mx-auto">
        <div
          ref={containerRef}
          className={expanded ? "@max-3xl:min-w-(--diagram-width)" : undefined}
        />
      </div>
      <button
        type="button"
        className="block cursor-pointer py-2 text-sm font-medium text-accent hover:underline @3xl:hidden"
        onClick={() => setExpanded((value) => !value)}
      >
        {expanded ? "Fit to width" : "Enlarge diagram"}
      </button>
    </div>
  );
};

export default Mermaid;
