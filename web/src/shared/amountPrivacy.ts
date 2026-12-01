import { useSyncExternalStore } from "react";

export const MASKED_AMOUNT = "****";
// 采集缺价原因中包含原币数量，保留标的、单位与缺价说明。
export function maskDiagnostic(text: string) {
  return text.replace(/-?\d+(?:\.\d+)?(?= (?:单位|股)缺价)/g, MASKED_AMOUNT);
}

const storageKey = "bifrost.amountsHidden";
const changeEvent = "bifrost:amount-visibility";
let sessionOverride: boolean | undefined;

function readPreference() {
  if (sessionOverride !== undefined) return sessionOverride;
  try {
    return localStorage.getItem(storageKey) === "true";
  } catch {
    return false;
  }
}

function subscribe(listener: () => void) {
  window.addEventListener(changeEvent, listener);
  window.addEventListener("storage", listener);
  return () => {
    window.removeEventListener(changeEvent, listener);
    window.removeEventListener("storage", listener);
  };
}

export function useAmountsHidden() {
  return useSyncExternalStore(subscribe, readPreference);
}

export function setAmountsHidden(hidden: boolean) {
  try {
    localStorage.setItem(storageKey, String(hidden));
    sessionOverride = undefined;
  } catch {
    // 存储不可用时，仍允许在当前页面切换。
    sessionOverride = hidden;
  }
  window.dispatchEvent(new Event(changeEvent));
}
