import { useEffect, useRef, useState } from "react";
import { accountProviders, accounts, RequestError } from "../../api/snapshots";
import type { Account } from "../../api/snapshots";
import { Button } from "../../shared/ui/components";
import { Replay } from "../replay/Replay";
import { Accounts } from "./Accounts";
import "./accounts-page.css";

interface ListState<T> {
  status: "loading" | "failed" | "ready";
  items?: T[];
}

function useAccountList<T>(
  read: (signal: AbortSignal) => Promise<T[]>,
  onUnauthorized: () => void,
) {
  const [state, setState] = useState<ListState<T>>({ status: "loading" });
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    read(controller.signal)
      .then((items) => {
        if (!controller.signal.aborted) setState({ items, status: "ready" });
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return;
        if (error instanceof RequestError && error.status === 401) {
          onUnauthorized();
        } else {
          setState((previous) => ({ ...previous, status: "failed" }));
        }
      });
    return () => controller.abort();
  }, [read, revision, onUnauthorized]);

  function reload(updateItems?: (items: T[]) => T[]) {
    setState((previous) => ({
      status: "loading",
      items: updateItems ? updateItems(previous.items ?? []) : previous.items,
    }));
    setRevision((previous) => previous + 1);
  }

  return { ...state, reload };
}

function ReadFailure({
  subject,
  onRetry,
}: {
  subject: string;
  onRetry: () => void;
}) {
  return (
    <div className="bf-accounts-read-failure">
      <span role="alert">{subject}列表读取失败</span>
      <Button
        variant="link"
        onClick={onRetry}
        aria-label={`重新读取${subject}列表`}
      >
        重新读取
      </Button>
    </div>
  );
}

export function AccountsPage({
  onUnauthorized,
  replayAvailable,
}: {
  onUnauthorized: () => void;
  replayAvailable: boolean;
}) {
  const accountList = useAccountList(accounts, onUnauthorized);
  const providerList = useAccountList(accountProviders, onUnauthorized);
  const [selected, setSelected] = useState<string>();
  const replayTrigger = useRef<HTMLElement>(null);
  const target = accountList.items?.find(
    (account) => account.id === selected && account.features.tradeReplay,
  );

  function updateAccount(updated: Account) {
    accountList.reload((items) =>
      items.some((account) => account.id === updated.id)
        ? items.map((account) =>
            account.id === updated.id ? updated : account,
          )
        : [...items, updated],
    );
  }

  const accountFeedback = {
    loading: <p role="status">正在读取账号…</p>,
    failed: <ReadFailure subject="账号" onRetry={() => accountList.reload()} />,
    ready: null,
  }[accountList.status];
  const providerFeedback = {
    loading: <p role="status">正在读取交易所…</p>,
    failed: (
      <ReadFailure subject="交易所" onRetry={() => providerList.reload()} />
    ),
    ready:
      providerList.items?.length === 0 ? (
        <p role="status">暂无可用交易所。</p>
      ) : null,
  }[providerList.status];

  return (
    <div className="bf-accounts-page">
      <Accounts
        items={accountList.items}
        providers={providerList.items ?? []}
        onChange={updateAccount}
        onUnauthorized={onUnauthorized}
        expandedAccountId={selected}
        onReplay={
          replayAvailable
            ? (account, trigger) => {
                replayTrigger.current = trigger;
                setSelected(account.id);
              }
            : undefined
        }
        feedback={
          (accountFeedback || providerFeedback) && (
            <>
              {accountFeedback}
              {providerFeedback}
            </>
          )
        }
      />
      {target && (
        <div className="bf-accounts-replay">
          <Replay
            key={target.id}
            account={target}
            onUnauthorized={onUnauthorized}
            onClose={() => {
              setSelected(undefined);
              replayTrigger.current?.focus();
            }}
          />
        </div>
      )}
    </div>
  );
}
