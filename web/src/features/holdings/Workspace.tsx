import { useEffect, useState } from "react";
import { Alert, Button, Select, Table } from "antd";
import { accounts, refresh, sync, RequestError } from "../../api/snapshots";
import type { Account, SyncStatus, Wallet } from "../../api/snapshots";
import {
  accountLabel,
  orderedScopes,
  scopeLabel,
} from "../../shared/accountScopes";
import { Latest } from "./Latest";

function enabledSelection(accounts: Account[], selected: string[]) {
  return accounts.filter(
    (account) =>
      !account.disabledAt &&
      (!selected.length || selected.includes(account.id)),
  );
}

export function Workspace() {
  const [items, setItems] = useState<Account[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [wallets, setWallets] = useState<Wallet[]>([]);
  const [version, setVersion] = useState(0);
  const [error, setError] = useState("");
  const [statuses, setStatuses] = useState<SyncStatus[]>([]);
  const [tasks, setTasks] = useState<string[]>([]);
  const [sending, setSending] = useState(false);
  const refreshAccounts = enabledSelection(items, selected);
  const refreshScopes = orderedScopes(
    refreshAccounts.flatMap((account) => account.wallets),
  );
  const selectedScopes = wallets.filter((wallet) =>
    refreshScopes.includes(wallet),
  );
  const accountLabels = new Map(
    items.map((account) => [account.id, accountLabel(account)]),
  );

  function selectAccounts(ids: string[]) {
    setSelected(ids);
    const scopes = new Set(
      enabledSelection(items, ids).flatMap((account) => account.wallets),
    );
    setWallets((current) => current.filter((wallet) => scopes.has(wallet)));
  }

  useEffect(() => {
    const c = new AbortController();
    accounts(c.signal)
      .then((next) => {
        if (!c.signal.aborted) setItems(next);
      })
      .catch((e: unknown) => {
        if (!c.signal.aborted)
          setError(
            e instanceof RequestError && e.status === 401
              ? "会话已过期，请重新登录。"
              : "账号列表读取失败，请重试。",
          );
      });
    return () => c.abort();
  }, [version]);
  useEffect(() => {
    if (!tasks.length) return;
    const c = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function poll() {
      try {
        const rows = (
          await Promise.all(tasks.map((id) => sync(id, c.signal)))
        ).flat();
        if (c.signal.aborted) return;
        setStatuses(rows);
        if (rows.some((r) => r.state === "running"))
          timer = setTimeout(() => void poll(), 1000);
        else {
          setTasks([]);
          setVersion((v) => v + 1);
        }
      } catch {
        if (!c.signal.aborted) {
          setError("刷新状态读取失败，请重新读取。");
          setTasks([]);
        }
      }
    }
    void poll();
    return () => {
      c.abort();
      clearTimeout(timer);
    };
  }, [tasks]);
  async function request() {
    setError("");
    setSending(true);
    try {
      const ids = refreshAccounts.map(({ id }) => id);
      if (!ids.length) {
        setError("请先绑定或选择已启用账号。");
        return;
      }
      const result = await refresh(
        ids,
        selectedScopes.length ? selectedScopes : undefined,
      );
      setTasks([...new Set(result.map((r) => r.batchId))]);
      if (!result.length) setError("本次选择没有可采集的钱包。");
      else if (result.some((r) => r.state === "already_running"))
        setError("正在复用已有刷新任务。");
    } catch {
      setError("无法开始刷新，请确认账号已启用并重试。");
    } finally {
      setSending(false);
    }
  }
  return (
    <>
      <section className="bf-panel" aria-labelledby="collection-controls-title">
        <div className="bf-panel-heading">
          <div>
            <h2 id="collection-controls-title">采集范围</h2>
            <p>选择需要查看的账号，以及本次采集的钱包。</p>
          </div>
        </div>
        <div className="controls">
          <label>
            账号范围
            <Select
              mode="multiple"
              allowClear
              aria-label="账号范围"
              placeholder="全部账号"
              value={selected}
              onChange={selectAccounts}
              options={items.map((a) => ({
                value: a.id,
                label: accountLabel(a),
              }))}
            />
          </label>
          <label>
            刷新钱包
            <Select
              mode="multiple"
              allowClear
              aria-label="刷新钱包"
              placeholder="所选启用账号的全部钱包"
              disabled={refreshScopes.length === 0}
              value={selectedScopes}
              onChange={setWallets}
              options={refreshScopes.map((value) => ({
                value,
                label: scopeLabel(value),
              }))}
            />
          </label>
          <div className="bf-actions">
            <Button
              type="primary"
              loading={sending}
              disabled={refreshScopes.length === 0}
              onClick={() => void request()}
            >
              立即采集
            </Button>
            <Button onClick={() => setVersion((v) => v + 1)}>重新读取</Button>
          </div>
        </div>
        {tasks.length > 0 && (
          <p className="bf-panel-note" role="status">
            正在跟踪采集进度…
          </p>
        )}
        {error && <Alert type="info" message={error} />}
        {statuses.length > 0 && (
          <Table
            className="bf-sync-table"
            size="small"
            scroll={{ x: 560 }}
            rowKey={(r) => r.batchId + r.accountId + r.wallet}
            pagination={false}
            dataSource={statuses}
            columns={[
              {
                title: "账号",
                dataIndex: "accountId",
                render: (id: string) => accountLabels.get(id) ?? id,
              },
              {
                title: "钱包",
                dataIndex: "wallet",
                render: scopeLabel,
              },
              {
                title: "状态",
                dataIndex: "state",
                render: (state: SyncStatus["state"]) => (
                  <span className="bf-status" data-state={state}>
                    {state}
                  </span>
                ),
              },
              {
                title: "说明",
                dataIndex: "reason",
                render: (_, row) =>
                  [row.reason, row.positionReason].filter(Boolean).join("；") ||
                  "—",
              },
            ]}
          />
        )}
      </section>
      <Latest
        accountIds={selected}
        revision={version}
        managed
        accountNames={items}
      />
    </>
  );
}
