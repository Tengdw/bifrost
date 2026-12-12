import { useSyncExternalStore } from "react";
import type { MouseEvent } from "react";

const routeChange = "workspace-route-change";

export function subscribeWorkspaceLocation(listener: () => void) {
  window.addEventListener("popstate", listener);
  window.addEventListener("hashchange", listener);
  window.addEventListener(routeChange, listener);
  return () => {
    window.removeEventListener("popstate", listener);
    window.removeEventListener("hashchange", listener);
    window.removeEventListener(routeChange, listener);
  };
}

function currentLocation() {
  return (
    window.location.pathname + window.location.search + window.location.hash
  );
}

export function useWorkspaceLocation() {
  return useSyncExternalStore(subscribeWorkspaceLocation, currentLocation);
}

export function navigateWorkspace(href: string, state: object | null = null) {
  const url = new URL(href, window.location.href);
  const next = url.pathname + url.search + url.hash;
  if (next === currentLocation()) return;
  window.history.pushState(state, "", next);
  window.dispatchEvent(new Event(routeChange));
}

export function followWorkspaceLink(
  event: MouseEvent<HTMLAnchorElement>,
  navigate: (href: string) => void = navigateWorkspace,
) {
  const link = event.currentTarget;
  if (
    event.defaultPrevented ||
    event.button !== 0 ||
    event.metaKey ||
    event.ctrlKey ||
    event.shiftKey ||
    event.altKey ||
    (link.target && link.target !== "_self") ||
    link.hasAttribute("download") ||
    link.origin !== window.location.origin
  ) {
    return;
  }

  event.preventDefault();
  navigate(link.href);
}
