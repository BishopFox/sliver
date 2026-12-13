import { useTheme } from "next-themes";

export enum Themes {
  DARK = "dark",
  LIGHT = "light",
}

// Embedded renderers need the active palette, even when EVA overrides the preference.
export function useDisplayTheme() {
  const { forcedTheme, theme } = useTheme();
  return forcedTheme ?? theme;
}
