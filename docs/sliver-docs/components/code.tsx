import { Themes, useDisplayTheme } from "@/util/themes";
import Editor, { loader } from "@monaco-editor/react";
import React from "react";

export type CodeSchema = {
  name: string;
  script_type: string;
  source_code: string;
};

export type CodeViewerProps = {
  script: CodeSchema;
  fontSize?: number;

  className?: string;
};

const CodeViewer = (props: CodeViewerProps) => {
  const theme = useDisplayTheme();

  // Editor
  loader.config({ paths: { vs: "/js/monaco" } });

  const vsTheme = React.useMemo(() => {
    return theme === Themes.DARK ? "vs-dark" : undefined;
  }, [theme]);
  const language = React.useMemo(() => {
    switch (props.script?.script_type) {
      case "bash":
        return "shell";
      default:
        return props.script?.script_type || "shell";
    }
  }, [props]);

  const [scriptSourceCode, setScriptSourceCode] = React.useState(
    props.script.source_code
  );
  const [fontSize, setFontSize] = React.useState(props.fontSize || 13);
  const editorContainerClassName =
    "col-span-12 mt-4 overflow-hidden rounded-2xl border border-separator bg-surface-secondary";

  return (
    <div className={editorContainerClassName}>
      <Editor
        className={props.className || "min-h-[200px]"}
        theme={vsTheme}
        defaultLanguage={language}
        defaultValue={scriptSourceCode}
        onChange={(value, event) => {
          setScriptSourceCode(value || "");
        }}
        options={{
          readOnly: true,
          fontFamily: "Fira Code",
          fontLigatures: true,
          fontSize: fontSize,
        }}
      />
    </div>
  );
};

export default CodeViewer;
