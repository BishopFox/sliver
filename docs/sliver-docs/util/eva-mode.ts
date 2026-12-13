import { useSyncExternalStore } from "react";

const preference = "sliver-docs-eva";
let fallback: boolean | undefined;

function readMode() {
  if (fallback !== undefined) return fallback;
  try {
    return localStorage.getItem(preference) === "on";
  } catch {
    return false;
  }
}

function subscribe(update: () => void) {
  window.addEventListener(preference, update);
  window.addEventListener("storage", update);
  return () => {
    window.removeEventListener(preference, update);
    window.removeEventListener("storage", update);
  };
}

export function useEvaMode() {
  return useSyncExternalStore(subscribe, readMode, () => false);
}

export function toggleEvaMode() {
  const enabled = !readMode();
  try {
    localStorage.setItem(preference, enabled ? "on" : "off");
    fallback = undefined;
  } catch {
    // Keep the setting in this tab when storage is blocked or full.
    fallback = enabled;
  }
  window.dispatchEvent(new Event(preference));
}
