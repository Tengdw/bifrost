import type { MouseEvent } from "react";
import {
  followWorkspaceLink,
  navigateWorkspace,
} from "../../workspaceNavigation";

export function accountReplayOrigin() {
  const state: unknown = window.history.state;
  if (
    state &&
    typeof state === "object" &&
    "accountReplayId" in state &&
    typeof state.accountReplayId === "string"
  ) {
    return state.accountReplayId;
  }
}

export function followAccountReplayLink(
  event: MouseEvent<HTMLAnchorElement>,
  accountReplayId: string,
) {
  followWorkspaceLink(event, (href) => {
    const state = { ...window.history.state, accountReplayId };
    // 返回原历史条目时，账号列表重新加载后仍能定位原入口。
    window.history.replaceState(state, "");
    navigateWorkspace(href, state);
  });
}

export function followAccountReplayReturn(
  event: MouseEvent<HTMLAnchorElement>,
  accountReplayId: string,
) {
  followWorkspaceLink(event, (href) =>
    navigateWorkspace(href, { accountReplayId }),
  );
}

export function navigateAccountReplayWorkspace(href: string) {
  const accountReplayId = accountReplayOrigin();
  navigateWorkspace(href, accountReplayId ? { accountReplayId } : null);
}

export { navigateAccountReplayWorkspace as changeReplaySelection };
